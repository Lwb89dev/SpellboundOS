//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const (
	defaultHostname = "spellbound"
	defaultLogCap   = 1024 // 256 lines covered only ~6 min of a worn day (2026-12-12)
	kmsgPath        = "/dev/kmsg"
)

type mountSpec struct {
	source     string
	target     string
	fstype     string
	flags      uintptr
	data       string
	dirPerm    os.FileMode
	optional   bool
	ignoreBusy bool
}

var essentialMounts = []mountSpec{
	{
		source:     "proc",
		target:     "/proc",
		fstype:     "proc",
		flags:      syscall.MS_NOSUID | syscall.MS_NOEXEC | syscall.MS_NODEV,
		dirPerm:    0o555,
		ignoreBusy: true,
	},
	{
		source:     "sysfs",
		target:     "/sys",
		fstype:     "sysfs",
		flags:      syscall.MS_NOSUID | syscall.MS_NOEXEC | syscall.MS_NODEV,
		dirPerm:    0o555,
		ignoreBusy: true,
	},
	{
		source:     "devtmpfs",
		target:     "/dev",
		fstype:     "devtmpfs",
		flags:      syscall.MS_NOSUID,
		data:       "mode=0755",
		dirPerm:    0o755,
		ignoreBusy: true,
	},
	{
		source:     "devpts",
		target:     "/dev/pts",
		fstype:     "devpts",
		flags:      syscall.MS_NOSUID | syscall.MS_NOEXEC,
		data:       "gid=5,mode=620",
		dirPerm:    0o755,
		optional:   true,
		ignoreBusy: true,
	},
	{
		source:     "tmpfs",
		target:     "/run",
		fstype:     "tmpfs",
		flags:      syscall.MS_NOSUID | syscall.MS_NODEV,
		data:       "mode=0755,size=16m",
		dirPerm:    0o755,
		ignoreBusy: true,
	},
	{
		source:     "tmpfs",
		target:     "/tmp",
		fstype:     "tmpfs",
		flags:      syscall.MS_NOSUID | syscall.MS_NODEV,
		data:       "mode=1777,size=32m",
		dirPerm:    0o1777,
		ignoreBusy: true,
	},
	{
		source:     "pstore",
		target:     "/sys/fs/pstore",
		fstype:     "pstore",
		flags:      syscall.MS_NOSUID | syscall.MS_NOEXEC | syscall.MS_NODEV,
		dirPerm:    0o755,
		optional:   true,
		ignoreBusy: true,
	},
	{
		source:     "configfs",
		target:     "/sys/kernel/config",
		fstype:     "configfs",
		flags:      syscall.MS_NOSUID | syscall.MS_NOEXEC | syscall.MS_NODEV,
		dirPerm:    0o755,
		optional:   true,
		ignoreBusy: true,
	},
}

var runtimeDirectories = []struct {
	path string
	perm os.FileMode
}{
	{"/run/spellbound", 0o700},
	{"/var/lib/spellbound", 0o700},
	{"/etc/spellbound", 0o755},
}

type mountOps interface {
	mkdirAll(path string, perm os.FileMode) error
	mount(source, target, fstype string, flags uintptr, data string) error
}

type linuxMountOps struct{}

func (linuxMountOps) mkdirAll(path string, perm os.FileMode) error {
	return os.MkdirAll(path, perm)
}

func (linuxMountOps) mount(source, target, fstype string, flags uintptr, data string) error {
	return syscall.Mount(source, target, fstype, flags, data)
}

type mountResult struct {
	Target  string
	FSType  string
	Mounted bool
	Skipped bool
	Err     error
}

func mountEssentialFilesystems(ops mountOps, specs []mountSpec) ([]mountResult, error) {
	results := make([]mountResult, 0, len(specs))
	var errs []error
	for _, spec := range specs {
		res := mountResult{Target: spec.target, FSType: spec.fstype}
		perm := spec.dirPerm
		if perm == 0 {
			perm = 0o755
		}
		if err := ops.mkdirAll(spec.target, perm); err != nil {
			if spec.optional {
				res.Skipped = true
				res.Err = err
				results = append(results, res)
				continue
			}
			res.Err = fmt.Errorf("mkdir %s: %w", spec.target, err)
			errs = append(errs, res.Err)
			results = append(results, res)
			continue
		}
		err := ops.mount(spec.source, spec.target, spec.fstype, spec.flags, spec.data)
		if err != nil {
			if spec.ignoreBusy && errors.Is(err, syscall.EBUSY) {
				res.Mounted = true
				results = append(results, res)
				continue
			}
			if spec.optional && (errors.Is(err, syscall.ENODEV) || errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.EPERM)) {
				res.Skipped = true
				res.Err = err
				results = append(results, res)
				continue
			}
			res.Err = fmt.Errorf("mount %s (%s): %w", spec.target, spec.fstype, err)
			if !spec.optional {
				errs = append(errs, res.Err)
			} else {
				res.Skipped = true
			}
			results = append(results, res)
			continue
		}
		res.Mounted = true
		results = append(results, res)
	}
	return results, errors.Join(errs...)
}

