//go:build linux

package main

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const (
	defaultBTUARTPort    = "/dev/ttyHS0"
	defaultBCMFirmware   = "/vendor/firmware/BCM4381A1_SIP.hcd"
	bcmOpWriteBDAddr     = 0xFC01
	bcmOpUpdateBaudRate  = 0xFC18
	bcmOpDownloadMiniDrv = 0xFC2E
	bcmOpLaunchRAM       = 0xFC4E
	bcmOpWriteSleepMode  = 0xFC27

	tcgets2Ioctl = 0x802C542A // _IOR('T', 0x2A, struct termios2)
	tcsets2Ioctl = 0x402C542B // _IOW('T', 0x2B, struct termios2)
	cbaudMask    = 0x0000100F
	cbaudBother  = 0x00001000
	b115200Flag  = 0x00001002
	b921600Flag  = 0x00001007
	b3000000Flag = 0x0000100D
	crtsctsFlag  = 0x80000000
	cs8Flag      = 0x00000030
	creadFlag    = 0x00000080
	clocalFlag   = 0x00000800
)

// Linux struct termios2 (44 bytes on arm64/amd64, uapi/asm-generic/termbits.h).
type linuxTermios2 struct {
	Iflag  uint32
	Oflag  uint32
	Cflag  uint32
	Lflag  uint32
	Line   uint8
	Cc     [19]uint8
	Ispeed uint32
	Ospeed uint32
}

func configureUARTBaud(fd uintptr, baud uint32, flowControl bool, vtimeDeciSec uint8) error {
	var t linuxTermios2
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, tcgets2Ioctl, uintptr(unsafe.Pointer(&t))); errno != 0 {
		return fmt.Errorf("TCGETS2: %w", errno)
	}
	t.Iflag = 0
	t.Oflag = 0
	t.Lflag = 0
	t.Cflag = cs8Flag | creadFlag | clocalFlag
	if flowControl {
		t.Cflag |= crtsctsFlag
	}
	t.Cflag &^= cbaudMask
	switch baud {
	case 115200:
		t.Cflag |= b115200Flag
	case 921600:
		t.Cflag |= b921600Flag
	case 3000000:
		t.Cflag |= b3000000Flag
	default:
		t.Cflag |= cbaudBother
	}
	t.Ispeed = baud
	t.Ospeed = baud
	if vtimeDeciSec > 0 {
		t.Cc[6] = 0            // VMIN = 0
		t.Cc[5] = vtimeDeciSec // VTIME in tenths of a second
	} else {
		t.Cc[6] = 1 // VMIN = 1
		t.Cc[5] = 0 // VTIME = 0
	}
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, tcsets2Ioctl, uintptr(unsafe.Pointer(&t))); errno != 0 {
		return fmt.Errorf("TCSETS2 baud=%d: %w", baud, errno)
	}
	return nil
}

// bcmSleepMode is hci_setup_low_power_mode for the 3 Mbps transport in the
// stock /vendor/etc/bluetooth/firmware_config.json. With it the controller
// raises HOST_WAKE when it has data, which can wake the suspended SoC.
var bcmSleepMode = []byte{0x01, 0x01, 0x05, 0x01, 0x01, 0x01, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00}

// toggleBluetoothRFKill cycles Bluetooth power via /sys/class/rfkill (goog,nitrous / brcm,rfkill).
func toggleBluetoothRFKill() (string, error) {
	nodes := listDirNames("/sys/class/rfkill")
	for _, n := range nodes {
		dir := filepath.Join("/sys/class/rfkill", n)
		typ := strings.ToLower(readAttribute(dir, "type"))
		name := strings.ToLower(readAttribute(dir, "name"))
		if typ == "bluetooth" || strings.Contains(name, "bt") || strings.Contains(name, "bcm") {
			statePath := filepath.Join(dir, "state")
			_ = os.WriteFile(statePath, []byte("0\n"), 0o644)
			time.Sleep(100 * time.Millisecond)
			if err := os.WriteFile(statePath, []byte("1\n"), 0o644); err != nil {
				return "", fmt.Errorf("enable %s: %w", statePath, err)
			}
			time.Sleep(150 * time.Millisecond)
			return n + " (" + readAttribute(dir, "name") + ")", nil
		}
	}
	return "", errors.New("no bluetooth rfkill node found under /sys/class/rfkill")
}

