package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

type testWatch struct {
	enabled byte
}

func (device *testWatch) status() watchStatus {
	return watchStatus{supported: 4, enabled: device.enabled, battery: 87}
}

func (device *testWatch) setFeature(feature byte, enabled bool) error {
	if enabled {
		device.enabled |= feature
	} else {
		device.enabled &^= feature
	}
	return nil
}

func (_ *testWatch) setTime(_ int64) error {
	return errors.New("clock disabled")
}

func TestAndroidWatchControl(t *testing.T) {
	javac, err := exec.LookPath("javac")
	if err != nil {
		t.Skip("JDK unavailable")
	}
	java, err := exec.LookPath("java")
	if err != nil {
		t.Skip("JVM unavailable")
	}
	classes := t.TempDir()
	main := "../android/SpellboundFit/app/src/main/java/dev/spellboundfit"
	test := "../android/SpellboundFit/app/src/test/java/dev/spellboundfit/SpellboundFitSelfTest.java"
	sources := []string{"-d", classes, test}
	for _, source := range []string{
		"protocol/Protocol.java",
		"protocol/SecureLink.java",
		"protocol/X25519.java",
		"protocol/Records.java",
		"protocol/PairingHandshake.java",
		"ble/WatchLocator.java",
		"roadstr/RoadstrParser.java",
		"runstr/RunstrImportBridge.java",
		"media/MediaSessionSelector.java",
		"nostr/NostrEventModel.java",
		"nostr/NostrClientRegistry.java",
		"service/NostrNotificationClassifier.java",
	} {
		sources = append(sources, filepath.Join(main, source))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if output, err := exec.CommandContext(ctx, javac, sources...).CombinedOutput(); err != nil {
		t.Fatalf("compile phone peer: %v\n%s", err, output)
	}
	phone := exec.CommandContext(ctx, java, "-cp", classes, "dev.spellboundfit.SpellboundFitSelfTest", "--watch-control")
	var stderr bytes.Buffer
	phone.Stderr = &stderr
	toPhone, err := phone.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	fromPhone, err := phone.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := phone.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cancel()
		phone.Wait()
	}()
	psk := bytes.Repeat([]byte{0x7c}, 32)
	device := &testWatch{}
	var session watchLink
	for i := 0; i < 6; i++ {
		var length uint16
		if err := binary.Read(fromPhone, binary.LittleEndian, &length); err != nil {
			t.Fatalf("read packet %d: %v", i, err)
		}
		if length == 0 || length > maxPacket {
			t.Fatalf("unexpected packet length: %d", length)
		}
		packet := make([]byte, length)
		if _, err := io.ReadFull(fromPhone, packet); err != nil {
			t.Fatal(err)
		}
		reply, err := session.reply(psk, packet, device)
		if i == 5 {
			if err == nil {
				t.Fatal("expected replay rejection")
			}
			break
		}
		if err != nil {
			t.Fatalf("reply %d: %v", i, err)
		}
		wire := binary.LittleEndian.AppendUint16(nil, uint16(len(reply)))
		if _, err := toPhone.Write(append(wire, reply...)); err != nil {
			t.Fatal(err)
		}
	}
	toPhone.Close()
	if err := phone.Wait(); err != nil {
		t.Fatalf("phone peer: %v\n%s", err, stderr.String())
	}
}

func TestPairingVault(t *testing.T) {
	key := bytes.Repeat([]byte{0xa2}, 32)
	passphrase := []byte("vault test fixture")
	envelope, err := sealPairing(passphrase, key)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(envelope, key) {
		t.Fatal("pairing material appeared in cleartext")
	}
	path := filepath.Join(t.TempDir(), "pairing.bin")
	if err := savePairing(path, envelope); err != nil {
		t.Fatal(err)
	}
	if err := savePairing(path, []byte("replacement")); !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected existing archive to be preserved, got %v", err)
	}
	unlocked, err := readPairing(path, passphrase)
	if err != nil || !bytes.Equal(unlocked, key) {
		t.Fatalf("vault round trip failed: %v", err)
	}
	envelope[len(envelope)-1] ^= 1
	if _, err := openPairing(passphrase, envelope); err == nil {
		t.Fatal("tampered archive accepted")
	}
}

