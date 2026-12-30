//go:build linux

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultStateDir  = "/var/lib/spellbound"
	fallbackStateDir = "/run/spellbound/state"
	configFileName   = "config.json"
	alertsFileName   = "notifications.json"
	maxCachedAlerts  = 64
)

// OSConfig holds persistent user and system settings for SpellboundOS.
type OSConfig struct {
	RelayURL             string   `json:"relay_url,omitempty"`
	RelayURLs            []string `json:"relay_urls,omitempty"`
	Identities           []string `json:"identities,omitempty"`
	Geohashes            []string `json:"geohashes,omitempty"`
	ActiveBrightness     int      `json:"active_brightness"`
	DimBrightness        int      `json:"dim_brightness"`
	DimTimeoutSec        int      `json:"dim_timeout_sec"`
	ScreenOffTimeoutSec  int      `json:"screen_off_timeout_sec"`
	SuspendTimeoutSec    int      `json:"suspend_timeout_sec"`
	AutoSuspend          bool     `json:"auto_suspend"`
	SuspendWhileCharging bool     `json:"suspend_while_charging"`
	HapticsMuted         bool     `json:"haptics_muted,omitempty"`
	FxDisabled           bool     `json:"fx_disabled,omitempty"`
	FxReducedMotion      bool     `json:"fx_reduced_motion,omitempty"`
	FxNoFlash            bool     `json:"fx_no_flash,omitempty"`
	FxDisableSatsScaling bool     `json:"fx_disable_sats_scaling,omitempty"`
	FxHideZapAmount      bool     `json:"fx_hide_zap_amount,omitempty"`

	// UI preferences (theme schema version 1). Every field is optional in the
	// file: a config written before the redesign loads with the defaults below.
	ThemeVersion    int      `json:"theme_version,omitempty"`
	AccentColor     string   `json:"accent_color,omitempty"`
	TextScale       float64  `json:"text_scale,omitempty"`
	UIReducedMotion bool     `json:"reduced_motion,omitempty"`
	HighContrast    bool     `json:"high_contrast,omitempty"`
	Clock12h        bool     `json:"clock_12h,omitempty"`
	Language        string   `json:"language,omitempty"`       // a code of uiLanguages, "en" by default
	PhoneLanguage   string   `json:"phone_language,omitempty"` // the last one the app sent
	CrownMode       string   `json:"crown_mode,omitempty"`
	TilesOff        []string `json:"tiles_off,omitempty"`
	DoNotDisturb    bool     `json:"dnd,omitempty"`
	BatterySaver    bool     `json:"battery_saver,omitempty"`
	// Onboarding is the first-start guide (ui_onboard.go): "pending" on a
	// brand-new configuration, "done" once finished. A configuration written
	// before the guide existed has "" and counts as done.
	Onboarding string `json:"onboarding,omitempty"`

	// Heart alerts (heart_rhythm.go). They are on unless switched off, so a
	// config written before them gets them: 0 means the default limit, -1 off.
	HeartRhythmOff bool `json:"heart_rhythm_off,omitempty"`
	HeartHighBPM   int  `json:"heart_high_bpm,omitempty"`
	HeartLowBPM    int  `json:"heart_low_bpm,omitempty"`

	// HapticsStrength is the vibration strength in percent; 0 (a config written
	// before it) means the default.
	HapticsStrength int `json:"haptics_strength,omitempty"`

	// PhoneCalls turns Bluetooth Classic on for calls on the watch (bt_classic.go).
	PhoneCalls bool `json:"phone_calls,omitempty"`

	// NFC allows paying with the payment card (nfc_pay.go). Off by default. The
	// controller has power only while the Pay screen is open.
	NFC bool `json:"nfc,omitempty"`
}

// hapticsStrength is the vibration strength in percent of full power.
func (c OSConfig) hapticsStrength() int {
	if c.HapticsStrength == 0 {
		return defaultHapticsStrength
	}
	return clampInt(c.HapticsStrength, minHapticsStrength, 100)
}

// Default limits of the heart-rate alerts, as on other watches.
const (
	defaultHeartHighBPM = 120
	defaultHeartLowBPM  = 40
)

