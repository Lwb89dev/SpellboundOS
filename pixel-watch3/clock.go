//go:build linux

package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const (
	defaultRTCDevice = "/dev/rtc0"
	defaultNTPServer = "pool.ntp.org:123"
	ntpEpochDelta    = 2208988800 // seconds between 1900-01-01 and 1970-01-01
	sntpPacketSize   = 48

	rtcRdTimeIoctl  = 0x80247009 // _IOR('p', 0x09, struct rtc_time)
	rtcSetTimeIoctl = 0x4024700A // _IOW('p', 0x0a, struct rtc_time)
)

// Linux struct rtc_time (36 bytes, uapi/linux/rtc.h).
type linuxRTCTime struct {
	Sec   int32
	Min   int32
	Hour  int32
	Mday  int32
	Mon   int32 // 0..11
	Year  int32 // years since 1900
	Wday  int32
	Yday  int32
	Isdst int32
}

func (r linuxRTCTime) toTime() time.Time {
	return time.Date(
		int(r.Year)+1900,
		time.Month(r.Mon)+1,
		int(r.Mday),
		int(r.Hour),
		int(r.Min),
		int(r.Sec),
		0,
		time.UTC,
	)
}

func timeToLinuxRTC(t time.Time) linuxRTCTime {
	u := t.UTC()
	return linuxRTCTime{
		Sec:  int32(u.Second()),
		Min:  int32(u.Minute()),
		Hour: int32(u.Hour()),
		Mday: int32(u.Day()),
		Mon:  int32(u.Month() - 1),
		Year: int32(u.Year() - 1900),
		Wday: int32(u.Weekday()),
		Yday: int32(u.YearDay() - 1),
	}
}

func readLinuxRTC(devPath string) (time.Time, error) {
	if devPath == "" {
		devPath = defaultRTCDevice
	}
	f, err := os.Open(devPath)
	if err != nil {
		return time.Time{}, err
	}
	defer f.Close()
	var rt linuxRTCTime
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), rtcRdTimeIoctl, uintptr(unsafe.Pointer(&rt))); errno != 0 {
		return time.Time{}, errno
	}
	return rt.toTime(), nil
}

func writeLinuxRTC(devPath string, t time.Time) error {
	if devPath == "" {
		devPath = defaultRTCDevice
	}
	f, err := os.OpenFile(devPath, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	rt := timeToLinuxRTC(t)
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), rtcSetTimeIoctl, uintptr(unsafe.Pointer(&rt))); errno != 0 {
		return errno
	}
	return nil
}

// SNTPResult captures one verified RFC 4330 SNTP time measurement.
type SNTPResult struct {
	ServerTime time.Time     `json:"server_time"`
	Offset     time.Duration `json:"offset"`
	RTT        time.Duration `json:"rtt"`
	Stratum    uint8         `json:"stratum"`
}

func encodeNTPTime(t time.Time) (sec uint32, frac uint32) {
	u := t.UTC()
	sec = uint32(u.Unix() + ntpEpochDelta)
	frac = uint32((uint64(u.Nanosecond()) << 32) / 1_000_000_000)
	return sec, frac
}

func decodeNTPTime(sec, frac uint32) time.Time {
	unixSec := int64(sec) - ntpEpochDelta
	nsec := (int64(frac) * 1_000_000_000) >> 32
	return time.Unix(unixSec, nsec).UTC()
}

// querySNTP sends a single RFC 4330 SNTP v4 UDP query and computes clock offset and RTT.
func querySNTP(ctx context.Context, server string) (SNTPResult, error) {
	if server == "" {
		server = defaultNTPServer
	}
	if _, _, err := net.SplitHostPort(server); err != nil {
		server = net.JoinHostPort(server, "123")
	}
	dialer := net.Dialer{Timeout: 5 * time.Second}
	conn, err := dialer.DialContext(ctx, "udp", server)
	if err != nil {
		return SNTPResult{}, err
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	} else {
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	}

	var req [sntpPacketSize]byte
	req[0] = 0x23 // LI=0, VN=4, Mode=3 (client)
	t1 := time.Now().UTC()
	txSec, txFrac := encodeNTPTime(t1)
	binary.BigEndian.PutUint32(req[40:44], txSec)
	binary.BigEndian.PutUint32(req[44:48], txFrac)

	if _, err := conn.Write(req[:]); err != nil {
		return SNTPResult{}, err
	}
	var resp [sntpPacketSize]byte
	n, err := conn.Read(resp[:])
	t4 := time.Now().UTC()
	if err != nil {
		return SNTPResult{}, err
	}
	if n < sntpPacketSize {
		return SNTPResult{}, errors.New("short SNTP response")
	}
	mode := resp[0] & 0x07
	stratum := resp[1]
	if mode != 4 || stratum == 0 || stratum > 15 {
		return SNTPResult{}, fmt.Errorf("invalid SNTP response mode=%d stratum=%d", mode, stratum)
	}
	t2 := decodeNTPTime(binary.BigEndian.Uint32(resp[32:36]), binary.BigEndian.Uint32(resp[36:40]))
	t3 := decodeNTPTime(binary.BigEndian.Uint32(resp[40:44]), binary.BigEndian.Uint32(resp[44:48]))

	rtt := t4.Sub(t1) - t3.Sub(t2)
	if rtt < 0 {
		rtt = 0
	}
	offset := (t2.Sub(t1) + t3.Sub(t4)) / 2
	return SNTPResult{
		ServerTime: t3,
		Offset:     offset,
		RTT:        rtt,
		Stratum:    stratum,
	}, nil
}

