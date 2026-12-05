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
		"protocol/Records.java",
		"roadstr/RoadstrParser.java",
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
