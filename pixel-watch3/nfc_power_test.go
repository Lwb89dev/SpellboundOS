//go:build linux

package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unsafe"
)

type fakeLine struct {
	value  int
	closed bool
}

func (l *fakeLine) Value() (int, error) { return l.value, nil }
func (l *fakeLine) Close() error        { l.closed = true; return nil }

// nfcTree is the watch's layout: three GPIO chips, the NFC controller on i2c
// with its enable pin on line 6 of the second one.
func nfcTree(t *testing.T, pin []byte) (*nfcPower, *[]string) {
	t.Helper()
	dir := t.TempDir()
	write := func(path string, data []byte) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for name, ph := range map[string]byte{"gpiochip0": 0x11, "gpiochip1": 0x68, "gpiochip2": 0x22} {
		write(filepath.Join(dir, "gpio", name, "of_node", "phandle"), []byte{0, 0, 0, ph})
	}
	write(filepath.Join(dir, "i2c", "0-0043", "name"), []byte("cs40l26a"))
	if pin != nil {
		write(filepath.Join(dir, "i2c", "0-0028", nfcEnableProp), pin)
	}
	var calls []string
	n := &nfcPower{i2cDevices: filepath.Join(dir, "i2c"), gpioDevices: filepath.Join(dir, "gpio"), dev: "/dev"}
	n.claim = func(chip string, line uint32, value int) (gpioLine, error) {
		calls = append(calls, chip+":"+string(rune('0'+line))+"="+string(rune('0'+value)))
		return &fakeLine{value: value}, nil
	}
	return n, &calls
}

var nfcPin = []byte{0, 0, 0, 0x68, 0, 0, 0, 6, 0, 0, 0, 0}

func TestNFCOffDrivesThePinFromTheDeviceTree(t *testing.T) {
	n, calls := nfcTree(t, nfcPin)
	var out bytes.Buffer
	if err := runPowerNFCCommand(&out, nil, n); err != nil || !strings.Contains(out.String(), "bootloader") {
		t.Fatalf("status before: %q %v", out.String(), err)
	}
	out.Reset()
	if err := runPowerNFCCommand(&out, []string{"off"}, n); err != nil || !strings.Contains(out.String(), "off (enable pin low)") {
		t.Fatalf("off: %q %v", out.String(), err)
	}
	first := n.line.(*fakeLine)
	if first.closed {
		t.Fatal("the pin was let go: it must stay ours")
	}
	if err := runPowerNFCCommand(&out, []string{"on"}, n); err != nil || !first.closed {
		t.Fatalf("on: %v, first handle closed=%v", err, first.closed)
	}
	if got := strings.Join(*calls, " "); got != "/dev/gpiochip1:6=0 /dev/gpiochip1:6=1" {
		t.Fatalf("calls %q", got)
	}
}

func TestNFCOffTouchesNothingItDoesNotKnow(t *testing.T) {
	cases := map[string][]byte{
		"no NFC node":        nil,
		"short property":     nfcPin[:8],
		"unknown controller": {0, 0, 0, 0x99, 0, 0, 0, 6, 0, 0, 0, 0},
		"active-low pin":     {0, 0, 0, 0x68, 0, 0, 0, 6, 0, 0, 0, 1},
	}
	for name, pin := range cases {
		n, calls := nfcTree(t, pin)
		if _, err := n.set(false); err == nil || len(*calls) != 0 {
			t.Errorf("%s: err=%v calls=%v", name, err, *calls)
		}
	}
	// With the stock driver loaded the pin is left alone and the driver is asked.
	n, calls := nfcTree(t, nfcPin)
	if err := os.MkdirAll(filepath.Join(n.i2cDevices, "0-0028", "driver"), 0o755); err != nil {
		t.Fatal(err)
	}
	var asked []bool
	n.driver = func(on bool) error { asked = append(asked, on); return nil }
	if _, err := n.set(false); err != nil || len(*calls) != 0 || len(asked) != 1 || asked[0] {
		t.Errorf("bound driver: err=%v calls=%v asked=%v", err, *calls, asked)
	}
}

func TestNFCOffReportsAPinThatDoesNotFollow(t *testing.T) {
	n, _ := nfcTree(t, nfcPin)
	n.claim = func(string, uint32, int) (gpioLine, error) { return &fakeLine{value: 1}, nil }
	if _, err := n.set(false); err == nil {
		t.Fatal("a pin stuck high was reported as off")
	}
	n.claim = func(string, uint32, int) (gpioLine, error) { return nil, errors.New("busy") }
	if _, err := n.set(false); err == nil {
		t.Fatal("a refused claim was hidden")
	}
	if err := runPowerNFCCommand(&bytes.Buffer{}, []string{"maybe"}, n); err == nil {
		t.Fatal("unknown argument accepted")
	}
}

// The size is part of the ioctl number.
func TestGPIOHandleRequestLayout(t *testing.T) {
	if got := unsafe.Sizeof(gpioHandleRequest{}); got != 364 || (gpioGetLineHandleIoctl>>16)&0x3FFF != 364 {
		t.Fatalf("struct is %d bytes", got)
	}
}

func TestNFCIsOffAfterBootWhateverTheSetting(t *testing.T) {
	n, _ := nfcTree(t, nfcPin)
	if err := runPowerNFCCommand(&bytes.Buffer{}, []string{"boot"}, n); err != nil {
		t.Fatal(err)
	}
	line := n.line.(*fakeLine)
	if line.value != 0 {
		t.Fatal("the chip has power after boot")
	}
	if n.release(); !line.closed || n.line != nil {
		t.Fatal("the pin was not given up")
	}
}