func TestAndroidWatchProtocolV2X25519AndChunks(t *testing.T) {
	javac, err := exec.LookPath("javac")
	if err != nil {
		t.Skip("JDK unavailable")
	}
	java, err := exec.LookPath("java")
	if err != nil {
		t.Skip("JVM unavailable")
	}
	classes := t.TempDir()
	mainDir := "../android/SpellboundFit/app/src/main/java/dev/spellboundfit"
	testSrc := "../android/SpellboundFit/app/src/test/java/dev/spellboundfit/SpellboundFitSelfTest.java"
	sources := []string{"-d", classes, testSrc}
	for _, source := range []string{
		"protocol/Protocol.java",
		"protocol/SecureLink.java",
		"protocol/X25519.java",
		"protocol/Records.java",
		"protocol/PairingHandshake.java",
		"ble/WatchLocator.java",
		"roadstr/RoadstrParser.java",
		"runstr/RunstrImportBridge.java",
		"media/MediaSessionSelector.java",
		"nostr/NostrEventModel.java",
		"nostr/NostrClientRegistry.java",
		"service/NostrNotificationClassifier.java",
	} {
		sources = append(sources, filepath.Join(mainDir, source))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if output, err := exec.CommandContext(ctx, javac, sources...).CombinedOutput(); err != nil {
		t.Fatalf("compile phone peer v2: %v\n%s", err, output)
	}

	rt := newOSRuntime(ctx, "")
	rt.store = newStateStore(t.TempDir(), "", rt.logs)
	rt.clock.allowSysSet = true
	rt.clock.setSystemClk = func(time.Time) error { return nil }
	bridge := newOSWatchBridge(rt, true)

	phone := exec.CommandContext(ctx, java, "-cp", classes, "dev.spellboundfit.SpellboundFitSelfTest", "--watch-v2")
	var stderr bytes.Buffer
	phone.Stderr = &stderr
	toPhone, err := phone.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	fromPhone, err := phone.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := phone.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cancel()
		phone.Wait()
	}()

	psk := bytes.Repeat([]byte{0x5A}, 32)
	var session watchLink
	// HELLO, ping, clock, notification, three generic chunks, device status, and two face chunks.
	for i := 0; i < 10; i++ {
		var length uint16
		if err := binary.Read(fromPhone, binary.LittleEndian, &length); err != nil {
			t.Fatalf("read v2 packet %d: %v (stderr: %s)", i, err, stderr.String())
		}
		packet := make([]byte, length)
		if _, err := io.ReadFull(fromPhone, packet); err != nil {
			t.Fatal(err)
		}
		reply, err := session.reply(psk, packet, bridge)
		if err != nil {
			t.Fatalf("v2 reply %d failed: %v", i, err)
		}
		wire := binary.LittleEndian.AppendUint16(nil, uint16(len(reply)))
		if _, err := toPhone.Write(append(wire, reply...)); err != nil {
			t.Fatal(err)
		}
	}
	toPhone.Close()
	if err := phone.Wait(); err != nil {
		t.Fatalf("phone v2 peer failed: %v\n%s", err, stderr.String())
	}
	if session.version != 2 || !session.authenticated {
		t.Fatalf("expected authenticated v2 session, got ver=%d auth=%v", session.version, session.authenticated)
	}
	clk := rt.clock.Status()
	if !clk.Synced || clk.Source != "companion" || clk.TZOffsetMin != 60 {
		t.Fatalf("expected companion TIME_SYNC via v2, got %+v", clk)
	}
	alerts := rt.store.Alerts()
	if len(alerts) != 1 || alerts[0].Category != "zap" || alerts[0].Sats != 21000 {
		t.Fatalf("expected zap alert via v2 link, got %+v", alerts)
	}
	if face := loadWatchFace(rt.store); face == nil || face.Name != "Interop" || len(face.Layers) != 2 {
		t.Fatalf("Java watch face transfer did not install the expected face: %+v", face)
	}

	hist := rt.bus.History(20)
	foundChunk := false
	for _, ev := range hist {
		if ev.Topic == "companion" && ev.Type == "chunk_transfer_complete" {
			foundChunk = true
		}
	}
	if !foundChunk {
		t.Fatalf("expected companion:chunk_transfer_complete event on bus")
	}
}

