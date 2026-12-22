package watchapps

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"unicode/utf8"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
)

// hostModule is the only module an app may import: no WASI, so there are no
// files, no sockets, no environment and no clock but the ones below.
const hostModule = "spellbound"

// ScreenUnits is the side of the square that apps draw in. The disc touches
// its sides; the watch scales it to the panel, so 41 mm and 45 mm look alike.
const ScreenUnits = 456

// Event kinds passed to sb_event(kind, a, b).
const (
	EvTap       = 1 // a, b: where
	EvLongPress = 2 // a, b: where
	EvDrag      = 3 // a, b: how far the finger moved since the last one
	EvDragEnd   = 4 // a, b: speed in units per second
	EvCrown     = 5 // a: units scrolled, positive = towards the end of a list
	EvTimer     = 6 // the timer set with timer()
	EvPause         = 7 // the screen went dark or the app is closing: storage is saved after this
	EvResume        = 8 // the screen is on again
	EvWorkoutUpdate = 9 // fresh live workout telemetry arrived from the paired phone
)

// WorkoutSnapshot holds live phone-companion workout stats (Kratos / RUNSTR).
// Contains only workout telemetry — never body profile metrics or GPS coordinates.
type WorkoutSnapshot struct {
	Flags        uint32 // bit0=active, bit1=paused, bit2=imperial, bit3=runstr, bit4=has_hr
	Sport        uint32
	DurationSec  uint32
	DistanceM    uint32
	AvgSpeedX100 uint32
	CurSpeedX100 uint32
	CaloriesKcal uint32
	ElevGainM    uint32
	PaceSecKm    uint32
	HRBPM        uint32
}

const workoutSnapshotBytes = 40

// OpKind is a drawing command.
type OpKind uint8

const (
	OpClear OpKind = iota
	OpRect
	OpCircle
	OpRing
	OpLine
	OpText
	OpImage
)

// Text style bits: weight, alignment, digits of equal width.
const (
	StyleWeight  = 3
	StyleCenter  = 1 << 2
	StyleRight   = 2 << 2
	StyleTabular = 1 << 4
)

// Op is one drawing command in screen units. Color is 0xRRGGBBAA.
type Op struct {
	Kind  OpKind
	V     [6]float32
	Color uint32
	Text  string
	Size  uint16
	Style uint8
	Pix   []byte // RGBA, W×H
	W, H  int
}

const (
	maxOps         = 4000
	maxCoord       = 2000 // a command with anything larger is dropped: far off the screen
	maxPaint       = 16   // screens' worth of pixels one frame may paint
	maxFrameText   = 32 << 10
	maxFramePixels = 2 * ScreenUnits * ScreenUnits
	maxTextBytes   = 2 << 10
	maxLogBytes    = 200
)

// Host is the part of the watch an app can reach.
type Host interface {
	NowMillis() int64
	UTCOffsetMinutes() int
	Language() string // two letters
	Accent() uint32   // 0xRRGGBBAA
	Battery() int     // percent, -1 if unknown
	Steps() int       // today, -1 if unknown
	HeartRate() int   // beats per minute of the last valid measurement, -1 if none
	Vibrate(kind int)
	StayLit(seconds int) // keep the screen on for that long from now
	TextWidth(size, style int, text string) float32
	Log(text string)
	Random(b []byte)
	// API level 2 (permission "workout_link"):
	// WorkoutStats returns (snapshot, status) where status is 1=active/fresh, 0=idle/connected, -1=disconnected/stale.
	WorkoutStats() (WorkoutSnapshot, int)
	// SendWorkoutCmd sends a control command (1=pause, 2=resume, 3=lap, 4=stop) to the phone workout app.
	SendWorkoutCmd(cmd int) bool
}

// cost estimates how many pixels painting op takes, so that an app cannot hold
// the watch's own screen loop by painting the disc a thousand times.
func (op *Op) cost() float64 {
	on := func(lo, hi float32) float64 {
		return math.Max(0, math.Min(float64(hi), ScreenUnits)-math.Max(float64(lo), 0))
	}
	v := op.V
	switch op.Kind {
	case OpRect:
		return on(v[0], v[0]+v[2])*on(v[1], v[1]+v[3]) + 4*math.Pow(math.Max(0, math.Min(float64(v[4]), float64(min(v[2], v[3]))/2)), 2)
	case OpCircle, OpRing:
		return on(v[0]-v[2], v[0]+v[2]) * on(v[1]-v[2], v[1]+v[2])
	case OpLine:
		w := v[4]/2 + 1
		return on(min(v[0], v[2])-w, max(v[0], v[2])+w) * on(min(v[1], v[3])-w, max(v[1], v[3])+w)
	case OpText:
		return float64(op.Size) * float64(op.Size) * float64(len(op.Text)) / 2
	case OpImage:
		return float64(op.W * op.H)
	}
	return 0
}

