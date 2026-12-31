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
	"sync/atomic"
	"time"
)

const (
	defaultPowerSupplyDir = "/sys/class/power_supply"
	defaultBacklightDir   = "/sys/class/backlight"
	defaultPowerStatePath = "/sys/power/state"
)

// PowerState models the smartwatch display and CPU sleep lifecycle.
type PowerState string

const (
	PowerActive    PowerState = "active"
	PowerDim       PowerState = "dim"
	PowerOff       PowerState = "screen-off"
	PowerSuspended PowerState = "suspended"
)

// BatteryInfo summarizes sysfs battery and charger telemetry.
type BatteryInfo struct {
	Present       bool   `json:"present"`
	Capacity      int    `json:"capacity"` // 0..100, or -1 if unknown
	Status        string `json:"status"`   // Charging, Discharging, Full, Not charging, Unknown
	Charging      bool   `json:"charging"`
	VoltageMV     int    `json:"voltage_mv"` // millivolts, 0 if unavailable
	CurrentMA     int    `json:"current_ma"` // milliamps, 0 if unavailable
	TempC         int    `json:"temp_c"`     // whole degrees Celsius, math.MinInt if unavailable
	ChargerOnline bool   `json:"charger_online"`
	SourceName    string `json:"source_name,omitempty"`
}

func (b BatteryInfo) Low() bool {
	return b.Present && b.Capacity >= 0 && b.Capacity <= 15 && !b.Charging
}

func (b BatteryInfo) Critical() bool {
	return b.Present && b.Capacity >= 0 && b.Capacity <= 5 && !b.Charging
}

func readBatteryInfo(powerSupplyDir string) BatteryInfo {
	info := BatteryInfo{
		Capacity: -1,
		Status:   "Unknown",
		TempC:    math.MinInt,
	}
	entries, err := os.ReadDir(powerSupplyDir)
	if err != nil {
		return info
	}
	for _, entry := range entries {
		dir := filepath.Join(powerSupplyDir, entry.Name())
		kind := readAttribute(dir, "type")
		switch kind {
		case "Battery":
			if info.Present {
				continue
			}
			info.Present = true
			info.SourceName = entry.Name()
			if capStr := readAttribute(dir, "capacity"); capStr != "" {
				if v, err := strconv.Atoi(capStr); err == nil && v >= 0 && v <= 100 {
					info.Capacity = v
				}
			}
			if st := readAttribute(dir, "status"); st != "" {
				info.Status = st
				info.Charging = st == "Charging"
			}
			if uV, err := strconv.Atoi(readAttribute(dir, "voltage_now")); err == nil && uV > 0 {
				info.VoltageMV = uV / 1000
			}
			if uA, err := strconv.Atoi(readAttribute(dir, "current_now")); err == nil {
				info.CurrentMA = uA / 1000
			}
			if dC, err := strconv.Atoi(readAttribute(dir, "temp")); err == nil {
				info.TempC = dC / 10
			}
		case "USB", "Mains", "Wireless":
			if readAttribute(dir, "online") == "1" {
				info.ChargerOnline = true
			}
		}
	}
	// After a boot from a flat battery on the cradle, usb/online stayed 0
	// while the battery charged (2026-12-19, until the watch was lifted and
	// put back): a charging battery has a charger.
	if info.Charging || info.Status == "Full" {
		info.ChargerOnline = true
	}
	return applyGaugeFallback(info)
}

// BacklightController manages a Linux /sys/class/backlight device.
type BacklightController struct {
	mu            sync.Mutex
	dir           string
	name          string
	maxBrightness int
	percent       int
	available     bool
}

func discoverBacklight(backlightDir string) *BacklightController {
	bc := &BacklightController{percent: 80}
	entries, err := os.ReadDir(backlightDir)
	if err != nil || len(entries) == 0 {
		return bc
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, entry := range entries {
		dir := filepath.Join(backlightDir, entry.Name())
		maxVal, err := strconv.Atoi(readAttribute(dir, "max_brightness"))
		if err != nil || maxVal <= 0 {
			continue
		}
		bc.dir = dir
		bc.name = entry.Name()
		bc.maxBrightness = maxVal
		bc.available = true
		if curVal, err := strconv.Atoi(readAttribute(dir, "brightness")); err == nil && curVal >= 0 {
			bc.percent = clampInt((curVal*100+maxVal/2)/maxVal, 0, 100)
		}
		break
	}
	return bc
}

func (b *BacklightController) Rediscover(backlightDir string) bool {
	if backlightDir == "" {
		backlightDir = defaultBacklightDir
	}
	fresh := discoverBacklight(backlightDir)
	b.mu.Lock()
	defer b.mu.Unlock()
	if !fresh.available {
		return b.available
	}
	b.dir = fresh.dir
	b.name = fresh.name
	b.maxBrightness = fresh.maxBrightness
	b.percent = fresh.percent
	b.available = true
	return true
}

func (b *BacklightController) Available() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.available
}

func (b *BacklightController) Name() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.name
}

func (b *BacklightController) Percent() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.percent
}

