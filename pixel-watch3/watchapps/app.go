package watchapps

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
)

const (
	startLimit   = 5 * time.Second        // compiled and sb_start done by then
	callLimit    = 500 * time.Millisecond // one event or one frame
	framePeriod  = 33 * time.Millisecond  // 30 frames a second at most
	minTimer     = 16 * time.Millisecond
	saveEvery    = 5 * time.Second
	vibrateEvery = 100 * time.Millisecond
	eventQueue   = 64
)

// Event is something that happened to the app.
type Event struct{ Kind, A, B int32 }

// App is a running app. It has its own goroutine: a slow app never holds the
// watch's screen, which keeps showing its last frame.
type App struct {
	Manifest *Manifest

	host    Host
	kv      *Store
	started time.Time
	events  chan Event
	cancel  context.CancelFunc
	done    chan struct{}
	changed func() // a new frame is there, or the app ended

	frame atomic.Pointer[[]Op]
	mu    sync.Mutex
	err   error

	// What follows belongs to the app's goroutine.
	ops       []Op
	drawing   bool
	frameText int
	framePix  int
	paint     float64
	logs      int
	redraw    bool
	leaving   bool
	paused    bool
	timerAt   time.Time
	lastBuzz  time.Time
}

// Start runs a packed app that passed Check. changed is called from the app's
// goroutine after every new frame and once when the app ends.
func Start(wasm []byte, host Host, kv *Store, changed func()) (*App, error) {
	m, err := ManifestOf(wasm)
	if err == nil {
		err = checkShape(wasm) // Check did it at install; the watch may hold apps from before
	}
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	a := &App{Manifest: m, host: host, kv: kv, started: time.Now(), events: make(chan Event, eventQueue),
		cancel: cancel, done: make(chan struct{}), changed: changed}
	go a.run(ctx, wasm)
	return a, nil
}

// Frame is the last complete frame; nil until there is one. Do not change it.
func (a *App) Frame() []Op {
	if f := a.frame.Load(); f != nil {
		return *f
	}
	return nil
}

// Err is why the app ended, nil while it runs or when it left by itself.
func (a *App) Err() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.err
}

// Ended says whether the app has stopped.
func (a *App) Ended() bool {
	select {
	case <-a.done:
		return true
	default:
		return false
	}
}

// Send passes an event on. An app that cannot keep up loses some of them.
func (a *App) Send(ev Event) bool {
	select {
	case a.events <- ev:
		return true
	default:
		return false
	}
}

// Close tells the app to finish and waits for its storage to be saved.
func (a *App) Close() {
	a.Send(Event{Kind: evClose})
	select {
	case <-a.done:
	case <-time.After(2 * callLimit):
		a.cancel()
		<-a.done
	}
}

const evClose = -1 // internal: pause, then end

func (a *App) uptime() int64 { return time.Since(a.started).Milliseconds() }

func (a *App) setTimer(ms int32) {
	if ms <= 0 {
		a.timerAt = time.Time{}
		return
	}
	a.timerAt = time.Now().Add(max(time.Duration(ms)*time.Millisecond, minTimer))
}

func (a *App) vibrate(kind int) {
	if now := time.Now(); !a.paused && now.Sub(a.lastBuzz) >= vibrateEvery {
		a.lastBuzz = now
		a.host.Vibrate(kind)
	}
}

func (a *App) add(op Op) {
	if !a.drawing {
		stop("drawing is only possible inside sb_frame()")
	}
	if len(a.ops) >= maxOps {
		stop("more than %d drawing commands in one frame", maxOps)
	}
	if a.paint += op.cost(); a.paint > maxPaint*ScreenUnits*ScreenUnits {
		stop("a frame paints more than %d times the screen", maxPaint)
	}
	if op.Kind == OpClear {
		a.ops = a.ops[:0] // nothing under it can be seen
	}
	a.ops = append(a.ops, op)
}

func (a *App) run(ctx context.Context, wasm []byte) {
	err := a.loop(ctx, wasm)
	if e := a.kv.Save(); err == nil {
		err = e
	}
	a.mu.Lock()
	a.err = err
	a.mu.Unlock()
	a.cancel()
	close(a.done)
	if a.changed != nil {
		a.changed()
	}
}

