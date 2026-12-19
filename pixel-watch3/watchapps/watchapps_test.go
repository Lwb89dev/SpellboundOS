package watchapps

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"fiatjaf.com/nostr"
)

type fakeHost struct {
	mu    sync.Mutex
	buzz  int
	lines []string
}

func (h *fakeHost) NowMillis() int64      { return 1_800_000_000_000 }
func (h *fakeHost) UTCOffsetMinutes() int { return 60 }
func (h *fakeHost) Language() string      { return "it" }
func (h *fakeHost) Accent() uint32        { return 0x22c55eff }
func (h *fakeHost) Battery() int          { return 80 }
func (h *fakeHost) Steps() int            { return 1234 }
func (h *fakeHost) HeartRate() int        { return -1 }
func (h *fakeHost) Vibrate(int)           { h.mu.Lock(); h.buzz++; h.mu.Unlock() }
func (h *fakeHost) StayLit(int)           {}
func (h *fakeHost) Random(b []byte)       { clear(b) }
func (h *fakeHost) Log(s string)          { h.mu.Lock(); h.lines = append(h.lines, s); h.mu.Unlock() }
func (h *fakeHost) TextWidth(size, _ int, s string) float32 {
	return float32(size * len(s))
}
func (h *fakeHost) WorkoutStats() (WorkoutSnapshot, int) { return WorkoutSnapshot{}, 0 }
func (h *fakeHost) SendWorkoutCmd(int) bool              { return true }

func manifestJSON(version string, perms ...Permission) []byte {
	raw, _ := json.Marshal(Manifest{ID: "org.example.probe", Name: "Probe", Version: version, API: 1, Permissions: perms, License: "MIT"})
	return raw
}

func module(t testing.TB, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name+".wasm"))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func probe(t testing.TB, version string) []byte {
	t.Helper()
	wasm, err := Pack(module(t, "probe"), manifestJSON(version, PermVibrate, PermSteps))
	if err != nil {
		t.Fatal(err)
	}
	return wasm
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !ok(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("timed out: %s", what)
		}
	}
}