func (b *BacklightController) SetPercent(pct int) error {
	pct = clampInt(pct, 0, 100)
	b.mu.Lock()
	defer b.mu.Unlock()
	b.percent = pct
	if !b.available {
		return nil
	}
	raw := (b.maxBrightness * pct) / 100
	if pct > 0 && raw == 0 {
		raw = 1
	}
	if err := os.WriteFile(filepath.Join(b.dir, "brightness"), []byte(strconv.Itoa(raw)+"\n"), 0o644); err != nil {
		return fmt.Errorf("set backlight %s: %w", b.name, err)
	}
	// Optionally toggle bl_power (0 = unblank, 4 = powerdown) if present.
	blPower := filepath.Join(b.dir, "bl_power")
	if _, err := os.Stat(blPower); err == nil {
		val := "0\n"
		if pct == 0 {
			val = "4\n"
		}
		_ = os.WriteFile(blPower, []byte(val), 0o644)
	}
	return nil
}

// SuspendBackend abstracts reading and triggering Linux kernel sleep states.
type SuspendBackend interface {
	SupportedStates() []string
	Suspend(mode string) error
}

type sysfsSuspendBackend struct {
	path string
}

func (s sysfsSuspendBackend) SupportedStates() []string {
	raw, err := os.ReadFile(s.path)
	if err != nil {
		return nil
	}
	return strings.Fields(string(raw))
}

func (s sysfsSuspendBackend) Suspend(mode string) error {
	if mode == "" {
		return errors.New("empty suspend mode")
	}
	defer releaseUARTForSuspend(btUARTPowerDir, uartSuspendWait)()
	snapshotBeforeSuspend()
	defer armSleepMarker(sleepMarker, readBatteryInfo(defaultPowerSupplyDir).VoltageMV)()
	return os.WriteFile(s.path, []byte(mode+"\n"), 0o644)
}

// WakeLock prevents the watch from entering deep suspend while active.
type WakeLock struct {
	Token     string        `json:"token"`
	Owner     string        `json:"owner"`
	Reason    string        `json:"reason,omitempty"`
	Acquired  time.Time     `json:"acquired"`
	ExpiresAt time.Time     `json:"expires_at,omitempty"`
	Remaining time.Duration `json:"remaining,omitempty"`
}

// PowerConfig defines timeouts and policy for watch power management.
type PowerConfig struct {
	DimTimeout           time.Duration
	ScreenOffTimeout     time.Duration
	SuspendTimeout       time.Duration
	ActiveBrightness     int
	DimBrightness        int
	SuspendWhileCharging bool
	AutoSuspend          bool
}

// suspendAfterOff is how long the watch stays awake once the screen is off. It
// was 15 s until v86: awake in the dark after each of some 25 raises an hour,
// a tenth of the day at twice the current of sleep or more (2026-12-29).
// What needs longer takes a wake lock or keeps the screen on.
const suspendAfterOff = 3 * time.Second

func defaultPowerConfig() PowerConfig {
	return PowerConfig{
		DimTimeout:           3 * time.Second,
		ScreenOffTimeout:     5 * time.Second,
		SuspendTimeout:       5*time.Second + suspendAfterOff,
		ActiveBrightness:     80,
		DimBrightness:        15,
		SuspendWhileCharging: false,
		AutoSuspend:          true,
	}
}

// PowerSnapshot is a read-only view of the watch power manager state.
type PowerSnapshot struct {
	State            PowerState    `json:"state"`
	Battery          BatteryInfo   `json:"battery"`
	BacklightName    string        `json:"backlight_name,omitempty"`
	BacklightAvail   bool          `json:"backlight_available"`
	BrightnessPct    int           `json:"brightness_pct"`
	ActiveBrightPct  int           `json:"active_brightness_pct"`
	IdleFor          time.Duration `json:"idle_for"`
	WakeLocks        []WakeLock    `json:"wake_locks,omitempty"`
	SupportedSleeps  []string      `json:"supported_sleeps,omitempty"`
	SuspendCount     int           `json:"suspend_count"`
	LastActivityFrom string        `json:"last_activity_from,omitempty"`
	// PanelFixes counts the times the panel was found dark under a screen that
	// should be lit and was lit again (see reassertPanel).
	PanelFixes int `json:"panel_fixes,omitempty"`
}

// PowerManager coordinates screen brightness, idle dimming/blanking, wake locks, and suspend.
type PowerManager struct {
	mu               sync.Mutex
	cfg              PowerConfig
	powerSupplyDir   string
	backlightDir     string
	backlight        *BacklightController
	suspend          SuspendBackend
	logs             *RingLog
	now              func() time.Time
	state            PowerState
	lastActivity     time.Time
	lastActivityFrom string
	wakeLocks        map[string]WakeLock
	lockSeq          atomic.Uint64
	suspendCount     int
	battery          BatteryInfo
	warnedLow        bool
	warnedCritical   bool
	onStateChange    func(from, to PowerState)
	// activitySeq counts NotifyActivity calls, to tell whether the user did
	// something while a suspend was returning.
	activitySeq  uint64
	scheduleWake func()
	onResume     func(slept time.Duration, reason string)

	// hwMu serializes the hardware side of a state change (backlight and
	// panel). A transition used to carry the state it had produced to its
	// callback, outside any lock, so two threads that changed the state in
	// quick succession (the resume and a button press, the idle timer and a
	// press) could deliver the older state last and leave the panel blank under
	// an active screen. Now whoever gets here reads the state as it is and
	// applies that. The callback must not call back into the power manager.
	hwMu sync.Mutex
	// panelDark says whether the panel is blank; with it the manager notices a
	// panel that stayed dark under a screen that should be lit.
	panelDark  func() bool
	panelFixes int

	// Auto sleep is what lets the watch last a day: a whole day without it
	// (2026-12-12) cost about half the battery. Turning it off is therefore
	// only ever temporary: it switches itself back on after autoSleepOffLimit
	// (measured on the monotonic clock, which a TIME_SYNC cannot move).
	autoOff           bool
	autoOffAt         time.Duration
	autoSleepOffLimit time.Duration
	mono              func() time.Duration
	// lastStep is when Step last ran, on that clock (see sleep_watch.go).
	lastStep time.Duration
	// onAutoSleepLapsed persists the switch-back (the config store lives
	// outside the power manager); the manager already re-enabled it in memory.
	onAutoSleepLapsed func(off time.Duration)

	// An empty battery powers the watch off before the cell gives out. On
	// 2026-12-19 the watch ran on past 0% down to 3.1 V and died: the PMIC
	// clock lost eight days and userdata went down without a sync.
	// emptySince is the boot time of the first empty reading in a row;
	// boot is the clock it is read on (suspended time counts).
	emptySince time.Duration
	emptyReads int
	emptyFired bool
	onEmpty    func(BatteryInfo)
	boot       func() time.Duration
}

