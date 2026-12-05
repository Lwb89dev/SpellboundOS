//go:build linux

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const (
	defaultWatchdogDevice = "/dev/watchdog0"
	altWatchdogDevice     = "/dev/watchdog"
	defaultPstoreDir      = "/sys/fs/pstore"
	bootStateFileName     = "boot-state.json"
	crashArchiveSubdir    = "crashes"
	maxCrashArchives      = 16
	maxCrashFileBytes     = 256 * 1024

	// Linux uapi/linux/watchdog.h ioctls.
	wdiocKeepalive  = 0x80045705 // _IOR('W', 5, int)
	wdiocSetTimeout = 0xC0045706 // _IOWR('W', 6, int)
	wdiocGetTimeout = 0x80045707 // _IOR('W', 7, int)
)

// BootState tracks consecutive boot attempts and safe-mode detection across reboots.
type BootState struct {
	BootCount            uint64    `json:"boot_count"`
	ConsecutiveUnhealthy int       `json:"consecutive_unhealthy"`
	Healthy              bool      `json:"healthy"`
	SafeMode             bool      `json:"safe_mode"`
	LastBootAt           time.Time `json:"last_boot_at,omitempty"`
	LastHealthyAt        time.Time `json:"last_healthy_at,omitempty"`
	ArchivedCrashes      int       `json:"archived_crashes"`
}

// WatchdogStatus reports hardware or software watchdog liveness.
type WatchdogStatus struct {
	Backend    string    `json:"backend"`
	Device     string    `json:"device,omitempty"`
	TimeoutSec int       `json:"timeout_sec"`
	PetCount   uint64    `json:"pet_count"`
	LastPetAt  time.Time `json:"last_pet_at,omitempty"`
	Armed      bool      `json:"armed"`
}

// WatchdogDevice abstracts /dev/watchdog0 ioctls for testability.
type WatchdogDevice interface {
	Name() string
	SetTimeout(seconds int) (int, error)
	Pet() error
	DisarmAndClose() error
}

type linuxWatchdogDevice struct {
	path string
	file *os.File
}

func openLinuxWatchdog(paths ...string) (*linuxWatchdogDevice, error) {
	for _, p := range paths {
		if p == "" {
			continue
		}
		f, err := os.OpenFile(p, os.O_RDWR, 0)
		if err == nil {
			return &linuxWatchdogDevice{path: p, file: f}, nil
		}
	}
	return nil, os.ErrNotExist
}

func (w *linuxWatchdogDevice) Name() string { return "hw-watchdog:" + filepath.Base(w.path) }

func (w *linuxWatchdogDevice) SetTimeout(seconds int) (int, error) {
	sec := int32(seconds)
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, w.file.Fd(), wdiocSetTimeout, uintptr(unsafe.Pointer(&sec))); errno != 0 {
		return 0, errno
	}
	return int(sec), nil
}

func (w *linuxWatchdogDevice) Pet() error {
	var dummy int32
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, w.file.Fd(), wdiocKeepalive, uintptr(unsafe.Pointer(&dummy))); errno != 0 {
		_, err := w.file.Write([]byte("1"))
		return err
	}
	return nil
}

func (w *linuxWatchdogDevice) DisarmAndClose() error {
	if w.file == nil {
		return nil
	}
	// Linux watchdog magic close character 'V' disarms timer cleanly before close.
	_, _ = w.file.Write([]byte("V"))
	err := w.file.Close()
	w.file = nil
	return err
}

// WatchdogManager manages hardware watchdog keepalive, boot health tracking, and pstore crash archiving.
type WatchdogManager struct {
	mu           sync.Mutex
	rt           *osRuntime
	pstoreDir    string
	dev          WatchdogDevice
	timeoutSec   int
	petCount     uint64
	lastPetAt    time.Time
	armed        bool
	bootState    BootState
	healthyDelay time.Duration
	bootRecorded bool
}

func newWatchdogManager(rt *osRuntime, pstoreDir string, openHW bool) *WatchdogManager {
	if pstoreDir == "" {
		pstoreDir = defaultPstoreDir
	}
	wm := &WatchdogManager{
		rt:           rt,
		pstoreDir:    pstoreDir,
		timeoutSec:   30,
		healthyDelay: 20 * time.Second,
	}
	wm.loadBootState()
	if openHW {
		if hw, err := openLinuxWatchdog(defaultWatchdogDevice, altWatchdogDevice); err == nil {
			wm.dev = hw
			wm.armed = true
			if actual, err := hw.SetTimeout(wm.timeoutSec); err == nil && actual > 0 {
				wm.timeoutSec = actual
			}
			if rt != nil && rt.logs != nil {
				rt.logs.Log("info", "watchdog", "armed %s timeout=%ds", hw.Name(), wm.timeoutSec)
			}
		}
	}
	return wm
}