func TestAndroidWatchProtocolV3FIPSP256AESGCM(t *testing.T) {
	if err := verifyFIPSSelfTest(); err != nil {
		t.Fatalf("FIPS 140-3 self-test failed: %v", err)
	}
	// Verify fipsOnly rejects non-FIPS v1/v2 handshakes.
	var strict watchLink
	strict.fipsOnly = true
	if _, err := strict.hello(bytes.Repeat([]byte{0x3F}, 32), append([]byte{wireHello}, make([]byte, 16)...)); err == nil {
		t.Fatal("expected fipsOnly link to reject v1 hello")
	}

	javac, err := exec.LookPath("javac")
	if err != nil {
		t.Skip("JDK unavailable")
	}
	java, err := exec.LookPath("java")
	if err != nil {
		t.Skip("JVM unavailable")
	}
	classes := t.TempDir()
	mainDir := "../android/SpellboundFit/app/src/main/java/dev/spellboundfit"
	testSrc := "../android/SpellboundFit/app/src/test/java/dev/spellboundfit/SpellboundFitSelfTest.java"
	sources := []string{"-d", classes, testSrc}
	for _, src := range []string{
		"protocol/Protocol.java",
		"protocol/SecureLink.java",
		"protocol/X25519.java",
		"protocol/Records.java",
		"protocol/PairingHandshake.java",
		"ble/WatchLocator.java",
		"roadstr/RoadstrParser.java",
		"runstr/RunstrImportBridge.java",
		"media/MediaSessionSelector.java",
		"nostr/NostrEventModel.java",
		"nostr/NostrClientRegistry.java",
		"service/NostrNotificationClassifier.java",
	} {
		sources = append(sources, filepath.Join(mainDir, src))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if output, err := exec.CommandContext(ctx, javac, sources...).CombinedOutput(); err != nil {
		t.Fatalf("compile Java FIPS peer: %v\n%s", err, output)
	}

	rt := newOSRuntime(ctx, t.TempDir())
	rt.sensors = newSensorManager(rt, t.TempDir())
	rt.sensors.RegisterHardwareCapabilities(sensorFeatureAll, "test:pw3-all")
	bridge := newOSWatchBridge(rt, false)

	phone := exec.CommandContext(ctx, java, "-cp", classes, "dev.spellboundfit.SpellboundFitSelfTest", "--watch-v3-fips")
	var stderr bytes.Buffer
	phone.Stderr = &stderr
	toPhone, err := phone.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	fromPhone, err := phone.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := phone.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cancel()
		phone.Wait()
	}()

	psk := bytes.Repeat([]byte{0x3F}, 32)
	session := watchLink{fipsOnly: true}
	// 0: HELLO_V3, 1: PING, 2: DEVICE_QUERY, 3: SET BARO OFF, 4: SET BARO ON, 5: REPLAY (must reject)
	for i := 0; i < 6; i++ {
		var length uint16
		if err := binary.Read(fromPhone, binary.LittleEndian, &length); err != nil {
			t.Fatalf("read v3 FIPS packet %d: %v (stderr: %s)", i, err, stderr.String())
		}
		packet := make([]byte, length)
		if _, err := io.ReadFull(fromPhone, packet); err != nil {
			t.Fatal(err)
		}
		reply, err := session.reply(psk, packet, bridge)
		if i == 5 {
			if err == nil {
				t.Fatal("expected v3 FIPS replay rejection")
			}
			break
		}
		if err != nil {
			t.Fatalf("v3 FIPS reply %d failed: %v", i, err)
		}
		wire := binary.LittleEndian.AppendUint16(nil, uint16(len(reply)))
		if _, err := toPhone.Write(append(wire, reply...)); err != nil {
			t.Fatal(err)
		}
	}
	toPhone.Close()
	if err := phone.Wait(); err != nil {
		t.Fatalf("Java v3 FIPS peer failed: %v\n%s", err, stderr.String())
	}
	if session.version != 3 || !session.authenticated {
		t.Fatalf("expected authenticated v3 FIPS session, got ver=%d auth=%v", session.version, session.authenticated)
	}
}