func startProbe(t *testing.T) (*App, *fakeHost, *Store) {
	t.Helper()
	h := &fakeHost{}
	kv, _ := NewStore("", nil)
	a, err := Start(probe(t, "1.0.0"), h, kv, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	eventually(t, "first frame", func() bool { return a.Frame() != nil || a.Ended() })
	if a.Ended() {
		t.Fatal(a.Err())
	}
	return a, h, kv
}

func number(kv *Store, key string) int {
	v, ok := kv.Get(key)
	if !ok || len(v) != 4 {
		return -999
	}
	return int(int32(binary.LittleEndian.Uint32(v)))
}

func TestPackKeepsCodeAndManifest(t *testing.T) {
	once := probe(t, "1.2.3")
	m, err := Check(once)
	if err != nil || m.ID != "org.example.probe" || m.Version != "1.2.3" || !m.Has(PermSteps) {
		t.Fatalf("%+v %v", m, err)
	}
	twice, err := Pack(once, manifestJSON("1.2.4", PermVibrate, PermSteps))
	if err != nil || len(twice) != len(once) {
		t.Fatalf("packing again must replace the manifest: %v", err)
	}
	if m, _ := ManifestOf(twice); m == nil || m.Version != "1.2.4" {
		t.Fatalf("%+v", m)
	}
	if _, err := ManifestOf(module(t, "probe")); err == nil {
		t.Fatal("a module without a manifest passed")
	}
}

func TestManifestRules(t *testing.T) {
	good := `{"id":"org.example.a","name":"A","version":"1.0.0","api":1,"license":"MIT"}`
	if _, err := ParseManifest([]byte(good)); err != nil {
		t.Fatal(err)
	}
	for _, change := range [][2]string{
		{`org.example.a`, `../../etc`}, {`org.example.a`, `Org.Example`}, {`org.example.a`, `single`},
		{`"name":"A"`, `"name":""`}, {`"name":"A"`, `"name":"A‮B"`}, {`1.0.0`, `1.0`}, {`1.0.0`, `01.0.0`},
		{`"api":1`, `"api":0`}, {`"api":1`, `"api":99`}, {`"license":"MIT"`, `"license":""`},
		{`"api":1`, `"api":1,"permissions":["camera"]`}, {`"api":1`, `"api":1,"permissions":["steps","steps"]`},
		{`"api":1`, `"api":1,"typo":true`}, {`"api":1`, `"api":1,"names":{"ita":"A"}`},
	} {
		if _, err := ParseManifest([]byte(strings.Replace(good, change[0], change[1], 1))); err == nil {
			t.Errorf("accepted %s", change[1])
		}
	}
}

func TestCheckRefusesWhatTheWatchDoesNotOffer(t *testing.T) {
	expect := func(wasm []byte, part string) {
		t.Helper()
		if _, err := Check(wasm); err == nil || !strings.Contains(err.Error(), part) {
			t.Errorf("want an error with %q, got %v", part, err)
		}
	}
	pack := func(raw []byte, perms ...Permission) []byte {
		wasm, err := Pack(raw, manifestJSON("1.0.0", perms...))
		if err != nil {
			t.Fatal(err)
		}
		return wasm
	}
	raw := module(t, "probe")
	expect(pack(raw, PermVibrate), `needs the permission "steps"`)
	expect(pack(raw, PermVibrate, PermSteps, PermHeartRate), "never uses it")
	expect(pack(bytes.Replace(raw, []byte("spellbound"), []byte("wasi_snaps"), 1), PermVibrate, PermSteps), "does not exist on the watch")
	expect(pack(bytes.Replace(raw, []byte("sb_frame"), []byte("sb_fraMe"), 1), PermVibrate, PermSteps), "must export sb_frame")
	expect(make([]byte, MaxAppBytes+1), "limit")
	expect(raw[:len(raw)/2], "")
}

func TestNoGoogleServices(t *testing.T) {
	for _, s := range []string{"https://maps.googleapis.com/x", "Com.Google.Android.gms", "https://fonts.gstatic.com"} {
		if GoogleMark([]byte(s)) == "" {
			t.Errorf("%q passed", s)
		}
	}
	if m := GoogleMark([]byte("This app uses nothing made by Google.")); m != "" {
		t.Errorf("plain text refused for %q", m)
	}
	dir := t.TempDir()
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("Cargo.toml", "[dependencies]\nlibm = \"0.2\"\n")
	write("main.c", "#include \"spellbound.h\"\n")
	if err := CheckSource(dir); err != nil {
		t.Fatal(err)
	}
	write("package.json", `{"dependencies":{"firebase":"^11"}}`)
	if err := CheckSource(dir); err == nil || !strings.Contains(err.Error(), "package.json") {
		t.Fatalf("firebase passed: %v", err)
	}
}

func TestAppDrawsAndHearsEvents(t *testing.T) {
	a, h, kv := startProbe(t)
	ops := a.Frame()
	if len(ops) != 3 || ops[0].Kind != OpClear || ops[1].V != [6]float32{1, 2, 3, 4, 5} || ops[1].Color != 0x11223344 {
		t.Fatalf("%+v", ops)
	}
	if ops[2].Text != "ciao è" || ops[2].Size != 30 || ops[2].Style != 3|StyleCenter {
		t.Fatalf("%+v", ops[2])
	}
	a.Send(Event{EvDrag, -7, 9})
	eventually(t, "drag", func() bool { return number(kv, "a") == -7 && number(kv, "b") == 9 })
	a.Send(Event{EvTap, 6, 0})
	eventually(t, "timer", func() bool { return number(kv, "timers") == 1 })
	a.Send(Event{EvTap, 10, 0})
	eventually(t, "second frame", func() bool { return number(kv, "frames") == 2 })
	a.Send(Event{EvTap, 11, 0})
	eventually(t, "sensors", func() bool { return number(kv, "steps") == 1234 })
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.buzz != 1 {
		t.Fatalf("%d vibrations", h.buzz)
	}
}

func TestPausedAppRests(t *testing.T) {
	a, _, kv := startProbe(t)
	a.Send(Event{EvTap, 6, 0}) // a timer in 20 ms
	a.Send(Event{Kind: EvPause})
	a.Send(Event{EvTap, 10, 0}) // a redraw nobody would see
	time.Sleep(100 * time.Millisecond)
	if number(kv, "timers") != -999 || number(kv, "frames") != 1 {
		t.Fatalf("a paused app ran: timers=%d frames=%d", number(kv, "timers"), number(kv, "frames"))
	}
	a.Send(Event{Kind: EvResume})
	eventually(t, "resumed", func() bool { return number(kv, "timers") == 1 && number(kv, "frames") == 2 })
}

func TestHostileAppsEndAlone(t *testing.T) {
	for name, c := range map[string]struct {
		tap  int32
		want string
	}{
		"endless loop":         {1, ErrSlow.Error()},
		"endless recursion":    {2, "crashed"},
		"draws out of a frame": {3, "only possible inside"},
		"reads outside memory": {4, "outside its memory"},
		"huge value":           {5, "the limit is"},
		"trap":                 {9, "crashed"},
		"paints too much":      {12, "times the screen"},
	} {
		t.Run(name, func(t *testing.T) {
			a, _, _ := startProbe(t)
			a.Send(Event{EvTap, c.tap, 0})
			eventually(t, "end", a.Ended)
			if err := a.Err(); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v", err)
			}
			if a.Frame() == nil {
				t.Fatal("the last frame is gone")
			}
		})
	}
}

