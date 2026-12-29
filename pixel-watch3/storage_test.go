//go:build linux

package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStateStorePersistenceAndFallback(t *testing.T) {
	primary := filepath.Join(t.TempDir(), "state")
	store := newStateStore(primary, "", newRingLog(16, ""))

	updated, err := store.UpdateConfig(func(c *OSConfig) error {
		c.RelayURL = "wss://relay.example.org"
		c.ActiveBrightness = 65
		c.DimTimeoutSec = 8
		c.ScreenOffTimeoutSec = 16
		c.SuspendTimeoutSec = 30
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.RelayURL != "wss://relay.example.org" || updated.ActiveBrightness != 65 {
		t.Fatalf("unexpected updated config: %+v", updated)
	}

	if err := store.AppendAlert(CachedAlert{Category: "zap", Source: "nostr", Author: "Outkast", Sats: 21000}); err != nil {
		t.Fatal(err)
	}

	// Reload from disk in a fresh store instance.
	reloaded := newStateStore(primary, "", nil)
	if reloaded.Config().RelayURL != "wss://relay.example.org" || reloaded.Config().ActiveBrightness != 65 {
		t.Fatalf("reloaded config mismatch: %+v", reloaded.Config())
	}
	alerts := reloaded.Alerts()
	if len(alerts) != 1 || alerts[0].BadgeText() != "ZAP 21000 SAT" {
		t.Fatalf("reloaded alerts mismatch: %+v", alerts)
	}

	// Verify fallback directory works when primary path cannot be created (file blocking dir).
	blockingFile := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blockingFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	fallback := filepath.Join(t.TempDir(), "fallback-state")
	fbStore := newStateStore(filepath.Join(blockingFile, "sub"), fallback, newRingLog(16, ""))
	if _, err := fbStore.UpdateConfig(func(c *OSConfig) error {
		c.ActiveBrightness = 55
		return nil
	}); err != nil {
		t.Fatalf("expected fallback write to succeed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(fallback, configFileName)); err != nil {
		t.Fatalf("expected config file in fallback dir: %v", err)
	}
}

func TestConfigCLILiveAppliesToPowerManager(t *testing.T) {
	psDir, blDir := makeFakeSysfsPower(t, "85", "Discharging", "0")
	rt := newOSRuntime(context.Background(), "")
	rt.store = newStateStore(t.TempDir(), "", rt.logs)
	rt.power = newPowerManager(rt.store.Config().toPowerConfig(), psDir, blDir, &fakeSuspendBackend{}, rt.logs)

	var out bytes.Buffer
	if err := runWithRuntime(&out, []string{"config", "set", "brightness", "42"}, rt); err != nil {
		t.Fatal(err)
	}
	if rt.power.Snapshot().BrightnessPct != 42 {
		t.Fatalf("expected live backlight update to 42%%, got %d%%", rt.power.Snapshot().BrightnessPct)
	}
	if err := runWithRuntime(&out, []string{"config", "set", "relay", "wss://relay.damus.io"}, rt); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := runWithRuntime(&out, []string{"config", "show"}, rt); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"relay_url": "wss://relay.damus.io"`) {
		t.Fatalf("unexpected config show output:\n%s", out.String())
	}
	if err := runWithRuntime(&out, []string{"config", "reset"}, rt); err != nil {
		t.Fatal(err)
	}
	if rt.store.Config().RelayURL != "" || rt.power.Snapshot().BrightnessPct != 80 {
		t.Fatalf("expected reset to defaults, got cfg=%+v bright=%d", rt.store.Config(), rt.power.Snapshot().BrightnessPct)
	}
}

// The screen goes off 5 s after the last touch or wrist raise (owner's choice,
// 2026-12-11); the SoC suspends 3 s after that (15 s until v86).
func TestDefaultScreenTimeouts(t *testing.T) {
	for name, cfg := range map[string]PowerConfig{
		"stored default": defaultOSConfig().toPowerConfig(),
		"power default":  defaultPowerConfig(),
	} {
		if cfg.DimTimeout != 3*time.Second || cfg.ScreenOffTimeout != 5*time.Second || cfg.SuspendTimeout != 8*time.Second {
			t.Errorf("%s: dim=%s off=%s suspend=%s, want 3s/5s/8s", name, cfg.DimTimeout, cfg.ScreenOffTimeout, cfg.SuspendTimeout)
		}
	}
	spec, err := getPowerProfileSpec(ProfileNormal)
	if err != nil || spec.DimTimeoutSec != 3 || spec.ScreenOffSec != 5 {
		t.Errorf("normal profile = %+v, %v; want dim 3 and off 5", spec, err)
	}
}

// `config set onboarding pending` brings the first-start guide back at the
// next boot on a watch that is already set up (2026-12-20).
func TestConfigSetOnboarding(t *testing.T) {
	rt := newOSRuntime(context.Background(), "")
	rt.store = newStateStore(t.TempDir(), "", rt.logs)
	var out bytes.Buffer
	if err := runWithRuntime(&out, []string{"config", "set", "onboarding", "done"}, rt); err != nil {
		t.Fatal(err)
	}
	if onboardingPending(rt.store.Config()) {
		t.Fatal("done still pending")
	}
	if err := runWithRuntime(&out, []string{"config", "set", "onboarding", "pending"}, rt); err != nil {
		t.Fatal(err)
	}
	if !onboardingPending(rt.store.Config()) {
		t.Fatal("pending not stored")
	}
	if err := runWithRuntime(&out, []string{"config", "set", "onboarding", "maybe"}, rt); err == nil {
		t.Fatal("bad value accepted")
	}
}
