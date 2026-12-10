//go:build linux

package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultInputDir      = "/dev/input"
	defaultSysInputDir   = "/sys/class/input"
	evdevEventSize       = 24
	defaultSwipeThreshPx = 24
	defaultLongPress     = 600 * time.Millisecond
)

// Linux evdev event types and codes (uapi/linux/input-event-codes.h).
const (
	evSyn uint16 = 0x00
	evKey uint16 = 0x01
	evRel uint16 = 0x02
	evAbs uint16 = 0x03

	synReport uint16 = 0x00

	keyEsc        uint16 = 1
	keyEnter      uint16 = 28
	keyHome       uint16 = 102
	keyPower      uint16 = 116
	keyBack       uint16 = 158
	btnTouch      uint16 = 330
	btnToolFinger uint16 = 325

	relHWheel      uint16 = 0x06
	relDial        uint16 = 0x07
	relWheel       uint16 = 0x08
	relWheelHiRes  uint16 = 0x0b
	relHWheelHiRes uint16 = 0x0c

	absX            uint16 = 0x00
	absY            uint16 = 0x01
	absMTPositionX  uint16 = 0x35
	absMTPositionY  uint16 = 0x36
	absMTTrackingID uint16 = 0x39
)

// RawInputEvent mirrors Linux struct input_event on 64-bit architectures (arm64/amd64).
type RawInputEvent struct {
	Sec   int64
	Usec  int64
	Type  uint16
	Code  uint16
	Value int32
}

func (e RawInputEvent) Timestamp() time.Time {
	return time.Unix(e.Sec, e.Usec*1000).UTC()
}

func encodeRawInputEvent(e RawInputEvent) [evdevEventSize]byte {
	var buf [evdevEventSize]byte
	binary.LittleEndian.PutUint64(buf[0:8], uint64(e.Sec))
	binary.LittleEndian.PutUint64(buf[8:16], uint64(e.Usec))
	binary.LittleEndian.PutUint16(buf[16:18], e.Type)
	binary.LittleEndian.PutUint16(buf[18:20], e.Code)
	binary.LittleEndian.PutUint32(buf[20:24], uint32(e.Value))
	return buf
}

func decodeRawInputEvent(buf []byte) (RawInputEvent, error) {
	if len(buf) < evdevEventSize {
		return RawInputEvent{}, io.ErrUnexpectedEOF
	}
	return RawInputEvent{
		Sec:   int64(binary.LittleEndian.Uint64(buf[0:8])),
		Usec:  int64(binary.LittleEndian.Uint64(buf[8:16])),
		Type:  binary.LittleEndian.Uint16(buf[16:18]),
		Code:  binary.LittleEndian.Uint16(buf[18:20]),
		Value: int32(binary.LittleEndian.Uint32(buf[20:24])),
	}, nil
}

// WatchInputKind categorizes high-level watch gestures and controls.
type WatchInputKind string

const (
	InputTap    WatchInputKind = "tap"
	InputSwipe  WatchInputKind = "swipe"
	InputCrown  WatchInputKind = "crown"
	InputButton WatchInputKind = "button"
)

// WatchInputEvent is a normalized smartwatch interaction event.
type WatchInputEvent struct {
	Kind      WatchInputKind `json:"kind"`
	Device    string         `json:"device,omitempty"`
	Timestamp time.Time      `json:"ts"`
	X         int32          `json:"x,omitempty"`
	Y         int32          `json:"y,omitempty"`
	DX        int32          `json:"dx,omitempty"`
	DY        int32          `json:"dy,omitempty"`
	Direction string         `json:"direction,omitempty"`
	Delta     int32          `json:"delta,omitempty"`
	Button    string         `json:"button,omitempty"`
	LongPress bool           `json:"long_press,omitempty"`
}

// InputDeviceInfo describes a discovered Linux evdev node.
type InputDeviceInfo struct {
	Path string `json:"path"`
	Name string `json:"name"`
}