type stack = []uint64

func f32s(s stack, n int) (v [6]float32, ok bool) {
	for i := 0; i < n; i++ {
		v[i] = api.DecodeF32(s[i])
		if f := float64(v[i]); math.IsNaN(f) || math.Abs(f) > maxCoord {
			return v, false
		}
	}
	return v, true
}

// hostFunc is one function of the API. Every one runs on the app's goroutine.
type hostFunc struct {
	name    string
	params  []api.ValueType
	results []api.ValueType
	perm    Permission // "" = always allowed
	call    func(a *App, mem api.Memory, s stack)
}

const (
	i32 = api.ValueTypeI32
	i64 = api.ValueTypeI64
	f32 = api.ValueTypeF32
)

func types(t ...api.ValueType) []api.ValueType { return t }

// stop ends the app from inside a host call: wazero turns it into an error.
func stop(format string, args ...any) { panic(fmt.Errorf(format, args...)) }

func guestBytes(mem api.Memory, ptr, n uint64, limit uint32) []byte {
	p, l := uint32(ptr), uint32(n)
	if l > limit {
		stop("the app passed %d bytes, the limit is %d", l, limit)
	}
	b, ok := mem.Read(p, l)
	if !ok {
		stop("the app passed an address outside its memory")
	}
	return b
}

func guestText(mem api.Memory, ptr, n uint64, limit uint32) string {
	b := guestBytes(mem, ptr, n, limit)
	if !utf8.Valid(b) {
		stop("the app passed text that is not UTF-8")
	}
	return string(b)
}

func draw(kind OpKind, floats int) func(*App, api.Memory, stack) {
	return func(a *App, _ api.Memory, s stack) {
		if v, ok := f32s(s, floats); ok {
			a.add(Op{Kind: kind, V: v, Color: uint32(s[floats])})
		}
	}
}

func getter(f func(a *App) int32) func(*App, api.Memory, stack) {
	return func(a *App, _ api.Memory, s stack) { s[0] = api.EncodeI32(f(a)) }
}

