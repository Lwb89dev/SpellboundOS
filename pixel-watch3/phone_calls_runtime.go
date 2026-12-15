//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
)

// Starting and stopping Bluetooth Classic with the "Calls on the watch"
// setting, and its console command.

var classicCtl struct {
	mu     sync.Mutex
	cancel context.CancelFunc
	c      *btClassic
}

// currentClassic is the running classic host, or nil.
func currentClassic() *btClassic {
	classicCtl.mu.Lock()
	defer classicCtl.mu.Unlock()
	return classicCtl.c
}

// applyPhoneCalls starts or stops the classic host to match the setting.
func (rt *osRuntime) applyPhoneCalls() {
	if rt == nil || rt.store == nil {
		return
	}

	want := rt.store.Config().PhoneCalls
	srv := rt.ble.Load()
	classicCtl.mu.Lock()
	defer classicCtl.mu.Unlock()
	switch {
	case want && srv != nil && classicCtl.c == nil:
		parent := rt.rootCtx
		if parent == nil {
			parent = context.Background()
		}
		ctx, cancel := context.WithCancel(parent)
		classicCtl.cancel = cancel
		classicCtl.c = srv.StartClassic(ctx, defaultStateDir, "SB Watch", phoneCalls, rt.classicUI())
	case !want && classicCtl.c != nil:
		classicCtl.c.Shutdown()
		classicCtl.cancel()
		classicCtl.c, classicCtl.cancel = nil, nil
		phoneCalls.classic.Store(nil)
		phoneCalls.hfpConnected(false)
	}
}

// requestCallsPairing answers the app's "pair for calls". Asking for it is
// asking for calls on the watch, so it also turns the setting on. The host is
// started outside the BLE receive path, which it needs for its own commands.
func (rt *osRuntime) requestCallsPairing() bool {
	if c := currentClassic(); c != nil {
		c.StartPairing()
		return true
	}
	if rt.store == nil || rt.ui == nil || rt.ble.Load() == nil {
		return false
	}
	go func() {
		rt.ui.setConfig(func(c *OSConfig) { c.PhoneCalls = true }, nil)
		rt.applyPhoneCalls()
		if c := currentClassic(); c != nil {
			c.StartPairing()
		}
	}()
	return true
}

// classicUI connects the host to the screen.
func (rt *osRuntime) classicUI() btUI {
	return btUI{
		confirmPairing: func(number uint32, answer func(bool)) {
			if rt.power != nil {
				rt.power.NotifyActivity("pairing")
			}
			if rt.haptics != nil {
				_ = rt.haptics.Play(HapticTick, 0)
			}
			if rt.ui == nil {
				answer(false)
				return
			}
			rt.ui.showCallsPairing(number, answer)
		},
		paired: func(ok bool) {
			if rt.ui != nil {
				rt.ui.callsPaired(ok)
			}
		},
		changed: func() {
			if rt.ui != nil {
				rt.ui.Invalidate()
			}
		},
	}
}

// runCallsCommand is the console's "calls" command.
func runCallsCommand(out io.Writer, rt *osRuntime, args []string) error {
	usage := errors.New("usage: calls status | on | off | pair | forget | answer | hangup | audio watch|phone")
	if len(args) == 0 {
		args = []string{"status"}
	}
	set := func(on bool) error {
		if rt == nil || rt.store == nil {
			return errors.New("no settings store")
		}
		if _, err := rt.store.UpdateConfig(func(c *OSConfig) error { c.PhoneCalls = on; return nil }); err != nil {
			return err
		}
		rt.applyPhoneCalls()
		return nil
	}
	c := currentClassic()
	switch args[0] {
	case "status":
		if c == nil {
			fmt.Fprintln(out, "calls on the watch: off")
			return nil
		}
		st := c.Status()
		v := phoneCalls.View()
		fmt.Fprintf(out, "calls on the watch: on (ready=%v)\npaired phone: %s\npairing window: %v\nlink: %v, hands-free: %v\ncall: %s %s %s, voice on watch: %v, muted: %v, level %d\n",
			st.Ready, nonEmpty(st.Paired, "none"), st.Pairing, st.Connected, st.HFP, v.State, v.Name, v.Number, v.Audio, v.Muted, v.Level)
		return nil
	case "on":
		return set(true)
	case "off":
		return set(false)
	}
	if c == nil {
		return errors.New("calls on the watch are off (calls on)")
	}
	switch args[0] {
	case "pair":
		c.StartPairing()
		fmt.Fprintln(out, "discoverable for 3 minutes: pair from the phone's Bluetooth settings or the app")
	case "forget":
		c.Forget()
	case "answer":
		if !phoneCalls.Answer() {
			return errors.New("no hands-free connection")
		}
	case "hangup":
		if !phoneCalls.Hangup() {
			return errors.New("no hands-free connection")
		}
	case "audio":
		if len(args) != 2 || (args[1] != "watch" && args[1] != "phone") {
			return usage
		}
		phoneCalls.MoveAudio(args[1] == "watch")
	default:
		return usage
	}
	return nil
}
