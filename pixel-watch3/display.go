//go:build linux

package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const (
	defaultFBDevice  = "/dev/fb0"
	defaultWatchSize = 408 // Pixel Watch 3 41mm circular OLED (45mm is 456x456)

	fbioGetVScreenInfo = 0x4600
	fbioGetFScreenInfo = 0x4602
	fbioBlank          = 0x4611

	fbBlankUnblank   = 0
	fbBlankPowerdown = 4
)

// RGB represents a 24-bit color.
type RGB struct {
	R, G, B uint8
}

var (
	colorBlack   = RGB{0, 0, 0}
	colorWhite   = RGB{245, 245, 248}
	colorMuted   = RGB{130, 138, 152}
	colorOrange  = RGB{255, 122, 24}  // Outkast accent
	colorRose    = RGB{244, 114, 182} // Mialuna accent
	colorGreen   = RGB{46, 213, 115}
	colorRed     = RGB{255, 71, 87}
	colorSurface = RGB{20, 22, 28}
)

// Canvas is an in-memory 24-bit RGB drawing surface for the circular watch display.
type Canvas struct {
	Width  int
	Height int
	Pixels []byte // RGB triplets, len == Width*Height*3
}

func newCanvas(width, height int) *Canvas {
	if width <= 0 {
		width = defaultWatchSize
	}
	if height <= 0 {
		height = defaultWatchSize
	}
	return &Canvas{
		Width:  width,
		Height: height,
		Pixels: make([]byte, width*height*3),
	}
}

// Clear fills the canvas with col: one pixel, then doubling copies.
func (c *Canvas) Clear(col RGB) {
	p := c.Pixels
	if len(p) < 3 {
		return
	}
	p[0], p[1], p[2] = col.R, col.G, col.B
	for filled := 3; filled < len(p); filled *= 2 {
		copy(p[filled:], p[:filled])
	}
}

func (c *Canvas) InCircle(x, y int) bool {
	cx := float64(c.Width) / 2.0
	cy := float64(c.Height) / 2.0
	r := math.Min(cx, cy)
	dx := float64(x) + 0.5 - cx
	dy := float64(y) + 0.5 - cy
	return dx*dx+dy*dy <= r*r
}

func (c *Canvas) SetPixel(x, y int, col RGB) {
	if x < 0 || y < 0 || x >= c.Width || y >= c.Height {
		return
	}
	off := (y*c.Width + x) * 3
	c.Pixels[off] = col.R
	c.Pixels[off+1] = col.G
	c.Pixels[off+2] = col.B
}

func (c *Canvas) PixelAt(x, y int) RGB {
	if x < 0 || y < 0 || x >= c.Width || y >= c.Height {
		return colorBlack
	}
	off := (y*c.Width + x) * 3
	return RGB{c.Pixels[off], c.Pixels[off+1], c.Pixels[off+2]}
}

func (c *Canvas) FillRect(x, y, w, h int, col RGB) {
	for dy := 0; dy < h; dy++ {
		for dx := 0; dx < w; dx++ {
			c.SetPixel(x+dx, y+dy, col)
		}
	}
}

func (c *Canvas) FillCircle(cx, cy, radius int, col RGB) {
	r2 := radius * radius
	for y := cy - radius; y <= cy+radius; y++ {
		for x := cx - radius; x <= cx+radius; x++ {
			dx, dy := x-cx, y-cy
			if dx*dx+dy*dy <= r2 {
				c.SetPixel(x, y, col)
			}
		}
	}
}

// DrawArc draws a circular progress ring starting at 12 o'clock clockwise for frac in [0, 1].
func (c *Canvas) DrawArc(cx, cy, outerR, thickness int, frac float64, col RGB) {
	if frac <= 0 {
		return
	}
	if frac > 1 {
		frac = 1
	}
	innerR := outerR - thickness
	if innerR < 0 {
		innerR = 0
	}
	inner2 := float64(innerR * innerR)
	outer2 := float64(outerR * outerR)
	maxAngle := frac * 2 * math.Pi
	for y := cy - outerR; y <= cy+outerR; y++ {
		for x := cx - outerR; x <= cx+outerR; x++ {
			dx := float64(x - cx)
			dy := float64(y - cy)
			d2 := dx*dx + dy*dy
			if d2 < inner2 || d2 > outer2 {
				continue
			}
			// Angle clockwise from 12 o'clock (-Y axis).
			ang := math.Atan2(dx, -dy)
			if ang < 0 {
				ang += 2 * math.Pi
			}
			if ang <= maxAngle {
				c.SetPixel(x, y, col)
			}
		}
	}
}