// heartHighLimit is the high heart-rate alert limit, or 0 when it is off.
func (c OSConfig) heartHighLimit() int {
	switch {
	case c.HeartHighBPM < 0:
		return 0
	case c.HeartHighBPM == 0:
		return defaultHeartHighBPM
	}
	return c.HeartHighBPM
}

// heartLowLimit is the low heart-rate alert limit, or 0 when it is off.
func (c OSConfig) heartLowLimit() int {
	switch {
	case c.HeartLowBPM < 0:
		return 0
	case c.HeartLowBPM == 0:
		return defaultHeartLowBPM
	}
	return c.HeartLowBPM
}

func defaultOSConfig() OSConfig {
	return OSConfig{
		ActiveBrightness:     80,
		DimBrightness:        15,
		DimTimeoutSec:        3, // the screen is off 5 s after the last touch or raise
		ScreenOffTimeoutSec:  5,
		SuspendTimeoutSec:    5 + int(suspendAfterOff/time.Second),
		AutoSuspend:          true, // wake sources verified off the cradle on 2026-12-11
		SuspendWhileCharging: false,
		Onboarding:           onboardingPendingValue,
	}
}

const (
	onboardingPendingValue = "pending"
	onboardingDoneValue    = "done"
)

func (c *OSConfig) normalize() {
	if c.ThemeVersion <= themeVersion {
		// A newer build's theme fields are left alone (themeFromConfig ignores them).
		c.ThemeVersion = themeVersion
		c.AccentColor = normalizeAccentHex(c.AccentColor)
		c.TextScale = clampTextScale(c.TextScale)
	}
	if !validLanguage(c.Language) {
		c.Language = defaultLanguage
	}
	if !validCrownMode(c.CrownMode) {
		c.CrownMode = crownOff
	}
	if c.ActiveBrightness < 1 || c.ActiveBrightness > 100 {
		c.ActiveBrightness = 80
	}
	if c.DimBrightness < 1 || c.DimBrightness > 100 {
		c.DimBrightness = 15
	}
	if c.DimTimeoutSec < 2 {
		c.DimTimeoutSec = 10
	}
	if c.ScreenOffTimeoutSec <= c.DimTimeoutSec {
		c.ScreenOffTimeoutSec = c.DimTimeoutSec + 10
	}
	if c.SuspendTimeoutSec <= c.ScreenOffTimeoutSec {
		c.SuspendTimeoutSec = c.ScreenOffTimeoutSec + int(suspendAfterOff/time.Second)
	}
	// The pairs the settings page stored until v86 (15 s to 2 min awake with
	// the screen off). `config set suspend_sec` can still ask for any other.
	switch [2]int{c.ScreenOffTimeoutSec, c.SuspendTimeoutSec} {
	case [2]int{5, 20}, [2]int{15, 45}, [2]int{30, 90}, [2]int{60, 180}:
		c.SuspendTimeoutSec = c.ScreenOffTimeoutSec + int(suspendAfterOff/time.Second)
	}
}

// Battery saver is applied on top of the stored values, never written into
// them, so switching it off restores exactly what the user had chosen.
const (
	batterySaverMaxActive = 35
	batterySaverMaxDim    = 8
)

func (c OSConfig) toPowerConfig() PowerConfig {
	c.normalize()
	if c.BatterySaver {
		c.ActiveBrightness = min(c.ActiveBrightness, batterySaverMaxActive)
		c.DimBrightness = min(c.DimBrightness, batterySaverMaxDim)
	}
	return PowerConfig{
		DimTimeout:           time.Duration(c.DimTimeoutSec) * time.Second,
		ScreenOffTimeout:     time.Duration(c.ScreenOffTimeoutSec) * time.Second,
		SuspendTimeout:       time.Duration(c.SuspendTimeoutSec) * time.Second,
		ActiveBrightness:     c.ActiveBrightness,
		DimBrightness:        c.DimBrightness,
		AutoSuspend:          c.AutoSuspend,
		SuspendWhileCharging: c.SuspendWhileCharging,
	}
}

