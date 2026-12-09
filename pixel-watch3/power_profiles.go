//go:build linux

package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// PowerProfileName identifies one of the 6 Section 27 operating power profiles.
// Core clock, alarms, and thermal protections remain active in EVERY profile.
type PowerProfileName string

const (
	ProfileUltraLowPower PowerProfileName = "ultra-low-power"
	ProfileNormal        PowerProfileName = "normal"
	ProfileFitness       PowerProfileName = "fitness"
	ProfileNavigation    PowerProfileName = "navigation"
	ProfileMedia         PowerProfileName = "media"
	ProfileDevelopment   PowerProfileName = "development"
)

// PowerProfileSpec defines safe, non-overclocked/non-undervolted policy parameters.
type PowerProfileSpec struct {
	Name                PowerProfileName `json:"name"`
	ActiveBrightnessPct int              `json:"active_brightness_pct"`
	DimBrightnessPct    int              `json:"dim_brightness_pct"`
	DimTimeoutSec       int              `json:"dim_timeout_sec"`
	ScreenOffSec        int              `json:"screen_off_sec"`
	DisableFx           bool             `json:"disable_fx"`
	ReducedMotion       bool             `json:"reduced_motion"`
	SensorSampleSec     int              `json:"sensor_sample_sec"`
	ThermalGuardLocked  bool             `json:"thermal_guard_locked"`
	ClockAlarmsActive   bool             `json:"clock_alarms_active"`
}

func getPowerProfileSpec(name PowerProfileName) (PowerProfileSpec, error) {
	switch PowerProfileName(strings.ToLower(strings.TrimSpace(string(name)))) {
	case ProfileUltraLowPower:
		return PowerProfileSpec{
			Name: ProfileUltraLowPower, ActiveBrightnessPct: 35, DimBrightnessPct: 8,
			DimTimeoutSec: 5, ScreenOffSec: 10, DisableFx: true, ReducedMotion: true,
			SensorSampleSec: 60, ThermalGuardLocked: true, ClockAlarmsActive: true,
		}, nil
	case ProfileNormal:
		return PowerProfileSpec{
			Name: ProfileNormal, ActiveBrightnessPct: 80, DimBrightnessPct: 15,
			DimTimeoutSec: 10, ScreenOffSec: 20, DisableFx: false, ReducedMotion: false,
			SensorSampleSec: 15, ThermalGuardLocked: true, ClockAlarmsActive: true,
		}, nil
	case ProfileFitness:
		return PowerProfileSpec{
			Name: ProfileFitness, ActiveBrightnessPct: 85, DimBrightnessPct: 18,
			DimTimeoutSec: 15, ScreenOffSec: 30, DisableFx: false, ReducedMotion: false,
			SensorSampleSec: 2, ThermalGuardLocked: true, ClockAlarmsActive: true,
		}, nil
	case ProfileNavigation:
		return PowerProfileSpec{
			Name: ProfileNavigation, ActiveBrightnessPct: 90, DimBrightnessPct: 20,
			DimTimeoutSec: 20, ScreenOffSec: 45, DisableFx: false, ReducedMotion: true,
			SensorSampleSec: 5, ThermalGuardLocked: true, ClockAlarmsActive: true,
		}, nil
	case ProfileMedia:
		return PowerProfileSpec{
			Name: ProfileMedia, ActiveBrightnessPct: 70, DimBrightnessPct: 12,
			DimTimeoutSec: 10, ScreenOffSec: 20, DisableFx: false, ReducedMotion: false,
			SensorSampleSec: 30, ThermalGuardLocked: true, ClockAlarmsActive: true,
		}, nil
	case ProfileDevelopment:
		return PowerProfileSpec{
			Name: ProfileDevelopment, ActiveBrightnessPct: 75, DimBrightnessPct: 20,
			DimTimeoutSec: 30, ScreenOffSec: 120, DisableFx: false, ReducedMotion: false,
			SensorSampleSec: 10, ThermalGuardLocked: true, ClockAlarmsActive: true,
		}, nil
	default:
		return PowerProfileSpec{}, fmt.Errorf("unknown power profile %q", name)
	}
}

// ApplyPowerProfile configures display/brightness/FX policies safely while keeping
// thermal guards and offline clock/alarms strictly enabled.
func ApplyPowerProfile(rt *osRuntime, name PowerProfileName) (PowerProfileSpec, error) {
	spec, err := getPowerProfileSpec(name)
	if err != nil {
		return PowerProfileSpec{}, err
	}
	if rt != nil && rt.store != nil {
		cfg, err := rt.store.UpdateConfig(func(c *OSConfig) error {
			c.ActiveBrightness = spec.ActiveBrightnessPct
			c.DimBrightness = spec.DimBrightnessPct
			c.DimTimeoutSec = spec.DimTimeoutSec
			c.ScreenOffTimeoutSec = spec.ScreenOffSec
			c.FxDisabled = spec.DisableFx
			c.FxReducedMotion = spec.ReducedMotion
			return nil
		})
		if err != nil {
			return spec, err
		}
		if rt.power != nil {
			rt.power.ApplyConfig(cfg.toPowerConfig())
		}
	}
	return spec, nil
}

// StorageCategoryUsage measures disk consumption against a per-category quota (Section 28).
type StorageCategoryUsage struct {
	Category   string `json:"category"`
	UsedBytes  int64  `json:"used_bytes"`
	QuotaBytes int64  `json:"quota_bytes"`
	FileCount  int    `json:"file_count"`
}