func TestMemoryIsBounded(t *testing.T) {
	a, _, kv := startProbe(t)
	a.Send(Event{EvTap, 8, 0})
	eventually(t, "grown", func() bool { return number(kv, "pages") >= 0 || a.Ended() })
	if p := number(kv, "pages"); p < 16 || p > maxMemoryPages {
		t.Fatalf("grew by %d pages", p)
	}
}

func TestExitSavesStorage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.json")
	for i := 1; i <= 2; i++ {
		kv, err := NewStore(path, os.WriteFile)
		if err != nil {
			t.Fatal(err)
		}
		a, err := Start(probe(t, "1.0.0"), &fakeHost{}, kv, nil)
		if err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			a.Send(Event{EvTap, 7, 0})
			eventually(t, "exit", a.Ended)
		} else {
			a.Close()
		}
		if a.Err() != nil || number(kv, "starts") != i {
			t.Fatalf("run %d: %v, starts=%d", i, a.Err(), number(kv, "starts"))
		}
	}
}

func TestStoreIsBounded(t *testing.T) {
	s, _ := NewStore("", nil)
	if !s.Set("a", make([]byte, maxStoreBytes-1)) || s.Set("b", nil) {
		t.Fatal("wrong limit")
	}
	if !s.Set("a", []byte{1}) || !s.Set("b", make([]byte, 100)) {
		t.Fatal("space is not given back")
	}
	s.Delete("b")
	if s.bytes != 2 || s.Set("", nil) || s.Set(strings.Repeat("k", maxKeyBytes+1), nil) {
		t.Fatalf("bytes=%d", s.bytes)
	}
}

// ---- publishing and installing ------------------------------------------------

var testListing = Listing{Summary: "A probe", Description: "For the tests", Repository: "https://example.org/probe", URLs: []string{"https://example.org/p.wasm"}}

func release(t *testing.T, key nostr.SecretKey, wasm []byte) (app, rel, asset nostr.Event) {
	t.Helper()
	app, rel, asset, err := Events(wasm, testListing, key.Public(), 1_800_000_000)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range []*nostr.Event{&app, &rel, &asset} {
		before := ev.ID
		if err := ev.Sign(key); err != nil || ev.ID != before {
			t.Fatalf("signing changed the event: %v", err)
		}
	}
	return app, rel, asset
}

func TestReleaseEventsFollowNIP82(t *testing.T) {
	key := nostr.Generate()
	wasm := probe(t, "1.2.3")
	app, rel, asset := release(t, key, wasm)
	if err := VerifyRelease(app, rel, asset); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyAsset(asset, wasm); err != nil {
		t.Fatal(err)
	}
	if app.Kind != 32267 || rel.Kind != 30063 || asset.Kind != 3063 ||
		first(rel.Tags, "d") != "org.example.probe@1.2.3" || first(rel.Tags, "c") != "main" || first(app.Tags, "f") != Platform {
		t.Fatal("wrong tags")
	}
	_, _, other := release(t, nostr.Generate(), wasm)
	if VerifyRelease(app, rel, other) == nil {
		t.Fatal("an asset by someone else passed")
	}
	if _, err := VerifyAsset(asset, probe(t, "1.2.4")); err == nil {
		t.Fatal("another file passed")
	}
	asset.Content = "changed"
	if _, err := VerifyAsset(asset, wasm); err == nil {
		t.Fatal("a changed event passed")
	}
	bad := testListing
	bad.Website = "https://play.google.com/store/apps/details?id=x"
	if _, _, _, err := Events(wasm, bad, key.Public(), 1); err == nil {
		t.Fatal("a Google link passed")
	}
}