func (a *App) loop(ctx context.Context, wasm []byte) error {
	// Compiled elsewhere first: what compiling costs is known before PID 1 pays it.
	if err := trial(ctx, wasm); err != nil {
		if ctx.Err() != nil {
			return nil // closed by the watch
		}
		return err
	}
	// The context closes the module even in the middle of an endless loop.
	rt := wazero.NewRuntimeWithConfig(ctx, runtimeConfig())
	defer rt.Close(context.Background())
	b := rt.NewHostModuleBuilder(hostModule)
	for _, h := range hostFuncs {
		if h.perm != "" && !a.Manifest.Has(h.perm) {
			continue // not even there: Check refuses such an app too
		}
		call := h.call
		b = b.NewFunctionBuilder().WithGoModuleFunction(api.GoModuleFunc(func(_ context.Context, mod api.Module, s []uint64) {
			call(a, mod.Memory(), s)
		}), h.params, h.results).Export(h.name)
	}
	if _, err := b.Instantiate(ctx); err != nil {
		return err
	}
	startCtx, cancel := context.WithTimeout(ctx, startLimit)
	defer cancel()
	// _initialize is how C and Rust modules run their constructors.
	mod, err := rt.InstantiateWithConfig(startCtx, wasm, wazero.NewModuleConfig().WithName("app").WithStartFunctions("_initialize"))
	if err != nil {
		return a.explain(startCtx, err)
	}
	if err := a.call(ctx, mod, startLimit, "sb_start"); err != nil {
		return err
	}
	a.redraw = true
	var lastFrame, lastSave time.Time
	wake := time.NewTimer(0)
	defer wake.Stop()
	for {
		if a.leaving {
			_ = a.call(ctx, mod, callLimit, "sb_event", EvPause, 0, 0)
			return nil
		}
		now := time.Now()
		if a.redraw && !a.paused && now.Sub(lastFrame) >= framePeriod {
			lastFrame = now
			if err := a.drawFrame(ctx, mod); err != nil {
				return err
			}
			continue
		}
		if now.Sub(lastSave) >= saveEvery {
			lastSave = now
			if err := a.kv.Save(); err != nil {
				return err
			}
		}
		wait := time.Hour
		if a.redraw && !a.paused {
			wait = framePeriod - now.Sub(lastFrame)
		}
		if !a.timerAt.IsZero() && !a.paused {
			wait = min(wait, a.timerAt.Sub(now))
		}
		if a.kv.Dirty() {
			wait = min(wait, saveEvery-now.Sub(lastSave))
		}
		wake.Reset(max(wait, 0))
		select {
		case <-ctx.Done():
			return nil
		case ev := <-a.events:
			switch ev.Kind {
			case evClose:
				a.leaving = true
				continue
			case EvPause:
				a.paused = true
			case EvResume:
				a.paused, a.redraw = false, true
			}
			if err := a.call(ctx, mod, callLimit, "sb_event", uint64(uint32(ev.Kind)), uint64(uint32(ev.A)), uint64(uint32(ev.B))); err != nil {
				return err
			}
			if ev.Kind == EvPause {
				if err := a.kv.Save(); err != nil {
					return err
				}
			}
		case <-wake.C:
			if !a.paused && !a.timerAt.IsZero() && !time.Now().Before(a.timerAt) {
				a.timerAt = time.Time{}
				if err := a.call(ctx, mod, callLimit, "sb_event", EvTimer, 0, 0); err != nil {
					return err
				}
			}
		}
	}
}

func (a *App) drawFrame(ctx context.Context, mod api.Module) error {
	a.ops, a.frameText, a.framePix, a.paint, a.redraw, a.drawing = make([]Op, 0, 64), 0, 0, 0, false, true
	err := a.call(ctx, mod, callLimit, "sb_frame")
	a.drawing = false
	if err != nil {
		return err
	}
	ops := a.ops
	a.frame.Store(&ops)
	if a.changed != nil {
		a.changed()
	}
	return nil
}

func (a *App) call(ctx context.Context, mod api.Module, limit time.Duration, name string, args ...uint64) error {
	f := mod.ExportedFunction(name)
	if f == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	if _, err := f.Call(ctx, args...); err != nil {
		return a.explain(ctx, err)
	}
	return nil
}

// ErrSlow ends an app that keeps the processor for too long.
var ErrSlow = errors.New("the app did not answer in time")

func (a *App) explain(ctx context.Context, err error) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return ErrSlow
	}
	if ctx.Err() != nil {
		return nil // closed by the watch
	}
	return fmt.Errorf("the app crashed: %w", err)
}
