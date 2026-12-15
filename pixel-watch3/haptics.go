//go:build linux

package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const (
	defaultVibratorDir = "/sys/class/leds/vibrator"

	// Linux input force-feedback ioctls and constants (uapi/linux/input.h).
	evFF       uint16 = 0x15
	ffRumble   uint16 = 0x50
	ffPeriodic uint16 = 0x51
	ffSine     uint16 = 0x5A
	ffGain     uint16 = 0x60
	eviocSFF          = 0x40304580 // _IOW('E', 0x80, struct ff_effect) (48 bytes on 64-bit)
	eviocRmFF         = 0x40044581 // _IOW('E', 0x81, int)
)

// HapticPattern identifies a distinct tactile waveform on the watch.
type HapticPattern string

const (
	HapticTick        HapticPattern = "tick"
	HapticComment     HapticPattern = "comment"
	HapticLike        HapticPattern = "like"
	HapticZap         HapticPattern = "zap"
	HapticNav         HapticPattern = "nav"
	HapticNavLeft     HapticPattern = "nav-left"
	HapticNavRight    HapticPattern = "nav-right"
	HapticNavArrive   HapticPattern = "nav-arrive"
	HapticNavOffRoute HapticPattern = "nav-off-route"
	HapticCall        HapticPattern = "call"
)

// HapticPulse is one atomic vibration segment followed by an optional pause.
type HapticPulse struct {
	DurationMS uint16
	Intensity  uint8 // 0..100, relative to the strength chosen in Settings
	PauseMS    uint16
}

func patternPulses(pattern HapticPattern, sats uint64) []HapticPulse {
	switch pattern {
	case HapticTick:
		return []HapticPulse{{DurationMS: 12, Intensity: 35}}
	case HapticComment:
		return []HapticPulse{{DurationMS: 65, Intensity: 100}}
	case HapticLike:
		return []HapticPulse{
			{DurationMS: 35, Intensity: 45, PauseMS: 55},
			{DurationMS: 55, Intensity: 60},
		}
	case HapticZap:
		switch {
		case sats >= 21000:
			return []HapticPulse{
				{DurationMS: 45, Intensity: 100, PauseMS: 35},
				{DurationMS: 55, Intensity: 100, PauseMS: 35},
				{DurationMS: 65, Intensity: 100, PauseMS: 40},
				{DurationMS: 120, Intensity: 100},
			}
		case sats >= 1000:
			return []HapticPulse{
				{DurationMS: 45, Intensity: 90, PauseMS: 40},
				{DurationMS: 60, Intensity: 95, PauseMS: 40},
				{DurationMS: 95, Intensity: 100},
			}
		default:
			return []HapticPulse{
				{DurationMS: 40, Intensity: 80, PauseMS: 45},
				{DurationMS: 75, Intensity: 90},
			}
		}
	case HapticNav:
		return []HapticPulse{
			{DurationMS: 50, Intensity: 75, PauseMS: 50},
			{DurationMS: 50, Intensity: 75},
		}
	case HapticNavLeft:
		return []HapticPulse{
			{DurationMS: 35, Intensity: 70, PauseMS: 45},
			{DurationMS: 35, Intensity: 70},
		}
	case HapticNavRight:
		return []HapticPulse{
			{DurationMS: 80, Intensity: 80, PauseMS: 45},
			{DurationMS: 30, Intensity: 65},
		}
	case HapticNavArrive:
		return []HapticPulse{
			{DurationMS: 45, Intensity: 85, PauseMS: 40},
			{DurationMS: 45, Intensity: 85, PauseMS: 40},
			{DurationMS: 90, Intensity: 95},
		}
	case HapticNavOffRoute:
		return []HapticPulse{
			{DurationMS: 120, Intensity: 95, PauseMS: 80},
			{DurationMS: 120, Intensity: 95},
		}
	case HapticCall:
		return []HapticPulse{
			{DurationMS: 280, Intensity: 100, PauseMS: 120},
			{DurationMS: 280, Intensity: 100},
		}
	default:
		return []HapticPulse{{DurationMS: 40, Intensity: 60}}
	}
}

// HapticsBackend drives a physical or simulated vibration actuator.
type HapticsBackend interface {
	Name() string
	Vibrate(durationMS uint16, intensity uint8) error
}

