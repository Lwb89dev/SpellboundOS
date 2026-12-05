//go:build linux

package main

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestSupervisorRestartBackoffAndStopAll(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	logs := newRingLog(64, "")
	sup := newSupervisor(ctx, logs)

	var runs atomic.Int32
	runningCh := make(chan struct{}, 4)
	err := sup.Register(ServiceSpec{
		Name:           "flaky",
		Restart:        RestartOnFailure,
		InitialBackoff: 15 * time.Millisecond,
		MaxBackoff:     60 * time.Millisecond,
		StableWindow:   200 * time.Millisecond,
		Autostart:      true,
		Run: func(ctx context.Context) error {
			n := runs.Add(1)
			if n < 3 {
				return errors.New("boom")
			}
			runningCh <- struct{}{}
			<-ctx.Done()
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	sup.StartAll()

	select {
	case <-runningCh:
	case <-time.After(2 * time.Second):
		t.Fatalf("service did not reach stable run; runs=%d", runs.Load())
	}

	st, ok := sup.Status("flaky")
	if !ok {
		t.Fatal("missing status for flaky")
	}
	if st.Restarts < 2 {
		t.Fatalf("expected at least 2 restarts, got %d", st.Restarts)
	}
	if st.State != StateRunning {
		t.Fatalf("expected StateRunning, got %s", st.State)
	}

	sup.StopAll(2 * time.Second)
	st, _ = sup.Status("flaky")
	if st.State != StateStopped {
		t.Fatalf("expected StateStopped after StopAll, got %s", st.State)
	}
}

func TestSupervisorRestartNeverMarksFailed(t *testing.T) {
	sup := newSupervisor(context.Background(), nil)
	done := make(chan struct{})
	if err := sup.Register(ServiceSpec{
		Name:    "oneshot-fail",
		Restart: RestartNever,
		Run: func(ctx context.Context) error {
			defer close(done)
			return errors.New("fatal init")
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := sup.Start("oneshot-fail"); err != nil {
		t.Fatal(err)
	}
	<-done

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		st, _ := sup.Status("oneshot-fail")
		if st.State == StateFailed {
			if st.LastError != "fatal init" {
				t.Fatalf("unexpected last error: %q", st.LastError)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	st, _ := sup.Status("oneshot-fail")
	t.Fatalf("expected StateFailed, got %s", st.State)
}

func TestSupervisorRejectsDuplicatesAndInvalidSpecs(t *testing.T) {
	sup := newSupervisor(context.Background(), nil)
	if err := sup.Register(ServiceSpec{}); err == nil {
		t.Fatal("expected error for empty name")
	}
	if err := sup.Register(ServiceSpec{Name: "empty"}); err == nil {
		t.Fatal("expected error for missing Run/Command")
	}
	spec := ServiceSpec{Name: "dup", Run: func(context.Context) error { return nil }}
	if err := sup.Register(spec); err != nil {
		t.Fatal(err)
	}
	if err := sup.Register(spec); err == nil {
		t.Fatal("expected duplicate registration error")
	}
}