// ClockStatus summarizes watch wall-clock and hardware RTC synchronization state.
type ClockStatus struct {
	Now         time.Time     `json:"now"`
	LocalNow    time.Time     `json:"local_now"`
	TZOffsetMin int16         `json:"tz_offset_min"`
	Synced      bool          `json:"synced"`
	Source      string        `json:"source"`
	LastSyncAt  time.Time     `json:"last_sync_at,omitempty"`
	LastOffset  time.Duration `json:"last_offset,omitempty"`
	NTPServer   string        `json:"ntp_server"`
	RTCDevice   string        `json:"rtc_device"`
}

// ClockManager synchronizes Linux system time and /dev/rtc0 from the companion phone (or devnet SNTP).
type ClockManager struct {
	mu           sync.Mutex
	rtcDevice    string
	ntpServer    string
	allowSysSet  bool
	synced       bool
	source       string
	tzOffsetMin  int16
	lastSyncAt   time.Time
	lastOffset   time.Duration
	setSystemClk func(time.Time) error
	// offsetFile keeps the wall-clock offset from the hardware RTC on
	// persistent storage: the PMIC RTC on the Pixel Watch 3 cannot be set,
	// so (like Android) the offset is stored instead.
	offsetFile string
	// floorFiles: see SetWallFloorFiles.
	floorFiles []string
	privacy    *PrivacyPolicy
	bus        *EventBus
	logs       *RingLog
}

func newClockManager(rtcDevice, ntpServer string, allowSysSet bool, logs *RingLog) *ClockManager {
	if rtcDevice == "" {
		rtcDevice = defaultRTCDevice
	}
	if ntpServer == "" {
		ntpServer = defaultNTPServer
	}
	return &ClockManager{
		rtcDevice:   rtcDevice,
		ntpServer:   ntpServer,
		allowSysSet: allowSysSet,
		source:      "system",
		setSystemClk: func(t time.Time) error {
			tv := syscall.NsecToTimeval(t.UnixNano())
			return syscall.Settimeofday(&tv)
		},
		logs: logs,
	}
}

type rtcOffsetRecord struct {
	OffsetNS    int64 `json:"offset_ns"`
	TZOffsetMin int16 `json:"tz_offset_min"`
}

// SetRTCOffsetFile enables the persistent RTC offset (see offsetFile).
func (c *ClockManager) SetRTCOffsetFile(path string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.offsetFile = path
}

func (c *ClockManager) loadRTCOffset() (rtcOffsetRecord, bool) {
	c.mu.Lock()
	path := c.offsetFile
	c.mu.Unlock()
	if path == "" {
		return rtcOffsetRecord{}, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return rtcOffsetRecord{}, false
	}
	var rec rtcOffsetRecord
	if json.Unmarshal(raw, &rec) != nil || rec.TZOffsetMin < -720 || rec.TZOffsetMin > 840 {
		return rtcOffsetRecord{}, false
	}
	return rec, true
}

// saveRTCOffset records wall time minus the current hardware RTC reading.
func (c *ClockManager) saveRTCOffset(wall time.Time) {
	c.mu.Lock()
	path, dev, tz := c.offsetFile, c.rtcDevice, c.tzOffsetMin
	c.mu.Unlock()
	if path == "" {
		return
	}
	rtc, err := readLinuxRTC(dev)
	if err != nil {
		return
	}
	raw, _ := json.Marshal(rtcOffsetRecord{OffsetNS: int64(wall.Sub(rtc)), TZOffsetMin: tz})
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err == nil {
		_ = os.Rename(tmp, path)
	}
}