// CachedAlert is an offline-cached Nostr or companion alert shown on the watch.
type CachedAlert struct {
	Timestamp          time.Time `json:"ts"`
	Category           string    `json:"category"` // zap, like, comment, mention, generic
	Source             string    `json:"source"`
	SourceClient       string    `json:"source_client,omitempty"`
	Author             string    `json:"author,omitempty"`
	AuthorHex          string    `json:"author_hex,omitempty"`
	EventID            string    `json:"event_id,omitempty"`
	Summary            string    `json:"summary,omitempty"`
	Sats               uint64    `json:"sats,omitempty"`
	AmountMsat         uint64    `json:"amount_msat,omitempty"`
	VerificationStatus string    `json:"verification_status,omitempty"`
	// PhoneID is the phone's id for a notification it forwarded (0: none). It
	// names the notification in actions, replies and dismissals.
	PhoneID uint32 `json:"phone_id,omitempty"`
	// Actions are the labels of the phone notification's actions, in order;
	// bit i of ReplyMask marks an action that takes a typed reply.
	Actions   []string `json:"actions,omitempty"`
	ReplyMask uint8    `json:"reply_mask,omitempty"`
}

// maxAlertBody bounds a body grown by msgNotifyMore frames.
const maxAlertBody = 1500

func (a CachedAlert) BadgeText() string {
	switch a.Category {
	case "zap":
		if a.Sats > 0 {
			return fmt.Sprintf("ZAP %d SAT", a.Sats)
		}
		return "ZAP"
	case "like":
		if a.Author != "" {
			return "LIKE " + strings.ToUpper(a.Author)
		}
		return "LIKE"
	case "comment":
		if a.Author != "" {
			return "MSG " + strings.ToUpper(a.Author)
		}
		return "COMMENT"
	default:
		if a.Summary != "" {
			r := []rune(strings.ToUpper(a.Summary))
			if len(r) > 16 {
				return string(r[:16])
			}
			return string(r)
		}
		return "ALERT"
	}
}

// StateStore provides atomic JSON persistence with RAM fallback for read-only roots.
type StateStore struct {
	mu       sync.Mutex
	dir      string
	fallback string
	cfg      OSConfig
	alerts   []CachedAlert
	logs     *RingLog
}

func newStateStore(primaryDir, fallbackDir string, logs *RingLog) *StateStore {
	if primaryDir == "" {
		primaryDir = defaultStateDir
	}
	if fallbackDir == "" {
		fallbackDir = fallbackStateDir
	}
	s := &StateStore{
		dir:      primaryDir,
		fallback: fallbackDir,
		cfg:      defaultOSConfig(),
		logs:     logs,
	}
	s.loadFromDisk()
	return s
}

// StateDir returns a concurrency-safe writable state directory (with RAM fallback).
func (s *StateStore) StateDir() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.activeDirLocked()
}

// SearchDirs returns a concurrency-safe snapshot of state search paths (primary then fallback).
func (s *StateStore) SearchDirs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	dirs := make([]string, 0, 2)
	if s.dir != "" {
		dirs = append(dirs, s.dir)
	}
	if s.fallback != "" && s.fallback != s.dir {
		dirs = append(dirs, s.fallback)
	}
	return dirs
}

func (s *StateStore) activeDirLocked() (string, error) {
	if err := os.MkdirAll(s.dir, 0o700); err == nil {
		return s.dir, nil
	}
	if s.fallback != "" {
		if err := os.MkdirAll(s.fallback, 0o700); err == nil {
			if s.logs != nil {
				s.logs.Log("warn", "storage", "primary state dir %s unavailable; using %s", s.dir, s.fallback)
			}
			s.dir = s.fallback
			return s.dir, nil
		}
	}
	return "", fmt.Errorf("no writable state directory (%s, %s)", s.dir, s.fallback)
}

// decodeOSConfig reads a config file. When the file as a whole does not decode
// (one field of the wrong type is enough) it falls back to reading the fields
// one by one, so a single bad value cannot reset the rest of the configuration.
func decodeOSConfig(raw []byte) (OSConfig, bool) {
	var cfg OSConfig
	if json.Unmarshal(raw, &cfg) == nil {
		return cfg, true
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return OSConfig{}, false
	}
	cfg = OSConfig{}
	for key, val := range fields {
		one, err := json.Marshal(map[string]json.RawMessage{key: val})
		if err != nil {
			continue
		}
		var probe OSConfig
		if json.Unmarshal(one, &probe) != nil {
			continue // wrong type for this field: keep its default
		}
		_ = json.Unmarshal(one, &cfg)
	}
	return cfg, true
}