const (
	// batteryEmptyMV powers the watch off at the kernel's 0% (3.40 V there
	// on 2026-12-19, under a ~25 mA load); batteryCutoffMV whatever the
	// percentage says.
	batteryEmptyMV  = 3450
	batteryCutoffMV = 3350
	// An empty battery must read empty for batteryEmptyHold of boot time and
	// batteryEmptyReads readings in a row: a voltage dip under load does not count.
	batteryEmptyHold  = 30 * time.Second
	batteryEmptyReads = 3
)

// batteryEmpty says whether bat is an empty battery off the charger. A
// missing voltage is never empty (the percentage alone reads 0 early in a boot).
func batteryEmpty(bat BatteryInfo, kernelCapacity int) bool {
	if !bat.Present || bat.VoltageMV <= 0 || bat.Charging || bat.ChargerOnline {
		return false
	}
	return bat.VoltageMV <= batteryCutoffMV || (kernelCapacity == 0 && bat.VoltageMV <= batteryEmptyMV)
}

// SetOnBatteryEmpty installs what powers the watch off once the battery is
// empty. It is called once, outside the manager's lock.
func (p *PowerManager) SetOnBatteryEmpty(fn func(BatteryInfo)) {
	p.mu.Lock()
	p.onEmpty = fn
	p.mu.Unlock()
}

// noteEmptyLocked records one reading; it returns the hook to call when the
// battery has now read empty long enough.
func (p *PowerManager) noteEmptyLocked(bat BatteryInfo, kernelCapacity int) func(BatteryInfo) {
	if !batteryEmpty(bat, kernelCapacity) {
		p.emptyReads, p.emptyFired = 0, false
		return nil
	}
	now := p.boot()
	if p.emptyReads == 0 {
		p.emptySince = now
	}
	p.emptyReads++
	if p.emptyFired || p.onEmpty == nil || p.emptyReads < batteryEmptyReads || now-p.emptySince < batteryEmptyHold {
		return nil
	}
	p.emptyFired = true
	// The shutdown runs outside the lock: the watch must not sleep meanwhile.
	token := fmt.Sprintf("wl-%d", p.lockSeq.Add(1))
	at := p.now()
	p.wakeLocks[token] = WakeLock{Token: token, Owner: "power", Reason: "battery empty", Acquired: at, ExpiresAt: at.Add(time.Minute)}
	if p.logs != nil {
		p.logs.Log("err", "power", "battery empty (%d mV, kernel %d%%): powering off", bat.VoltageMV, kernelCapacity)
	}
	return p.onEmpty
}

// autoSleepOffLimit is how long auto sleep may stay off.
const defaultAutoSleepOffLimit = time.Hour

// SetAutoSleepLapsedHook installs what persists the automatic switch-back of
// auto sleep (see autoSleepOffLimit).
func (p *PowerManager) SetAutoSleepLapsedHook(fn func(off time.Duration)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.onAutoSleepLapsed = fn
}

// SetSleepHooks installs what runs around kernel sleep. With schedule set,
// an unforced suspend may end by a timed wake, so it resumes with the screen
// dark and only user activity turns it on.
func (p *PowerManager) SetSleepHooks(schedule func(), resumed func(slept time.Duration, reason string)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.scheduleWake, p.onResume = schedule, resumed
}

// allowSleepOnCharger turns auto sleep on, also on external power, until the
// returned function restores the settings.
func (p *PowerManager) allowSleepOnCharger() (restore func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	auto, charging := p.cfg.AutoSuspend, p.cfg.SuspendWhileCharging
	p.cfg.AutoSuspend, p.cfg.SuspendWhileCharging = true, true
	return func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.cfg.AutoSuspend, p.cfg.SuspendWhileCharging = auto, charging
	}
}