// SetWallFloorFiles names files on persistent storage that are written while
// the watch runs (the battery log): the newest of their modification times is
// a time the clock cannot be before. On 2026-12-19 the battery ran flat, the
// PMIC RTC restarted, and rtc+offset brought the watch back eight days early.
func (c *ClockManager) SetWallFloorFiles(paths ...string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.floorFiles = append([]string(nil), paths...)
}

// wallFloor is the newest modification time of the floor files.
func (c *ClockManager) wallFloor() time.Time {
	c.mu.Lock()
	paths := c.floorFiles
	c.mu.Unlock()
	var floor time.Time
	for _, p := range paths {
		if fi, err := os.Stat(p); err == nil && fi.ModTime().After(floor) {
			floor = fi.ModTime()
		}
	}
	return floor
}

// restoredTime is the wall time a boot starts from: the RTC plus the stored
// offset, but never before floor (an RTC that lost power counts from an
// earlier value). It also tells how far the RTC was behind.
func restoredTime(rtc time.Time, offset time.Duration, haveOffset bool, floor time.Time) (time.Time, string, time.Duration) {
	t, source := rtc, "rtc"
	if haveOffset {
		t, source = rtc.Add(offset), "rtc+offset"
	}
	if !floor.IsZero() && t.Before(floor) {
		return floor, source + "+floor", floor.Sub(t)
	}
	return t, source, 0
}

func (c *ClockManager) RestoreFromRTC() error {
	rtc, err := readLinuxRTC(c.rtcDevice)
	if err != nil {
		return err
	}
	rec, haveRec := c.loadRTCOffset()
	if haveRec {
		c.mu.Lock()
		c.tzOffsetMin = rec.TZOffsetMin
		c.mu.Unlock()
	}
	t, source, behind := restoredTime(rtc, time.Duration(rec.OffsetNS), haveRec, c.wallFloor())
	if behind > 0 && c.logs != nil {
		c.logs.Log("warn", "clock", "hardware RTC %s behind the last saved time (lost power?): starting from that time", behind.Truncate(time.Second))
	}
	if t.Year() < 2025 {
		return fmt.Errorf("hardware RTC holds implausible year %d", t.Year())
	}
	c.mu.Lock()
	allow := c.allowSysSet
	setter := c.setSystemClk
	c.mu.Unlock()

	if allow && time.Now().Year() < 2025 {
		if err := setter(t); err != nil {
			return err
		}
	}
	c.mu.Lock()
	c.source = source
	c.lastSyncAt = time.Now().UTC()
	c.mu.Unlock()
	if c.logs != nil {
		c.logs.Log("info", "clock", "restored %s from %s", t.Format(time.RFC3339), source)
	}
	return nil
}

func (c *ClockManager) SetPrivacyPolicy(p *PrivacyPolicy) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.privacy = p
}

func (c *ClockManager) SetEventBus(bus *EventBus) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.bus = bus
}

func (c *ClockManager) LocalTime(utc time.Time) time.Time {
	c.mu.Lock()
	offMin := c.tzOffsetMin
	c.mu.Unlock()
	if offMin == 0 {
		return utc.UTC()
	}
	loc := time.FixedZone("LOCAL", int(offMin)*60)
	return utc.In(loc)
}

func (c *ClockManager) ApplyCompanionTime(t time.Time, tzOffsetMin int16) error {
	if tzOffsetMin < -720 || tzOffsetMin > 840 {
		return fmt.Errorf("invalid timezone offset %d minutes", tzOffsetMin)
	}
	return c.applyExternalTime(t, "companion", true, tzOffsetMin)
}

func (c *ClockManager) ApplyExternalTime(t time.Time, source string) error {
	return c.applyExternalTime(t, source, false, 0)
}

func (c *ClockManager) applyExternalTime(t time.Time, source string, setTZ bool, tzOffsetMin int16) error {
	if t.Year() < 2025 || t.Year() > 2100 {
		return errors.New("refusing implausible timestamp outside 2025-2100")
	}
	offset := time.Until(t)
	c.mu.Lock()
	allow := c.allowSysSet
	setter := c.setSystemClk
	rtcDev := c.rtcDevice
	c.mu.Unlock()

	if allow {
		if err := setter(t); err != nil {
			return err
		}
		_ = writeLinuxRTC(rtcDev, t)
	}
	c.mu.Lock()
	c.synced = true
	c.source = source
	if setTZ {
		c.tzOffsetMin = tzOffsetMin
	}
	activeTZ := c.tzOffsetMin
	c.lastSyncAt = time.Now().UTC()
	c.lastOffset = offset
	bus := c.bus
	c.mu.Unlock()
	if allow {
		// After the timezone update above, so the stored record carries it.
		c.saveRTCOffset(t)
	}

	local := t.UTC()
	if activeTZ != 0 {
		local = local.In(time.FixedZone("LOCAL", int(activeTZ)*60))
	}
	if c.logs != nil {
		c.logs.Log("info", "clock", "synced from %s (offset=%s tz_min=%d local=%s)",
			source, offset.Truncate(time.Millisecond), activeTZ, local.Format("15:04:05"))
	}
	if bus != nil {
		bus.Publish(OSEvent{
			Topic:  "clock",
			Type:   "synced",
			Source: source,
			Payload: map[string]any{
				"unix":          t.Unix(),
				"tz_offset_min": int(activeTZ),
				"local":         local.Format(time.RFC3339),
			},
		})
	}
	return nil
}