func discoverInputDevices(devDir, sysDir string) []InputDeviceInfo {
	if devDir == "" {
		devDir = defaultInputDir
	}
	if sysDir == "" {
		sysDir = defaultSysInputDir
	}
	entries, err := os.ReadDir(devDir)
	if err != nil {
		return nil
	}
	var devices []InputDeviceInfo
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, "event") {
			continue
		}
		devName := readAttribute(filepath.Join(sysDir, name, "device"), "name")
		if devName == "" {
			devName = name
		}
		devices = append(devices, InputDeviceInfo{
			Path: filepath.Join(devDir, name),
			Name: devName,
		})
	}
	sort.Slice(devices, func(i, j int) bool { return devices[i].Path < devices[j].Path })
	return devices
}

// InputDecoder translates a stream of Linux evdev packets into high-level watch gestures.
type InputDecoder struct {
	deviceName    string
	swipeThreshPx int32
	longPress     time.Duration

	touchDown   bool
	touchActive bool
	startX      int32
	startY      int32
	curX        int32
	curY        int32
	hasX        bool
	hasY        bool

	hiResAccum int32
	btnDownAt  map[uint16]time.Time
}

func newInputDecoder(deviceName string) *InputDecoder {
	return &InputDecoder{
		deviceName:    deviceName,
		swipeThreshPx: defaultSwipeThreshPx,
		longPress:     defaultLongPress,
		btnDownAt:     make(map[uint16]time.Time),
	}
}

func (d *InputDecoder) Feed(raw RawInputEvent) []WatchInputEvent {
	ts := raw.Timestamp()
	if raw.Sec == 0 && raw.Usec == 0 {
		ts = time.Now().UTC()
	}
	switch raw.Type {
	case evAbs:
		switch raw.Code {
		case absX, absMTPositionX:
			d.curX = raw.Value
			if !d.hasX {
				d.startX = raw.Value
				d.hasX = true
			}
		case absY, absMTPositionY:
			d.curY = raw.Value
			if !d.hasY {
				d.startY = raw.Value
				d.hasY = true
			}
		case absMTTrackingID:
			if raw.Value >= 0 {
				d.touchDown = true
			} else {
				d.touchDown = false
			}
		}
	case evKey:
		if raw.Code == btnTouch || raw.Code == btnToolFinger {
			d.touchDown = raw.Value != 0
			return nil
		}
		btn := mapButtonCode(raw.Code)
		if btn == "" {
			return nil
		}
		if raw.Value == 1 {
			d.btnDownAt[raw.Code] = ts
		} else if raw.Value == 0 {
			downAt, ok := d.btnDownAt[raw.Code]
			delete(d.btnDownAt, raw.Code)
			long := ok && ts.Sub(downAt) >= d.longPress
			return []WatchInputEvent{{
				Kind:      InputButton,
				Device:    d.deviceName,
				Timestamp: ts,
				Button:    btn,
				LongPress: long,
			}}
		}
	case evRel:
		switch raw.Code {
		case relWheel, relHWheel, relDial:
			if raw.Value != 0 {
				return []WatchInputEvent{{
					Kind:      InputCrown,
					Device:    d.deviceName,
					Timestamp: ts,
					Delta:     raw.Value,
				}}
			}
		case relWheelHiRes, relHWheelHiRes:
			d.hiResAccum += raw.Value
			detents := d.hiResAccum / 120
			if detents != 0 {
				d.hiResAccum -= detents * 120
				return []WatchInputEvent{{
					Kind:      InputCrown,
					Device:    d.deviceName,
					Timestamp: ts,
					Delta:     detents,
				}}
			}
		}
	case evSyn:
		if raw.Code != synReport {
			return nil
		}
		if d.touchDown && !d.touchActive {
			d.touchActive = true
			if d.hasX {
				d.startX = d.curX
			}
			if d.hasY {
				d.startY = d.curY
			}
			return nil
		}
		if !d.touchDown && d.touchActive {
			d.touchActive = false
			ev := d.finishTouch(ts)
			d.hasX, d.hasY = false, false
			return []WatchInputEvent{ev}
		}
	}
	return nil
}

