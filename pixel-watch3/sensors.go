//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultIIODir = "/sys/bus/iio/devices"

	// Feature bitmask matching Protocol.java / kernel/proto.h (bits 0..3).
	sensorFeatureHR         byte = 1 << 0
	sensorFeatureSteps      byte = 1 << 1
	sensorFeatureGNSS       byte = 1 << 2
	sensorFeatureAutoBright byte = 1 << 3
)

// AccelSample holds 3-axis acceleration in m/s^2.
type AccelSample struct {
	Valid bool    `json:"valid"`
	X     float64 `json:"x"`
	Y     float64 `json:"y"`
	Z     float64 `json:"z"`
}

// SensorSnapshot summarizes current Linux IIO watch telemetry.
type SensorSnapshot struct {
	Devices        []string    `json:"devices,omitempty"`
	SupportedMask  byte        `json:"supported_mask"`
	EnabledMask    byte        `json:"enabled_mask"`
	Steps          uint32      `json:"steps"`
	HasSteps       bool        `json:"has_steps"`
	HeartRateBPM   uint16      `json:"heart_rate_bpm"`
	HasHeartRate   bool        `json:"has_heart_rate"`
	AmbientLux     float64     `json:"ambient_lux"`
	HasAmbientLux  bool        `json:"has_ambient_lux"`
	Accel          AccelSample `json:"accel"`
	WristWakeCount uint64      `json:"wrist_wake_count"`
}

func readFloatAttr(dir, name string) (float64, bool) {
	raw := readAttribute(dir, name)
	if raw == "" {
		return 0, false
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	return v, true
}

// luxToBrightness maps ambient light in lux to a comfortable circular OLED brightness percentage.
func luxToBrightness(lux float64) int {
	switch {
	case lux < 0:
		return 20
	case lux <= 10:
		return 15
	case lux <= 100:
		return 25 + int((lux-10)*30/90) // 25..55%
	case lux <= 1000:
		return 55 + int((lux-100)*30/900) // 55..85%
	case lux <= 5000:
		return 85 + int((lux-1000)*15/4000) // 85..100%
	default:
		return 100
	}
}

// detectWristRaise triggers when the watch transitions from resting side/down to face-up viewing angle.
func detectWristRaise(prev, cur AccelSample) bool {
	if !prev.Valid || !cur.Valid {
		return false
	}
	wasDown := prev.Z < 4.5
	nowFaceUp := cur.Z >= 7.5 && math.Abs(cur.X) <= 4.5 && math.Abs(cur.Y) <= 4.5
	return wasDown && nowFaceUp
}

// SensorManager polls Linux IIO devices for steps, heart rate, ambient lux, and wrist-raise wake.
type SensorManager struct {
	mu             sync.Mutex
	rt             *osRuntime
	iioDir         string
	supported      byte
	enabled        byte
	steps          uint32
	hasSteps       bool
	heartRate      uint16
	hasHR          bool
	lux            float64
	hasLux         bool
	accel          AccelSample
	prevAccel      AccelSample
	devices        []string
	wristWakeCount uint64
	pollInterval   time.Duration
}

func newSensorManager(rt *osRuntime, iioDir string) *SensorManager {
	if iioDir == "" {
		iioDir = defaultIIODir
	}
	sm := &SensorManager{
		rt:           rt,
		iioDir:       iioDir,
		enabled:      sensorFeatureSteps | sensorFeatureHR,
		pollInterval: 2 * time.Second,
	}
	sm.SampleOnce()
	return sm
}

func (s *SensorManager) SetFeature(feature byte, on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.supported&feature == 0 {
		return errors.New("sensor feature unsupported on current hardware")
	}
	if on {
		s.enabled |= feature
	} else {
		s.enabled &^= feature
	}
	return nil
}

// SampleOnce reads all available Linux IIO sensor channels and triggers auto-brightness / wrist-raise hooks.
func (s *SensorManager) SampleOnce() SensorSnapshot {
	entries, err := os.ReadDir(s.iioDir)
	var devNames []string
	var supported byte
	var steps uint32
	var hasSteps bool
	var hr uint16
	var hasHR bool
	var lux float64
	var hasLux bool
	var accel AccelSample

	if err == nil {
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, e := range entries {
			if !strings.HasPrefix(e.Name(), "iio:device") {
				continue
			}
			dir := filepath.Join(s.iioDir, e.Name())
			name := nonEmpty(readAttribute(dir, "name"), e.Name())
			devNames = append(devNames, name)

			if v, ok := readFloatAttr(dir, "in_steps_input"); ok && v >= 0 {
				steps = uint32(v)
				hasSteps = true
				supported |= sensorFeatureSteps
			}
			if v, ok := readFloatAttr(dir, "in_heart_rate_input"); ok && v > 0 && v < 260 {
				hr = uint16(v)
				hasHR = true
				supported |= sensorFeatureHR
			}
			if v, ok := readFloatAttr(dir, "in_illuminance_input"); ok && v >= 0 {
				lux = v
				hasLux = true
				supported |= sensorFeatureAutoBright
			} else if raw, ok := readFloatAttr(dir, "in_illuminance_raw"); ok && raw >= 0 {
				scale, hasScale := readFloatAttr(dir, "in_illuminance_scale")
				if !hasScale || scale <= 0 {
					scale = 1.0
				}
				lux = raw * scale
				hasLux = true
				supported |= sensorFeatureAutoBright
			}
			if ax, okX := readFloatAttr(dir, "in_accel_x_raw"); okX {
				ay, okY := readFloatAttr(dir, "in_accel_y_raw")
				az, okZ := readFloatAttr(dir, "in_accel_z_raw")
				if okY && okZ {
					scale, hasScale := readFloatAttr(dir, "in_accel_scale")
					if !hasScale || scale <= 0 {
						scale = 1.0
					}
					accel = AccelSample{Valid: true, X: ax * scale, Y: ay * scale, Z: az * scale}
				}
			}
		}
	}

	s.mu.Lock()
	s.devices = devNames
	s.supported = supported
	if hasSteps && s.enabled&sensorFeatureSteps != 0 {
		s.steps = steps
		s.hasSteps = true
	}
	if hasHR && s.enabled&sensorFeatureHR != 0 {
		s.heartRate = hr
		s.hasHR = true
	}
	if hasLux {
		s.lux = lux
		s.hasLux = true
	}
	wristWake := false
	if accel.Valid {
		wristWake = detectWristRaise(s.prevAccel, accel)
		s.prevAccel = accel
		s.accel = accel
		if wristWake {
			s.wristWakeCount++
		}
	}
	autoBright := hasLux && (s.enabled&sensorFeatureAutoBright != 0)
	snap := s.snapshotLocked()
	s.mu.Unlock()

	if wristWake && s.rt != nil {
		if s.rt.power != nil {
			s.rt.power.NotifyActivity("sensor:wrist-raise")
		}
		if s.rt.bus != nil {
			s.rt.bus.Publish(OSEvent{
				Topic:  "sensor",
				Type:   "wrist_raise",
				Source: "sensor-mgr",
			})
		}
	}
	if autoBright && s.rt != nil && s.rt.power != nil {
		_ = s.rt.power.SetActiveBrightness(luxToBrightness(lux))
	}
	return snap
}

// IngestSSCSample updates real sensor state from a live Qualcomm ADSP SSC QMI indication.
func (s *SensorManager) IngestSSCSample(samp SNSSensorSample) {
	if len(samp.Values) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch strings.ToLower(samp.DataType) {
	case "accel":
		if len(samp.Values) >= 3 {
			s.accel = AccelSample{
				Valid: true,
				X:     float64(samp.Values[0]),
				Y:     float64(samp.Values[1]),
				Z:     float64(samp.Values[2]),
			}
			s.prevAccel = s.accel
		}
	case "ambient_light":
		s.lux = float64(samp.Values[0])
		s.hasLux = true
		s.supported |= sensorFeatureAutoBright
	case "heart_rate":
		if samp.Values[0] > 0 && samp.Values[0] < 260 {
			s.heartRate = uint16(math.Round(float64(samp.Values[0])))
			s.hasHR = true
			s.supported |= sensorFeatureHR
		}
	case "step_counter", "pedometer":
		if samp.Values[0] >= 0 {
			s.steps = uint32(math.Round(float64(samp.Values[0])))
			s.hasSteps = true
			s.supported |= sensorFeatureSteps
		}
	}
	tag := "qmi-ssc:" + samp.DataType
	for _, existing := range s.devices {
		if existing == tag {
			return
		}
	}
	s.devices = append(s.devices, tag)
}

func (s *SensorManager) Snapshot() SensorSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshotLocked()
}

