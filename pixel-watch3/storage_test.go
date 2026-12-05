//go:build linux

package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