func (s *StateStore) loadFromDisk() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, dir := range []string{s.dir, s.fallback} {
		if dir == "" {
			continue
		}
		if raw, err := os.ReadFile(filepath.Join(dir, configFileName)); err == nil {
			if cfg, ok := decodeOSConfig(raw); ok {
				cfg.normalize()
				s.cfg = cfg
				break
			}
		}
	}
	for _, dir := range []string{s.dir, s.fallback} {
		if dir == "" {
			continue
		}
		if raw, err := os.ReadFile(filepath.Join(dir, alertsFileName)); err == nil {
			var alerts []CachedAlert
			if json.Unmarshal(raw, &alerts) == nil {
				if len(alerts) > maxCachedAlerts {
					alerts = alerts[len(alerts)-maxCachedAlerts:]
				}
				s.alerts = alerts
				break
			}
		}
	}
}

func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func (s *StateStore) Config() OSConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := s.cfg
	cp.RelayURLs = append([]string(nil), s.cfg.RelayURLs...)
	cp.Identities = append([]string(nil), s.cfg.Identities...)
	cp.Geohashes = append([]string(nil), s.cfg.Geohashes...)
	cp.TilesOff = append([]string(nil), s.cfg.TilesOff...)
	return cp
}

func (s *StateStore) UpdateConfig(fn func(*OSConfig) error) (OSConfig, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.cfg
	next.RelayURLs = append([]string(nil), s.cfg.RelayURLs...)
	next.Identities = append([]string(nil), s.cfg.Identities...)
	next.Geohashes = append([]string(nil), s.cfg.Geohashes...)
	next.TilesOff = append([]string(nil), s.cfg.TilesOff...)
	if err := fn(&next); err != nil {
		return s.cfg, err
	}
	next.normalize()
	dir, err := s.activeDirLocked()
	if err != nil {
		return s.cfg, err
	}
	raw, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return s.cfg, err
	}
	if err := atomicWriteFile(filepath.Join(dir, configFileName), append(raw, '\n'), 0o600); err != nil {
		return s.cfg, err
	}
	if s.cfg.AutoSuspend != next.AutoSuspend && s.logs != nil {
		// Auto sleep off keeps the watch out of kernel suspend all day (about
		// +50 % drain on 2026-12-12); leave a trace of when it changed.
		s.logs.Log("notice", "config", "auto_suspend %v -> %v", s.cfg.AutoSuspend, next.AutoSuspend)
	}
	s.cfg = next
	return next, nil
}

// logSecretError records that a sealed secrets file could not be read or
// written. The file is left alone: a wrong key must never destroy the data.
func (s *StateStore) logSecretError(name string, err error) {
	if s != nil && s.logs != nil {
		s.logs.Log("warn", "storage", "secrets file %s: %v", name, err)
	}
}

// CrownMode returns the stored crown mode without copying the whole config.
func (s *StateStore) CrownMode() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg.CrownMode
}

func (s *StateStore) ResetConfig() (OSConfig, error) {
	return s.UpdateConfig(func(c *OSConfig) error {
		*c = defaultOSConfig()
		return nil
	})
}

