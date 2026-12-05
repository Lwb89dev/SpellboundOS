//go:build linux

package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

type fakeMountCall struct {
	source, target, fstype, data string
	flags                        uintptr
}

type fakeMountOps struct {
	dirs      []string
	mounts    []fakeMountCall
	mountErrs map[string]error
	mkdirErrs map[string]error
}

func (f *fakeMountOps) mkdirAll(path string, _ os.FileMode) error {
	if err := f.mkdirErrs[path]; err != nil {
		return err
	}
	f.dirs = append(f.dirs, path)
	return nil
}

func (f *fakeMountOps) mount(source, target, fstype string, flags uintptr, data string) error {
	f.mounts = append(f.mounts, fakeMountCall{
		source: source, target: target, fstype: fstype, flags: flags, data: data,
	})
	return f.mountErrs[target]
}

func TestMountEssentialFilesystems(t *testing.T) {
	ops := &fakeMountOps{
		mountErrs: map[string]error{
			"/proc":          syscall.EBUSY,  // already mounted: treated as ok
			"/sys/fs/pstore": syscall.ENODEV, // optional: skipped cleanly
		},
	}
	results, err := mountEssentialFilesystems(ops, essentialMounts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) != len(essentialMounts) {
		t.Fatalf("expected %d results, got %d", len(essentialMounts), len(results))
	}
	var procOK, pstoreSkipped bool
	for _, r := range results {
		if r.Target == "/proc" && r.Mounted && !r.Skipped && r.Err == nil {
			procOK = true
		}
		if r.Target == "/sys/fs/pstore" && r.Skipped && !r.Mounted {
			pstoreSkipped = true
		}
	}
	if !procOK {
		t.Fatal("expected /proc EBUSY to be treated as mounted")
	}
	if !pstoreSkipped {
		t.Fatal("expected optional /sys/fs/pstore ENODEV to be skipped")
	}
}

func TestMountEssentialFilesystemsRequiredFailure(t *testing.T) {
	ops := &fakeMountOps{
		mountErrs: map[string]error{
			"/run": syscall.EACCES,
		},
	}
	_, err := mountEssentialFilesystems(ops, essentialMounts)
	if err == nil || !strings.Contains(err.Error(), "/run") {
		t.Fatalf("expected error mentioning /run, got %v", err)
	}
}

func TestRingLogBoundingAndKmsg(t *testing.T) {
	kmsg := filepath.Join(t.TempDir(), "kmsg")
	if err := os.WriteFile(kmsg, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	log := newRingLog(3, kmsg)
	log.Log("info", "init", "one")
	log.Log("warn", "init", "two")
	log.Log("err", "svc", "three")
	log.Log("notice", "svc", "four")

	all := log.Entries(0)
	if len(all) != 3 {
		t.Fatalf("expected 3 bounded entries, got %d", len(all))
	}
	if all[0].Message != "two" || all[1].Message != "three" || all[2].Message != "four" {
		t.Fatalf("unexpected entries order: %+v", all)
	}
	last2 := log.Entries(2)
	if len(last2) != 2 || last2[0].Message != "three" || last2[1].Message != "four" {
		t.Fatalf("unexpected tail entries: %+v", last2)
	}
	raw, err := os.ReadFile(kmsg)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "<5>spellbound[svc]: four") {
		t.Fatalf("expected kmsg write, got %q", string(raw))
	}
}

func TestSysAndSvcCLI(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rt := newOSRuntime(ctx, "")
	rt.logs.Log("info", "test", "hello-os")
	if err := rt.sup.Register(ServiceSpec{
		Name:        "dummy",
		Description: "test service",
		Restart:     RestartNever,
		Run: func(ctx context.Context) error {
			<-ctx.Done()
			return nil
		},
	}); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := runWithRuntime(&out, []string{"svc", "start", "dummy"}, rt); err != nil {
		t.Fatalf("svc start: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if st, ok := rt.sup.Status("dummy"); ok && st.State == StateRunning {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	out.Reset()
	if err := runWithRuntime(&out, []string{"sys", "status"}, rt); err != nil {
		t.Fatalf("sys status: %v", err)
	}
	if !strings.Contains(out.String(), "SpellboundOS") || !strings.Contains(out.String(), "dummy") {
		t.Fatalf("unexpected sys status output:\n%s", out.String())
	}

	out.Reset()
	if err := runWithRuntime(&out, []string{"sys", "log", "5"}, rt); err != nil {
		t.Fatalf("sys log: %v", err)
	}
	if !strings.Contains(out.String(), "hello-os") {
		t.Fatalf("expected hello-os in sys log:\n%s", out.String())
	}

	if err := runWithRuntime(&out, []string{"svc", "stop", "dummy"}, rt); err != nil {
		t.Fatalf("svc stop: %v", err)
	}
	st, _ := rt.sup.Status("dummy")
	if st.State != StateStopped {
		t.Fatalf("expected stopped state, got %s", st.State)
	}
}

func TestBuildInitramfsContentsAndReproducibility(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 unavailable")
	}
	dir := t.TempDir()
	fakeInit := filepath.Join(dir, "init")
	caFile := filepath.Join(dir, "ca.pem")
	out1 := filepath.Join(dir, "initramfs1.cpio.gz")
	out2 := filepath.Join(dir, "initramfs2.cpio.gz")
	if err := os.WriteFile(fakeInit, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(caFile, []byte("-----BEGIN CERTIFICATE-----\nTEST\n-----END CERTIFICATE-----\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, out := range []string{out1, out2} {
		cmd := exec.Command(python, "build_initramfs.py", "--ca-bundle", caFile, fakeInit, out)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build_initramfs.py failed: %v\n%s", err, output)
		}
	}
	b1, err := os.ReadFile(out1)
	if err != nil {
		t.Fatal(err)
	}
	b2, err := os.ReadFile(out2)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(b1, b2) {
		t.Fatal("initramfs build is not byte-for-byte reproducible")
	}

	gz, err := gzip.NewReader(bytes.NewReader(b1))
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	raw, err := io.ReadAll(gz)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"etc/os-release",
		"etc/hostname",
		"etc/ssl/certs/ca-certificates.crt",
		"run/spellbound",
		"var/lib/spellbound",
		"dev/console",
		"init",
	} {
		if !bytes.Contains(raw, []byte(want)) {
			t.Errorf("expected cpio archive to contain %q", want)
		}
	}
}

func TestEnsureRuntimeDirectoriesError(t *testing.T) {
	ops := &fakeMountOps{
		mkdirErrs: map[string]error{"/run/spellbound": errors.New("read-only")},
	}
	if err := ensureRuntimeDirectories(ops); err == nil {
		t.Fatal("expected error from ensureRuntimeDirectories")
	}
}
