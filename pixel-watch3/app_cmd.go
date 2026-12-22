//go:build linux

package main

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"image"
	"image/png"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"fiatjaf.com/nostr"

	"dev.spellboundfit/watch/watchapps"
)

// The "apps" command. On the watch it manages the installed apps; on a PC the
// same binary is the developer's tool, so an app that passes there passes here.

var appTools = map[string]func(io.Writer, []string) error{
	"pack": appPack, "check": appCheck, "shot": appShot, "events": appEvents,
	"verify": appVerify, "bundle": appBundle, "info": appInfo, "release": appRelease,
}

var sideload struct { // pieces of a bundle typed on the console
	sync.Mutex
	data []byte
}

func runAppsCommand(out io.Writer, args []string, rt *osRuntime) error {
	if len(args) == 0 {
		args = []string{"list"}
	}
	if tool, ok := appTools[args[0]]; ok {
		return tool(out, args[1:])
	}
	if rt == nil || rt.ui == nil || rt.apps == nil {
		return errors.New("apps unavailable")
	}
	reg, err := rt.apps.registry()
	if err != nil {
		return err
	}
	switch {
	case args[0] == "list" && len(args) == 1:
		for _, in := range reg.List() {
			fmt.Fprintf(out, "%s %s %q %d KiB by %s %v\n", in.Manifest.ID, in.Manifest.Version, in.Manifest.Name, (in.Bytes+1023)>>10, in.Author.Hex()[:16], in.Manifest.Permissions)
		}
		fmt.Fprintf(out, "%d installed\n", len(reg.List()))
		return nil
	case args[0] == "open" && len(args) == 2:
		if _, ok := reg.Get(args[1]); !ok {
			return fmt.Errorf("app %q is not installed", args[1])
		}
		rt.ui.with(func() {
			rt.ui.goHomeLocked()
			rt.ui.pushLocked(routeUserApp+args[1], false)
		})
		return nil
	case args[0] == "close" && len(args) == 1:
		rt.ui.with(rt.ui.goHomeLocked)
		return nil
	case args[0] == "remove" && len(args) == 2:
		rt.ui.closeApp(args[1])
		return reg.Remove(args[1])
	case args[0] == "load" && len(args) == 2:
		part, err := base64.StdEncoding.DecodeString(args[1])
		if err != nil {
			return err
		}
		sideload.Lock()
		defer sideload.Unlock()
		if len(sideload.data)+len(part) > watchapps.MaxBundleBytes {
			sideload.data = nil
			return errors.New("too large: start again")
		}
		sideload.data = append(sideload.data, part...)
		fmt.Fprintf(out, "%d bytes\n", len(sideload.data))
		return nil
	case args[0] == "install" && len(args) == 1:
		sideload.Lock()
		bundle := sideload.data
		sideload.data = nil
		sideload.Unlock()
		in, err := rt.ui.installApp(bundle)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "installed %s %s\n", in.Manifest.ID, in.Manifest.Version)
		return nil
	}
	return errors.New("usage: apps list | info <file> | open <id> | close | remove <id> | load <base64> | install")
}

// ---- developer tool -------------------------------------------------------------

func readJSON(path string, into any) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

func describeApp(out io.Writer, m *watchapps.Manifest, size int) {
	fmt.Fprintf(out, "%s %s %q, API %d, %s, %d bytes, permissions %v\n", m.ID, m.Version, m.Name, m.API, m.License, size, m.Permissions)
}

func appPack(out io.Writer, args []string) error {
	if len(args) != 3 {
		return errors.New("usage: apps pack <module.wasm> <manifest.json> <app.wasm>")
	}
	raw, err := os.ReadFile(args[0])
	if err != nil {
		return err
	}
	manifest, err := os.ReadFile(args[1])
	if err != nil {
		return err
	}
	app, err := watchapps.Pack(raw, manifest)
	if err != nil {
		return err
	}
	m, err := watchapps.Check(app)
	if err != nil {
		return err
	}
	if err := os.WriteFile(args[2], app, 0o644); err != nil {
		return err
	}
	describeApp(out, m, len(app))
	return nil
}