// Minimal 5x7 uppercase/digits bitmap font for OS status screens.
var font5x7 = map[rune][7]uint8{
	'0': {0x0E, 0x11, 0x13, 0x15, 0x19, 0x11, 0x0E},
	'1': {0x04, 0x0C, 0x04, 0x04, 0x04, 0x04, 0x0E},
	'2': {0x0E, 0x11, 0x01, 0x02, 0x04, 0x08, 0x1F},
	'3': {0x1F, 0x02, 0x04, 0x02, 0x01, 0x11, 0x0E},
	'4': {0x02, 0x06, 0x0A, 0x12, 0x1F, 0x02, 0x02},
	'5': {0x1F, 0x10, 0x1E, 0x01, 0x01, 0x11, 0x0E},
	'6': {0x06, 0x08, 0x10, 0x1E, 0x11, 0x11, 0x0E},
	'7': {0x1F, 0x01, 0x02, 0x04, 0x08, 0x08, 0x08},
	'8': {0x0E, 0x11, 0x11, 0x0E, 0x11, 0x11, 0x0E},
	'9': {0x0E, 0x11, 0x11, 0x0F, 0x01, 0x02, 0x0C},
	':': {0x00, 0x04, 0x04, 0x00, 0x04, 0x04, 0x00},
	'%': {0x18, 0x19, 0x02, 0x04, 0x08, 0x13, 0x03},
	'-': {0x00, 0x00, 0x00, 0x1F, 0x00, 0x00, 0x00},
	'.': {0x00, 0x00, 0x00, 0x00, 0x00, 0x06, 0x06},
	'/': {0x01, 0x02, 0x02, 0x04, 0x08, 0x08, 0x10},
	'>': {0x10, 0x08, 0x04, 0x02, 0x04, 0x08, 0x10},
	'<': {0x01, 0x02, 0x04, 0x08, 0x04, 0x02, 0x01},
	'+': {0x00, 0x04, 0x04, 0x1F, 0x04, 0x04, 0x00},
	'!': {0x04, 0x04, 0x04, 0x04, 0x04, 0x00, 0x04},
	'?': {0x0E, 0x11, 0x01, 0x02, 0x04, 0x00, 0x04},
	'_': {0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x1F},
	' ': {0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00},
	'A': {0x0E, 0x11, 0x11, 0x1F, 0x11, 0x11, 0x11},
	'B': {0x1E, 0x11, 0x11, 0x1E, 0x11, 0x11, 0x1E},
	'C': {0x0E, 0x11, 0x10, 0x10, 0x10, 0x11, 0x0E},
	'D': {0x1C, 0x12, 0x11, 0x11, 0x11, 0x12, 0x1C},
	'E': {0x1F, 0x10, 0x10, 0x1E, 0x10, 0x10, 0x1F},
	'F': {0x1F, 0x10, 0x10, 0x1E, 0x10, 0x10, 0x10},
	'G': {0x0E, 0x11, 0x10, 0x17, 0x11, 0x11, 0x0F},
	'H': {0x11, 0x11, 0x11, 0x1F, 0x11, 0x11, 0x11},
	'I': {0x0E, 0x04, 0x04, 0x04, 0x04, 0x04, 0x0E},
	'J': {0x07, 0x02, 0x02, 0x02, 0x02, 0x12, 0x0C},
	'K': {0x11, 0x12, 0x14, 0x18, 0x14, 0x12, 0x11},
	'L': {0x10, 0x10, 0x10, 0x10, 0x10, 0x10, 0x1F},
	'M': {0x11, 0x1B, 0x15, 0x15, 0x11, 0x11, 0x11},
	'N': {0x11, 0x19, 0x15, 0x13, 0x11, 0x11, 0x11},
	'O': {0x0E, 0x11, 0x11, 0x11, 0x11, 0x11, 0x0E},
	'P': {0x1E, 0x11, 0x11, 0x1E, 0x10, 0x10, 0x10},
	'Q': {0x0E, 0x11, 0x11, 0x11, 0x15, 0x12, 0x0D},
	'R': {0x1E, 0x11, 0x11, 0x1E, 0x14, 0x12, 0x11},
	'S': {0x0F, 0x10, 0x10, 0x0E, 0x01, 0x01, 0x1E},
	'T': {0x1F, 0x04, 0x04, 0x04, 0x04, 0x04, 0x04},
	'U': {0x11, 0x11, 0x11, 0x11, 0x11, 0x11, 0x0E},
	'V': {0x11, 0x11, 0x11, 0x11, 0x11, 0x0A, 0x04},
	'W': {0x11, 0x11, 0x11, 0x15, 0x15, 0x1B, 0x11},
	'X': {0x11, 0x11, 0x0A, 0x04, 0x0A, 0x11, 0x11},
	'Y': {0x11, 0x11, 0x0A, 0x04, 0x04, 0x04, 0x04},
	'Z': {0x1F, 0x01, 0x02, 0x04, 0x08, 0x10, 0x1F},
}

