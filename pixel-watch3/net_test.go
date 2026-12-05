//go:build linux

package main

import (
	"bytes"
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func startMockWPASupplicant(t *testing.T, sockPath string) ([]string, func()) {
	t.Helper()
	_ = os.Remove(sockPath)
	conn, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: sockPath, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	var received []string
	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 4096)
		for {
			n, peer, err := conn.ReadFromUnix(buf)
			if err != nil {
				return
			}
			cmd := strings.TrimSpace(string(buf[:n]))
			received = append(received, cmd)
			var reply string
			switch {
			case cmd == "PING":
				reply = "PONG\n"
			case cmd == "STATUS":
				reply = "ssid=SpellboundLab\nwpa_state=COMPLETED\nip_address=192.168.1.42\n"
			case cmd == "SCAN":
				reply = "OK\n"
			case cmd == "SCAN_RESULTS":
				reply = "bssid / frequency / signal level / flags / ssid\n" +
					"aa:bb:cc:dd:ee:01\t2412\t-68\t[WPA2-PSK-CCMP]\tCafeWiFi\n" +
					"aa:bb:cc:dd:ee:02\t5180\t-45\t[WPA2-PSK-CCMP]\tSpellboundLab\n"
			case cmd == "ADD_NETWORK":
				reply = "0\n"
			case strings.HasPrefix(cmd, "SET_NETWORK"), strings.HasPrefix(cmd, "SELECT_NETWORK"), cmd == "SAVE_CONFIG", cmd == "DISCONNECT":
				reply = "OK\n"
			default:
				reply = "FAIL\n"
			}
			_, _ = conn.WriteToUnix([]byte(reply), peer)
		}
	}()
	return received, func() {
		_ = conn.Close()
		<-done
		_ = os.Remove(sockPath)
	}
}

func TestWPAClientControlSocketProtocol(t *testing.T) {
	dir := t.TempDir()
	sockPath := filepath.Join(dir, "wlan0")
	_, stop := startMockWPASupplicant(t, sockPath)
	defer stop()

	client := newWPAClient(sockPath)
	if err := client.Ping(); err != nil {
		t.Fatalf("PING failed: %v", err)
	}
	st, err := client.Status()
	if err != nil || st["ssid"] != "SpellboundLab" || st["wpa_state"] != "COMPLETED" {
		t.Fatalf("unexpected STATUS: %+v err=%v", st, err)
	}
	aps, err := client.ScanResults()
	if err != nil || len(aps) != 2 || aps[0].SSID != "SpellboundLab" || aps[0].SignalDB != -45 {
		t.Fatalf("unexpected SCAN_RESULTS (expected strongest first): %+v err=%v", aps, err)
	}
	if err := client.Connect("SpellboundLab", "supersecret"); err != nil {
		t.Fatalf("Connect failed: %v", err)
	}
	if err := client.Disconnect(); err != nil {
		t.Fatalf("Disconnect failed: %v", err)
	}
}

func TestNetworkManagerProfilesAndCLI(t *testing.T) {
	dir := t.TempDir()
	sockPath := filepath.Join(dir, "wlan0")
	_, stop := startMockWPASupplicant(t, sockPath)
	defer stop()

	resolv := filepath.Join(t.TempDir(), "resolv.conf")
	if err := os.WriteFile(resolv, []byte("nameserver 1.1.1.1\nnameserver 9.9.9.9\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	rt := newOSRuntime(context.Background(), "")
	rt.store = newStateStore(t.TempDir(), "", rt.logs)
	rt.net = newNetworkManager(rt, defaultSysNetDir, resolv)
	rt.net.wpaCtrlDirs = []string{dir}

	var out bytes.Buffer
	if err := runWithRuntime(&out, []string{"net", "wifi", "save", "HomeNet", "pass1234"}, rt); err != nil {
		t.Fatal(err)
	}
	if err := runWithRuntime(&out, []string{"net", "wifi", "scan"}, rt); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "SpellboundLab") {
		t.Fatalf("expected SpellboundLab in scan output:\n%s", out.String())
	}

	out.Reset()
	if err := runWithRuntime(&out, []string{"net", "wifi", "connect", "SpellboundLab", "pass5678"}, rt); err != nil {
		t.Fatal(err)
	}
	if err := runWithRuntime(&out, []string{"net", "status"}, rt); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "1.1.1.1") || !strings.Contains(out.String(), "saved_ssids=2") {
		t.Fatalf("unexpected net status output:\n%s", out.String())
	}

	// Reload from disk to confirm private persistence.
	reloaded := newNetworkManager(rt, defaultSysNetDir, resolv)
	if len(reloaded.Snapshot().SavedSSIDs) != 2 {
		t.Fatalf("expected 2 persisted Wi-Fi profiles, got %+v", reloaded.Snapshot().SavedSSIDs)
	}
}