func appCheck(out io.Writer, args []string) error {
	if len(args) < 1 || len(args) > 2 {
		return errors.New("usage: apps check <app.wasm> [source directory]")
	}
	app, err := os.ReadFile(args[0])
	if err != nil {
		return err
	}
	m, err := watchapps.Check(app)
	if err != nil {
		return err
	}
	describeApp(out, m, len(app))
	if !watchapps.OpenLicense(m.License) {
		return fmt.Errorf("license %q is not an open-source licence the catalogue knows", m.License)
	}
	if len(args) == 2 {
		if err := watchapps.CheckSource(args[1]); err != nil {
			return err
		}
		fmt.Fprintln(out, "source: no Google dependency")
	}
	fmt.Fprintln(out, "OK")
	return nil
}

func appInfo(out io.Writer, args []string) error {
	if len(args) != 1 {
		return errors.New("usage: apps info <app.wasm>")
	}
	app, err := os.ReadFile(args[0])
	if err != nil {
		return err
	}
	m, err := watchapps.ManifestOf(app)
	if err == nil {
		describeApp(out, m, len(app))
	}
	return err
}

// appEvents writes the three unsigned NIP-82 events of a release.
func appEvents(out io.Writer, args []string) error {
	if len(args) != 4 {
		return errors.New("usage: apps events <app.wasm> <listing.json> <npub or hex> <output directory>")
	}
	app, err := os.ReadFile(args[0])
	if err != nil {
		return err
	}
	var listing watchapps.Listing
	if err := readJSON(args[1], &listing); err != nil {
		return err
	}
	author, err := parseAuthor(args[2])
	if err != nil {
		return err
	}
	return writeEvents(out, app, listing, author, args[3])
}

func writeEvents(out io.Writer, app []byte, listing watchapps.Listing, author nostr.PubKey, dir string) error {
	if len(listing.URLs) == 0 { // where the file will be once the app is in the catalogue
		sum := sha256.Sum256(app)
		listing.URLs = []string{watchapps.PublicCatalog + "/files/" + hex.EncodeToString(sum[:]) + ".wasm"}
	}
	a, r, f, err := watchapps.Events(app, listing, author, nostr.Now())
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, e := range []struct {
		name string
		ev   nostr.Event
	}{{"app", a}, {"release", r}, {"asset", f}} {
		path := filepath.Join(dir, e.name+".json")
		if err := os.WriteFile(path, []byte(e.ev.String()+"\n"), 0o644); err != nil {
			return err
		}
		fmt.Fprintf(out, "%s: kind %d, id %s\n", path, e.ev.Kind, e.ev.ID.Hex())
	}
	fmt.Fprintln(out, "Sign the three without changing anything else, or their ids no longer match.")
	return nil
}

// appRelease makes everything the catalogue wants for one release out of a
// commit, the way the catalogue will check it: source.tar (the app's directory
// at that commit), app.wasm (built from it by the fixed recipe) and the three
// unsigned events, which name the commit and the directory.
func appRelease(out io.Writer, args []string) error {
	if len(args) != 5 {
		return errors.New("usage: apps release <git repository> <commit> <app directory in it, or .> <npub or hex> <output directory>")
	}
	repo, dir := args[0], filepath.ToSlash(filepath.Clean(args[2]))
	if dir == "." {
		dir = ""
	}
	author, err := parseAuthor(args[3])
	if err != nil {
		return err
	}
	if entries, err := os.ReadDir(args[4]); err == nil && len(entries) > 0 {
		return fmt.Errorf("%s is not empty", args[4])
	}
	id, err := exec.Command("git", "-C", repo, "rev-parse", "--verify", "--end-of-options", args[1]+"^{commit}").Output()
	if err != nil {
		return fmt.Errorf("%s is not a commit of %s", args[1], repo)
	}
	commit := strings.TrimSpace(string(id))
	source, err := watchapps.SourceTar(repo, commit, dir)
	if err != nil {
		return err
	}
	work, err := os.MkdirTemp("", "spellbound-release-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	if err := watchapps.UnpackSource(source, work); err != nil {
		return err
	}
	var listing watchapps.Listing
	if err := readJSON(filepath.Join(work, "listing.json"), &listing); err != nil {
		return fmt.Errorf("listing.json must be in the app's directory at that commit: %w", err)
	}
	if listing.Commit != "" || listing.SourcePath != "" {
		return errors.New("listing.json: leave out commit and source_path, this command fills them in")
	}
	listing.Commit, listing.SourcePath = commit, dir

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	tools := watchapps.DefaultToolchain()
	if err := tools.Pinned(ctx); err != nil {
		fmt.Fprintf(out, "warning: %v\nThe catalogue refuses the app unless it gets the same bytes: build with %s.\n", err, watchapps.BuildToolchain)
	}
	app, err := watchapps.Build(ctx, work, tools)
	if err != nil {
		return err
	}
	m, err := watchapps.Check(app)
	if err != nil {
		return err
	}
	describeApp(out, m, len(app))
	if !watchapps.OpenLicense(m.License) {
		return fmt.Errorf("license %q is not an open-source licence the catalogue knows", m.License)
	}
	if err := watchapps.CheckSource(work); err != nil {
		return err
	}
	if err := os.MkdirAll(args[4], 0o755); err != nil {
		return err
	}
	for name, body := range map[string][]byte{"app.wasm": app, "source.tar": source} {
		if err := os.WriteFile(filepath.Join(args[4], name), body, 0o644); err != nil {
			return err
		}
	}
	fmt.Fprintf(out, "source: %s at %s, %d bytes\n", cmp.Or(dir, "."), commit, len(source))
	if err := writeEvents(out, app, listing, author, args[4]); err != nil {
		return err
	}
	fmt.Fprintln(out, "Push the commit to the public repository first: the catalogue fetches it and builds the app again.")
	return nil
}

