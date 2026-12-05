//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"net"
	"strings"
	"testing"
	"time"
	"unsafe"
)

func TestDRMandRTCKernelABISizes(t *testing.T) {
	checks := []struct {
		name string
		got  uintptr
		want uintptr
	}{
		{"drm_mode_card_res", unsafe.Sizeof(drmModeCardRes{}), 64},
		{"drm_mode_modeinfo", unsafe.Sizeof(drmModeModeInfo{}), 68},
		{"drm_mode_get_connector", unsafe.Sizeof(drmModeGetConnector{}), 80},
		{"drm_mode_get_encoder", unsafe.Sizeof(drmModeGetEncoder{}), 20},
		{"drm_mode_create_dumb", unsafe.Sizeof(drmModeCreateDumb{}), 32},
		{"drm_mode_map_dumb", unsafe.Sizeof(drmModeMapDumb{}), 16},
		{"drm_mode_destroy_dumb", unsafe.Sizeof(drmModeDestroyDumb{}), 4},
		{"drm_mode_fb_cmd", unsafe.Sizeof(drmModeFBCmd{}), 28},
		{"drm_mode_crtc", unsafe.Sizeof(drmModeCRTC{}), 104},
		{"drm_mode_fb_dirty_cmd", unsafe.Sizeof(drmModeFBDirtyCmd{}), 24},
		{"rtc_time", unsafe.Sizeof(linuxRTCTime{}), 36},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("%s ABI size mismatch: got %d, want %d", c.name, c.got, c.want)
		}
	}
}

func TestRTCTimeRoundTrip(t *testing.T) {
	orig := time.Date(2026, 12, 5, 22, 45, 19, 0, time.UTC)
	rtc := timeToLinuxRTC(orig)
	if rtc.Year != 126 || rtc.Mon != 11 || rtc.Mday != 5 {
		t.Fatalf("unexpected linuxRTCTime fields: %+v", rtc)
	}
	if back := rtc.toTime(); !back.Equal(orig) {
		t.Fatalf("RTC round trip mismatch: got %s want %s", back, orig)
	}
}

func TestSNTPClientAndClockManager(t *testing.T) {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()

	serverNow := time.Now().UTC().Add(5 * time.Second).Truncate(time.Millisecond)
	go func() {
		buf := make([]byte, 128)
		n, addr, err := pc.ReadFrom(buf)
		if err != nil || n < sntpPacketSize {
			return
		}
		var resp [sntpPacketSize]byte
		resp[0] = 0x24 // LI=0, VN=4, Mode=4 (server)
		resp[1] = 2    // stratum 2
		// Copy client transmit timestamp into originate timestamp
		copy(resp[24:32], buf[40:48])
		sec, frac := encodeNTPTime(serverNow)
		binary.BigEndian.PutUint32(resp[32:36], sec)
		binary.BigEndian.PutUint32(resp[36:40], frac)
		binary.BigEndian.PutUint32(resp[40:44], sec)
		binary.BigEndian.PutUint32(resp[44:48], frac)
		_, _ = pc.WriteTo(resp[:], addr)
	}()

	var applied time.Time
	cm := newClockManager("/nonexistent/rtc0", pc.LocalAddr().String(), true, newRingLog(16, ""))
	cm.setSystemClk = func(target time.Time) error {
		applied = target
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	res, err := cm.SyncSNTP(ctx, "")
	if err != nil {
		t.Fatalf("SyncSNTP failed: %v", err)
	}
	if res.Stratum != 2 || res.Offset < 4*time.Second || res.Offset > 6*time.Second {
		t.Fatalf("unexpected SNTP result: %+v", res)
	}
	if applied.IsZero() {
		t.Fatal("expected setSystemClk to be called")
	}

	rt := newOSRuntime(context.Background(), "")
	rt.clock = cm
	var out bytes.Buffer
	if err := runWithRuntime(&out, []string{"clock", "status"}, rt); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "synced=true source=sntp") {
		t.Fatalf("unexpected clock status output: %q", out.String())
	}
}