func (c *Canvas) DrawTextCentered(cy int, text string, scale int, col RGB) {
	if scale < 1 {
		scale = 1
	}
	runes := []rune(text)
	totalW := len(runes)*6*scale - scale
	startX := (c.Width - totalW) / 2
	c.DrawText(startX, cy, text, scale, col)
}

func (c *Canvas) DrawText(x, y int, text string, scale int, col RGB) {
	if scale < 1 {
		scale = 1
	}
	cursor := x
	for _, r := range text {
		if r >= 'a' && r <= 'z' {
			r = r - 'a' + 'A'
		}
		glyph, ok := font5x7[r]
		if !ok {
			glyph = font5x7[' ']
		}
		for row := 0; row < 7; row++ {
			bits := glyph[row]
			for bit := 0; bit < 5; bit++ {
				if bits&(1<<(4-bit)) != 0 {
					c.FillRect(cursor+bit*scale, y+row*scale, scale, scale, col)
				}
			}
		}
		cursor += 6 * scale
	}
}

// EncodePPM encodes the canvas as a binary P6 PPM image for inspection and testing.
func (c *Canvas) EncodePPM() []byte {
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "P6\n%d %d\n255\n", c.Width, c.Height)
	buf.Write(c.Pixels)
	return buf.Bytes()
}

// ConvertRGB565 converts the canvas into little-endian RGB565 scanlines.
func (c *Canvas) ConvertRGB565(strideBytes int) []byte { return c.ConvertRGB565Into(nil, strideBytes) }

// ConvertRGB565Into is ConvertRGB565 writing into dst when it is large enough,
// so a display backend can reuse one buffer for every frame.
func (c *Canvas) ConvertRGB565Into(dst []byte, strideBytes int) []byte {
	minStride := c.Width * 2
	if strideBytes < minStride {
		strideBytes = minStride
	}
	n := strideBytes * c.Height
	if cap(dst) < n {
		dst = make([]byte, n)
	} else {
		dst = dst[:n]
	}
	for y := 0; y < c.Height; y++ {
		src := c.Pixels[y*c.Width*3 : (y+1)*c.Width*3]
		row := dst[y*strideBytes : y*strideBytes+c.Width*2]
		for x, s := 0, 0; x+1 < len(row); x, s = x+2, s+3 {
			v := uint16(src[s]>>3)<<11 | uint16(src[s+1]>>2)<<5 | uint16(src[s+2]>>3)
			row[x], row[x+1] = byte(v), byte(v>>8)
		}
	}
	return dst
}

// ConvertXRGB8888 converts the canvas into little-endian BGRA/XRGB8888 scanlines.
func (c *Canvas) ConvertXRGB8888(strideBytes int) []byte {
	return c.ConvertXRGB8888Into(nil, strideBytes)
}

// ConvertXRGB8888Into is ConvertXRGB8888 writing into dst when it is large enough.
func (c *Canvas) ConvertXRGB8888Into(dst []byte, strideBytes int) []byte {
	minStride := c.Width * 4
	if strideBytes < minStride {
		strideBytes = minStride
	}
	n := strideBytes * c.Height
	if cap(dst) < n {
		dst = make([]byte, n)
	} else {
		dst = dst[:n]
	}
	for y := 0; y < c.Height; y++ {
		src := c.Pixels[y*c.Width*3 : (y+1)*c.Width*3]
		row := dst[y*strideBytes : y*strideBytes+c.Width*4]
		for x, s := 0, 0; x+3 < len(row); x, s = x+4, s+3 {
			row[x], row[x+1], row[x+2], row[x+3] = src[s+2], src[s+1], src[s], 0xFF // B G R X
		}
	}
	return dst
}

