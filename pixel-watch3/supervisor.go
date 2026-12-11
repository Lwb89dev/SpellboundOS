//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime/debug"
	"sort"
	"sync"
	"time"
)

// RestartPolicy controls how the supervisor reacts when a service exits.
type RestartPolicy string

const (
	RestartAlways    RestartPolicy = "always"
	RestartOnFailure RestartPolicy = "on-failure"
	RestartNever     RestartPolicy = "never"
)

// ServiceState describes the lifecycle state of a managed service.
type ServiceState string

const (
	StateStopped  ServiceState = "stopped"
	StateStarting ServiceState = "starting"
	StateRunning  ServiceState = "running"
	StateBackoff  ServiceState = "backoff"
	StateFailed   ServiceState = "failed"
)

// ServiceSpec defines a managed in-process or external OS service.
type ServiceSpec struct {
	Name           string
	Description    string
	Run            func(ctx context.Context) error
	Command        []string
	Restart        RestartPolicy
	InitialBackoff time.Duration
	MaxBackoff     time.Duration
	StableWindow   time.Duration
	Autostart      bool
}

// ServiceStatus is an immutable snapshot of a service's runtime state.
type ServiceStatus struct {
	Name        string       `json:"name"`
	Description string       `json:"description,omitempty"`
	State       ServiceState `json:"state"`
	Restarts    int          `json:"restarts"`
	StartedAt   time.Time    `json:"started_at,omitempty"`
	StoppedAt   time.Time    `json:"stopped_at,omitempty"`
	LastError   string       `json:"last_error,omitempty"`
}

type managedService struct {
	spec      ServiceSpec
	state     ServiceState
	restarts  int
	startedAt time.Time
	stoppedAt time.Time
	lastError string
	cancel    context.CancelFunc
	done      chan struct{}
}

// Supervisor manages watch OS services with restart backoff and clean shutdown.
type Supervisor struct {
	mu       sync.Mutex
	rootCtx  context.Context
	services map[string]*managedService
	order    []string
	logs     *RingLog
}

func newSupervisor(rootCtx context.Context, logs *RingLog) *Supervisor {
	if rootCtx == nil {
		rootCtx = context.Background()
	}
	if logs == nil {
		logs = newRingLog(defaultLogCap, "")
	}
	return &Supervisor{
		rootCtx:  rootCtx,
		services: make(map[string]*managedService),
		logs:     logs,
	}
}