func (s *StateStore) AppendAlert(alert CachedAlert) error {
	if alert.Timestamp.IsZero() {
		alert.Timestamp = time.Now().UTC()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if alert.PhoneID != 0 {
		// The phone posted this notification again (a new message in the same
		// chat, a progress update): the new one replaces the old.
		keep := s.alerts[:0]
		for _, a := range s.alerts {
			if a.PhoneID != alert.PhoneID {
				keep = append(keep, a)
			}
		}
		s.alerts = keep
	}
	s.alerts = append(s.alerts, alert)
	if len(s.alerts) > maxCachedAlerts {
		s.alerts = s.alerts[len(s.alerts)-maxCachedAlerts:]
	}
	return s.persistAlertsLocked()
}

func (s *StateStore) persistAlertsLocked() error {
	dir, err := s.activeDirLocked()
	if err != nil {
		return err
	}
	raw, err := json.MarshalIndent(s.alerts, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteFile(filepath.Join(dir, alertsFileName), append(raw, '\n'), 0o600)
}

// RemoveAlert deletes the cached alert with exactly this timestamp and reports
// whether it was there (swipe-to-dismiss on the notification centre).
func (s *StateStore) RemoveAlert(ts time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, a := range s.alerts {
		if a.Timestamp.Equal(ts) {
			s.alerts = append(s.alerts[:i:i], s.alerts[i+1:]...)
			return true, s.persistAlertsLocked()
		}
	}
	return false, nil
}

// AppendAlertBody adds text to the body of the alert the phone calls id; it
// reports whether there was one.
func (s *StateStore) AppendAlertBody(id uint32, more string) bool {
	if id == 0 || more == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.alerts) - 1; i >= 0; i-- {
		if s.alerts[i].PhoneID != id {
			continue
		}
		body := s.alerts[i].Summary + more
		if len(body) > maxAlertBody {
			body = truncateUTF8(body, maxAlertBody)
		}
		s.alerts[i].Summary = body
		_ = s.persistAlertsLocked()
		return true
	}
	return false
}

// AlertByPhoneID returns the alert the phone calls id.
func (s *StateStore) AlertByPhoneID(id uint32) (CachedAlert, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.alerts) - 1; i >= 0 && id != 0; i-- {
		if s.alerts[i].PhoneID == id {
			return s.alerts[i], true
		}
	}
	return CachedAlert{}, false
}

// RemoveAlertByPhoneID deletes the alert the phone calls id (it was dismissed
// on the phone) and reports whether there was one.
func (s *StateStore) RemoveAlertByPhoneID(id uint32) bool {
	if id == 0 {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.alerts) - 1; i >= 0; i-- {
		if s.alerts[i].PhoneID == id {
			s.alerts = append(s.alerts[:i:i], s.alerts[i+1:]...)
			_ = s.persistAlertsLocked()
			return true
		}
	}
	return false
}

// ClearAlerts deletes every cached alert.
func (s *StateStore) ClearAlerts() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.alerts) == 0 {
		return nil
	}
	s.alerts = nil
	return s.persistAlertsLocked()
}

func (s *StateStore) Alerts() []CachedAlert {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]CachedAlert, len(s.alerts))
	copy(out, s.alerts)
	return out
}

func (p *PowerManager) ApplyConfig(cfg PowerConfig) {
	p.mu.Lock()
	if cfg.DimTimeout > 0 {
		p.cfg.DimTimeout = cfg.DimTimeout
	}
	if cfg.ScreenOffTimeout > p.cfg.DimTimeout {
		p.cfg.ScreenOffTimeout = cfg.ScreenOffTimeout
	}
	if cfg.SuspendTimeout > p.cfg.ScreenOffTimeout {
		p.cfg.SuspendTimeout = cfg.SuspendTimeout
	}
	if cfg.ActiveBrightness >= 1 && cfg.ActiveBrightness <= 100 {
		p.cfg.ActiveBrightness = cfg.ActiveBrightness
	}
	if cfg.DimBrightness >= 1 && cfg.DimBrightness <= 100 {
		p.cfg.DimBrightness = cfg.DimBrightness
	}
	p.cfg.AutoSuspend = cfg.AutoSuspend
	p.cfg.SuspendWhileCharging = cfg.SuspendWhileCharging
	state := p.state
	bright := p.cfg.ActiveBrightness
	p.mu.Unlock()
	if state == PowerActive {
		_ = p.backlight.SetPercent(bright)
	}
}

