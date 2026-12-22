package main

import (
	"math"
	"math/rand/v2"
	"strings"
	"testing"

	"dev.spellboundfit/watch/watchapps"
)

// An app chooses every number of its drawing commands. Whatever the sandbox
// lets through must draw without a panic: the screen runs inside PID 1.
func TestDrawAppSurvivesHostileCommands(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	edge := []float32{0, -0, 1, -1, 0.5, 227, 228, 455, 456, 457, -456, 1999.99, -1999.99, 2000, -2000, math.SmallestNonzeroFloat32, -math.SmallestNonzeroFloat32}
	num := func() float32 {
		if r.IntN(2) == 0 {
			return edge[r.IntN(len(edge))]
		}
		return (r.Float32()*2 - 1) * 2000
	}
	texts := []string{"", "a", "\u202e\u200b\ufeff", strings.Repeat("́", 500), strings.Repeat("W", 4096), "\U0001F600\U000E0041�", "\x00\x7f"}
	for _, size := range []int{456, 408, 1} {
		c := newCanvas(size, size)
		dc := &drawCtx{p: newPainter(c), m: newMetrics(size, size, 1)}
		for round := 0; round < 300; round++ {
			var ops []watchapps.Op
			for i := 0; i < 40; i++ {
				op := watchapps.Op{Kind: watchapps.OpKind(r.IntN(7)), Color: r.Uint32()}
				for j := range op.V {
					op.V[j] = num()
				}
				switch op.Kind {
				case watchapps.OpText:
					op.Text, op.Size, op.Style = texts[r.IntN(len(texts))], uint16(8+r.IntN(193)), uint8(r.IntN(256))
				case watchapps.OpImage:
					op.W, op.H = 1+r.IntN(watchapps.ScreenUnits), 1+r.IntN(4)
					op.Pix = make([]byte, op.W*op.H*4)
				}
				ops = append(ops, op)
			}
			func() {
				defer func() {
					if p := recover(); p != nil {
						t.Fatalf("size %d: %v with %+v", size, p, ops)
					}
				}()
				drawApp(dc, ops, 0, 0)
				drawApp(dc, ops, -size/2, size/3) // during a page turn
			}()
		}
	}
}