func (d *InputDecoder) finishTouch(ts time.Time) WatchInputEvent {
	dx := d.curX - d.startX
	dy := d.curY - d.startY
	absX := int32(math.Abs(float64(dx)))
	absY := int32(math.Abs(float64(dy)))
	if absX < d.swipeThreshPx && absY < d.swipeThreshPx {
		return WatchInputEvent{
			Kind:      InputTap,
			Device:    d.deviceName,
			Timestamp: ts,
			X:         d.curX,
			Y:         d.curY,
		}
	}
	dir := "right"
	if absX >= absY {
		if dx < 0 {
			dir = "left"
		}
	} else if dy < 0 {
		dir = "up"
	} else {
		dir = "down"
	}
	return WatchInputEvent{
		Kind:      InputSwipe,
		Device:    d.deviceName,
		Timestamp: ts,
		X:         d.curX,
		Y:         d.curY,
		DX:        dx,
		DY:        dy,
		Direction: dir,
	}
}

func mapButtonCode(code uint16) string {
	switch code {
	case keyPower:
		return "power"
	case keyHome, keyEnter:
		return "crown"
	case keyBack, keyEsc:
		return "side"
	default:
		return ""
	}
}

// InputManager monitors Linux evdev devices, dispatches normalized events, and wakes the power manager.
type InputManager struct {
	mu          sync.Mutex
	devDir      string
	sysDir      string
	power       *PowerManager
	logs        *RingLog
	handlers    []func(WatchInputEvent)
	recent      []WatchInputEvent
	recentLimit int
}

func newInputManager(devDir, sysDir string, power *PowerManager, logs *RingLog) *InputManager {
	if devDir == "" {
		devDir = defaultInputDir
	}
	if sysDir == "" {
		sysDir = defaultSysInputDir
	}
	return &InputManager{
		devDir:      devDir,
		sysDir:      sysDir,
		power:       power,
		logs:        logs,
		recentLimit: 32,
	}
}

func (m *InputManager) OnEvent(fn func(WatchInputEvent)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.handlers = append(m.handlers, fn)
}

func (m *InputManager) Recent() []WatchInputEvent {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]WatchInputEvent, len(m.recent))
	copy(out, m.recent)
	return out
}

func (m *InputManager) Devices() []InputDeviceInfo {
	return discoverInputDevices(m.devDir, m.sysDir)
}

func (m *InputManager) Emit(ev WatchInputEvent) {
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now().UTC()
	}
	if m.power != nil {
		m.power.NotifyActivity("input:" + string(ev.Kind))
	}
	m.mu.Lock()
	if len(m.recent) >= m.recentLimit {
		copy(m.recent, m.recent[1:])
		m.recent[len(m.recent)-1] = ev
	} else {
		m.recent = append(m.recent, ev)
	}
	handlers := append([]func(WatchInputEvent){}, m.handlers...)
	m.mu.Unlock()

	if m.logs != nil {
		m.logs.Log("info", "input", "%s dev=%s dir=%s delta=%d btn=%s long=%v pos=(%d,%d)",
			ev.Kind, ev.Device, ev.Direction, ev.Delta, ev.Button, ev.LongPress, ev.X, ev.Y)
	}
	for _, fn := range handlers {
		fn(ev)
	}
}

// ReadStream decodes Linux evdev events from an io.Reader until EOF or ctx cancellation.
func (m *InputManager) ReadStream(ctx context.Context, deviceName string, r io.Reader) error {
	dec := newInputDecoder(deviceName)
	buf := make([]byte, evdevEventSize)
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if _, err := io.ReadFull(r, buf); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return nil
			}
			return err
		}
		raw, err := decodeRawInputEvent(buf)
		if err != nil {
			return err
		}
		for _, ev := range dec.Feed(raw) {
			m.Emit(ev)
		}
	}
}

// inputRescanInterval is how often Run looks for evdev nodes that appeared
// after boot (vendor touch, crown and key drivers are loaded later by the
// autostart bring-up or from the console).
const inputRescanInterval = 2 * time.Second

