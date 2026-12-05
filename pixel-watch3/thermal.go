//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultThermalDir = "/sys/class/thermal"

	skinWarnC     = 43.0
	skinCriticalC = 48.0
	socWarnC      = 70.0
	socCriticalC  = 85.0

	thermalWarnBrightnessCap     = 40
	thermalCriticalBrightnessCap = 15
)

// ThermalLevel categorizes wrist and SoC thermal headroom.
type ThermalLevel string

const (
	ThermalNominal  ThermalLevel = "nominal"
	ThermalWarning  ThermalLevel = "warning"
	ThermalCritical ThermalLevel = "critical"
)

// ThermalZoneReading represents one /sys/class/thermal/thermal_zoneN sensor.
type ThermalZoneReading struct {
	Name   string  `json:"name"`
	Type   string  `json:"type"`
	TempC  float64 `json:"temp_c"`
	IsSkin bool    `json:"is_skin"`
}

// ThermalSnapshot summarizes all thermal zones and active throttling policy.
type ThermalSnapshot struct {
	Level     ThermalLevel         `json:"level"`
	MaxSkinC  float64              `json:"max_skin_c"`
	MaxSoCC   float64              `json:"max_soc_c"`
	Throttled bool                 `json:"throttled"`
	Zones     []ThermalZoneReading `json:"zones,omitempty"`
}

func isSkinThermalZone(zoneType string) bool {
	t := strings.ToLower(zoneType)
	for _, kw := range []string{"skin", "battery", "quiet", "xo-therm", "case", "back", "display"} {
		if strings.Contains(t, kw) {
			return true
		}
	}
	return false
}

func readThermalZones(dir string) []ThermalZoneReading {
	if dir == "" {
		dir = defaultThermalDir
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []ThermalZoneReading
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), "thermal_zone") {
			continue
		}
		zdir := filepath.Join(dir, e.Name())
		rawTemp := readAttribute(zdir, "temp")
		if rawTemp == "" {
			continue
		}
		milliC, err := strconv.Atoi(rawTemp)
		if err != nil || milliC < -40000 || milliC > 150000 {
			continue
		}
		ztype := nonEmpty(readAttribute(zdir, "type"), e.Name())
		out = append(out, ThermalZoneReading{
			Name:   e.Name(),
			Type:   ztype,
			TempC:  float64(milliC) / 1000.0,
			IsSkin: isSkinThermalZone(ztype),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// ThermalManager monitors wrist/SoC thermal zones and protects the wearer via OLED brightness throttling.
type ThermalManager struct {
	mu           sync.Mutex
	rt           *osRuntime
	thermalDir   string
	level        ThermalLevel
	throttled    bool
	zones        []ThermalZoneReading
	maxSkinC     float64
	maxSoCC      float64
	pollInterval time.Duration
}

func newThermalManager(rt *osRuntime, thermalDir string) *ThermalManager {
	if thermalDir == "" {
		thermalDir = defaultThermalDir
	}
	tm := &ThermalManager{
		rt:           rt,
		thermalDir:   thermalDir,
		level:        ThermalNominal,
		pollInterval: 10 * time.Second,
	}
	tm.SampleOnce()
	return tm
}

func (t *ThermalManager) SampleOnce() ThermalSnapshot {
	zones := readThermalZones(t.thermalDir)
	var maxSkin, maxSoC float64
	for _, z := range zones {
		if z.IsSkin {
			if z.TempC > maxSkin {
				maxSkin = z.TempC
			}
		} else if z.TempC > maxSoC {
			maxSoC = z.TempC
		}
	}

	next := ThermalNominal
	switch {
	case maxSkin >= skinCriticalC || maxSoC >= socCriticalC:
		next = ThermalCritical
	case maxSkin >= skinWarnC || maxSoC >= socWarnC:
		next = ThermalWarning
	}

	t.mu.Lock()
	prev := t.level
	// Hysteresis before clearing throttle so brightness does not oscillate at boundary.
	if next == ThermalNominal && prev != ThermalNominal {
		if maxSkin >= skinWarnC-3.0 || maxSoC >= socWarnC-5.0 {
			next = ThermalWarning
		}
	}
	t.level = next
	t.throttled = next != ThermalNominal
	t.zones = zones
	t.maxSkinC = maxSkin
	t.maxSoCC = maxSoC
	snap := t.snapshotLocked()
	t.mu.Unlock()

	if t.rt != nil {
		if t.rt.power != nil {
			switch next {
			case ThermalCritical:
				if t.rt.power.Snapshot().ActiveBrightPct > thermalCriticalBrightnessCap {
					_ = t.rt.power.SetActiveBrightness(thermalCriticalBrightnessCap)
				}
			case ThermalWarning:
				if t.rt.power.Snapshot().ActiveBrightPct > thermalWarnBrightnessCap {
					_ = t.rt.power.SetActiveBrightness(thermalWarnBrightnessCap)
				}
			case ThermalNominal:
				if prev != ThermalNominal && t.rt.store != nil {
					_ = t.rt.power.SetActiveBrightness(t.rt.store.Config().ActiveBrightness)
				}
			}
		}
		if next != prev {
			if t.rt.logs != nil {
				t.rt.logs.Log("warn", "thermal", "state %s -> %s (skin=%.1fC soc=%.1fC)", prev, next, maxSkin, maxSoC)
			}
			if t.rt.bus != nil {
				t.rt.bus.Publish(OSEvent{
					Topic:  "thermal",
					Type:   string(next),
					Source: "thermal-mgr",
					Payload: map[string]any{
						"skin_c": maxSkin,
						"soc_c":  maxSoC,
					},
				})
			}
		}
	}
	return snap
}

func (t *ThermalManager) Snapshot() ThermalSnapshot {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.snapshotLocked()
}

func (t *ThermalManager) snapshotLocked() ThermalSnapshot {
	return ThermalSnapshot{
		Level:     t.level,
		MaxSkinC:  t.maxSkinC,
		MaxSoCC:   t.maxSoCC,
		Throttled: t.throttled,
		Zones:     append([]ThermalZoneReading(nil), t.zones...),
	}
}

func (t *ThermalManager) Run(ctx context.Context) error {
	if t.rt != nil && t.rt.logs != nil {
		t.rt.logs.Log("info", "thermal-mgr", "thermal monitor started (zones=%d)", len(t.Snapshot().Zones))
	}
	ticker := time.NewTicker(t.pollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			t.SampleOnce()
		}
	}
}

func runThermalCommand(out io.Writer, args []string, rt *osRuntime) error {
	if rt == nil || rt.thermal == nil {
		return errors.New("thermal manager unavailable")
	}
	var snap ThermalSnapshot
	if len(args) == 0 || (len(args) == 1 && args[0] == "status") {
		snap = rt.thermal.Snapshot()
	} else if len(args) == 1 && args[0] == "sample" {
		snap = rt.thermal.SampleOnce()
	} else {
		return errors.New("usage: thermal status | thermal sample")
	}
	fmt.Fprintf(out, "Thermal: level=%s throttled=%v skin=%.1fC soc=%.1fC zones=%d\n",
		snap.Level, snap.Throttled, snap.MaxSkinC, snap.MaxSoCC, len(snap.Zones))
	for _, z := range snap.Zones {
		kind := "soc"
		if z.IsSkin {
			kind = "skin"
		}
		fmt.Fprintf(out, "  %-14s %-18s (%s) %.1fC\n", z.Name, z.Type, kind, z.TempC)
	}
	return nil
}