// bcmHCICommandSync sends one synchronous HCI command on a freshly opened UART and waits for Command Complete.
func bcmHCICommandSync(rw io.ReadWriter, r *bufio.Reader, opcode uint16, params []byte) ([]byte, error) {
	pkt := make([]byte, 4+len(params))
	pkt[0] = h4Command
	binary.LittleEndian.PutUint16(pkt[1:3], opcode)
	pkt[3] = byte(len(params))
	copy(pkt[4:], params)
	if _, err := rw.Write(pkt); err != nil {
		return nil, err
	}
	for range 32 {
		pt, err := r.ReadByte()
		if err != nil {
			return nil, err
		}
		if pt != h4Event {
			continue
		}
		var hdr [2]byte
		if _, err := io.ReadFull(r, hdr[:]); err != nil {
			return nil, err
		}
		body := make([]byte, int(hdr[1]))
		if _, err := io.ReadFull(r, body); err != nil {
			return nil, err
		}
		if hdr[0] == hciEvtCmdComplete && len(body) >= 4 {
			gotOp := binary.LittleEndian.Uint16(body[1:3])
			if gotOp == opcode {
				if body[3] != 0 {
					return body[4:], fmt.Errorf("bcm hci 0x%04x status=0x%02x", opcode, body[3])
				}
				return body[4:], nil
			}
		}
	}
	return nil, fmt.Errorf("no Command Complete for 0x%04x", opcode)
}

// bcmDownloadHCD streams a Broadcom .hcd patch file (opcode u16 LE + len u8 + params) over HCI H4.
func bcmDownloadHCD(rw io.ReadWriter, r *bufio.Reader, hcdBytes []byte) (int, uint16, error) {
	off := 0
	count := 0
	var lastOp uint16
	for off+3 <= len(hcdBytes) {
		opcode := binary.LittleEndian.Uint16(hcdBytes[off : off+2])
		plen := int(hcdBytes[off+2])
		off += 3
		if off+plen > len(hcdBytes) {
			return count, lastOp, errors.New("truncated Broadcom .hcd record")
		}
		params := hcdBytes[off : off+plen]
		off += plen
		if _, err := bcmHCICommandSync(rw, r, opcode, params); err != nil {
			return count, lastOp, fmt.Errorf("hcd record %d (op=0x%04x): %w", count, opcode, err)
		}
		lastOp = opcode
		count++
	}
	return count, lastOp, nil
}

// setUARTPowerControl switches Linux runtime PM for Qualcomm msm_geni_serial ("auto" vs "on").
// Qualcomm GENI SE5 requires "auto" across close()/reopen() after Launch_RAM so the DMA/RX FIFO
// resets cleanly from 3 Mbps back to 115200 bps, then "on" once HCI_Reset succeeds so runtime PM
// never autosuspends and drops incoming BLE LE Connection Complete / ATT packets.
func setUARTPowerControl(port, mode string, logFn func(string)) {
	base := filepath.Base(port)
	pmDir := filepath.Join("/sys/class/tty", base, "device", "power")
	if err := os.WriteFile(filepath.Join(pmDir, "control"), []byte(mode+"\n"), 0o644); err != nil {
		if logFn != nil {
			logFn(fmt.Sprintf("UART runtime PM control=%s skipped (%s): %v", mode, pmDir, err))
		}
		return
	}
	if logFn != nil {
		logFn(fmt.Sprintf("UART runtime PM set (%s: control=%s status=%s)",
			base, readAttribute(pmDir, "control"), readAttribute(pmDir, "runtime_status")))
	}
}