func appVerify(out io.Writer, args []string) error {
	if len(args) != 2 {
		return errors.New("usage: apps verify <app.wasm> <directory with the signed app.json, release.json, asset.json>")
	}
	app, err := os.ReadFile(args[0])
	if err != nil {
		return err
	}
	var evs [3]nostr.Event
	for i, name := range []string{"app", "release", "asset"} {
		raw, err := os.ReadFile(filepath.Join(args[1], name+".json"))
		if err != nil {
			return err
		}
		if err := json.Unmarshal(raw, &evs[i]); err != nil {
			return fmt.Errorf("%s.json: %w", name, err)
		}
	}
	if err := watchapps.VerifyRelease(evs[0], evs[1], evs[2]); err != nil {
		return err
	}
	if _, err := watchapps.VerifyAsset(evs[2], app); err != nil {
		return err
	}
	fmt.Fprintln(out, "OK: signed by", evs[0].PubKey.Hex())
	return nil
}

// appBundle makes the file the phone sends to the watch. With -dev-key it also
// signs, with a key that is only for trying apps on one's own watch.
func appBundle(out io.Writer, args []string) error {
	fl := flag.NewFlagSet("bundle", flag.ContinueOnError)
	fl.SetOutput(out)
	devKey := fl.String("dev-key", "", "sign with the test key in this file, made if missing")
	if err := fl.Parse(args); err != nil {
		return err
	}
	args = fl.Args()
	if len(args) != map[bool]int{true: 2, false: 3}[*devKey != ""] {
		return errors.New("usage: apps bundle <app.wasm> <signed asset.json> <out.bundle> | apps bundle -dev-key <file> <app.wasm> <out.bundle>")
	}
	app, err := os.ReadFile(args[0])
	if err != nil {
		return err
	}
	var asset nostr.Event
	if *devKey == "" {
		raw, err := os.ReadFile(args[1])
		if err != nil {
			return err
		}
		if err := json.Unmarshal(raw, &asset); err != nil {
			return err
		}
	} else {
		key, err := loadDevKey(*devKey)
		if err != nil {
			return err
		}
		listing := watchapps.Listing{Summary: "Development build", Description: "Development build", Repository: "https://example.org/development", URLs: []string{"https://example.org/app.wasm"}}
		if _, _, asset, err = watchapps.Events(app, listing, key.Public(), nostr.Now()); err != nil {
			return err
		}
		if err := asset.Sign(key); err != nil {
			return err
		}
	}
	if _, err := watchapps.VerifyAsset(asset, app); err != nil {
		return err
	}
	bundle := watchapps.EncodeBundle(asset, app)
	if err := os.WriteFile(args[len(args)-1], bundle, 0o644); err != nil {
		return err
	}
	fmt.Fprintf(out, "%d bytes, author %s\n", len(bundle), asset.PubKey.Hex())
	return nil
}