func newPowerManager(cfg PowerConfig, powerSupplyDir, backlightDir string, suspend SuspendBackend, logs *RingLog) *PowerManager {
	if cfg.DimTimeout <= 0 {
		cfg.DimTimeout = 10 * time.Second
	}
	if cfg.ScreenOffTimeout <= cfg.DimTimeout {
		cfg.ScreenOffTimeout = cfg.DimTimeout + 10*time.Second
	}
	if cfg.SuspendTimeout <= cfg.ScreenOffTimeout {
		cfg.SuspendTimeout = cfg.ScreenOffTimeout + suspendAfterOff
	}
	if cfg.ActiveBrightness <= 0 {
		cfg.ActiveBrightness = 80
	}
	if cfg.DimBrightness <= 0 {
		cfg.DimBrightness = 15
	}
	if powerSupplyDir == "" {
		powerSupplyDir = defaultPowerSupplyDir
	}
	if backlightDir == "" {
		backlightDir = defaultBacklightDir
	}
	if suspend == nil {
		suspend = sysfsSuspendBackend{path: defaultPowerStatePath}
	}
	nowFn := time.Now
	pm := &PowerManager{
		cfg:              cfg,
		powerSupplyDir:   powerSupplyDir,
		backlightDir:     backlightDir,
		backlight:        discoverBacklight(backlightDir),
		suspend:          suspend,
		logs:             logs,
		now:              nowFn,
		state:            PowerActive,
		lastActivity:     nowFn(),
		lastActivityFrom: "boot",
		wakeLocks:        make(map[string]WakeLock),

		autoSleepOffLimit: defaultAutoSleepOffLimit,
		mono:              monoNow,
		boot:              func() time.Duration { return time.Duration(clockNS(clockBoottime)) },
	}
	pm.battery = readBatteryInfo(powerSupplyDir)
	return pm
}

// RediscoverBacklight re-scans sysfs for newly probed panel backlight devices.
func (p *PowerManager) RediscoverBacklight() (string, int, bool) {
	p.mu.Lock()
	dir := p.backlightDir
	bc := p.backlight
	p.mu.Unlock()
	if bc == nil {
		return "", 0, false
	}
	avail := bc.Rediscover(dir)
	return bc.Name(), bc.Percent(), avail
}

func (p *PowerManager) SetOnStateChange(fn func(from, to PowerState)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.onStateChange = fn
}

// SetPanelProbe installs the check that lets Step light a panel that is dark
// under a screen that should be on.
func (p *PowerManager) SetPanelProbe(dark func() bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.panelDark = dark
}

// applyState makes the backlight and, through the state callback, the panel
// follow the power state as it is now. from is only what the callback is told
// the state came from.
func (p *PowerManager) applyState(from PowerState) {
	p.hwMu.Lock()
	defer p.hwMu.Unlock()
	p.applyStateLocked(from)
}

func (p *PowerManager) applyStateLocked(from PowerState) {
	p.mu.Lock()
	to, cb := p.state, p.onStateChange
	pct := 0
	switch to {
	case PowerActive:
		pct = p.cfg.ActiveBrightness
	case PowerDim:
		pct = p.cfg.DimBrightness
	}
	p.mu.Unlock()
	_ = p.backlight.SetPercent(pct)
	if cb != nil {
		cb(from, to)
	}
}

// reassertPanel is the safety net: when the panel does not match the state
// (dark under a screen that is on, lit under one that is off: an unblank or a
// blank that failed, or a transition that slipped past applyState) it applies
// the state again.
func (p *PowerManager) reassertPanel() {
	p.hwMu.Lock()
	defer p.hwMu.Unlock()
	p.mu.Lock()
	state, dark := p.state, p.panelDark
	p.mu.Unlock()
	if dark == nil {
		return
	}
	wantDark := state == PowerOff || state == PowerSuspended
	if dark() == wantDark {
		return
	}
	p.mu.Lock()
	p.panelFixes++
	n := p.panelFixes
	p.mu.Unlock()
	if p.logs != nil {
		p.logs.Log("warn", "power", "panel dark=%v under state %s: applied again (%d so far)", dark(), state, n)
	}
	p.applyStateLocked(state)
}

func (p *PowerManager) SetActiveBrightness(pct int) error {
	pct = clampInt(pct, 1, 100)
	p.mu.Lock()
	p.cfg.ActiveBrightness = pct
	state := p.state
	p.mu.Unlock()
	if state == PowerActive {
		return p.backlight.SetPercent(pct)
	}
	return nil
}

func (p *PowerManager) NotifyActivity(source string) {
	p.mu.Lock()
	now := p.now()
	p.lastActivity = now
	p.lastActivityFrom = source
	p.activitySeq++
	prev := p.state
	p.state = PowerActive
	p.mu.Unlock()

	if prev != PowerActive {
		if p.logs != nil {
			p.logs.Log("info", "power", "wake %s -> %s (by %s)", prev, PowerActive, source)
		}
		p.applyState(prev)
	}
}

func (p *PowerManager) AcquireWakeLock(owner, reason string, ttl time.Duration) string {
	if owner == "" {
		owner = "unknown"
	}
	token := fmt.Sprintf("wl-%d", p.lockSeq.Add(1))
	p.mu.Lock()
	now := p.now()
	wl := WakeLock{
		Token:    token,
		Owner:    owner,
		Reason:   reason,
		Acquired: now,
	}
	if ttl > 0 {
		wl.ExpiresAt = now.Add(ttl)
	}
	p.wakeLocks[token] = wl
	p.mu.Unlock()

	if p.logs != nil {
		p.logs.Log("info", "power", "wakelock acquired %s owner=%s reason=%q ttl=%s", token, owner, reason, ttl)
	}
	return token
}

func (p *PowerManager) ReleaseWakeLock(token string) bool {
	p.mu.Lock()
	wl, existed := p.wakeLocks[token]
	if existed {
		delete(p.wakeLocks, token)
	}
	p.mu.Unlock()
	if existed && p.logs != nil {
		p.logs.Log("info", "power", "wakelock released %s owner=%s", token, wl.Owner)
	}
	return existed
}