// presentXRGB8888 writes the canvas into dst, the scan-out buffer, as
// XRGB8888 in one pass. A row that equals the same row of the previous frame
// (kept in prev, RGB, the size of c.Pixels) is not touched, so a frame in which
// little moves costs little. It returns how many rows were written. prev is
// updated; pass nil to write every row. The stores into dst are 64-bit and
// naturally aligned, as a write-combined buffer needs; with an odd layout it
// falls back to 32-bit stores.
func (c *Canvas) presentXRGB8888(dst []byte, stride int, prev []byte) int {
	w, h := c.Width, c.Height
	if stride < w*4 || len(dst) < stride*(h-1)+w*4 || len(c.Pixels) < w*h*3 {
		return 0
	}
	wide := w%2 == 0 && stride%8 == 0 && uintptr(unsafe.Pointer(&dst[0]))%8 == 0
	rows := 0
	for y := 0; y < h; y++ {
		src := c.Pixels[y*w*3 : (y+1)*w*3]
		if prev != nil {
			old := prev[y*w*3 : (y+1)*w*3]
			if bytes.Equal(src, old) {
				continue
			}
			copy(old, src)
		}
		row := dst[y*stride : y*stride+w*4]
		if wide {
			xrgbRow64(row, src, w)
		} else {
			for x, s := 0, 0; x+3 < len(row); x, s = x+4, s+3 {
				binary.LittleEndian.PutUint32(row[x:], uint32(src[s+2])|uint32(src[s+1])<<8|uint32(src[s])<<16|0xFF000000)
			}
		}
		rows++
	}
	return rows
}

// xrgbRow64 converts one row of RGB triplets to XRGB8888, two pixels per 64-bit
// store. Black, most of an OLED screen, is stored without any arithmetic.
func xrgbRow64(dst, src []byte, w int) {
	pairs := w / 2
	out := unsafe.Slice((*uint64)(unsafe.Pointer(&dst[0])), pairs)
	src = src[:w*3]
	const blackPair = 0xFF000000FF000000
	s := 0
	for i := 0; i < pairs-1; i++ {
		v := binary.LittleEndian.Uint64(src[s : s+8]) // 2 pixels and 2 bytes of the next
		s += 6
		if v&0xFFFFFFFFFFFF == 0 {
			out[i] = blackPair
			continue
		}
		out[i] = (v>>16&0xFF | v>>8&0xFF<<8 | v&0xFF<<16 | 0xFF<<24) |
			(v>>40&0xFF|v>>32&0xFF<<8|v>>24&0xFF<<16|0xFF<<24)<<32
	}
	if pairs > 0 { // the last pair, without reading past the row
		r0, g0, b0, r1, g1, b1 := uint64(src[s]), uint64(src[s+1]), uint64(src[s+2]), uint64(src[s+3]), uint64(src[s+4]), uint64(src[s+5])
		out[pairs-1] = (b0 | g0<<8 | r0<<16 | 0xFF<<24) | (b1|g1<<8|r1<<16|0xFF<<24)<<32
	}
}

// DisplayInfo describes the active display hardware or fallback surface.
type DisplayInfo struct {
	Backend     string `json:"backend"`
	Device      string `json:"device,omitempty"`
	Width       int    `json:"width"`
	Height      int    `json:"height"`
	BitsPerPx   int    `json:"bpp"`
	LineLength  int    `json:"line_length"`
	Blanked     bool   `json:"blanked"`
	FramesDrawn uint64 `json:"frames_drawn"`
}

// DisplayBackend writes frames to either Linux /dev/fb0 or an in-memory surface.
type DisplayBackend interface {
	Info() DisplayInfo
	Flush(c *Canvas) error
	SetBlank(blank bool) error
	Close() error
}

// MemoryDisplayBackend is an offscreen fallback for QEMU/headless systems and tests.
type MemoryDisplayBackend struct {
	mu      sync.Mutex
	info    DisplayInfo
	lastBuf []byte
}