func loadDevKey(path string) (nostr.SecretKey, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		key := nostr.Generate()
		return key, os.WriteFile(path, []byte(key.Hex()+"\n"), 0o600)
	}
	if err != nil {
		return nostr.SecretKey{}, err
	}
	key, err := nostr.SecretKeyFromHex(strings.TrimSpace(string(raw)))
	if err != nil {
		return key, errors.New("the development key file is damaged") // never echo it
	}
	return key, nil
}

// ---- screenshots ------------------------------------------------------------------

// toolHost stands in for the watch on a PC, with values that never change.
type toolHost struct {
	out           io.Writer
	lang          string
	size          int
	start         time.Time
	workout       watchapps.WorkoutSnapshot
	workoutStatus int
}

func (h *toolHost) NowMillis() int64 {
	return time.Date(2026, 1, 15, 9, 9, 0, 0, time.UTC).Add(time.Since(h.start)).UnixMilli()
}
func (h *toolHost) UTCOffsetMinutes() int { return 60 }
func (h *toolHost) Language() string      { return h.lang }
func (h *toolHost) Accent() uint32        { return 0xff7a1aff }
func (h *toolHost) Battery() int          { return 76 }
func (h *toolHost) Steps() int            { return 6240 }
func (h *toolHost) HeartRate() int        { return 72 }
func (h *toolHost) Vibrate(kind int)      { fmt.Fprintf(h.out, "vibrate %d\n", kind) }
func (h *toolHost) StayLit(seconds int)   { fmt.Fprintf(h.out, "stay_lit %d\n", seconds) }
func (h *toolHost) Log(text string)       { fmt.Fprintf(h.out, "log %q\n", text) }
func (h *toolHost) Random(b []byte) {
	for i := range b {
		b[i] = byte(i*73 + 41) // the same every time: screenshots can be compared
	}
}
func (h *toolHost) TextWidth(size, style int, text string) float32 {
	m := newMetrics(h.size, h.size, 1)
	return float32(m.TextWidth(appTextStyle(size, uint8(style)), text)) * watchapps.ScreenUnits / float32(h.size)
}
func (h *toolHost) WorkoutStats() (watchapps.WorkoutSnapshot, int) {
	return h.workout, h.workoutStatus
}
func (h *toolHost) SendWorkoutCmd(cmd int) bool {
	fmt.Fprintf(h.out, "workout_cmd %d\n", cmd)
	return h.workoutStatus >= 0
}

func presetShotWorkout(name string) (watchapps.WorkoutSnapshot, int, bool) {
	switch name {
	case "", "idle":
		return watchapps.WorkoutSnapshot{}, 0, true
	case "disconnected":
		return watchapps.WorkoutSnapshot{}, -1, true
	case "kratos_run":
		return watchapps.WorkoutSnapshot{
			Flags:        wkFlagActive | wkFlagHasHR,
			Sport:        1,
			DurationSec:  1945,
			DistanceM:    6420,
			AvgSpeedX100: 1188,
			CurSpeedX100: 1240,
			CaloriesKcal: 468,
			ElevGainM:    142,
			PaceSecKm:    303,
			HRBPM:        154,
		}, 1, true
	case "runstr_bike":
		return watchapps.WorkoutSnapshot{
			Flags:        wkFlagActive | wkFlagRunstr,
			Sport:        4,
			DurationSec:  4215,
			DistanceM:    31850,
			AvgSpeedX100: 2720,
			CurSpeedX100: 2940,
			CaloriesKcal: 912,
			ElevGainM:    485,
			PaceSecKm:    132,
			HRBPM:        0,
		}, 1, true
	case "paused":
		return watchapps.WorkoutSnapshot{
			Flags:        wkFlagActive | wkFlagPaused,
			Sport:        3,
			DurationSec:  2810,
			DistanceM:    8910,
			AvgSpeedX100: 1141,
			CurSpeedX100: 0,
			CaloriesKcal: 675,
			ElevGainM:    390,
			PaceSecKm:    315,
			HRBPM:        138,
		}, 1, true
	case "imperial":
		return watchapps.WorkoutSnapshot{
			Flags:        wkFlagActive | wkFlagImperial,
			Sport:        1,
			DurationSec:  2410,
			DistanceM:    8047,
			AvgSpeedX100: 1202,
			CurSpeedX100: 1250,
			CaloriesKcal: 540,
			ElevGainM:    95,
			PaceSecKm:    299,
			HRBPM:        149,
		}, 1, true
	default:
		return watchapps.WorkoutSnapshot{}, -1, false
	}
}

