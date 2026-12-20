//go:build linux

package main

import (
	"bytes"
	_ "embed"
	"image"
	"image/png"
	"sync"

	xdraw "golang.org/x/image/draw"
)

// The SpellboundOS logo. Its source is assets/logo.svg; tools/build_logo.sh
// renders the PNG embedded here, which is scaled once per size on first use.

//go:embed assets/logo.png
var logoPNG []byte

var (
	logoOnce   sync.Once
	logoSource *image.NRGBA
	logoMu     sync.Mutex
	logoSizes  = map[int]*image.NRGBA{}
)

func logoAt(size int) *image.NRGBA {
	logoOnce.Do(func() {
		img, err := png.Decode(bytes.NewReader(logoPNG))
		if err != nil {
			return
		}
		n := image.NewNRGBA(img.Bounds())
		xdraw.Draw(n, n.Bounds(), img, img.Bounds().Min, xdraw.Src)
		logoSource = n
	})
	if logoSource == nil || size <= 0 {
		return nil
	}
	logoMu.Lock()
	defer logoMu.Unlock()
	if img, ok := logoSizes[size]; ok {
		return img
	}
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	xdraw.CatmullRom.Scale(img, img.Bounds(), logoSource, logoSource.Bounds(), xdraw.Src, nil)
	if len(logoSizes) > 8 { // a splash that grows asks for many sizes: keep a few
		clear(logoSizes)
	}
	logoSizes[size] = img
	return img
}

// drawLogo paints the logo into the square r at the given opacity.
func drawLogo(p *Painter, r Rect, alpha uint8) {
	size := min(r.W, r.H)
	img := logoAt(size)
	if img == nil || alpha == 0 {
		return
	}
	for y := 0; y < size; y++ {
		row := img.Pix[y*img.Stride : y*img.Stride+size*4]
		for x := 0; x < size; x++ {
			a := uint32(row[x*4+3])
			if a == 0 {
				continue
			}
			if alpha != 255 {
				a = a * uint32(alpha) / 255
			}
			p.blend(r.X+x, r.Y+y, RGB{row[x*4], row[x*4+1], row[x*4+2]}, uint8(a))
		}
	}
}
