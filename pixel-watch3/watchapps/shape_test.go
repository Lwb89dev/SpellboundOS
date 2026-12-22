package watchapps

import (
	"encoding/binary"
	"strings"
	"testing"
	"time"
)

func sec(id byte, body ...byte) []byte {
	return append(binary.AppendUvarint([]byte{id}, uint64(len(body))), body...)
}

func hostileModule(parts ...[]byte) []byte {
	out := append([]byte(nil), wasmMagic...)
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

var (
	oneType  = sec(1, 1, 0x60, 0, 0)
	oneFunc  = sec(3, 1, 0)
	emptyFn  = sec(10, 1, 2, 0, 0x0b)
	leb4G    = []byte{0xff, 0xff, 0xff, 0xff, 0x0f}
	leb100M  = []byte{0x80, 0xc2, 0xd7, 0x2f} // 100 000 000
	memoryOK = sec(5, 1, 0, 2)
)

// Modules an attacker would write: each costs a few bytes and, unchecked, the
// whole memory or minutes of compiling on the watch.
func TestShapeRefusesHostileModules(t *testing.T) {
	locals := append(append([]byte{1}, leb4G...), 0x7f, 0x0b)
	for name, wasm := range map[string][]byte{
		"table of 100 million":  hostileModule(sec(4, append([]byte{1, 0x70, 0}, leb100M...)...)),
		"table without maximum": hostileModule(sec(4, 1, 0x70, 0, 1)),
		"table grows too far":   hostileModule(sec(4, append([]byte{1, 0x70, 1, 1}, leb100M...)...)),
		"imported huge table":   hostileModule(sec(2, append([]byte{1, 1, 'a', 1, 'b', 1, 0x70, 0}, leb100M...)...)),
		"four billion locals":   hostileModule(oneType, oneFunc, sec(10, append([]byte{1, byte(len(locals))}, locals...)...)),
		"huge memory":           hostileModule(sec(5, 1, 0, 0x80, 0x10)),
		"shared memory":         hostileModule(sec(5, 1, 3, 1, 1)),
		"64-bit memory":         hostileModule(sec(5, 1, 4, 1)),
		"two memories":          hostileModule(sec(5, 2, 0, 1, 0, 1)),
		"many functions":        hostileModule(oneType, sec(3, 0x80, 0x80, 0x10)),
		"exception tags":        hostileModule(sec(13, 0)),
		"typed reference local": hostileModule(oneType, oneFunc, sec(10, 1, 4, 1, 1, 0x64, 0x0b)),
		"lying count":           hostileModule(oneType, oneFunc, sec(10, 5, 2, 0, 0x0b)),
	} {
		start := time.Now()
		if err := checkShape(wasm); err == nil {
			t.Errorf("%s: accepted", name)
		} else if time.Since(start) > 50*time.Millisecond {
			t.Errorf("%s: took %v", name, time.Since(start))
		}
	}
	if err := checkShape(hostileModule(oneType, sec(4, 1, 0x70, 1, 1, 1), memoryOK, oneFunc, emptyFn)); err != nil {
		t.Fatalf("a small, honest module: %v", err)
	}
}

// The checks run before the module is compiled, on the watch and on the phone.
func TestCheckRefusesAHugeTableBeforeCompiling(t *testing.T) {
	module := hostileModule(sec(4, append([]byte{1, 0x70, 0}, leb100M...)...), memoryOK)
	wasm, err := Pack(module, manifestJSON("1.0.0"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Check(wasm); err == nil || !strings.Contains(err.Error(), "table") {
		t.Fatalf("%v", err)
	}
	if _, err := Start(wasm, &fakeHost{}, nil, nil); err == nil {
		t.Fatal("started")
	}
}

func TestShapeAcceptsTheExamples(t *testing.T) {
	for _, name := range []string{"probe", "tea", "breathe"} {
		if err := checkShape(module(t, name)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}