// sysfsVibratorBackend drives /sys/class/leds/vibrator (e.g. Qualcomm leds-qti-haptics).
type sysfsVibratorBackend struct {
	dir string
}

func openSysfsVibrator(dir string) *sysfsVibratorBackend {
	if dir == "" {
		dir = defaultVibratorDir
	}
	if _, err := os.Stat(filepath.Join(dir, "activate")); err == nil {
		return &sysfsVibratorBackend{dir: dir}
	}
	if _, err := os.Stat(filepath.Join(dir, "duration")); err == nil {
		return &sysfsVibratorBackend{dir: dir}
	}
	return nil
}

func (s *sysfsVibratorBackend) Name() string { return "sysfs-vibrator:" + filepath.Base(s.dir) }

func (s *sysfsVibratorBackend) Vibrate(durationMS uint16, intensity uint8) error {
	if durationMS == 0 {
		return nil
	}
	// Optional gain/amplitude attribute on QTI haptics drivers.
	gainPath := filepath.Join(s.dir, "gain")
	if _, err := os.Stat(gainPath); err == nil {
		// QTI gain typically uses 0..128 (0x80)
		gain := (int(clampInt(int(intensity), 1, 100)) * 128) / 100
		_ = os.WriteFile(gainPath, []byte(strconv.Itoa(gain)+"\n"), 0o644)
	}
	if err := os.WriteFile(filepath.Join(s.dir, "duration"), []byte(strconv.Itoa(int(durationMS))+"\n"), 0o644); err != nil {
		return err
	}
	activate := filepath.Join(s.dir, "activate")
	if _, err := os.Stat(activate); err == nil {
		return os.WriteFile(activate, []byte("1\n"), 0o644)
	}
	return nil
}

// Linux struct ff_effect layout on 64-bit little-endian (48 bytes total, union u at offset 16).
type ffEffectRumble struct {
	Type            uint16
	ID              int16
	Direction       uint16
	TriggerButton   uint16
	TriggerInterval uint16
	ReplayLength    uint16
	ReplayDelay     uint16
	_               uint16 // 8-byte alignment padding for union u on 64-bit Linux
	StrongMagnitude uint16
	WeakMagnitude   uint16
	_               [28]byte
}

// Linux struct ff_effect + ff_periodic_effect layout on 64-bit little-endian (48 bytes total).
type ffEffectPeriodic struct {
	Type            uint16
	ID              int16
	Direction       uint16
	TriggerButton   uint16
	TriggerInterval uint16
	ReplayLength    uint16
	ReplayDelay     uint16
	_               uint16 // align union u to 8 bytes
	Waveform        uint16 // FF_SINE = 0x5A
	Period          uint16 // ms (the CS40L26 driver takes 4..10)
	Magnitude       int16  // the CS40L26 driver cuts it at 0xFF
	Offset          int16
	Phase           uint16
	AttackLength    uint16
	AttackLevel     uint16
	FadeLength      uint16
	FadeLevel       uint16
	_               uint16 // align custom_len to 4 bytes
	CustomLen       uint32
	CustomData      uintptr
}

// evdevFFBackend drives a Linux ff-memless vibrator exposed as /dev/input/eventN.
type evdevFFBackend struct {
	path string
}

func discoverEvdevFF(devDir, sysDir string) *evdevFFBackend {
	if devDir == "" {
		devDir = defaultInputDir
	}
	if sysDir == "" {
		sysDir = defaultSysInputDir
	}
	for _, dev := range discoverInputDevices(devDir, sysDir) {
		evName := filepath.Base(dev.Path)
		ffCaps := readAttribute(filepath.Join(sysDir, evName, "device", "capabilities"), "ff")
		ffCaps = strings.Trim(ffCaps, "0 \t\n\r")
		if ffCaps != "" {
			return &evdevFFBackend{path: dev.Path}
		}
	}
	return nil
}

func (e *evdevFFBackend) Name() string { return "evdev-ff:" + filepath.Base(e.path) }