func newMemoryDisplayBackend(w, h, bpp int) *MemoryDisplayBackend {
	if w <= 0 {
		w = defaultWatchSize
	}
	if h <= 0 {
		h = defaultWatchSize
	}
	if bpp != 16 && bpp != 32 {
		bpp = 32
	}
	return &MemoryDisplayBackend{
		info: DisplayInfo{
			Backend:    "memory",
			Width:      w,
			Height:     h,
			BitsPerPx:  bpp,
			LineLength: w * (bpp / 8),
		},
	}
}

func (m *MemoryDisplayBackend) Info() DisplayInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.info
}

func (m *MemoryDisplayBackend) Flush(c *Canvas) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.info.BitsPerPx == 16 {
		m.lastBuf = c.ConvertRGB565Into(m.lastBuf, m.info.LineLength)
	} else {
		m.lastBuf = c.ConvertXRGB8888Into(m.lastBuf, m.info.LineLength)
	}
	m.info.FramesDrawn++
	return nil
}

func (m *MemoryDisplayBackend) SetBlank(blank bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.info.Blanked = blank
	return nil
}

func (m *MemoryDisplayBackend) Close() error { return nil }

// Linux fb_var_screeninfo and fb_fix_screeninfo subsets (matching uapi/linux/fb.h).
type fbBitfield struct {
	Offset   uint32
	Length   uint32
	MsbRight uint32
}

type fbVarScreenInfo struct {
	XRes         uint32
	YRes         uint32
	XResVirtual  uint32
	YResVirtual  uint32
	XOffset      uint32
	YOffset      uint32
	BitsPerPixel uint32
	Grayscale    uint32
	Red          fbBitfield
	Green        fbBitfield
	Blue         fbBitfield
	Transp       fbBitfield
	Nonstd       uint32
	Activate     uint32
	Height       uint32
	Width        uint32
	AccelFlags   uint32
	PixClock     uint32
	LeftMargin   uint32
	RightMargin  uint32
	UpperMargin  uint32
	LowerMargin  uint32
	HSyncLen     uint32
	VSyncLen     uint32
	Sync         uint32
	VMode        uint32
	Rotate       uint32
	Colorspace   uint32
	Reserved     [4]uint32
}

type fbFixScreenInfo struct {
	ID           [16]byte
	SmemStart    uintptr
	SmemLen      uint32
	Type         uint32
	TypeAux      uint32
	Visual       uint32
	XPanStep     uint16
	YPanStep     uint16
	YWrapStep    uint16
	_            uint16
	LineLength   uint32
	MMIOStart    uintptr
	MMIOLen      uint32
	Accel        uint32
	Capabilities uint16
	Reserved     [2]uint16
}

// LinuxFBBackend renders directly to a Linux /dev/fbN framebuffer via mmap.
type LinuxFBBackend struct {
	mu   sync.Mutex
	file *os.File
	mem  []byte
	info DisplayInfo
	buf  []byte // reused conversion buffer, guarded by mu
}

func openLinuxFB(path string) (*LinuxFBBackend, error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	var vinfo fbVarScreenInfo
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), fbioGetVScreenInfo, uintptr(unsafe.Pointer(&vinfo))); errno != 0 {
		_ = f.Close()
		return nil, errno
	}
	var finfo fbFixScreenInfo
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), fbioGetFScreenInfo, uintptr(unsafe.Pointer(&finfo))); errno != 0 {
		_ = f.Close()
		return nil, errno
	}
	if vinfo.XRes == 0 || vinfo.YRes == 0 || finfo.SmemLen == 0 {
		_ = f.Close()
		return nil, errors.New("invalid framebuffer geometry")
	}
	mem, err := syscall.Mmap(int(f.Fd()), 0, int(finfo.SmemLen), syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_SHARED)
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return &LinuxFBBackend{
		file: f,
		mem:  mem,
		info: DisplayInfo{
			Backend:    "fbdev",
			Device:     path,
			Width:      int(vinfo.XRes),
			Height:     int(vinfo.YRes),
			BitsPerPx:  int(vinfo.BitsPerPixel),
			LineLength: int(finfo.LineLength),
		},
	}, nil
}

func (l *LinuxFBBackend) Info() DisplayInfo {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.info
}