// runPairingPeer starts the phone's pairing peer (Java) and returns streams to it.
func runPairingPeer(t *testing.T) (toPhone io.WriteCloser, fromPhone io.Reader, wait func() error, stderr *bytes.Buffer) {
	t.Helper()
	javac, err := exec.LookPath("javac")
	if err != nil {
		t.Skip("JDK unavailable")
	}
	java, err := exec.LookPath("java")
	if err != nil {
		t.Skip("JVM unavailable")
	}
	classes := t.TempDir()
	main := "../android/SpellboundFit/app/src/main/java/dev/spellboundfit"
	test := "../android/SpellboundFit/app/src/test/java/dev/spellboundfit/SpellboundFitSelfTest.java"
	sources := []string{"-d", classes, test}
	for _, source := range []string{
		"protocol/Protocol.java",
		"protocol/SecureLink.java",
		"protocol/X25519.java",
		"protocol/Records.java",
		"protocol/PairingHandshake.java",
		"ble/WatchLocator.java",
		"roadstr/RoadstrParser.java",
		"runstr/RunstrImportBridge.java",
		"media/MediaSessionSelector.java",
		"nostr/NostrEventModel.java",
		"nostr/NostrClientRegistry.java",
		"service/NostrNotificationClassifier.java",
	} {
		sources = append(sources, filepath.Join(main, source))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	if output, err := exec.CommandContext(ctx, javac, sources...).CombinedOutput(); err != nil {
		t.Fatalf("compile phone peer: %v\n%s", err, output)
	}
	phone := exec.CommandContext(ctx, java, "-cp", classes, "dev.spellboundfit.SpellboundFitSelfTest", "--pair-watch")
	stderr = &bytes.Buffer{}
	phone.Stderr = stderr
	toPhone, err = phone.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	fromPhone, err = phone.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := phone.Start(); err != nil {
		t.Fatal(err)
	}
	return toPhone, fromPhone, phone.Wait, stderr
}

func readPeerPacket(t *testing.T, r io.Reader) []byte {
	t.Helper()
	var length uint16
	if err := binary.Read(r, binary.LittleEndian, &length); err != nil {
		t.Fatalf("read packet: %v", err)
	}
	packet := make([]byte, length)
	if _, err := io.ReadFull(r, packet); err != nil {
		t.Fatal(err)
	}
	return packet
}

func writePeerPacket(t *testing.T, w io.Writer, packet []byte) {
	t.Helper()
	wire := binary.LittleEndian.AppendUint16(nil, uint16(len(packet)))
	if _, err := w.Write(append(wire, packet...)); err != nil {
		t.Fatal(err)
	}
}

// The Java phone pairs with the Go watch, both agree on the number, and the key
// they made opens a v3 link on the watch.
func TestAndroidPairsByComparingNumbers(t *testing.T) {
	toPhone, fromPhone, wait, stderr := runPairingPeer(t)
	dir := t.TempDir()
	oldKey := bytes.Repeat([]byte{0x33}, 32)
	srv := newHCIGATTServer(nil, oldKey, &testWatch{}, "SB Watch", nil)
	hub := newPairingHub()
	srv.attachPairing(hub, func(key []byte) error { return storeBLEPSK(dir, key) })
	srv.link = watchLink{fipsOnly: true, hub: hub}
	hub.Open(0)

	answer := func(packet []byte) {
		t.Helper()
		reply, err := srv.link.reply(srv.currentPSK(), packet, srv.device)
		if err != nil {
			t.Fatalf("watch rejected %x: %v", packet[:1], err)
		}
		writePeerPacket(t, toPhone, reply)
	}
	answer(readPeerPacket(t, fromPhone)) // REQ → COMMIT
	answer(readPeerPacket(t, fromPhone)) // NONCE → REVEAL
	report := readPeerPacket(t, fromPhone)
	if len(report) != 7 || report[0] != 0xFF {
		t.Fatalf("the phone did not report a number: %x", report)
	}
	shown := hub.Status()
	if shown.Phase != pairComparing || string(report[1:]) != shown.Code {
		t.Fatalf("the phone shows %q, the watch shows %+v", report[1:], shown)
	}
	hub.Accept()
	writePeerPacket(t, toPhone, []byte{0xFE})
	answer(readPeerPacket(t, fromPhone)) // CONFIRM → DONE

	// The phone now opens a v3 link with the key it made; the watch must take it.
	answer(readPeerPacket(t, fromPhone)) // HELLO v3 → proof
	answer(readPeerPacket(t, fromPhone)) // PING → PONG
	if !srv.link.authenticated {
		t.Fatal("the link did not authenticate with the paired key")
	}
	stored, _, err := loadOrCreateBLEPSK(dir)
	if err != nil || !bytes.Equal(stored, srv.currentPSK()) || bytes.Equal(stored, oldKey) {
		t.Fatalf("the key file and the running key disagree: %x %v", stored, err)
	}
	toPhone.Close()
	if err := wait(); err != nil {
		t.Fatalf("phone peer: %v\n%s", err, stderr.String())
	}
}

// A watch that reveals another nonce than it committed to is caught by the phone.
func TestAndroidPairingRejectsABrokenCommitment(t *testing.T) {
	toPhone, fromPhone, wait, stderr := runPairingPeer(t)
	hub := newPairingHub()
	hub.Open(0)
	link := watchLink{fipsOnly: true, hub: hub}
	reply, err := link.reply(nil, readPeerPacket(t, fromPhone), &testWatch{})
	if err != nil {
		t.Fatal(err)
	}
	writePeerPacket(t, toPhone, reply)
	reply, err = link.reply(nil, readPeerPacket(t, fromPhone), &testWatch{})
	if err != nil {
		t.Fatal(err)
	}
	reply[3] ^= 0x40
	writePeerPacket(t, toPhone, reply)
	if report := readPeerPacket(t, fromPhone); !bytes.Equal(report, []byte{0xFF, 'X'}) {
		t.Fatalf("the phone did not refuse the nonce: %x", report)
	}
	toPhone.Close()
	if err := wait(); err != nil {
		t.Fatalf("phone peer: %v\n%s", err, stderr.String())
	}
}