func (e *evdevFFBackend) Vibrate(durationMS uint16, intensity uint8) error {
	f, err := os.OpenFile(e.path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()

	// The CS40L26 driver takes FF_GAIN as a percentage and ignores anything
	// above 100; the effect's own magnitude is cut at 255. Both used to get
	// 16-bit values, so every pulse played at full power whatever was asked.
	gain := clampInt(int(intensity), 1, 100)
	gainRaw := encodeRawInputEvent(RawInputEvent{Type: evFF, Code: ffGain, Value: int32(gain)})
	var gainBuf [evdevEventSize]byte
	copy(gainBuf[:], gainRaw[:])
	if _, err := f.Write(gainBuf[:]); err != nil {
		return err
	}

	// A 100 Hz sine at full scale, scaled by the gain. FF_RUMBLE ends up as the
	// same wave (the input core converts it), so it is only the fallback for
	// another driver.
	var effectID int16
	per := ffEffectPeriodic{
		Type:         ffPeriodic,
		ID:           -1,
		ReplayLength: max(durationMS, 10),
		Waveform:     ffSine,
		Period:       10,
		Magnitude:    0xFF,
	}
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), eviocSFF, uintptr(unsafe.Pointer(&per))); errno == 0 {
		effectID = per.ID
	} else {
		mag := uint16(gain * 0xFFFF / 100)
		eff := ffEffectRumble{Type: ffRumble, ID: -1, ReplayLength: durationMS, StrongMagnitude: mag, WeakMagnitude: mag / 2}
		if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), eviocSFF, uintptr(unsafe.Pointer(&eff))); errno != 0 {
			return errno
		}
		effectID = eff.ID
	}
	defer func(id int32) {
		_, _, _ = syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), eviocRmFF, uintptr(id))
	}(int32(effectID))

	raw := encodeRawInputEvent(RawInputEvent{Type: evFF, Code: uint16(effectID), Value: 1})
	var buf [evdevEventSize]byte
	copy(buf[:], raw[:])
	if _, err := f.Write(buf[:]); err != nil {
		return err
	}
	// Keep the uploaded effect alive while the hardware plays the pulse.
	if durationMS > 0 {
		time.Sleep(time.Duration(durationMS) * time.Millisecond)
	}
	return nil
}

// softwareHapticsBackend is the dry-run fallback for QEMU and hosts without a vibrator.
type softwareHapticsBackend struct {
	mu     sync.Mutex
	pulses []HapticPulse
}

func (s *softwareHapticsBackend) Name() string { return "software" }

func (s *softwareHapticsBackend) Vibrate(durationMS uint16, intensity uint8) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pulses = append(s.pulses, HapticPulse{DurationMS: durationMS, Intensity: intensity})
	return nil
}

// HapticsStatus summarizes the haptics subsystem state.
type HapticsStatus struct {
	Backend     string        `json:"backend"`
	Enabled     bool          `json:"enabled"`
	Strength    int           `json:"strength"` // percent of the motor's full power
	PlayedCount uint64        `json:"played_count"`
	LastPattern HapticPattern `json:"last_pattern,omitempty"`
}

// HapticsManager coordinates tactile patterns with DND muting and non-blocking playback.
type HapticsManager struct {
	mu          sync.Mutex
	vibDir      string
	inputDir    string
	sysInputDir string
	backend     HapticsBackend
	enabled     bool
	strength    int // percent of full power, set by the wearer
	playedCount uint64
	lastPattern HapticPattern
	sleep       func(time.Duration)
	logs        *RingLog

	notificationMuted func() bool // Do Not Disturb
	callRinging       func() bool // a phone call still rings on the screen
	ringingNow        bool        // a ring loop runs
}

// callRingRepeat and callRingMax pace the buzz of a ringing phone call.
const (
	callRingRepeat = 2500 * time.Millisecond
	callRingMax    = 12
)

// SetCallRinging tells the haptics whether a phone call still rings, so its
// pattern repeats until it is answered, declined or silenced.
func (h *HapticsManager) SetCallRinging(ringing func() bool) {
	h.mu.Lock()
	h.callRinging = ringing
	h.mu.Unlock()
}

