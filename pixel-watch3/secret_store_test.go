//go:build linux

package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fiatjaf.com/nostr"
)

// useHardwareID points the key derivation at a fixture instead of the sysfs
// files of the machine running the tests.
func useHardwareID(t *testing.T, content string) {
	t.Helper()
	old := secretHardwareFiles
	t.Cleanup(func() { secretHardwareFiles = old })
	if content == "" {
		secretHardwareFiles = []string{filepath.Join(t.TempDir(), "missing")}
		return
	}
	path := filepath.Join(t.TempDir(), "id")
	if err := os.WriteFile(path, []byte(content+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	secretHardwareFiles = []string{path}
}

func TestSecretRoundTripHidesThePlainText(t *testing.T) {
	useHardwareID(t, "watch-A")
	dir := t.TempDir()
	plain := []byte(`{"psk":"correct horse battery staple"}`)
	if err := writeSecretFile(dir, "x.json", plain); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "x.json"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("correct horse")) || !bytes.HasPrefix(raw, []byte(secretMagic)) {
		t.Fatalf("the file must be sealed, got %q", raw)
	}
	got, upgrade, err := openSecret(dir, "x.json", raw)
	if err != nil || upgrade || !bytes.Equal(got, plain) {
		t.Fatalf("round trip failed: %q upgrade=%v err=%v", got, upgrade, err)
	}
}

func TestSecretIsBoundToTheFileNameTheWatchAndTheBytes(t *testing.T) {
	useHardwareID(t, "watch-A")
	dir := t.TempDir()
	sealed, err := sealSecret(dir, "a.json", []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := openSecret(dir, "b.json", sealed); err == nil {
		t.Fatal("a blob must not open under another file name")
	}
	tampered := append([]byte(nil), sealed...)
	tampered[len(tampered)-1] ^= 1
	if _, _, err := openSecret(dir, "a.json", tampered); err == nil {
		t.Fatal("a damaged blob must not open")
	}
	flipped := append([]byte(nil), sealed...)
	flipped[len(secretMagic)+1] = secretModeSalt // claim the weaker key
	if _, _, err := openSecret(dir, "a.json", flipped); err == nil {
		t.Fatal("the key mode is part of what is authenticated")
	}
	useHardwareID(t, "watch-B")
	if _, _, err := openSecret(dir, "a.json", sealed); err == nil {
		t.Fatal("a copy of the files must not open on other hardware")
	}
	otherDir := t.TempDir() // same hardware, different salt: the copy of the file alone is not enough
	useHardwareID(t, "watch-A")
	if _, _, err := openSecret(otherDir, "a.json", sealed); err == nil {
		t.Fatal("the salt is part of the key")
	}
}

func TestSecretSaltOnlyModeIsUpgradedOnRealHardware(t *testing.T) {
	useHardwareID(t, "") // QEMU, host tests: nothing readable
	dir := t.TempDir()
	sealed, err := sealSecret(dir, "a.json", []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	if sealed[len(secretMagic)+1] != secretModeSalt {
		t.Fatalf("without an identifier the salt-only mode is used, got mode %d", sealed[len(secretMagic)+1])
	}
	if plain, upgrade, err := openSecret(dir, "a.json", sealed); err != nil || upgrade || string(plain) != "secret" {
		t.Fatalf("salt-only open failed: %q upgrade=%v err=%v", plain, upgrade, err)
	}
	useHardwareID(t, "watch-A")
	if plain, upgrade, err := openSecret(dir, "a.json", sealed); err != nil || !upgrade || string(plain) != "secret" {
		t.Fatalf("on real hardware the file should be marked for re-sealing: %q upgrade=%v err=%v", plain, upgrade, err)
	}
	hw, err := sealSecret(dir, "a.json", []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	if hw[len(secretMagic)+1] != secretModeHW {
		t.Fatal("the re-sealed file must use the hardware-bound key")
	}
	useHardwareID(t, "")
	if _, _, err := openSecret(dir, "a.json", hw); err == nil {
		t.Fatal("a hardware-bound file must never fall back to the weaker key")
	}
}

func TestSecretPlainJSONFromOlderVersionsIsAcceptedAndFlagged(t *testing.T) {
	useHardwareID(t, "watch-A")
	for _, legacy := range []string{"{\"a\":1}\n", "[{\"ssid\":\"x\"}]\n"} {
		plain, upgrade, err := openSecret(t.TempDir(), "x.json", []byte(legacy))
		if err != nil || !upgrade || string(plain) != legacy {
			t.Fatalf("legacy %q: plain=%q upgrade=%v err=%v", legacy, plain, upgrade, err)
		}
	}
	if _, _, err := openSecret(t.TempDir(), "x.json", []byte("garbage")); err == nil {
		t.Fatal("unrecognised content must be refused")
	}
}

func TestNIP46SecretsAreSealedOnDiskAndMigrated(t *testing.T) {
	useHardwareID(t, "watch-A")
	dir := t.TempDir()
	sk := nostr.Generate()
	legacy := `{"client_secret_hex":"` + sk.Hex() + `"}` + "\n"
	path := filepath.Join(dir, nip46FileName)
	if err := os.WriteFile(path, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	store := newStateStore(dir, "", nil)
	mgr := newNIP46Manager(store)
	if st := mgr.Status(); st.ClientPubKeyHex != sk.Public().Hex() {
		t.Fatalf("the plain file was not loaded: %+v", st)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(raw, []byte(secretMagic)) || bytes.Contains(raw, []byte(sk.Hex())) {
		t.Fatalf("loading a plain file must seal it, got %q", raw)
	}
	reloaded := newNIP46Manager(newStateStore(dir, "", nil))
	if st := reloaded.Status(); st.ClientPubKeyHex != sk.Public().Hex() {
		t.Fatalf("the sealed file did not load back: %+v", st)
	}
	// A watch whose files were copied elsewhere does not get the key, and the file is left alone.
	useHardwareID(t, "watch-B")
	other := newNIP46Manager(newStateStore(dir, "", nil))
	if other.Status().ClientPubKeyHex != "" {
		t.Fatal("other hardware must not read the client key")
	}
	again, _ := os.ReadFile(path)
	if !bytes.Equal(again, raw) {
		t.Fatal("an unreadable secrets file must be left untouched")
	}
}

func TestWiFiPassphrasesAreSealedOnDiskAndMigrated(t *testing.T) {
	useHardwareID(t, "watch-A")
	dir := t.TempDir()
	path := filepath.Join(dir, wifiProfilesFileName)
	if err := os.WriteFile(path, []byte(`[{"ssid":"HomeNet","psk":"hunter2-hunter2"}]`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rt := newOSRuntime(context.Background(), "")
	rt.store = newStateStore(dir, "", rt.logs)
	n := newNetworkManager(rt, defaultSysNetDir, "")
	if len(n.Snapshot().SavedSSIDs) != 1 {
		t.Fatalf("the plain profile was not loaded: %+v", n.Snapshot().SavedSSIDs)
	}
	raw, _ := os.ReadFile(path)
	if !bytes.HasPrefix(raw, []byte(secretMagic)) || strings.Contains(string(raw), "hunter2") {
		t.Fatalf("loading a plain file must seal it, got %q", raw)
	}
	if err := n.SaveProfile("Cafe", "latte-latte-1"); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(path)
	if strings.Contains(string(raw), "latte") || strings.Contains(string(raw), "Cafe") {
		t.Fatalf("saved profiles must be sealed, got %q", raw)
	}
	reloaded := newNetworkManager(rt, defaultSysNetDir, "")
	if len(reloaded.Snapshot().SavedSSIDs) != 2 {
		t.Fatalf("sealed profiles did not load back: %+v", reloaded.Snapshot().SavedSSIDs)
	}
}