func (p *PowerManager) pruneWakeLocksLocked(now time.Time) {
	for token, wl := range p.wakeLocks {
		if !wl.ExpiresAt.IsZero() && !now.Before(wl.ExpiresAt) {
			delete(p.wakeLocks, token)
			if p.logs != nil {
				p.logs.Log("info", "power", "wakelock expired %s owner=%s", token, wl.Owner)
			}
		}
	}
}

func (p *PowerManager) preferredSuspendMode() string {
	states := p.suspend.SupportedStates()
	for _, pref := range []string{"mem", "freeze", "standby"} {
		for _, avail := range states {
			if avail == pref {
				return pref
			}
		}
	}
	return ""
}

// Step advances the power state machine according to elapsed idle time and battery status.
func (p *PowerManager) Step() error {
	bat := readBatteryInfo(p.powerSupplyDir)

	p.mu.Lock()
	now := p.now()
	p.battery = bat
	p.lastStep = p.mono()
	p.pruneWakeLocksLocked(now)

	if bat.Critical() && !p.warnedCritical {
		p.warnedCritical = true
		if p.logs != nil {
			p.logs.Log("err", "power", "battery critical: %d%%", bat.Capacity)
		}
	} else if !bat.Critical() {
		p.warnedCritical = false
	}
	if bat.Low() && !p.warnedLow {
		p.warnedLow = true
		if p.logs != nil {
			p.logs.Log("warn", "power", "battery low: %d%%", bat.Capacity)
		}
	} else if !bat.Low() {
		p.warnedLow = false
	}
	// The kernel's own percentage: bat.Capacity may be the voltage estimate.
	kernelCap := -1
	if bat.SourceName != "" {
		if v, err := strconv.Atoi(readAttribute(filepath.Join(p.powerSupplyDir, bat.SourceName), "capacity")); err == nil {
			kernelCap = v
		}
	}
	emptyHook := p.noteEmptyLocked(bat, kernelCap)

	// Auto sleep may stay off for autoSleepOffLimit, not for the rest of the day.
	var lapsedAfter time.Duration
	var lapsedHook func(time.Duration)
	if p.cfg.AutoSuspend {
		p.autoOff = false
	} else if m := p.mono(); !p.autoOff {
		p.autoOff, p.autoOffAt = true, m
	} else if off := m - p.autoOffAt; off >= p.autoSleepOffLimit {
		p.cfg.AutoSuspend, p.autoOff = true, false
		lapsedAfter, lapsedHook = off, p.onAutoSleepLapsed
		if p.logs != nil {
			p.logs.Log("notice", "power", "auto sleep was off for %s: switched back on to save the battery", off.Truncate(time.Second))
		}
	}

	idle := now.Sub(p.lastActivity)
	if idle < 0 {
		idle = 0
	}
	prev := p.state
	next := prev
	trySuspend := false
	// decided is what the decision to sleep rests on: activity after it
	// cancels the sleep (suspendIfStill).
	decided := p.activitySeq

	switch {
	case idle >= p.cfg.SuspendTimeout && p.cfg.AutoSuspend:
		// Never auto-suspend when battery/charger telemetry is unavailable (unknown dock state).
		if len(p.wakeLocks) == 0 && bat.Present && (p.cfg.SuspendWhileCharging || (!bat.Charging && !bat.ChargerOnline)) {
			trySuspend = true
		} else if prev != PowerOff {
			next = PowerOff
		}
	case idle >= p.cfg.ScreenOffTimeout:
		if prev != PowerOff {
			next = PowerOff
		}
	case idle >= p.cfg.DimTimeout:
		if prev == PowerActive {
			next = PowerDim
		}
	}

	if next != prev && !trySuspend {
		p.state = next
	}
	p.mu.Unlock()

	if lapsedHook != nil {
		lapsedHook(lapsedAfter)
	}
	if emptyHook != nil {
		go emptyHook(bat)
	}

	if next != prev && !trySuspend {
		if p.logs != nil {
			p.logs.Log("info", "power", "state %s -> %s (idle=%s)", prev, next, idle.Truncate(time.Second))
		}
		p.applyState(prev)
	}
	if trySuspend {
		return p.suspendIfStill(decided)
	}
	p.reassertPanel()
	return nil
}

// SuspendNow transitions the device to kernel sleep if no wake locks block it (unless force is true).
func (p *PowerManager) SuspendNow(force bool) error {
	return p.suspend1(force, false, 0)
}

// suspendIfStill is the sleep Step decides on: it does not happen if there was
// any activity after the decision (decided is activitySeq when it was taken).
// A press that lands between the decision and the sleep used to be answered
// with a flash of the screen and the watch going to sleep over it.
func (p *PowerManager) suspendIfStill(decided uint64) error {
	return p.suspend1(false, true, decided)
}