func ensureRuntimeDirectories(ops mountOps) error {
	var errs []error
	for _, dir := range runtimeDirectories {
		if err := ops.mkdirAll(dir.path, dir.perm); err != nil {
			errs = append(errs, fmt.Errorf("mkdir %s: %w", dir.path, err))
		}
	}
	return errors.Join(errs...)
}

type ifreqFlags struct {
	name  [16]byte
	flags uint16
	_     [22]byte
}

func bringUpLoopback() error {
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_DGRAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer syscall.Close(fd)

	var req ifreqFlags
	copy(req.name[:], "lo")
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), syscall.SIOCGIFFLAGS, uintptr(unsafe.Pointer(&req))); errno != 0 {
		return errno
	}
	req.flags |= syscall.IFF_UP | syscall.IFF_RUNNING
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), syscall.SIOCSIFFLAGS, uintptr(unsafe.Pointer(&req))); errno != 0 {
		return errno
	}
	return nil
}

// LogEntry represents one structured system or service log entry.
type LogEntry struct {
	Timestamp time.Time `json:"ts"`
	Level     string    `json:"level"`
	Source    string    `json:"source"`
	Message   string    `json:"msg"`
}

// RingLog is a bounded, concurrency-safe in-memory log buffer with optional kmsg mirroring.
type RingLog struct {
	mu       sync.Mutex
	entries  []LogEntry
	capacity int
	kmsgPath string
}

func newRingLog(capacity int, kmsg string) *RingLog {
	if capacity <= 0 {
		capacity = defaultLogCap
	}
	return &RingLog{
		entries:  make([]LogEntry, 0, capacity),
		capacity: capacity,
		kmsgPath: kmsg,
	}
}

func (r *RingLog) Log(level, source, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	entry := LogEntry{
		Timestamp: time.Now().UTC(),
		Level:     level,
		Source:    source,
		Message:   msg,
	}
	r.mu.Lock()
	if len(r.entries) >= r.capacity {
		copy(r.entries, r.entries[1:])
		r.entries[len(r.entries)-1] = entry
	} else {
		r.entries = append(r.entries, entry)
	}
	kpath := r.kmsgPath
	r.mu.Unlock()

	if kpath != "" {
		writeKmsg(kpath, level, source, msg)
	}
}

func (r *RingLog) Entries(limit int) []LogEntry {
	r.mu.Lock()
	defer r.mu.Unlock()
	if limit <= 0 || limit >= len(r.entries) {
		out := make([]LogEntry, len(r.entries))
		copy(out, r.entries)
		return out
	}
	start := len(r.entries) - limit
	out := make([]LogEntry, limit)
	copy(out, r.entries[start:])
	return out
}

func writeKmsg(path, level, source, msg string) {
	prio := 6 // KERN_INFO
	switch level {
	case "err", "error":
		prio = 3
	case "warn":
		prio = 4
	case "notice":
		prio = 5
	}
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = fmt.Fprintf(f, "<%d>spellbound[%s]: %s\n", prio, source, strings.ReplaceAll(msg, "\n", " "))
}

// startZombieReaper reaps orphaned children on SIGCHLD when running as PID 1.
func startZombieReaper(ctx context.Context, logs *RingLog) {
	ch := make(chan os.Signal, 16)
	signal.Notify(ch, syscall.SIGCHLD)
	go func() {
		defer signal.Stop(ch)
		for {
			select {
			case <-ctx.Done():
				return
			case <-ch:
				reaped := reapZombies()
				if reaped > 0 && logs != nil {
					logs.Log("info", "init", "reaped %d child process(es)", reaped)
				}
			}
		}
	}()
}