func (w *WatchdogManager) loadBootState() {
	if w.rt == nil || w.rt.store == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, dir := range w.rt.store.SearchDirs() {
		if dir == "" {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, bootStateFileName))
		if err != nil {
			continue
		}
		var st BootState
		if json.Unmarshal(raw, &st) == nil {
			w.bootState = st
			return
		}
	}
}

func (w *WatchdogManager) saveBootStateLocked() error {
	if w.rt == nil || w.rt.store == nil {
		return nil
	}
	dir, err := w.rt.store.StateDir()
	if err != nil {
		return err
	}
	raw, err := json.MarshalIndent(w.bootState, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteFile(filepath.Join(dir, bootStateFileName), append(raw, '\n'), 0o600)
}

// RecordBootStart increments boot counters, detects safe mode, and archives any pstore crash dumps.
func (w *WatchdogManager) RecordBootStart() BootState {
	archived := w.ArchivePstoreCrashes()

	w.mu.Lock()
	defer w.mu.Unlock()
	w.bootState.BootCount++
	w.bootState.ConsecutiveUnhealthy++
	w.bootState.Healthy = false
	w.bootState.SafeMode = w.bootState.ConsecutiveUnhealthy >= 3
	w.bootState.LastBootAt = time.Now().UTC()
	w.bootState.ArchivedCrashes += archived
	w.bootRecorded = true
	_ = w.saveBootStateLocked()

	if w.rt != nil && w.rt.logs != nil {
		w.rt.logs.Log("info", "watchdog", "boot #%d unhealthy_streak=%d safe_mode=%v pstore_archived=%d",
			w.bootState.BootCount, w.bootState.ConsecutiveUnhealthy, w.bootState.SafeMode, archived)
	}
	return w.bootState
}

// MarkHealthy resets the consecutive unhealthy boot counter once core services are stable.
func (w *WatchdogManager) MarkHealthy() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.bootState.Healthy = true
	w.bootState.SafeMode = false
	w.bootState.ConsecutiveUnhealthy = 0
	w.bootState.LastHealthyAt = time.Now().UTC()
	if w.rt != nil && w.rt.logs != nil {
		w.rt.logs.Log("notice", "watchdog", "boot #%d marked healthy", w.bootState.BootCount)
	}
	return w.saveBootStateLocked()
}

// ArchivePstoreCrashes copies kernel ramoops/console logs from /sys/fs/pstore into persistent storage.
func (w *WatchdogManager) ArchivePstoreCrashes() int {
	if w.rt == nil || w.rt.store == nil {
		return 0
	}
	entries, err := os.ReadDir(w.pstoreDir)
	if err != nil || len(entries) == 0 {
		return 0
	}
	stateDir, err := w.rt.store.StateDir()
	if err != nil {
		return 0
	}
	crashDir := filepath.Join(stateDir, crashArchiveSubdir)
	if err := os.MkdirAll(crashDir, 0o700); err != nil {
		return 0
	}
	stamp := time.Now().UTC().Format("20060102T150405Z")
	copied := 0
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		srcPath := filepath.Join(w.pstoreDir, e.Name())
		f, err := os.Open(srcPath)
		if err != nil {
			continue
		}
		data, readErr := io.ReadAll(io.LimitReader(f, maxCrashFileBytes))
		_ = f.Close()
		if readErr != nil || len(data) == 0 {
			continue
		}
		dstName := fmt.Sprintf("%s-%s", stamp, filepath.Base(e.Name()))
		if atomicWriteFile(filepath.Join(crashDir, dstName), data, 0o600) == nil {
			copied++
		}
	}
	pruneCrashArchives(crashDir, maxCrashArchives)
	return copied
}

func pruneCrashArchives(dir string, keep int) {
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) <= keep {
		return
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	for i := 0; i < len(names)-keep; i++ {
		_ = os.Remove(filepath.Join(dir, names[i]))
	}
}

func (w *WatchdogManager) ArchivedCrashes() []string {
	if w.rt == nil || w.rt.store == nil {
		return nil
	}
	for _, dir := range w.rt.store.SearchDirs() {
		if dir == "" {
			continue
		}
		names := listDirNames(filepath.Join(dir, crashArchiveSubdir))
		if len(names) > 0 {
			return names
		}
	}
	return nil
}

func (w *WatchdogManager) Pet() error {
	w.mu.Lock()
	dev := w.dev
	w.mu.Unlock()
	if dev != nil {
		if err := dev.Pet(); err != nil {
			return err
		}
	}
	w.mu.Lock()
	w.petCount++
	w.lastPetAt = time.Now().UTC()
	w.mu.Unlock()
	return nil
}