func (l *LinuxFBBackend) Flush(c *Canvas) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	var frame []byte
	switch l.info.BitsPerPx {
	case 16:
		l.buf = c.ConvertRGB565Into(l.buf, l.info.LineLength)
		frame = l.buf
	case 32:
		l.buf = c.ConvertXRGB8888Into(l.buf, l.info.LineLength)
		frame = l.buf
	default:
		return fmt.Errorf("unsupported fbdev bpp: %d", l.info.BitsPerPx)
	}
	n := len(frame)
	if n > len(l.mem) {
		n = len(l.mem)
	}
	copy(l.mem[:n], frame[:n])
	l.info.FramesDrawn++
	return nil
}

func (l *LinuxFBBackend) SetBlank(blank bool) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	arg := uintptr(fbBlankUnblank)
	if blank {
		arg = uintptr(fbBlankPowerdown)
	}
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, l.file.Fd(), fbioBlank, arg)
	l.info.Blanked = blank
	if errno != 0 {
		return errno
	}
	return nil
}

func (l *LinuxFBBackend) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	var err1, err2 error
	if l.mem != nil {
		err1 = syscall.Munmap(l.mem)
		l.mem = nil
	}
	if l.file != nil {
		err2 = l.file.Close()
		l.file = nil
	}
	return errors.Join(err1, err2)
}

// DisplayManager owns the watch canvas and active framebuffer backend.
type DisplayManager struct {
	mu      sync.Mutex
	fbPath  string
	backend DisplayBackend
	canvas  *Canvas
	logs    *RingLog
}

func openDisplayBackend(fbPath string, logs *RingLog) DisplayBackend {
	tryDRM := fbPath == "" || fbPath == defaultFBDevice
	if fbPath == "" {
		fbPath = defaultFBDevice
	}
	var drmErr error
	if tryDRM {
		if drm, err := openLinuxDRM(defaultDRMDevice); err == nil {
			if logs != nil {
				info := drm.Info()
				logs.Log("info", "display", "opened DRM/KMS %s (%dx%d %dbpp)", defaultDRMDevice, info.Width, info.Height, info.BitsPerPx)
			}
			return drm
		} else {
			drmErr = err
		}
	}
	if fb, err := openLinuxFB(fbPath); err == nil {
		if logs != nil {
			info := fb.Info()
			logs.Log("info", "display", "opened %s (%dx%d %dbpp)", fbPath, info.Width, info.Height, info.BitsPerPx)
		}
		return fb
	} else {
		if logs != nil {
			logs.Log("info", "display", "drm(%v)/fbdev(%v) unavailable; using %dx%d memory backend", drmErr, err, defaultWatchSize, defaultWatchSize)
		}
		return newMemoryDisplayBackend(defaultWatchSize, defaultWatchSize, 32)
	}
}

func newDisplayManager(fbPath string, logs *RingLog) *DisplayManager {
	backend := openDisplayBackend(fbPath, logs)
	info := backend.Info()
	return &DisplayManager{
		fbPath:  fbPath,
		backend: backend,
		canvas:  newCanvas(info.Width, info.Height),
		logs:    logs,
	}
}

// Reinit re-probes DRM/KMS and fbdev after dynamic display module loading.
func (d *DisplayManager) Reinit() DisplayInfo {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.backend != nil {
		_ = d.backend.Close()
	}
	d.backend = openDisplayBackend(d.fbPath, d.logs)
	info := d.backend.Info()
	d.canvas = newCanvas(info.Width, info.Height)
	return info
}

func (d *DisplayManager) Info() DisplayInfo {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.backend.Info()
}

func (d *DisplayManager) SetBlank(blank bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.backend.SetBlank(blank)
}

func (d *DisplayManager) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.backend.Close()
}