var hostFuncs = []hostFunc{
	{"clear", types(i32), nil, "", draw(OpClear, 0)},
	{"rect", types(f32, f32, f32, f32, f32, i32), nil, "", draw(OpRect, 5)},
	{"circle", types(f32, f32, f32, i32), nil, "", draw(OpCircle, 3)},
	{"ring", types(f32, f32, f32, f32, f32, f32, i32), nil, "", draw(OpRing, 6)},
	{"line", types(f32, f32, f32, f32, f32, i32), nil, "", draw(OpLine, 5)},
	{"text", types(f32, f32, i32, i32, i32, i32, i32), nil, "", func(a *App, mem api.Memory, s stack) {
		v, ok := f32s(s, 2)
		t := guestText(mem, s[2], s[3], maxTextBytes)
		if a.frameText += len(t); a.frameText > maxFrameText {
			stop("too much text in one frame")
		}
		if size := int32(s[4]); ok && size >= 8 && size <= 200 {
			a.add(Op{Kind: OpText, V: v, Text: t, Size: uint16(size), Style: uint8(s[5]), Color: uint32(s[6])})
		}
	}},
	{"text_width", types(i32, i32, i32, i32), types(f32), "", func(a *App, mem api.Memory, s stack) {
		t, size := guestText(mem, s[0], s[1], maxTextBytes), int32(s[2])
		w := float32(0)
		if size >= 8 && size <= 200 {
			w = a.host.TextWidth(int(size), int(uint8(s[3])), t)
		}
		s[0] = api.EncodeF32(w)
	}},
	{"image", types(f32, f32, i32, i32, i32), nil, "", func(a *App, mem api.Memory, s stack) {
		v, ok := f32s(s, 2)
		w, h := int(uint32(s[3])), int(uint32(s[4]))
		if w < 1 || h < 1 || w > ScreenUnits || h > ScreenUnits {
			stop("an image must be 1 to %d pixels a side", ScreenUnits)
		}
		if a.framePix += w * h; a.framePix > maxFramePixels {
			stop("too many image pixels in one frame")
		}
		pix := append([]byte(nil), guestBytes(mem, s[2], uint64(w*h*4), maxFramePixels*4)...)
		if ok {
			a.add(Op{Kind: OpImage, V: v, Pix: pix, W: w, H: h})
		}
	}},
	{"redraw", nil, nil, "", func(a *App, _ api.Memory, _ stack) { a.redraw = true }},
	{"timer", types(i32), nil, "", func(a *App, _ api.Memory, s stack) { a.setTimer(int32(s[0])) }},
	{"exit", nil, nil, "", func(a *App, _ api.Memory, _ stack) { a.leaving = true }},

	{"now", nil, types(i64), "", func(a *App, _ api.Memory, s stack) { s[0] = uint64(a.host.NowMillis()) }},
	{"uptime", nil, types(i64), "", func(a *App, _ api.Memory, s stack) { s[0] = uint64(a.uptime()) }},
	{"utc_offset", nil, types(i32), "", getter(func(a *App) int32 { return int32(a.host.UTCOffsetMinutes()) })},
	{"lang", nil, types(i32), "", getter(func(a *App) int32 {
		l := a.host.Language()
		if len(l) != 2 {
			l = "en"
		}
		return int32(l[0])<<8 | int32(l[1])
	})},
	{"accent", nil, types(i32), "", getter(func(a *App) int32 { return int32(a.host.Accent()) })},
	{"battery", nil, types(i32), "", getter(func(a *App) int32 { return int32(a.host.Battery()) })},
	{"random", types(i32, i32), nil, "", func(a *App, mem api.Memory, s stack) {
		a.host.Random(guestBytes(mem, s[0], s[1], 4096))
	}},
	{"log", types(i32, i32), nil, "", func(a *App, mem api.Memory, s stack) {
		if t := guestText(mem, s[0], s[1], maxTextBytes); a.logs < 100 { // an app cannot flood the system log
			a.logs++
			a.host.Log(t[:min(len(t), maxLogBytes)])
		}
	}},

	{"kv_get", types(i32, i32, i32, i32), types(i32), "", func(a *App, mem api.Memory, s stack) {
		v, ok := a.kv.Get(guestText(mem, s[0], s[1], maxKeyBytes))
		if !ok {
			s[0] = api.EncodeI32(-1)
			return
		}
		// The length of the value; it is written only when it fits.
		if uint32(len(v)) <= uint32(s[3]) && !mem.Write(uint32(s[2]), v) {
			stop("the app passed an address outside its memory")
		}
		s[0] = api.EncodeI32(int32(len(v)))
	}},
	{"kv_set", types(i32, i32, i32, i32), types(i32), "", func(a *App, mem api.Memory, s stack) {
		key := guestText(mem, s[0], s[1], maxKeyBytes)
		ok := a.kv.Set(key, guestBytes(mem, s[2], s[3], maxStoreBytes))
		s[0] = api.EncodeI32(boolInt(ok))
	}},
	{"kv_del", types(i32, i32), nil, "", func(a *App, mem api.Memory, s stack) {
		a.kv.Delete(guestText(mem, s[0], s[1], maxKeyBytes))
	}},

	{"vibrate", types(i32), nil, PermVibrate, func(a *App, _ api.Memory, s stack) { a.vibrate(int(int32(s[0]))) }},
	{"stay_lit", types(i32), nil, PermScreen, func(a *App, _ api.Memory, s stack) {
		if !a.paused {
			a.host.StayLit(int(max(0, min(int32(s[0]), 60))))
		}
	}},
	{"steps", nil, types(i32), PermSteps, getter(func(a *App) int32 { return int32(a.host.Steps()) })},
	{"heart_rate", nil, types(i32), PermHeartRate, getter(func(a *App) int32 { return int32(a.host.HeartRate()) })},
	{"workout_stats", types(i32, i32), types(i32), PermWorkoutLink, func(a *App, mem api.Memory, s stack) {
		snap, status := a.host.WorkoutStats()
		if uint32(s[1]) < workoutSnapshotBytes {
			s[0] = api.EncodeI32(-2)
			return
		}
		var buf [workoutSnapshotBytes]byte
		le := binary.LittleEndian
		le.PutUint32(buf[0:4], snap.Flags)
		le.PutUint32(buf[4:8], snap.Sport)
		le.PutUint32(buf[8:12], snap.DurationSec)
		le.PutUint32(buf[12:16], snap.DistanceM)
		le.PutUint32(buf[16:20], snap.AvgSpeedX100)
		le.PutUint32(buf[20:24], snap.CurSpeedX100)
		le.PutUint32(buf[24:28], snap.CaloriesKcal)
		le.PutUint32(buf[28:32], snap.ElevGainM)
		le.PutUint32(buf[32:36], snap.PaceSecKm)
		le.PutUint32(buf[36:40], snap.HRBPM)
		if !mem.Write(uint32(s[0]), buf[:]) {
			stop("the app passed an address outside its memory")
		}
		s[0] = api.EncodeI32(int32(status))
	}},
	{"workout_cmd", types(i32), types(i32), PermWorkoutLink, func(a *App, _ api.Memory, s stack) {
		cmd := int(int32(s[0]))
		if cmd < 1 || cmd > 4 {
			s[0] = api.EncodeI32(0)
			return
		}
		s[0] = api.EncodeI32(boolInt(a.host.SendWorkoutCmd(cmd)))
	}},
}