func (s *Supervisor) Register(spec ServiceSpec) error {
	if spec.Name == "" {
		return errors.New("service name is required")
	}
	if spec.Run == nil && len(spec.Command) == 0 {
		return fmt.Errorf("service %q requires Run or Command", spec.Name)
	}
	if spec.Restart == "" {
		spec.Restart = RestartOnFailure
	}
	if spec.InitialBackoff <= 0 {
		spec.InitialBackoff = 500 * time.Millisecond
	}
	if spec.MaxBackoff <= 0 {
		spec.MaxBackoff = 30 * time.Second
	}
	if spec.MaxBackoff < spec.InitialBackoff {
		spec.MaxBackoff = spec.InitialBackoff
	}
	if spec.StableWindow <= 0 {
		spec.StableWindow = 10 * time.Second
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.services[spec.Name]; exists {
		return fmt.Errorf("service %q already registered", spec.Name)
	}
	s.services[spec.Name] = &managedService{
		spec:  spec,
		state: StateStopped,
	}
	s.order = append(s.order, spec.Name)
	return nil
}

func (s *Supervisor) StartAll() {
	s.mu.Lock()
	names := append([]string(nil), s.order...)
	s.mu.Unlock()
	for _, name := range names {
		s.mu.Lock()
		svc := s.services[name]
		auto := svc != nil && svc.spec.Autostart
		s.mu.Unlock()
		if auto {
			_ = s.Start(name)
		}
	}
}

func (s *Supervisor) Start(name string) error {
	s.mu.Lock()
	svc, ok := s.services[name]
	if !ok {
		s.mu.Unlock()
		return fmt.Errorf("unknown service %q", name)
	}
	if svc.cancel != nil {
		s.mu.Unlock()
		return nil
	}
	ctx, cancel := context.WithCancel(s.rootCtx)
	done := make(chan struct{})
	svc.cancel = cancel
	svc.done = done
	svc.state = StateStarting
	svc.lastError = ""
	s.mu.Unlock()

	s.logs.Log("info", "supervisor", "starting %s", name)
	go s.runLoop(ctx, svc, done)
	return nil
}

func (s *Supervisor) Stop(name string, timeout time.Duration) error {
	s.mu.Lock()
	svc, ok := s.services[name]
	if !ok {
		s.mu.Unlock()
		return fmt.Errorf("unknown service %q", name)
	}
	cancel := svc.cancel
	done := svc.done
	s.mu.Unlock()

	if cancel == nil {
		return nil
	}
	s.logs.Log("info", "supervisor", "stopping %s", name)
	cancel()
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	select {
	case <-done:
		return nil
	case <-time.After(timeout):
		return fmt.Errorf("timeout waiting for service %q to stop", name)
	}
}

func (s *Supervisor) Restart(name string, timeout time.Duration) error {
	if err := s.Stop(name, timeout); err != nil {
		return err
	}
	return s.Start(name)
}

func (s *Supervisor) StopAll(timeout time.Duration) {
	s.mu.Lock()
	var dones []chan struct{}
	for i := len(s.order) - 1; i >= 0; i-- {
		svc := s.services[s.order[i]]
		if svc.cancel != nil {
			svc.cancel()
			dones = append(dones, svc.done)
		}
	}
	s.mu.Unlock()

	if len(dones) == 0 {
		return
	}
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for _, done := range dones {
		select {
		case <-done:
		case <-deadline.C:
			s.logs.Log("warn", "supervisor", "timed out waiting for services to exit")
			return
		}
	}
}

func (s *Supervisor) Snapshot() []ServiceStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]ServiceStatus, 0, len(s.services))
	for _, name := range s.order {
		svc := s.services[name]
		out = append(out, ServiceStatus{
			Name:        svc.spec.Name,
			Description: svc.spec.Description,
			State:       svc.state,
			Restarts:    svc.restarts,
			StartedAt:   svc.startedAt,
			StoppedAt:   svc.stoppedAt,
			LastError:   svc.lastError,
		})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (s *Supervisor) Status(name string) (ServiceStatus, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	svc, ok := s.services[name]
	if !ok {
		return ServiceStatus{}, false
	}
	return ServiceStatus{
		Name:        svc.spec.Name,
		Description: svc.spec.Description,
		State:       svc.state,
		Restarts:    svc.restarts,
		StartedAt:   svc.startedAt,
		StoppedAt:   svc.stoppedAt,
		LastError:   svc.lastError,
	}, true
}

func (s *Supervisor) runLoop(ctx context.Context, svc *managedService, done chan struct{}) {
	defer func() {
		s.mu.Lock()
		if svc.done == done {
			svc.cancel = nil
			svc.done = nil
		}
		if svc.state != StateFailed {
			svc.state = StateStopped
		}
		svc.stoppedAt = time.Now().UTC()
		s.mu.Unlock()
		close(done)
	}()

	backoff := svc.spec.InitialBackoff
	for {
		start := time.Now()
		s.mu.Lock()
		svc.state = StateRunning
		svc.startedAt = start
		s.mu.Unlock()

		err := executeService(ctx, svc.spec)
		ranFor := time.Since(start)

		if ctx.Err() != nil {
			s.logs.Log("info", svc.spec.Name, "stopped cleanly")
			return
		}

		shouldRestart := false
		switch svc.spec.Restart {
		case RestartAlways:
			shouldRestart = true
		case RestartOnFailure:
			shouldRestart = err != nil
		case RestartNever:
			shouldRestart = false
		}

		s.mu.Lock()
		if err != nil {
			svc.lastError = err.Error()
		} else {
			svc.lastError = ""
		}
		svc.stoppedAt = time.Now().UTC()
		if !shouldRestart {
			if err != nil {
				svc.state = StateFailed
				s.logs.Log("err", svc.spec.Name, "exited with error (no restart): %v", err)
			} else {
				svc.state = StateStopped
				s.logs.Log("info", svc.spec.Name, "completed")
			}
			s.mu.Unlock()
			return
		}
		svc.restarts++
		svc.state = StateBackoff
		s.mu.Unlock()

		if ranFor >= svc.spec.StableWindow {
			backoff = svc.spec.InitialBackoff
		}
		if err != nil {
			s.logs.Log("warn", svc.spec.Name, "exited after %s (%v); restarting in %s", ranFor.Truncate(time.Millisecond), err, backoff)
		} else {
			s.logs.Log("info", svc.spec.Name, "exited cleanly after %s; restarting in %s", ranFor.Truncate(time.Millisecond), backoff)
		}

		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		backoff *= 2
		if backoff > svc.spec.MaxBackoff {
			backoff = svc.spec.MaxBackoff
		}
	}
}

// panicError turns a recovered panic into an error that keeps the origin of
// the failure without flooding the log ring with a whole goroutine dump.
func panicError(recovered any) error {
	stack := debug.Stack()
	if len(stack) > 1536 {
		stack = stack[:1536]
	}
	return fmt.Errorf("panic: %v\n%s", recovered, stack)
}

// executeService runs one service. A panic inside it ends only that service,
// which the restart policy then handles; unrecovered, it would take down the
// whole process, and with it PID 1 and the watch.
func executeService(ctx context.Context, spec ServiceSpec) (err error) {
	if spec.Run != nil {
		defer func() {
			if r := recover(); r != nil {
				err = panicError(r)
			}
		}()
		return spec.Run(ctx)
	}
	cmd := exec.CommandContext(ctx, spec.Command[0], spec.Command[1:]...)
	return cmd.Run()
}