func (p *PowerManager) suspend1(force, guarded bool, decided uint64) error {
	p.mu.Lock()
	now := p.now()
	p.pruneWakeLocksLocked(now)
	if !force && len(p.wakeLocks) > 0 {
		count := len(p.wakeLocks)
		p.mu.Unlock()
		return fmt.Errorf("suspend blocked by %d active wake lock(s)", count)
	}
	if guarded && p.activitySeq != decided {
		p.mu.Unlock()
		return nil
	}
	prev := p.state
	schedule, resumed := p.scheduleWake, p.onResume
	p.mu.Unlock()

	mode := p.preferredSuspendMode()
	if mode == "" {
		return errors.New("no supported kernel suspend state")
	}
	// A forced suspend (CLI, tests) arms its own alarm, or none on purpose.
	timed := schedule != nil && !force
	if timed {
		schedule()
	}

	p.mu.Lock()
	if guarded && p.activitySeq != decided {
		p.mu.Unlock()
		return nil
	}
	p.state = PowerSuspended
	seq := p.activitySeq
	p.mu.Unlock()
	if prev != PowerSuspended {
		p.applyState(prev) // backlight off, panel blank
	}
	// Activity during that last step has lit the screen again by itself.
	p.mu.Lock()
	cancelled := p.activitySeq != seq
	p.mu.Unlock()
	if cancelled {
		return nil
	}
	if p.logs != nil {
		p.logs.Log("notice", "power", "entering kernel suspend (%s)", mode)
	}

	boot0, mono0 := clockNS(clockBoottime), clockNS(clockMonotonic)
	err := p.suspend.Suspend(mode)
	slept := sleptFor(boot0, mono0, clockNS(clockBoottime), clockNS(clockMonotonic))
	reason := readTrim(wakeupReasonPath)

	p.mu.Lock()
	if err == nil {
		p.suspendCount++
	}
	switch {
	case p.activitySeq != seq:
		// Input arrived while resuming and already woke the screen.
	case err != nil:
		p.lastActivity = p.now()
		p.state = PowerOff
	case timed:
		p.lastActivity = p.now().Add(wakeGrace(reason) - p.cfg.SuspendTimeout)
		p.lastActivityFrom = "timed wake"
		p.state = PowerOff
	default:
		p.lastActivity = p.now()
		p.lastActivityFrom = "resume"
		p.state = PowerActive
	}
	p.mu.Unlock()

	if err != nil {
		p.applyState(PowerSuspended)
		if p.logs != nil {
			p.logs.Log("warn", "power", "suspend (%s) failed: %v", mode, err)
		}
		return err
	}
	if p.logs != nil {
		p.logs.Log("notice", "power", "resumed from suspend (%s) after %s, wake=%q", mode, slept.Truncate(time.Millisecond), reason)
	}
	if resumed != nil {
		resumed(slept, reason)
	}
	// Report the state as it is now, not as the resume left it: a press can
	// have changed it since.
	p.applyState(PowerSuspended)
	return nil
}

// State returns the power state without reading the battery (Snapshot does,
// from sysfs, on every call).
func (p *PowerManager) State() PowerState {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.state
}

func (p *PowerManager) Snapshot() PowerSnapshot {
	bat := readBatteryInfo(p.powerSupplyDir)
	p.mu.Lock()
	now := p.now()
	p.battery = bat
	p.pruneWakeLocksLocked(now)
	locks := make([]WakeLock, 0, len(p.wakeLocks))
	for _, wl := range p.wakeLocks {
		if !wl.ExpiresAt.IsZero() {
			rem := wl.ExpiresAt.Sub(now)
			if rem < 0 {
				rem = 0
			}
			wl.Remaining = rem.Truncate(time.Second)
			// Re-anchor wall-clock timestamp to current `now` so large TIME_SYNC jumps
			// (e.g. 1972 RTC epoch -> 2026 companion wall clock) display accurately.
			wl.ExpiresAt = now.Add(rem)
		}
		locks = append(locks, wl)
	}
	sort.Slice(locks, func(i, j int) bool { return locks[i].Token < locks[j].Token })
	idle := now.Sub(p.lastActivity)
	if idle < 0 {
		idle = 0
	}
	snap := PowerSnapshot{
		State:            p.state,
		Battery:          bat,
		BacklightName:    p.backlight.Name(),
		BacklightAvail:   p.backlight.Available(),
		BrightnessPct:    p.backlight.Percent(),
		ActiveBrightPct:  p.cfg.ActiveBrightness,
		IdleFor:          idle.Truncate(time.Second),
		WakeLocks:        locks,
		SupportedSleeps:  p.suspend.SupportedStates(),
		SuspendCount:     p.suspendCount,
		LastActivityFrom: p.lastActivityFrom,
		PanelFixes:       p.panelFixes,
	}
	p.mu.Unlock()
	return snap
}

func (p *PowerManager) Run(ctx context.Context) error {
	if p.logs != nil {
		p.logs.Log("info", "power", "power manager started (dim=%s off=%s suspend=%s)",
			p.cfg.DimTimeout, p.cfg.ScreenOffTimeout, p.cfg.SuspendTimeout)
	}
	period := stepSlow
	ticker := time.NewTicker(period)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			_ = p.Step()
			if want := p.stepPeriod(); want != period {
				period = want
				ticker.Reset(period)
			}
		}
	}
}

const (
	stepSlow = time.Second
	// After a timed wake the watch only waits out a short grace (half a
	// second for sensor data) before it sleeps again. A one-second step
	// would double that, and the hub wakes the watch every few seconds
	// during a heart-rate window.
	stepFast = 100 * time.Millisecond
)

// stepPeriod is how often Step should run: fast while the watch waits to
// go back to sleep after a timed wake, slow otherwise.
func (p *PowerManager) stepPeriod() time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	// Only while the grace runs (plus a second): a wake lock or the charger
	// can keep the watch awake much longer, and then there is nothing to
	// wait for.
	if p.state == PowerOff && p.lastActivityFrom == "timed wake" &&
		p.now().Sub(p.lastActivity) < p.cfg.SuspendTimeout+time.Second {
		return stepFast
	}
	return stepSlow
}