func boolInt(b bool) int32 {
	if b {
		return 1
	}
	return 0
}

func findHostFunc(name string) *hostFunc {
	for i := range hostFuncs {
		if hostFuncs[i].name == name {
			return &hostFuncs[i]
		}
	}
	return nil
}

func sameTypes(a, b []api.ValueType) bool { return string(a) == string(b) }

// guestFuncs is what an app exports; only sb_frame is required.
var guestFuncs = map[string][]api.ValueType{
	"sb_start": nil,
	"sb_frame": nil,
	"sb_event": {i32, i32, i32},
}

// maxMemoryPages is 16 MiB, in pages of 64 KiB.
const maxMemoryPages = 256

// Check applies every rule of the platform to a packed app and returns its
// manifest. The watch runs it before it installs, whoever sent the app.
func Check(wasm []byte) (*Manifest, error) {
	if len(wasm) > MaxAppBytes {
		return nil, fmt.Errorf("the app is %d KiB, the limit is %d KiB", len(wasm)>>10, MaxAppBytes>>10)
	}
	m, err := ManifestOf(wasm)
	if err != nil {
		return nil, err
	}
	if err := checkShape(wasm); err != nil {
		return nil, err
	}
	if mark := GoogleMark(wasm); mark != "" {
		return nil, fmt.Errorf("the app uses a Google service or library (%q): not allowed on this platform", mark)
	}
	ctx := context.Background()
	rt := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfigInterpreter().WithMemoryLimitPages(maxMemoryPages))
	defer rt.Close(ctx)
	mod, err := rt.CompileModule(ctx, wasm)
	if err != nil {
		return nil, fmt.Errorf("not a valid module: %w", err)
	}
	return m, checkModule(mod, m)
}

func checkModule(mod wazero.CompiledModule, m *Manifest) error {
	var errs []error
	if len(mod.ImportedMemories()) > 0 {
		errs = append(errs, errors.New("the app imports a memory: it must have its own"))
	}
	used := map[Permission]bool{}
	for _, f := range mod.ImportedFunctions() {
		from, name, _ := f.Import()
		h := findHostFunc(name)
		switch {
		case from != hostModule || h == nil:
			errs = append(errs, fmt.Errorf("import %s.%s does not exist on the watch", from, name))
		case !sameTypes(f.ParamTypes(), h.params) || !sameTypes(f.ResultTypes(), h.results):
			errs = append(errs, fmt.Errorf("import %s.%s has the wrong signature", from, name))
		case h.perm != "" && !m.Has(h.perm):
			errs = append(errs, fmt.Errorf("%s() needs the permission %q in the manifest", name, h.perm))
		default:
			used[h.perm] = true
		}
	}
	for _, p := range m.Permissions {
		if !used[p] {
			errs = append(errs, fmt.Errorf("the manifest asks for %q but the app never uses it", p))
		}
	}
	if len(mod.ExportedMemories()) != 1 || mod.ExportedMemories()["memory"] == nil {
		errs = append(errs, errors.New(`the app must export its memory as "memory"`))
	}
	exported := mod.ExportedFunctions()
	for name, params := range guestFuncs {
		f := exported[name]
		if f == nil {
			if name == "sb_frame" {
				errs = append(errs, errors.New("the app must export sb_frame()"))
			}
		} else if !sameTypes(f.ParamTypes(), params) || len(f.ResultTypes()) != 0 {
			errs = append(errs, fmt.Errorf("export %s has the wrong signature", name))
		}
	}
	return errors.Join(errs...)
}