// StorageReport summarizes local data partitioning and reserved free space.
type StorageReport struct {
	RootDir           string                 `json:"root_dir"`
	TotalBudgetBytes  int64                  `json:"total_budget_bytes"`
	ReservedFreeBytes int64                  `json:"reserved_free_bytes"`
	TotalUsedBytes    int64                  `json:"total_used_bytes"`
	Categories        []StorageCategoryUsage `json:"categories"`
}

// StorageQuotaManager prevents optional content (media, maps, logs) from exhausting
// essential OS/settings/health storage.
type StorageQuotaManager struct {
	mu                sync.Mutex
	rootDir           string
	totalBudgetBytes  int64
	reservedFreeBytes int64
	quotas            map[string]int64
}

func newStorageQuotaManager(rootDir string, totalBudgetBytes, reservedFreeBytes int64) *StorageQuotaManager {
	if totalBudgetBytes <= 0 {
		totalBudgetBytes = 4 * 1024 * 1024 * 1024 // 4 GiB default conservative budget
	}
	if reservedFreeBytes <= 0 {
		reservedFreeBytes = 256 * 1024 * 1024 // 256 MiB always reserved free
	}
	return &StorageQuotaManager{
		rootDir:           rootDir,
		totalBudgetBytes:  totalBudgetBytes,
		reservedFreeBytes: reservedFreeBytes,
		quotas: map[string]int64{
			"settings":       4 * 1024 * 1024,
			"watchfaces":     16 * 1024 * 1024,
			"media":          2 * 1024 * 1024 * 1024,
			"health":         64 * 1024 * 1024,
			"workouts":       256 * 1024 * 1024,
			"maps":           512 * 1024 * 1024,
			"logs":           16 * 1024 * 1024,
			"update-staging": 96 * 1024 * 1024,
		},
	}
}

func dirUsage(path string) (int64, int) {
	var total int64
	var count int
	_ = filepath.WalkDir(path, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, iErr := d.Info(); iErr == nil {
			total += info.Size()
			count++
		}
		return nil
	})
	return total, count
}

func (s *StorageQuotaManager) Report() StorageReport {
	s.mu.Lock()
	defer s.mu.Unlock()
	cats := []string{"settings", "watchfaces", "media", "health", "workouts", "maps", "logs", "update-staging"}
	rep := StorageReport{
		RootDir:           s.rootDir,
		TotalBudgetBytes:  s.totalBudgetBytes,
		ReservedFreeBytes: s.reservedFreeBytes,
		Categories:        make([]StorageCategoryUsage, 0, len(cats)),
	}
	for _, cat := range cats {
		sub := filepath.Join(s.rootDir, cat)
		used, files := dirUsage(sub)
		rep.TotalUsedBytes += used
		rep.Categories = append(rep.Categories, StorageCategoryUsage{
			Category:   cat,
			UsedBytes:  used,
			QuotaBytes: s.quotas[cat],
			FileCount:  files,
		})
	}
	return rep
}

func (s *StorageQuotaManager) CanAllocate(category string, addBytes int64) error {
	if addBytes < 0 {
		return errors.New("negative allocation size")
	}
	rep := s.Report()
	s.mu.Lock()
	quota, ok := s.quotas[category]
	s.mu.Unlock()
	if !ok {
		return fmt.Errorf("unknown storage category %q", category)
	}
	for _, c := range rep.Categories {
		if c.Category == category && c.UsedBytes+addBytes > quota {
			return fmt.Errorf("category %q quota exceeded (%d + %d > %d)", category, c.UsedBytes, addBytes, quota)
		}
	}
	maxUsable := rep.TotalBudgetBytes - rep.ReservedFreeBytes
	if rep.TotalUsedBytes+addBytes > maxUsable {
		return fmt.Errorf("total usable storage exceeded (preserving %dB reserved free)", rep.ReservedFreeBytes)
	}
	return nil
}

func (s *StorageQuotaManager) CleanupTransient() int64 {
	var freed int64
	for _, cat := range []string{"update-staging", "logs"} {
		dir := filepath.Join(s.rootDir, cat)
		used, _ := dirUsage(dir)
		if used > 0 {
			_ = os.RemoveAll(dir)
			freed += used
		}
	}
	return freed
}

func runStorageCommand(out io.Writer, args []string, rt *osRuntime) error {
	if rt == nil || rt.quota == nil {
		return errors.New("storage quota manager unavailable")
	}
	if len(args) == 0 || (len(args) == 1 && args[0] == "status") {
		rep := rt.quota.Report()
		fmt.Fprintf(out, "Storage (%s): used=%dB budget=%dB reserved_free=%dB\n",
			rep.RootDir, rep.TotalUsedBytes, rep.TotalBudgetBytes, rep.ReservedFreeBytes)
		for _, c := range rep.Categories {
			fmt.Fprintf(out, "  %-15s %8d / %10d B (%d files)\n", c.Category, c.UsedBytes, c.QuotaBytes, c.FileCount)
		}
		return nil
	}
	switch args[0] {
	case "cleanup":
		freed := rt.quota.CleanupTransient()
		fmt.Fprintf(out, "Cleaned transient staging/logs: freed %d bytes\n", freed)
		return nil
	default:
		return errors.New("usage: storage status | storage cleanup")
	}
}