func runConfigCommand(out io.Writer, args []string, rt *osRuntime) error {
	if rt == nil || rt.store == nil {
		return errors.New("state store unavailable")
	}
	if len(args) == 0 || (len(args) == 1 && args[0] == "show") {
		raw, err := json.MarshalIndent(rt.store.Config(), "", "  ")
		if err != nil {
			return err
		}
		fmt.Fprintln(out, string(raw))
		return nil
	}
	switch args[0] {
	case "reset":
		if len(args) != 1 {
			return errors.New("usage: config reset")
		}
		cfg, err := rt.store.ResetConfig()
		if err != nil {
			return err
		}
		if rt.power != nil {
			rt.power.ApplyConfig(cfg.toPowerConfig())
		}
		fmt.Fprintln(out, "Configuration reset to defaults.")
		return nil
	case "set":
		if len(args) != 3 {
			return errors.New("usage: config set <key> <value>")
		}
		key, val := args[1], args[2]
		cfg, err := rt.store.UpdateConfig(func(c *OSConfig) error {
			switch key {
			case "relay":
				if !strings.HasPrefix(val, "wss://") && !strings.HasPrefix(val, "ws://") {
					return errors.New("relay must start with wss:// or ws://")
				}
				c.RelayURL = val
			case "brightness":
				n, err := strconv.Atoi(val)
				if err != nil || n < 1 || n > 100 {
					return errors.New("brightness must be 1..100")
				}
				c.ActiveBrightness = n
			case "dim_sec":
				n, err := strconv.Atoi(val)
				if err != nil || n < 2 {
					return errors.New("dim_sec must be >= 2")
				}
				c.DimTimeoutSec = n
			case "off_sec":
				n, err := strconv.Atoi(val)
				if err != nil || n < 4 {
					return errors.New("off_sec must be >= 4")
				}
				c.ScreenOffTimeoutSec = n
			case "suspend_sec":
				n, err := strconv.Atoi(val)
				if err != nil || n < 6 {
					return errors.New("suspend_sec must be >= 6")
				}
				c.SuspendTimeoutSec = n
			case "auto_suspend":
				b, err := strconv.ParseBool(val)
				if err != nil {
					return errors.New("auto_suspend must be true or false")
				}
				c.AutoSuspend = b
			case "suspend_while_charging":
				b, err := strconv.ParseBool(val)
				if err != nil {
					return errors.New("suspend_while_charging must be true or false")
				}
				c.SuspendWhileCharging = b
			case "haptics_muted":
				b, err := strconv.ParseBool(val)
				if err != nil {
					return errors.New("haptics_muted must be true or false")
				}
				c.HapticsMuted = b
			case "haptics_strength":
				n, err := strconv.Atoi(val)
				if err != nil || n < minHapticsStrength || n > 100 {
					return errors.New("haptics_strength must be 10..100")
				}
				c.HapticsStrength = n
			case "fx_disabled":
				b, err := strconv.ParseBool(val)
				if err != nil {
					return errors.New("fx_disabled must be true or false")
				}
				c.FxDisabled = b
			case "fx_reduced_motion":
				b, err := strconv.ParseBool(val)
				if err != nil {
					return errors.New("fx_reduced_motion must be true or false")
				}
				c.FxReducedMotion = b
			case "fx_no_flash":
				b, err := strconv.ParseBool(val)
				if err != nil {
					return errors.New("fx_no_flash must be true or false")
				}
				c.FxNoFlash = b
			case "fx_disable_sats_scaling":
				b, err := strconv.ParseBool(val)
				if err != nil {
					return errors.New("fx_disable_sats_scaling must be true or false")
				}
				c.FxDisableSatsScaling = b
			case "fx_hide_zap_amount":
				b, err := strconv.ParseBool(val)
				if err != nil {
					return errors.New("fx_hide_zap_amount must be true or false")
				}
				c.FxHideZapAmount = b
			case "identity_add":
				if _, err := parseIdentities([]string{val}); err != nil {
					return err
				}
				c.Identities = append(c.Identities, val)
			case "geohash_add":
				if len(val) < 4 || len(val) > 6 {
					return errors.New("geohash must be 4..6 characters")
				}
				c.Geohashes = append(c.Geohashes, val)
			case "onboarding":
				// "pending" shows the first-start guide at the next boot.
				if val != onboardingPendingValue && val != onboardingDoneValue {
					return errors.New("onboarding must be pending or done")
				}
				c.Onboarding = val
			default:
				return fmt.Errorf("unknown config key %q", key)
			}
			return nil
		})
		if err != nil {
			return err
		}
		if rt.power != nil {
			rt.power.ApplyConfig(cfg.toPowerConfig())
		}
		if rt.haptics != nil {
			rt.haptics.SetEnabled(!cfg.HapticsMuted)
			rt.haptics.SetStrength(cfg.hapticsStrength())
		}
		fmt.Fprintf(out, "Updated %s\n", key)
		return nil
	default:
		return errors.New("usage: config show | config set <key> <value> | config reset")
	}
}