func (c *ClockManager) SyncSNTP(ctx context.Context, server string) (SNTPResult, error) {
	c.mu.Lock()
	if server == "" {
		server = c.ntpServer
	}
	allow := c.allowSysSet
	setter := c.setSystemClk
	rtcDev := c.rtcDevice
	privacy := c.privacy
	c.mu.Unlock()

	if privacy != nil {
		if err := privacy.CheckDirectNetwork("clock.sntp", server); err != nil {
			return SNTPResult{}, err
		}
	}

	res, err := querySNTP(ctx, server)
	if err != nil {
		return SNTPResult{}, err
	}
	target := time.Now().UTC().Add(res.Offset)
	if allow {
		if err := setter(target); err != nil {
			return res, err
		}
		_ = writeLinuxRTC(rtcDev, target)
	}
	c.mu.Lock()
	c.synced = true
	c.source = "sntp"
	c.lastSyncAt = time.Now().UTC()
	c.lastOffset = res.Offset
	activeTZ := c.tzOffsetMin
	bus := c.bus
	c.mu.Unlock()
	if c.logs != nil {
		c.logs.Log("info", "clock", "SNTP synced via %s offset=%s rtt=%s stratum=%d",
			server, res.Offset.Truncate(time.Millisecond), res.RTT.Truncate(time.Millisecond), res.Stratum)
	}
	if bus != nil {
		local := target.UTC()
		if activeTZ != 0 {
			local = local.In(time.FixedZone("LOCAL", int(activeTZ)*60))
		}
		bus.Publish(OSEvent{
			Topic:  "clock",
			Type:   "synced",
			Source: "sntp",
			Payload: map[string]any{
				"unix":          target.Unix(),
				"tz_offset_min": int(activeTZ),
				"local":         local.Format(time.RFC3339),
			},
		})
	}
	return res, nil
}

func (c *ClockManager) Status() ClockStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	nowUTC := time.Now().UTC()
	localNow := nowUTC
	if c.tzOffsetMin != 0 {
		localNow = nowUTC.In(time.FixedZone("LOCAL", int(c.tzOffsetMin)*60))
	}
	return ClockStatus{
		Now:         nowUTC,
		LocalNow:    localNow,
		TZOffsetMin: c.tzOffsetMin,
		Synced:      c.synced,
		Source:      c.source,
		LastSyncAt:  c.lastSyncAt,
		LastOffset:  c.lastOffset,
		NTPServer:   c.ntpServer,
		RTCDevice:   c.rtcDevice,
	}
}

func runClockCommand(out io.Writer, args []string, rt *osRuntime) error {
	if rt == nil || rt.clock == nil {
		return errors.New("clock manager unavailable")
	}
	if len(args) == 0 || (len(args) == 1 && args[0] == "status") {
		st := rt.clock.Status()
		fmt.Fprintf(out, "Clock: %s local=%s tz_min=%d synced=%v source=%s offset=%s ntp=%s\n",
			st.Now.Format(time.RFC3339), st.LocalNow.Format("15:04:05"), st.TZOffsetMin,
			st.Synced, st.Source, st.LastOffset.Truncate(time.Millisecond), st.NTPServer)
		return nil
	}
	switch args[0] {
	case "sync":
		if len(args) > 2 {
			return errors.New("usage: clock sync [host:port]")
		}
		server := ""
		if len(args) == 2 {
			server = args[1]
		}
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		res, err := rt.clock.SyncSNTP(ctx, server)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "SNTP synced: server_time=%s offset=%s rtt=%s stratum=%d\n",
			res.ServerTime.Format(time.RFC3339), res.Offset.Truncate(time.Millisecond), res.RTT.Truncate(time.Millisecond), res.Stratum)
		return nil
	case "rtc":
		t, err := readLinuxRTC(rt.clock.rtcDevice)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "RTC (%s): %s\n", rt.clock.rtcDevice, t.Format(time.RFC3339))
		return nil
	default:
		return errors.New("usage: clock status | clock sync [host:port] | clock rtc")
	}
}