func formatPowerStatus(out io.Writer, snap PowerSnapshot) {
	fmt.Fprintf(out, "Power: state=%s idle=%s suspends=%d last_wake=%s\n",
		snap.State, snap.IdleFor, snap.SuspendCount, snap.LastActivityFrom)
	if snap.PanelFixes > 0 {
		fmt.Fprintf(out, "Panel out of step with the screen state, put right: %d times (see sys log: \"panel dark=\")\n", snap.PanelFixes)
	}
	if snap.Battery.Present {
		extra := ""
		if snap.Battery.VoltageMV > 0 {
			extra += fmt.Sprintf(" %dmV", snap.Battery.VoltageMV)
		}
		if snap.Battery.CurrentMA != 0 {
			extra += fmt.Sprintf(" %dmA", snap.Battery.CurrentMA)
		}
		if snap.Battery.TempC != math.MinInt {
			extra += fmt.Sprintf(" %dC", snap.Battery.TempC)
		}
		fmt.Fprintf(out, "Battery (%s): %d%% %s%s\n",
			snap.Battery.SourceName, snap.Battery.Capacity, snap.Battery.Status, extra)
	} else {
		fmt.Fprintln(out, "Battery: unavailable")
	}
	if snap.BacklightAvail {
		fmt.Fprintf(out, "Backlight (%s): %d%% (active=%d%%)\n",
			snap.BacklightName, snap.BrightnessPct, snap.ActiveBrightPct)
	} else {
		fmt.Fprintf(out, "Backlight: software %d%% (no sysfs device)\n", snap.BrightnessPct)
	}
	if len(snap.SupportedSleeps) > 0 {
		fmt.Fprintf(out, "Sleep states: %s\n", strings.Join(snap.SupportedSleeps, " "))
	}
	if len(snap.WakeLocks) == 0 {
		fmt.Fprintln(out, "Wake locks: none")
	} else {
		fmt.Fprintln(out, "Wake locks:")
		for _, wl := range snap.WakeLocks {
			exp := "manual"
			if !wl.ExpiresAt.IsZero() {
				exp = fmt.Sprintf("expires=%s (in %s)", wl.ExpiresAt.Format(time.RFC3339), wl.Remaining)
			}
			fmt.Fprintf(out, "  %s owner=%s reason=%q %s\n", wl.Token, wl.Owner, wl.Reason, exp)
		}
	}
}