func (s *SensorManager) snapshotLocked() SensorSnapshot {
	return SensorSnapshot{
		Devices:        append([]string(nil), s.devices...),
		SupportedMask:  s.supported,
		EnabledMask:    s.enabled & s.supported,
		Steps:          s.steps,
		HasSteps:       s.hasSteps,
		HeartRateBPM:   s.heartRate,
		HasHeartRate:   s.hasHR,
		AmbientLux:     s.lux,
		HasAmbientLux:  s.hasLux,
		Accel:          s.accel,
		WristWakeCount: s.wristWakeCount,
	}
}

func (s *SensorManager) Run(ctx context.Context) error {
	if s.rt != nil && s.rt.logs != nil {
		s.rt.logs.Log("info", "sensor-mgr", "IIO sensor monitor started (devices=%d)", len(s.Snapshot().Devices))
	}
	ticker := time.NewTicker(s.pollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			s.SampleOnce()
		}
	}
}

func runSensorsCommand(out io.Writer, args []string, rt *osRuntime) error {
	if rt == nil || rt.sensors == nil {
		return errors.New("sensor manager unavailable")
	}
	if len(args) > 1 {
		return errors.New("usage: sensors status | sensors sample")
	}
	var snap SensorSnapshot
	if len(args) == 1 && args[0] == "sample" {
		snap = rt.sensors.SampleOnce()
	} else if len(args) == 0 || args[0] == "status" {
		snap = rt.sensors.Snapshot()
	} else {
		return errors.New("usage: sensors status | sensors sample")
	}
	fmt.Fprintf(out, "Sensors: iio=%v supported=0x%02x enabled=0x%02x wrist_wakes=%d\n",
		snap.Devices, snap.SupportedMask, snap.EnabledMask, snap.WristWakeCount)
	if snap.HasSteps {
		fmt.Fprintf(out, "  Steps: %d\n", snap.Steps)
	}
	if snap.HasHeartRate {
		fmt.Fprintf(out, "  Heart rate: %d bpm\n", snap.HeartRateBPM)
	}
	if snap.HasAmbientLux {
		fmt.Fprintf(out, "  Ambient light: %.1f lux (target brightness %d%%)\n", snap.AmbientLux, luxToBrightness(snap.AmbientLux))
	}
	if snap.Accel.Valid {
		fmt.Fprintf(out, "  Accel: (%.2f, %.2f, %.2f) m/s^2\n", snap.Accel.X, snap.Accel.Y, snap.Accel.Z)
	}
	return nil
}