// openBroadcomUART initializes Pixel Watch 3's BCM4381A1 controller on /dev/ttyHS0
// using the stock /vendor/firmware/BCM4381A1_SIP.hcd patch and returns a live H4 stream.
// The controller is given addr as its device address (see ble_address.go).
func openBroadcomUART(port, hcdPath string, addr bleAddress, logFn func(string)) (*os.File, error) {
	if port == "" {
		port = defaultBTUARTPort
	}
	if hcdPath == "" {
		hcdPath = defaultBCMFirmware
	}
	setUARTPowerControl(port, "auto", nil)
	if rf, err := toggleBluetoothRFKill(); err == nil && logFn != nil {
		logFn("BT rfkill enabled: " + rf)
	}
	// Keep nitrous UART awake (disable LPM auto-sleep so incoming BLE ACL/HCI events never stall).
	_ = os.WriteFile("/proc/bluetooth/sleep/lpm", []byte("0\n"), 0o644)
	_ = os.WriteFile("/proc/bluetooth/sleep/btwake", []byte("1\n"), 0o644)
	_ = os.WriteFile("/proc/bluetooth/sleep/btwrite", []byte("1\n"), 0o644)
	time.Sleep(50 * time.Millisecond)

	fd, err := syscall.Open(port, syscall.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", port, err)
	}
	f := os.NewFile(uintptr(fd), port)
	if err := configureUARTBaud(f.Fd(), 115200, true, 20); err != nil {
		f.Close()
		return nil, err
	}

	r := bufio.NewReaderSize(f, 4096)
	if _, err := bcmHCICommandSync(f, r, hciOpReset, nil); err != nil {
		f.Close()
		return nil, fmt.Errorf("initial HCI_Reset on %s: %w", port, err)
	}
	if logFn != nil {
		logFn("BCM4381A1 responded to initial HCI_Reset at 115200")
	}

	if hcdBytes, err := os.ReadFile(hcdPath); err == nil && len(hcdBytes) > 0 {
		if logFn != nil {
			logFn(fmt.Sprintf("Loaded %s (%d bytes)", filepath.Base(hcdPath), len(hcdBytes)))
		}
		// Switch to 3,000,000 bps per /vendor/etc/bluetooth/firmware_config.json.
		baudParams := []byte{0x00, 0x00, 0xC0, 0xC6, 0x2D, 0x00}
		if _, err := bcmHCICommandSync(f, r, bcmOpUpdateBaudRate, baudParams); err == nil {
			if cfgErr := configureUARTBaud(f.Fd(), 3000000, true, 20); cfgErr != nil {
				f.Close()
				return nil, fmt.Errorf("host UART 3Mbps switch failed: %w", cfgErr)
			}
			time.Sleep(30 * time.Millisecond)
			if logFn != nil {
				logFn("Switched BCM4381A1 + UART to 3000000 bps")
			}
		} else if logFn != nil {
			logFn(fmt.Sprintf("Baud update skipped (%v), continuing at 115200", err))
		}
		if _, err := bcmHCICommandSync(f, r, bcmOpDownloadMiniDrv, nil); err != nil {
			f.Close()
			return nil, fmt.Errorf("download minidriver: %w", err)
		}
		time.Sleep(50 * time.Millisecond)
		recs, lastOp, err := bcmDownloadHCD(f, r, hcdBytes)
		if err != nil {
			f.Close()
			return nil, err
		}
		if logFn != nil {
			logFn(fmt.Sprintf("Streamed %d HCD patch records (lastOp=0x%04x); launching RAM...", recs, lastOp))
		}
		if lastOp != bcmOpLaunchRAM {
			_, _ = bcmHCICommandSync(f, r, bcmOpLaunchRAM, []byte{0xFF, 0xFF, 0xFF, 0xFF})
		}
		// Close and re-open Qualcomm msm_geni_serial after Launch_RAM with power/control=auto so
		// GENI SE5 cleanly suspends and resets RX DMA/RTS/CTS state from 3 Mbps back to 115200 bps.
		setUARTPowerControl(port, "auto", nil)
		_ = f.Close()
		time.Sleep(350 * time.Millisecond)
		_ = os.WriteFile("/proc/bluetooth/sleep/lpm", []byte("0\n"), 0o644)
		_ = os.WriteFile("/proc/bluetooth/sleep/btwake", []byte("1\n"), 0o644)
		_ = os.WriteFile("/proc/bluetooth/sleep/btwrite", []byte("1\n"), 0o644)

		newFD, err := syscall.Open(port, syscall.O_RDWR|syscall.O_NOCTTY, 0)
		if err != nil {
			return nil, fmt.Errorf("reopen %s after Launch_RAM: %w", port, err)
		}
		f = os.NewFile(uintptr(newFD), port)
		r = bufio.NewReaderSize(f, 4096)

		type probeCfg struct {
			baud uint32
			rts  bool
		}
		activeCfg := probeCfg{}
		var resetErr error
		for _, cand := range []probeCfg{{115200, true}, {115200, false}, {3000000, true}, {3000000, false}} {
			if err := configureUARTBaud(f.Fd(), cand.baud, cand.rts, 15); err != nil {
				resetErr = err
				continue
			}
			time.Sleep(50 * time.Millisecond)
			r.Reset(f)
			if _, err := bcmHCICommandSync(f, r, hciOpReset, nil); err == nil {
				activeCfg = cand
				break
			} else {
				resetErr = err
			}
		}
		if activeCfg.baud == 0 {
			f.Close()
			return nil, fmt.Errorf("post-firmware HCI_Reset: %w", resetErr)
		}
		if logFn != nil {
			logFn(fmt.Sprintf("BCM4381A1 RAM firmware LIVE at %d bps (rts=%v, %d records from %s)!",
				activeCfg.baud, activeCfg.rts, recs, filepath.Base(hcdPath)))
		}
		bdAddr := addr.controllerBytes()
		_, _ = bcmHCICommandSync(f, r, bcmOpWriteBDAddr, bdAddr)
		if got, err := bcmHCICommandSync(f, r, hciOpReadBDAddr, nil); err == nil && len(got) >= 6 && logFn != nil {
			logFn(fmt.Sprintf("BCM4381A1 active BD_ADDR: %02X:%02X:%02X:%02X:%02X:%02X",
				got[5], got[4], got[3], got[2], got[1], got[0]))
		}
		_, wakeErr := bcmHCICommandSync(f, r, bcmOpWriteSleepMode, bcmSleepMode)
		if wakeErr == nil {
			wakeErr = enableBluetoothHostWake(btDriverPMDir, btLPMPath)
		}
		if wakeErr != nil && logFn != nil {
			logFn(fmt.Sprintf("BLE will not wake the watch from sleep: %v", wakeErr))
		}
		_ = configureUARTBaud(f.Fd(), activeCfg.baud, activeCfg.rts, 0)
		setUARTPowerControl(port, "on", logFn)
		return f, nil
	}

	// Fallback if no .hcd file was found:
	bdAddr := addr.controllerBytes()
	_, _ = bcmHCICommandSync(f, r, bcmOpWriteBDAddr, bdAddr)
	if got, err := bcmHCICommandSync(f, r, hciOpReadBDAddr, nil); err == nil && len(got) >= 6 && logFn != nil {
		logFn(fmt.Sprintf("BCM4381A1 active BD_ADDR: %02X:%02X:%02X:%02X:%02X:%02X",
			got[5], got[4], got[3], got[2], got[1], got[0]))
	}
	_ = configureUARTBaud(f.Fd(), 115200, true, 0)
	setUARTPowerControl(port, "on", logFn)
	return f, nil
}
