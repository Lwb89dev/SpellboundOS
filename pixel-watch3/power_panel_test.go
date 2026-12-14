package main

import (
	"sync"
	"testing"
	"time"
)

// fakePanel is what main.go's state callback drives: the panel is blank
// whenever the last callback said the screen is off.
type fakePanel struct {
	mu    sync.Mutex
	blank bool
	sets  int
}

func (p *fakePanel) follow(_, to PowerState) {
	p.mu.Lock()
	p.blank = to == PowerOff || to == PowerSuspended
	p.sets++
	p.mu.Unlock()
}

func (p *fakePanel) dark() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.blank
}

func (p *fakePanel) force(blank bool) {
	p.mu.Lock()
	p.blank = blank
	p.mu.Unlock()
}

// A button that lands right after the resume has looked at the state but before
// the resume has told the panel left the screen black with the state "active":
// the late callback of the resume blanked the panel after the button had lit it
// (and the button, which woke the screen, was not given to the UI either). The
// panel must follow the state as it is when the callback runs.
func TestButtonRightAfterResumeLeavesPanelLit(t *testing.T) {
	psDir, blDir := makeFakeSysfsPower(t, "80", "Discharging", "0")
	pm := newPowerManager(defaultPowerConfig(), psDir, blDir, wakingBackend{}, nil)
	panel := &fakePanel{}
	pm.SetOnStateChange(panel.follow)
	// The resume hook runs after the resume has settled the state and before it
	// reports it: where an input goroutine can slip in.
	pm.SetSleepHooks(func() {}, func(time.Duration, string) { pm.NotifyActivity("input:button") })
	if err := pm.SuspendNow(false); err != nil {
		t.Fatal(err)
	}
	snap := pm.Snapshot()
	if snap.State != PowerActive || snap.BrightnessPct == 0 {
		t.Fatalf("button press lost: %+v", snap)
	}
	if panel.dark() {
		t.Fatal("the panel stayed blank although the screen is active")
	}
}

// Activity that arrives between the decision to sleep and the sleep itself
// keeps the watch awake: the old code slept anyway, lit the screen for an
// instant and left the press unanswered.
func TestActivityBeforeSleepCancelsIt(t *testing.T) {
	psDir, blDir := makeFakeSysfsPower(t, "80", "Discharging", "0")
	slept := 0
	pm := newPowerManager(defaultPowerConfig(), psDir, blDir, wakingBackend{func() { slept++ }}, nil)
	panel := &fakePanel{}
	pm.SetOnStateChange(panel.follow)
	pm.SetSleepHooks(func() {}, nil)

	pm.mu.Lock()
	decided := pm.activitySeq
	pm.mu.Unlock()
	pm.NotifyActivity("input:button") // the press lands after the decision
	if err := pm.suspendIfStill(decided); err != nil {
		t.Fatal(err)
	}
	if slept != 0 {
		t.Fatal("the watch went to sleep over a button press")
	}
	if snap := pm.Snapshot(); snap.State != PowerActive || snap.SuspendCount != 0 || panel.dark() {
		t.Fatalf("snapshot=%+v dark=%v", snap, panel.dark())
	}
	// With no activity since the decision it sleeps as before.
	pm.mu.Lock()
	decided = pm.activitySeq
	pm.mu.Unlock()
	if err := pm.suspendIfStill(decided); err != nil {
		t.Fatal(err)
	}
	if slept != 1 {
		t.Fatalf("slept %d times", slept)
	}
}

// A panel that does not match the screen state (a failed unblank or blank, a
// callback that arrived late) is put right at the next step.
func TestStepLightsADarkPanelOfAnActiveScreen(t *testing.T) {
	psDir, blDir := makeFakeSysfsPower(t, "80", "Discharging", "0")
	pm := newPowerManager(defaultPowerConfig(), psDir, blDir, wakingBackend{}, nil)
	panel := &fakePanel{}
	pm.SetOnStateChange(panel.follow)
	pm.SetPanelProbe(panel.dark)

	panel.force(true)
	if err := pm.Step(); err != nil {
		t.Fatal(err)
	}
	if panel.dark() {
		t.Fatal("the panel stayed dark under an active screen")
	}
	if got := pm.Snapshot().PanelFixes; got != 1 {
		t.Fatalf("PanelFixes = %d, want 1", got)
	}
	// A dark panel under a dark screen is right and must not be touched.
	pm.mu.Lock()
	pm.state = PowerOff
	pm.mu.Unlock()
	panel.force(true)
	sets := panel.sets
	if err := pm.Step(); err != nil {
		t.Fatal(err)
	}
	if !panel.dark() || panel.sets != sets {
		t.Fatal("a dark panel under a dark screen was touched")
	}
	// A lit panel under a dark screen (a blank that was refused) is blanked.
	panel.force(false)
	if err := pm.Step(); err != nil {
		t.Fatal(err)
	}
	if !panel.dark() {
		t.Fatal("a lit panel under a dark screen stayed lit")
	}
	if got := pm.Snapshot().PanelFixes; got != 2 {
		t.Fatalf("PanelFixes = %d, want 2", got)
	}
}