// ring repeats the call pattern while the call rings on the screen.
func (h *HapticsManager) ring() {
	h.mu.Lock()
	if h.ringingNow {
		h.mu.Unlock()
		return
	}
	h.ringingNow = true
	ringing, sleepFn := h.callRinging, h.sleep
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		h.ringingNow = false
		h.mu.Unlock()
	}()
	for i := 0; i < callRingMax; i++ {
		if i > 0 && (ringing == nil || !ringing()) {
			return
		}
		_ = h.Play(HapticCall, 0)
		if ringing == nil || sleepFn == nil {
			return
		}
		sleepFn(callRingRepeat)
	}
}

func probeHapticsBackend(vibDir, inputDir, sysInputDir string) HapticsBackend {
	if sysfs := openSysfsVibrator(vibDir); sysfs != nil {
		return sysfs
	}
	if ff := discoverEvdevFF(inputDir, sysInputDir); ff != nil {
		return ff
	}
	return &softwareHapticsBackend{}
}

func newHapticsManager(vibDir, inputDir, sysInputDir string, enabled bool, logs *RingLog) *HapticsManager {
	backend := probeHapticsBackend(vibDir, inputDir, sysInputDir)
	if logs != nil {
		logs.Log("info", "haptics", "initialized backend=%s enabled=%v", backend.Name(), enabled)
	}
	return &HapticsManager{
		vibDir:      vibDir,
		inputDir:    inputDir,
		sysInputDir: sysInputDir,
		backend:     backend,
		enabled:     enabled,
		strength:    defaultHapticsStrength,
		sleep:       time.Sleep,
		logs:        logs,
	}
}

// Reinit re-probes sysfs vibrator and evdev force-feedback devices after dynamic driver load.
func (h *HapticsManager) Reinit() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.backend = probeHapticsBackend(h.vibDir, h.inputDir, h.sysInputDir)
	name := h.backend.Name()
	if h.logs != nil {
		h.logs.Log("info", "haptics", "reinitialized backend=%s", name)
	}
	return name
}

func (h *HapticsManager) SetEnabled(enabled bool) {
	h.mu.Lock()
	h.enabled = enabled
	h.mu.Unlock()
}

// Limits of the vibration strength in Settings. The motor at full power is
// very harsh on the wrist, so half is the default.
const (
	minHapticsStrength     = 10
	defaultHapticsStrength = 50
)

// SetStrength sets how strong every pattern plays, in percent of full power.
func (h *HapticsManager) SetStrength(percent int) {
	h.mu.Lock()
	h.strength = clampInt(percent, minHapticsStrength, 100)
	h.mu.Unlock()
}

func (h *HapticsManager) Status() HapticsStatus {
	h.mu.Lock()
	defer h.mu.Unlock()
	return HapticsStatus{
		Backend:     h.backend.Name(),
		Enabled:     h.enabled,
		Strength:    h.strength,
		PlayedCount: h.playedCount,
		LastPattern: h.lastPattern,
	}
}

func (h *HapticsManager) Play(pattern HapticPattern, sats uint64) error {
	h.mu.Lock()
	if !h.enabled {
		h.mu.Unlock()
		return nil
	}
	backend := h.backend
	sleepFn := h.sleep
	strength := h.strength
	h.playedCount++
	h.lastPattern = pattern
	h.mu.Unlock()

	pulses := patternPulses(pattern, sats)
	for i, pulse := range pulses {
		if err := backend.Vibrate(pulse.DurationMS, uint8(max(1, (int(pulse.Intensity)*strength+50)/100))); err != nil {
			return err
		}
		if pulse.PauseMS > 0 && i < len(pulses)-1 && sleepFn != nil {
			sleepFn(time.Duration(pulse.DurationMS+pulse.PauseMS) * time.Millisecond)
		}
	}
	return nil
}

// SetNotificationGate lets a policy (Do Not Disturb) silence the buzz of incoming
// notifications. Calls, alarms, timers and navigation are never gated.
func (h *HapticsManager) SetNotificationGate(muted func() bool) {
	h.mu.Lock()
	h.notificationMuted = muted
	h.mu.Unlock()
}