func runPowerCommand(out io.Writer, args []string, rt *osRuntime) error {
	if rt == nil || rt.power == nil {
		return errors.New("power manager unavailable")
	}
	if len(args) == 0 || (len(args) == 1 && args[0] == "status") {
		formatPowerStatus(out, rt.power.Snapshot())
		return nil
	}
	switch args[0] {
	case "cpu":
		return runPowerCPUCommand(out, args[1:], cpufreqDir)
	case "sync-state":
		return runPowerSyncStateCommand(out, args[1:], platformDevicesDir)
	case "nfc":
		return runPowerNFCCommand(out, args[1:], watchNFC)
	case "bluetooth":
		return runPowerBluetoothCommand(out, args[1:], watchBT, userdataMounted)
	case "gauge":
		return runPowerGaugeCommand(out, args[1:])
	case "deep-idle":
		return runPowerDeepIdleCommand(out, args[1:],
			deepIdle{memSleep: memSleepPath, devices: platformDevicesDir, stateDir: defaultStateDir}, userdataMounted)
	case "wake":
		rt.power.NotifyActivity("cli")
		fmt.Fprintln(out, "Power: awake")
		return nil
	case "profile":
		if len(args) != 2 {
			return errors.New("usage: power profile <ultra-low-power|normal|fitness|navigation|media|development>")
		}
		spec, err := ApplyPowerProfile(rt, PowerProfileName(args[1]))
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Power profile set: %s (bright=%d%% dim=%ds off=%ds fx_disabled=%v)\n",
			spec.Name, spec.ActiveBrightnessPct, spec.DimTimeoutSec, spec.ScreenOffSec, spec.DisableFx)
		return nil
	case "brightness":
		if len(args) != 2 {
			return errors.New("usage: power brightness <1-100>")
		}
		pct, err := strconv.Atoi(args[1])
		if err != nil || pct < 1 || pct > 100 {
			return errors.New("brightness must be an integer between 1 and 100")
		}
		if err := rt.power.SetActiveBrightness(pct); err != nil {
			return err
		}
		fmt.Fprintf(out, "Backlight set to %d%%\n", pct)
		return nil
	case "sleep-test":
		const usage = "usage: power sleep-test <60-3600 seconds>"
		if len(args) != 2 {
			return errors.New(usage)
		}
		sec, err := strconv.Atoi(args[1])
		if err != nil || sec < 60 || sec > 3600 {
			return errors.New(usage)
		}
		if batteryLogPath == "" {
			return errors.New("sleep-test logs to userdata, which is not mounted")
		}
		go runSleepTest(rt, time.Duration(sec)*time.Second)
		fmt.Fprintf(out, "armed: the USB console drops for about %ds; results in: power log\n", sec+5)
		return nil
	case "bench":
		const usage = "usage: power bench start [minutes per variant 10-240, default 45] [cycles 1-6, default 2] | stop | status"
		if len(args) < 2 {
			return errors.New(usage)
		}
		boot := time.Duration(clockNS(clockBoottime))
		switch args[1] {
		case "status":
			fmt.Fprintln(out, benchStatus(boot))
		case "stop":
			if benchStop() {
				fmt.Fprintln(out, "bench stopped, sensors restored")
			} else {
				fmt.Fprintln(out, "bench: not running")
			}
		case "start":
			mins, cycles := benchDefaultMinutes, benchDefaultCycles
			var err error
			if len(args) > 2 {
				if mins, err = strconv.Atoi(args[2]); err != nil || mins < 10 || mins > 240 {
					return errors.New(usage)
				}
			}
			if len(args) > 3 {
				if cycles, err = strconv.Atoi(args[3]); err != nil || cycles < 1 || cycles > 6 {
					return errors.New(usage)
				}
			}
			if len(args) > 4 {
				return errors.New(usage)
			}
			if batteryLogPath == "" {
				return errors.New("the bench logs to userdata, which is not mounted")
			}
			if rt == nil || rt.sensors == nil {
				return errors.New("sensor manager unavailable")
			}
			if err := benchStart(rt.sensors, boot, time.Duration(mins)*time.Minute, cycles); err != nil {
				return err
			}
			appendBatteryLog(rt, fmt.Sprintf("bench start: %d min per variant, %d cycles of %d variants", mins, cycles, len(benchVariants)))
			fmt.Fprintf(out, "bench started: %d variants of %d min (about %s). Unplug the watch and leave it still; the result is in: power log all (lines with bench=)\n",
				cycles*len(benchVariants), mins, (time.Duration(cycles*len(benchVariants)*mins) * time.Minute).Round(time.Minute))
		default:
			return errors.New(usage)
		}
		return nil
	case "suspend-test":
		const usage = "usage: power suspend-test <5-3600 seconds> [--usb-off | --unplugged <cycles 1-100>]"
		if len(args) < 2 || len(args) > 4 {
			return errors.New(usage)
		}
		sec, err := strconv.Atoi(args[1])
		if err != nil || sec < 5 || sec > 3600 {
			return errors.New(usage)
		}
		if len(args) == 3 {
			if args[2] != "--usb-off" {
				return errors.New(usage)
			}
			if batteryLogPath == "" {
				return errors.New("suspend-test --usb-off logs to userdata, which is not mounted")
			}
			go runUSBOffSuspendTest(rt, sec)
			fmt.Fprintf(out, "armed: the USB console drops for about %ds; results in: power log\n", sec+10)
			return nil
		}
		if len(args) == 4 {
			cycles, err := strconv.Atoi(args[3])
			if args[2] != "--unplugged" || err != nil || cycles < 1 || cycles > 100 {
				return errors.New(usage)
			}
			if batteryLogPath == "" {
				return errors.New("suspend-test --unplugged logs to userdata, which is not mounted")
			}
			go runUnpluggedSuspendTest(rt, sec, cycles)
			fmt.Fprintf(out, "armed: unplug USB within 10 minutes; %d cycles of %ds; results in: power log\n", cycles, sec)
			return nil
		}
		return runPowerSuspendTest(out, rt, sec)
	case "log":
		if batteryLogPath == "" {
			return errors.New("battery log needs userdata")
		}
		if len(args) > 2 || (len(args) == 2 && args[1] != "all") {
			return errors.New("usage: power log [all]")
		}
		raw, err := readBatteryLog(batteryLogPath, len(args) == 2)
		if err != nil {
			return err
		}
		_, err = out.Write(raw)
		return err
	case "suspend":
		force := len(args) == 2 && args[1] == "--force"
		if len(args) > 2 || (len(args) == 2 && !force) {
			return errors.New("usage: power suspend [--force]")
		}
		return rt.power.SuspendNow(force)
	case "wakelock":
		if len(args) < 2 {
			return errors.New("usage: power wakelock list | acquire <owner> [seconds] | release <token>")
		}
		switch args[1] {
		case "list":
			snap := rt.power.Snapshot()
			if len(snap.WakeLocks) == 0 {
				fmt.Fprintln(out, "No active wake locks.")
				return nil
			}
			for _, wl := range snap.WakeLocks {
				fmt.Fprintf(out, "%s owner=%s reason=%q\n", wl.Token, wl.Owner, wl.Reason)
			}
			return nil
		case "acquire":
			if len(args) < 3 || len(args) > 4 {
				return errors.New("usage: power wakelock acquire <owner> [seconds]")
			}
			var ttl time.Duration
			if len(args) == 4 {
				sec, err := strconv.Atoi(args[3])
				if err != nil || sec < 0 {
					return errors.New("seconds must be >= 0")
				}
				ttl = time.Duration(sec) * time.Second
			}
			token := rt.power.AcquireWakeLock(args[2], "cli", ttl)
			fmt.Fprintln(out, token)
			return nil
		case "release":
			if len(args) != 3 {
				return errors.New("usage: power wakelock release <token>")
			}
			if !rt.power.ReleaseWakeLock(args[2]) {
				return fmt.Errorf("unknown wake lock %q", args[2])
			}
			fmt.Fprintln(out, "released")
			return nil
		default:
			return errors.New("usage: power wakelock list | acquire <owner> [seconds] | release <token>")
		}
	default:
		return errors.New("usage: power status | wake | brightness <1-100> | cpu [governor] | nfc [off|on] | bluetooth [off-once|cancel] | suspend [--force] | suspend-test <s> | log | wakelock ...")
	}
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