func reapZombies() int {
	reaped := 0
	for {
		var status syscall.WaitStatus
		pid, err := syscall.Wait4(-1, &status, syscall.WNOHANG, nil)
		if pid <= 0 || err != nil {
			break
		}
		reaped++
	}
	return reaped
}

// SystemInfo captures a point-in-time snapshot of the Linux watch OS state.
type SystemInfo struct {
	Hostname      string
	KernelRelease string
	PID           int
	Uptime        time.Duration
	TotalRAMBytes uint64
	FreeRAMBytes  uint64
	Procs         uint16
}

func readSystemInfo() SystemInfo {
	info := SystemInfo{PID: os.Getpid()}
	if h, err := os.Hostname(); err == nil {
		info.Hostname = h
	}
	if rel, err := os.ReadFile("/proc/sys/kernel/osrelease"); err == nil {
		info.KernelRelease = strings.TrimSpace(string(rel))
	}
	var si syscall.Sysinfo_t
	if syscall.Sysinfo(&si) == nil {
		if si.Uptime >= 0 {
			info.Uptime = time.Duration(si.Uptime) * time.Second
		}
		unit := uint64(si.Unit)
		if unit == 0 {
			unit = 1
		}
		info.TotalRAMBytes = uint64(si.Totalram) * unit
		info.FreeRAMBytes = uint64(si.Freeram) * unit
		info.Procs = si.Procs
	}
	return info
}

func formatSystemStatus(out io.Writer, info SystemInfo, services []ServiceStatus) {
	fmt.Fprintf(out, "SpellboundOS host=%s kernel=%s pid=%d uptime=%s\n",
		info.Hostname, info.KernelRelease, info.PID, info.Uptime)
	if info.TotalRAMBytes > 0 {
		usedMiB := float64(info.TotalRAMBytes-info.FreeRAMBytes) / (1024 * 1024)
		totalMiB := float64(info.TotalRAMBytes) / (1024 * 1024)
		fmt.Fprintf(out, "Memory: %.1f / %.1f MiB  Procs: %d\n", usedMiB, totalMiB, info.Procs)
	}
	if len(services) == 0 {
		fmt.Fprintln(out, "Services: none")
		return
	}
	fmt.Fprintln(out, "Services:")
	for _, svc := range services {
		line := fmt.Sprintf("  %-18s %-9s restarts=%d", svc.Name, svc.State, svc.Restarts)
		if svc.State == StateRunning && !svc.StartedAt.IsZero() {
			line += fmt.Sprintf(" up=%s", time.Since(svc.StartedAt).Truncate(time.Second))
		}
		if svc.LastError != "" {
			line += fmt.Sprintf(" err=%q", svc.LastError)
		}
		fmt.Fprintln(out, line)
	}
}

func bootstrapPID1(logs *RingLog) {
	ops := linuxMountOps{}
	results, err := mountEssentialFilesystems(ops, essentialMounts)
	for _, r := range results {
		switch {
		case r.Err != nil && r.Skipped:
			logs.Log("info", "init", "skipped optional mount %s (%s): %v", r.Target, r.FSType, r.Err)
		case r.Err != nil:
			logs.Log("err", "init", "mount failed %s: %v", r.Target, r.Err)
		default:
			logs.Log("info", "init", "mounted %s (%s)", r.Target, r.FSType)
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "init mount errors:", err)
	}

	if err := ensureRuntimeDirectories(ops); err != nil {
		logs.Log("warn", "init", "runtime dirs: %v", err)
	}
	if err := syscall.Sethostname([]byte(defaultHostname)); err != nil {
		logs.Log("warn", "init", "sethostname: %v", err)
	}
	if err := bringUpLoopback(); err != nil {
		logs.Log("warn", "init", "loopback up: %v", err)
	} else {
		logs.Log("info", "init", "loopback interface lo up")
	}
	_ = os.Setenv("PATH", "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin")
	_ = os.Setenv("HOME", "/root")
	_ = os.Setenv("SSL_CERT_FILE", "/etc/ssl/certs/ca-certificates.crt")
}

func gracefulShutdown(sup *Supervisor, logs *RingLog, rebootCmd int) error {
	action := "poweroff"
	if rebootCmd == syscall.LINUX_REBOOT_CMD_RESTART {
		action = "reboot"
	}
	if logs != nil {
		logs.Log("notice", "init", "initiating %s", action)
	}
	if sup != nil {
		sup.StopAll(3 * time.Second)
	}
	syscall.Sync()
	return syscall.Reboot(rebootCmd)
}