func (w *WatchdogManager) Arm() error {
	w.mu.Lock()
	if w.dev != nil {
		w.mu.Unlock()
		return nil
	}
	timeout := w.timeoutSec
	w.mu.Unlock()

	hw, err := openLinuxWatchdog(defaultWatchdogDevice, altWatchdogDevice)
	if err != nil {
		return err
	}
	if actual, err := hw.SetTimeout(timeout); err == nil && actual > 0 {
		timeout = actual
	}
	w.mu.Lock()
	w.dev = hw
	w.armed = true
	w.timeoutSec = timeout
	w.mu.Unlock()
	if w.rt != nil && w.rt.logs != nil {
		w.rt.logs.Log("info", "watchdog", "armed %s timeout=%ds", hw.Name(), timeout)
	}
	return nil
}

func (w *WatchdogManager) Disarm() error {
	w.mu.Lock()
	dev := w.dev
	w.dev = nil
	w.armed = false
	w.mu.Unlock()
	if dev != nil {
		return dev.DisarmAndClose()
	}
	return nil
}

func (w *WatchdogManager) Status() WatchdogStatus {
	w.mu.Lock()
	defer w.mu.Unlock()
	backend := "software"
	if w.dev != nil {
		backend = w.dev.Name()
	}
	return WatchdogStatus{
		Backend:    backend,
		TimeoutSec: w.timeoutSec,
		PetCount:   w.petCount,
		LastPetAt:  w.lastPetAt,
		Armed:      w.armed,
	}
}

func (w *WatchdogManager) BootState() BootState {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.bootState
}

func (w *WatchdogManager) coreServicesHealthy() bool {
	if w.rt == nil || w.rt.sup == nil {
		return true
	}
	for _, req := range []string{"ipc-bus", "power-mgr", "ui-shell"} {
		st, ok := w.rt.sup.Status(req)
		if !ok || st.State != StateRunning {
			return false
		}
	}
	return true
}

func (w *WatchdogManager) Run(ctx context.Context) error {
	w.mu.Lock()
	timeoutSec := w.timeoutSec
	healthyDelay := w.healthyDelay
	w.mu.Unlock()

	interval := time.Duration(max(2, timeoutSec/3)) * time.Second
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	healthyTimer := time.NewTimer(healthyDelay)
	defer healthyTimer.Stop()

	_ = w.Pet()
	for {
		select {
		case <-ctx.Done():
			_ = w.Disarm()
			return nil
		case <-ticker.C:
			_ = w.Pet()
		case <-healthyTimer.C:
			if w.coreServicesHealthy() {
				_ = w.MarkHealthy()
			}
		}
	}
}

func runBootCommand(out io.Writer, args []string, rt *osRuntime) error {
	if rt == nil || rt.watchdog == nil {
		return errors.New("watchdog/boot manager unavailable")
	}
	if len(args) == 0 || (len(args) == 1 && args[0] == "status") {
		bs := rt.watchdog.BootState()
		ws := rt.watchdog.Status()
		fmt.Fprintf(out, "Boot: count=%d healthy=%v unhealthy_streak=%d safe_mode=%v crashes=%d\n",
			bs.BootCount, bs.Healthy, bs.ConsecutiveUnhealthy, bs.SafeMode, bs.ArchivedCrashes)
		fmt.Fprintf(out, "Watchdog: backend=%s armed=%v timeout=%ds pets=%d\n",
			ws.Backend, ws.Armed, ws.TimeoutSec, ws.PetCount)
		return nil
	}
	switch args[0] {
	case "mark-healthy":
		if err := rt.watchdog.MarkHealthy(); err != nil {
			return err
		}
		fmt.Fprintln(out, "Boot marked healthy.")
		return nil
	case "arm":
		if err := rt.watchdog.Arm(); err != nil {
			return err
		}
		fmt.Fprintf(out, "Watchdog armed (%s)\n", rt.watchdog.Status().Backend)
		return nil
	case "pet":
		if err := rt.watchdog.Pet(); err != nil {
			return err
		}
		fmt.Fprintf(out, "Watchdog petted (count=%d)\n", rt.watchdog.Status().PetCount)
		return nil
	case "crashes":
		list := rt.watchdog.ArchivedCrashes()
		if len(list) == 0 {
			fmt.Fprintln(out, "No archived pstore crashes.")
			return nil
		}
		for _, name := range list {
			fmt.Fprintln(out, name)
		}
		return nil
	default:
		return errors.New("usage: boot status | mark-healthy | arm | pet | crashes")
	}
}