func (h *HapticsManager) HandleBusEvent(ev OSEvent) {
	switch ev.Topic {
	case "notification":
		h.mu.Lock()
		gate := h.notificationMuted
		h.mu.Unlock()
		if quietUpdate(ev) {
			return
		}
		// A heart alert is not muted by Do Not Disturb.
		if gate != nil && gate() && ev.Type != "health" {
			return
		}
		switch ev.Type {
		case "dismiss":
			return
		case "zap":
			alert := alertFromNotificationEvent(ev)
			_ = h.Play(HapticZap, alert.Sats)
		case "like":
			_ = h.Play(HapticLike, 0)
		case "call":
			go h.ring()
		case "health":
			_ = h.Play(HapticCall, 0)
		default:
			_ = h.Play(HapticComment, 0)
		}
	case "nav":
		if ev.Type == "update" && navStepIsNew(ev) {
			man, _ := ev.Payload["maneuver"].(string)
			switch strings.ToLower(man) {
			case "left", "slight-left", "sharp-left":
				_ = h.Play(HapticNavLeft, 0)
			case "right", "slight-right", "sharp-right":
				_ = h.Play(HapticNavRight, 0)
			case "arrive":
				_ = h.Play(HapticNavArrive, 0)
			case "off-route":
				_ = h.Play(HapticNavOffRoute, 0)
			default:
				_ = h.Play(HapticNav, 0)
			}
		}
	case "call":
		if ev.Type == "ringing" {
			_ = h.Play(HapticCall, 0)
		}
	case "clock":
		if ev.Type == "alarm" || ev.Type == "timer" {
			_ = h.Play(HapticCall, 0)
		}
		// Crown rotation is intentionally silent (no automatic tick vibration on touch/turn).
	}
}

// Keep binary import used cleanly across architectures if struct verification is needed.
var _ = binary.LittleEndian

func runHapticsCommand(out io.Writer, args []string, rt *osRuntime) error {
	if rt == nil || rt.haptics == nil {
		return errors.New("haptics manager unavailable")
	}
	if len(args) == 0 || (len(args) == 1 && args[0] == "status") {
		st := rt.haptics.Status()
		fmt.Fprintf(out, "Haptics: backend=%s enabled=%v strength=%d%% played=%d last=%s\n",
			st.Backend, st.Enabled, st.Strength, st.PlayedCount, nonEmpty(string(st.LastPattern), "-"))
		return nil
	}
	switch args[0] {
	case "reinit":
		name := rt.haptics.Reinit()
		fmt.Fprintf(out, "Haptics reinitialized: backend=%s\n", name)
		return nil
	case "mute":
		rt.haptics.SetEnabled(false)
		if rt.store != nil {
			_, _ = rt.store.UpdateConfig(func(c *OSConfig) error {
				c.HapticsMuted = true
				return nil
			})
		}
		fmt.Fprintln(out, "Haptics muted.")
		return nil
	case "unmute":
		rt.haptics.SetEnabled(true)
		if rt.store != nil {
			_, _ = rt.store.UpdateConfig(func(c *OSConfig) error {
				c.HapticsMuted = false
				return nil
			})
		}
		fmt.Fprintln(out, "Haptics enabled.")
		return nil
	case "strength":
		if len(args) != 2 {
			return errors.New("usage: haptics strength <10-100>")
		}
		n, err := strconv.Atoi(strings.TrimSuffix(args[1], "%"))
		if err != nil || n < minHapticsStrength || n > 100 {
			return errors.New("usage: haptics strength <10-100>")
		}
		rt.haptics.SetStrength(n)
		if rt.store != nil {
			if _, err := rt.store.UpdateConfig(func(c *OSConfig) error { c.HapticsStrength = n; return nil }); err != nil {
				return err
			}
		}
		fmt.Fprintf(out, "Haptics strength %d%%.\n", n)
		return nil
	case "play":
		if len(args) < 2 || len(args) > 3 {
			return errors.New("usage: haptics play <tick|comment|like|zap|nav|call> [sats]")
		}
		var sats uint64
		if len(args) == 3 {
			n, err := strconv.ParseUint(args[2], 10, 64)
			if err != nil {
				return errors.New("sats must be an unsigned integer")
			}
			sats = n
		}
		pat := HapticPattern(strings.ToLower(args[1]))
		if err := rt.haptics.Play(pat, sats); err != nil {
			return err
		}
		fmt.Fprintf(out, "Played haptic pattern %s\n", pat)
		return nil
	default:
		return errors.New("usage: haptics status | mute | unmute | strength <10-100> | play <pattern> [sats]")
	}
}