func TestRegistry(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "apps")
	r, err := OpenRegistry(dir, os.WriteFile)
	if err != nil {
		t.Fatal(err)
	}
	alice, mallory := nostr.Generate(), nostr.Generate()
	bundle := func(key nostr.SecretKey, version string) []byte {
		wasm := probe(t, version)
		_, _, asset := release(t, key, wasm)
		return EncodeBundle(asset, wasm)
	}
	if _, err := r.Install(bundle(alice, "1.1.0")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Install(bundle(mallory, "9.0.0")); err != ErrOtherAuthor {
		t.Fatalf("another author replaced the app: %v", err)
	}
	if _, err := r.Install(bundle(alice, "1.1.0-beta")); err != ErrOlder {
		t.Fatalf("went back: %v", err)
	}
	damaged := bundle(alice, "2.0.0")
	damaged[len(damaged)-1] ^= 1
	if _, err := r.Install(damaged); err == nil {
		t.Fatal("a damaged bundle was installed")
	}
	_, kv, err := r.Load("org.example.probe")
	if err != nil {
		t.Fatal(err)
	}
	kv.Set("secret", []byte("of alice"))
	if err := kv.Save(); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Install(bundle(alice, "1.2.0")); err != nil {
		t.Fatal(err)
	}
	if r, err = OpenRegistry(dir, os.WriteFile); err != nil || len(r.List()) != 1 || r.List()[0].Manifest.Version != "1.2.0" {
		t.Fatalf("after a restart: %v %+v", err, r.List())
	}
	if _, kv, _ = r.Load("org.example.probe"); kv == nil || kv.bytes == 0 {
		t.Fatal("an update lost the app's storage")
	}

	// The file is damaged on disk: the app is gone, and whoever takes its
	// place does not inherit its storage.
	if err := os.WriteFile(filepath.Join(dir, "org.example.probe", appFile), []byte("junk"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.Load("org.example.probe"); err == nil {
		t.Fatal("a damaged app was loaded")
	}
	if r, err = OpenRegistry(dir, os.WriteFile); err == nil || len(r.List()) != 0 {
		t.Fatal("a damaged app is listed")
	}
	if _, err := r.Install(bundle(mallory, "1.0.0")); err != nil {
		t.Fatal(err)
	}
	if _, kv, _ = r.Load("org.example.probe"); kv == nil || kv.bytes != 0 {
		t.Fatal("storage passed from one author to another")
	}
	if err := r.Remove("org.example.probe"); err != nil || len(r.List()) != 0 {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Fatalf("left behind: %v", left)
	}
}

func TestDecodeBundleBounds(t *testing.T) {
	for _, b := range [][]byte{nil, {1, 0}, {255, 255, 255, 255, 1}, {9, 0, 0, 0, 1}, {2, 0, 0, 0, '[', ']'}} {
		if _, _, err := DecodeBundle(b); err == nil {
			t.Errorf("accepted %v", b)
		}
	}
}

func TestCompareVersions(t *testing.T) {
	order := []string{"0.9.9", "1.0.0-alpha", "1.0.0-alpha.1", "1.0.0-alpha.beta", "1.0.0-beta.2", "1.0.0-beta.11", "1.0.0-rc.1", "1.0.0", "1.0.1", "1.10.0"}
	for i, a := range order {
		for j, b := range order {
			if got := CompareVersions(a, b); got != compareUint(uint64(i), uint64(j)) {
				t.Errorf("%s vs %s = %d", a, b, got)
			}
		}
	}
}

func FuzzSections(f *testing.F) {
	f.Add(append(append([]byte{}, wasmMagic...), 0, 3, 1, 'a', 9))
	f.Fuzz(func(t *testing.T, b []byte) { _, _ = ManifestOf(b) })
}

func TestExampleApps(t *testing.T) {
	for _, name := range []string{"breathe", "tea"} {
		dir := "../../sdk/examples/" + name
		manifest, err := os.ReadFile(dir + "/manifest.json")
		if err != nil {
			t.Fatal(err)
		}
		wasm, err := Pack(module(t, name), manifest)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Check(wasm); err != nil {
			t.Fatal(err)
		}
		if err := CheckSource(dir); err != nil {
			t.Fatal(err)
		}
	}
}

// TestCountdownSurvivesClosing follows the pattern the skill teaches: store the
// end, not the time left.
func TestCountdownSurvivesClosing(t *testing.T) {
	manifest, _ := os.ReadFile("../../sdk/examples/tea/manifest.json")
	wasm, err := Pack(module(t, "tea"), manifest)
	if err != nil {
		t.Fatal(err)
	}
	kv, _ := NewStore("", nil)
	rings := func() (n int) {
		a, err := Start(wasm, &fakeHost{}, kv, nil)
		if err != nil {
			t.Fatal(err)
		}
		eventually(t, "frame", func() bool { return a.Frame() != nil })
		if len(kv.data) == 0 {
			a.Send(Event{EvTap, 228, 228})
			eventually(t, "started", func() bool { _, ok := kv.Get("end"); return ok })
		}
		a.Close()
		for _, op := range a.Frame() {
			if op.Kind == OpRing {
				n++
			}
		}
		return n
	}
	rings()
	if n := rings(); n != 2 { // the track and the time left
		t.Fatalf("%d rings: the countdown was forgotten", n)
	}
}