func (m *InputManager) Run(ctx context.Context) error {
	var wg sync.WaitGroup
	defer wg.Wait()
	watching := make(map[string]bool)
	warned := make(map[string]bool)
	idleLogged := false
	ticker := time.NewTicker(inputRescanInterval)
	defer ticker.Stop()
	for {
		for _, dev := range m.Devices() {
			if watching[dev.Path] {
				continue
			}
			f, err := os.Open(dev.Path)
			if err != nil {
				if m.logs != nil && !warned[dev.Path] {
					m.logs.Log("warn", "input", "cannot open %s (%s): %v", dev.Path, dev.Name, err)
				}
				warned[dev.Path] = true
				continue
			}
			watching[dev.Path] = true
			if m.logs != nil {
				m.logs.Log("info", "input", "watching %s (%s)", dev.Path, dev.Name)
			}
			wg.Add(1)
			go func(file *os.File, info InputDeviceInfo) {
				defer wg.Done()
				go func() {
					<-ctx.Done()
					_ = file.Close()
				}()
				_ = m.ReadStream(ctx, info.Name, file)
				_ = file.Close()
			}(f, dev)
		}
		if len(watching) == 0 && !idleLogged && m.logs != nil {
			m.logs.Log("info", "input", "no evdev nodes under %s yet; standing by for virtual events and hotplug", m.devDir)
			idleLogged = true
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func runInputCommand(out io.Writer, args []string, rt *osRuntime) error {
	if rt == nil || rt.input == nil {
		return errors.New("input manager unavailable")
	}
	if len(args) == 0 || (len(args) == 1 && args[0] == "devices") {
		devs := rt.input.Devices()
		if len(devs) == 0 {
			fmt.Fprintln(out, "No evdev input devices detected.")
			return nil
		}
		for _, d := range devs {
			fmt.Fprintf(out, "%s  %s\n", d.Path, d.Name)
		}
		return nil
	}
	switch args[0] {
	case "recent":
		recent := rt.input.Recent()
		if len(recent) == 0 {
			fmt.Fprintln(out, "No input events recorded.")
			return nil
		}
		for _, ev := range recent {
			fmt.Fprintf(out, "%s %s dev=%s pos=(%d,%d) dir=%s delta=%d btn=%s long=%v\n",
				ev.Timestamp.Format(time.RFC3339), ev.Kind, ev.Device, ev.X, ev.Y, ev.Direction, ev.Delta, ev.Button, ev.LongPress)
		}
		return nil
	case "inject":
		if len(args) < 2 {
			return errors.New("usage: input inject tap <x> <y> | swipe <up|down|left|right> | crown <delta> | button <power|crown|side> [long]")
		}
		switch args[1] {
		case "tap":
			if len(args) != 4 {
				return errors.New("usage: input inject tap <x> <y>")
			}
			x, err1 := strconv.Atoi(args[2])
			y, err2 := strconv.Atoi(args[3])
			if err1 != nil || err2 != nil {
				return errors.New("tap coordinates must be integers")
			}
			rt.input.Emit(WatchInputEvent{Kind: InputTap, Device: "virtual", X: int32(x), Y: int32(y)})
			fmt.Fprintf(out, "Injected tap (%d,%d)\n", x, y)
			return nil
		case "swipe":
			if len(args) != 3 {
				return errors.New("usage: input inject swipe <up|down|left|right>")
			}
			dir := args[2]
			if dir != "up" && dir != "down" && dir != "left" && dir != "right" {
				return errors.New("swipe direction must be up, down, left, or right")
			}
			rt.input.Emit(WatchInputEvent{Kind: InputSwipe, Device: "virtual", Direction: dir})
			fmt.Fprintf(out, "Injected swipe %s\n", dir)
			return nil
		case "crown":
			if len(args) != 3 {
				return errors.New("usage: input inject crown <delta>")
			}
			delta, err := strconv.Atoi(args[2])
			if err != nil || delta == 0 {
				return errors.New("crown delta must be a non-zero integer")
			}
			rt.input.Emit(WatchInputEvent{Kind: InputCrown, Device: "virtual", Delta: int32(delta)})
			fmt.Fprintf(out, "Injected crown %+d\n", delta)
			return nil
		case "button":
			if len(args) < 3 || len(args) > 4 {
				return errors.New("usage: input inject button <power|crown|side> [long]")
			}
			long := len(args) == 4 && args[3] == "long"
			if len(args) == 4 && !long {
				return errors.New("usage: input inject button <power|crown|side> [long]")
			}
			rt.input.Emit(WatchInputEvent{Kind: InputButton, Device: "virtual", Button: args[2], LongPress: long})
			fmt.Fprintf(out, "Injected button %s (long=%v)\n", args[2], long)
			return nil
		default:
			return errors.New("usage: input inject tap|swipe|crown|button ...")
		}
	default:
		return errors.New("usage: input devices | recent | inject ...")
	}
}