// RenderStatusCard draws the SpellboundOS circular OLED status watchface and flushes it.
func (d *DisplayManager) RenderStatusCard(now time.Time, powerSnap PowerSnapshot, serviceCount int, alertLine string) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	c := d.canvas
	c.Clear(colorBlack)
	cx, cy := c.Width/2, c.Height/2
	outerR := min(cx, cy) - 6

	// Outer dim track + battery progress ring
	c.DrawArc(cx, cy, outerR, 10, 1.0, colorSurface)
	batFrac := 1.0
	batCol := colorOrange
	batLabel := "BAT --"
	if powerSnap.Battery.Present && powerSnap.Battery.Capacity >= 0 {
		batFrac = float64(powerSnap.Battery.Capacity) / 100.0
		batLabel = fmt.Sprintf("BAT %d%%", powerSnap.Battery.Capacity)
		switch {
		case powerSnap.Battery.Charging:
			batCol = colorGreen
		case powerSnap.Battery.Critical():
			batCol = colorRed
		case powerSnap.Battery.Low():
			batCol = colorOrange
		default:
			batCol = colorOrange
		}
	}
	c.DrawArc(cx, cy, outerR, 10, batFrac, batCol)

	// Header
	c.DrawTextCentered(cy-105, "SPELLBOUND OS", 2, colorOrange)
	// Clock
	c.DrawTextCentered(cy-45, now.Format("15:04"), 6, colorWhite)
	// Telemetry line
	c.DrawTextCentered(cy+28, fmt.Sprintf("%s  SVC %d", batLabel, serviceCount), 2, colorMuted)
	// Optional alert badge (e.g., Nostr zap/like/comment)
	if alertLine != "" {
		c.DrawTextCentered(cy+68, alertLine, 2, colorRose)
	}

	return d.backend.Flush(c)
}

func (d *DisplayManager) SnapshotPPM() []byte {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.canvas.EncodePPM()
}

func runDisplayCommand(out io.Writer, args []string, rt *osRuntime) error {
	if rt == nil || rt.display == nil {
		return errors.New("display manager unavailable")
	}
	if len(args) == 0 || (len(args) == 1 && args[0] == "info") {
		info := rt.display.Info()
		fmt.Fprintf(out, "Display: backend=%s %dx%d %dbpp stride=%d blanked=%v frames=%d\n",
			info.Backend, info.Width, info.Height, info.BitsPerPx, info.LineLength, info.Blanked, info.FramesDrawn)
		return nil
	}
	switch args[0] {
	case "probe":
		if len(args) != 1 {
			return errors.New("usage: display probe")
		}
		fmt.Fprintf(out, "sysfs drm: %v\n", listDirNames("/sys/class/drm"))
		fmt.Fprintf(out, "sysfs backlight: %v\n", listDirNames(defaultBacklightDir))
		report, err := probeLinuxDRM(defaultDRMDevice)
		if err != nil {
			fmt.Fprintf(out, "DRM probe error: %v\n", err)
			return nil
		}
		fmt.Fprint(out, report)
		return nil
	case "reinit":
		if len(args) != 1 {
			return errors.New("usage: display reinit")
		}
		info := rt.display.Reinit()
		fmt.Fprintf(out, "Display reinitialized: backend=%s %dx%d %dbpp stride=%d\n",
			info.Backend, info.Width, info.Height, info.BitsPerPx, info.LineLength)
		if rt.power != nil {
			if name, pct, ok := rt.power.RediscoverBacklight(); ok {
				fmt.Fprintf(out, "Backlight discovered: %s (%d%%)\n", name, pct)
			}
		}
		if rt.ui != nil {
			_ = rt.ui.Render()
		}
		return nil
	case "blank":
		if len(args) != 2 || (args[1] != "on" && args[1] != "off") {
			return errors.New("usage: display blank on|off")
		}
		if err := rt.display.SetBlank(args[1] == "on"); err != nil {
			return err
		}
		fmt.Fprintf(out, "Display blank=%s\n", args[1])
		return nil
	case "test-card":
		if len(args) > 2 {
			return errors.New("usage: display test-card [output.ppm]")
		}
		var snap PowerSnapshot
		if rt.power != nil {
			snap = rt.power.Snapshot()
		}
		svcCount := 0
		if rt.sup != nil {
			svcCount = len(rt.sup.Snapshot())
		}
		now := time.Now()
		if rt.clock != nil {
			now = rt.clock.LocalTime(now)
		}
		if err := rt.display.RenderStatusCard(now, snap, svcCount, "NOSTR READY"); err != nil {
			return err
		}
		if len(args) == 2 {
			if err := os.WriteFile(args[1], rt.display.SnapshotPPM(), 0o644); err != nil {
				return err
			}
			fmt.Fprintf(out, "Rendered test card to %s\n", args[1])
			return nil
		}
		info := rt.display.Info()
		fmt.Fprintf(out, "Rendered test card (frames=%d)\n", info.FramesDrawn)
		return nil
	default:
		return errors.New("usage: display info | probe | reinit | blank on|off | test-card [output.ppm]")
	}
}