type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(b)
}

const shotUsage = `usage: apps shot [-size 456|408] [-lang en] [-workout idle|disconnected|kratos_run|runstr_bike|paused|imperial] [-do "<steps>"] <app.wasm> <out.png>
steps, in order: tap:x,y hold:x,y drag:dx,dy fling:vx,vy crown:n wait:ms pause resume`

// appShot runs an app, plays a script of events and saves the last frame.
func appShot(out io.Writer, args []string) error {
	fl := flag.NewFlagSet("shot", flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	size := fl.Int("size", 456, "")
	lang := fl.String("lang", "en", "")
	workout := fl.String("workout", "idle", "")
	steps := fl.String("do", "", "")
	if err := fl.Parse(args); err != nil || fl.NArg() != 2 || *size < 200 || *size > 1024 {
		return errors.New(shotUsage)
	}
	wkSnap, wkStatus, ok := presetShotWorkout(*workout)
	if !ok {
		return errors.New(shotUsage)
	}
	app, err := os.ReadFile(fl.Arg(0))
	if err != nil {
		return err
	}
	if _, err := watchapps.Check(app); err != nil {
		return err
	}
	kv, _ := watchapps.NewStore("", nil)
	a, err := watchapps.Start(app, &toolHost{out: &lockedWriter{w: out}, lang: *lang, size: *size, start: time.Now(), workout: wkSnap, workoutStatus: wkStatus}, kv, nil)
	if err != nil {
		return err
	}
	defer a.Close()
	for t := time.Now(); a.Frame() == nil && !a.Ended() && time.Since(t) < 10*time.Second; {
		time.Sleep(time.Millisecond)
	}
	for _, step := range strings.Fields(*steps) {
		name, rest, _ := strings.Cut(step, ":")
		var v [2]int
		if rest != "" {
			for i, n := range strings.SplitN(rest, ",", 2) {
				if v[i], err = strconv.Atoi(n); err != nil {
					return fmt.Errorf("step %q: %w", step, err)
				}
			}
		}
		if name == "wait" {
			time.Sleep(time.Duration(v[0]) * time.Millisecond)
			continue
		}
		kind, ok := map[string]int32{"tap": watchapps.EvTap, "hold": watchapps.EvLongPress, "drag": watchapps.EvDrag, "fling": watchapps.EvDragEnd,
			"crown": watchapps.EvCrown, "pause": watchapps.EvPause, "resume": watchapps.EvResume}[name]
		if !ok {
			return errors.New(shotUsage)
		}
		a.Send(watchapps.Event{Kind: kind, A: int32(v[0]), B: int32(v[1])})
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond) // the frame after the last step
	if a.Err() != nil {
		return a.Err()
	}
	ops := a.Frame()
	if ops == nil {
		return errors.New("the app drew nothing")
	}
	c := newCanvas(*size, *size)
	drawApp(&drawCtx{p: newPainter(c), m: newMetrics(*size, *size, 1)}, ops, 0, 0)
	if err := writePNG(fl.Arg(1), c); err != nil {
		return err
	}
	fmt.Fprintf(out, "%s: %d drawing commands\n", fl.Arg(1), len(ops))
	return nil
}

// canvasToImage copies a Canvas into an image.RGBA so it can be written as PNG.
func canvasToImage(c *Canvas) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, c.Width, c.Height))
	for i, o := 0, 0; i < len(c.Pixels); i, o = i+3, o+4 {
		img.Pix[o] = c.Pixels[i]
		img.Pix[o+1] = c.Pixels[i+1]
		img.Pix[o+2] = c.Pixels[i+2]
		img.Pix[o+3] = 0xFF
	}
	return img
}

func writePNG(path string, c *Canvas) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := png.Encode(f, canvasToImage(c)); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}
