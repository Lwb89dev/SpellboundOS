//go:build linux

package main

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"sync"
	"time"
)

// The raw PPG of the last few measured windows stays in RAM (never on
// flash), so a window that read wrong on the wrist can be studied on the
// PC afterwards: `sensors hr-raw [n]` prints it gzipped and in base64.
// Nothing measured on the cradle replaces it, since no window runs there.

// A dozen windows (about 115 KB each) hold a whole ride with its automatic ones.
const hrRawKeep = 12

type hrRawWindow struct {
	at   time.Time
	line string      // the window's hr-log line
	t    []float64   // sample times, s since the first sample
	x    [][]float64 // every channel
}

var hrRaw struct {
	sync.Mutex
	windows []hrRawWindow // oldest first
}

// keepHRRaw stores one window; t and x are not changed afterwards.
func keepHRRaw(at time.Time, line string, t []float64, x [][]float64) {
	if len(t) == 0 {
		return
	}
	hrRaw.Lock()
	defer hrRaw.Unlock()
	hrRaw.windows = append(hrRaw.windows, hrRawWindow{at: at, line: line, t: t, x: x})
	if len(hrRaw.windows) > hrRawKeep {
		hrRaw.windows = append([]hrRawWindow(nil), hrRaw.windows[len(hrRaw.windows)-hrRawKeep:]...)
	}
}

// encodeHRRaw packs a window as gzip of little-endian
// uint32 samples, uint32 channels, float32 t[samples], float32 x[ch][samples].
func encodeHRRaw(w hrRawWindow) ([]byte, error) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	put := func(v any) error { return binary.Write(zw, binary.LittleEndian, v) }
	n := len(w.t)
	if err := put([2]uint32{uint32(n), uint32(len(w.x))}); err != nil {
		return nil, err
	}
	row := make([]float32, n)
	for _, src := range append([][]float64{w.t}, w.x...) {
		for i := range row {
			row[i] = float32(math.NaN())
			if i < len(src) {
				row[i] = float32(src[i])
			}
		}
		if err := put(row); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// writeHRRaw prints window n (0 = the newest), or the list when n < 0.
func writeHRRaw(out io.Writer, n int) error {
	hrRaw.Lock()
	ws := append([]hrRawWindow(nil), hrRaw.windows...)
	hrRaw.Unlock()
	if len(ws) == 0 {
		return fmt.Errorf("no window measured since boot")
	}
	if n < 0 {
		for i := len(ws) - 1; i >= 0; i-- {
			fmt.Fprintf(out, "%d: %s samples=%d channels=%d | %s\n", len(ws)-1-i, ws[i].at.Format(time.RFC3339), len(ws[i].t), len(ws[i].x), ws[i].line)
		}
		return nil
	}
	if n >= len(ws) {
		return fmt.Errorf("only %d windows kept", len(ws))
	}
	w := ws[len(ws)-1-n]
	blob, err := encodeHRRaw(w)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "hr-raw %s samples=%d channels=%d gzip=%d | %s\n", w.at.Format(time.RFC3339), len(w.t), len(w.x), len(blob), w.line)
	enc := base64.StdEncoding.EncodeToString(blob)
	for len(enc) > 0 {
		k := min(len(enc), 76)
		fmt.Fprintln(out, enc[:k])
		enc = enc[k:]
	}
	fmt.Fprintln(out, "hr-raw end")
	return nil
}
