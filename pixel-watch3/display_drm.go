//go:build linux

package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const (
	defaultDRMDevice = "/dev/dri/card0"

	drmModeConnected     = 1
	drmModeConnectorDSI  = 16
	drmModeTypePreferred = 1 << 3

	drmIoctlModeGetResources = 0xC04064A0 // _IOWR('d', 0xA0, 64)
	drmIoctlModeSetCRTC      = 0xC06864A2 // _IOWR('d', 0xA2, 104)
	drmIoctlModeGetEncoder   = 0xC01464A6 // _IOWR('d', 0xA6, 20)
	drmIoctlModeGetConnector = 0xC05064A7 // _IOWR('d', 0xA7, 80)
	drmIoctlModeAddFB        = 0xC01C64AE // _IOWR('d', 0xAE, 28)
	drmIoctlModeRmFB         = 0xC00464AF // _IOWR('d', 0xAF, 4)
	drmIoctlModeDirtyFB      = 0xC01864B1 // _IOWR('d', 0xB1, 24)
	drmIoctlModeCreateDumb   = 0xC02064B2 // _IOWR('d', 0xB2, 32)
	drmIoctlModeMapDumb      = 0xC01064B3 // _IOWR('d', 0xB3, 16)
	drmIoctlModeDestroyDumb  = 0xC00464B4 // _IOWR('d', 0xB4, 4)
)

// Linux uapi/drm/drm_mode.h structs (64-bit little-endian ABI).

type drmModeCardRes struct {
	FBIDPtr        uint64
	CRTCIDPtr      uint64
	ConnectorIDPtr uint64
	EncoderIDPtr   uint64
	CountFBs       uint32
	CountCRTCs     uint32
	CountConns     uint32
	CountEncoders  uint32
	MinWidth       uint32
	MaxWidth       uint32
	MinHeight      uint32
	MaxHeight      uint32
}

type drmModeModeInfo struct {
	Clock      uint32
	HDisplay   uint16
	HSyncStart uint16
	HSyncEnd   uint16
	HTotal     uint16
	HSkew      uint16
	VDisplay   uint16
	VSyncStart uint16
	VSyncEnd   uint16
	VTotal     uint16
	VScan      uint16
	VRefresh   uint32
	Flags      uint32
	Type       uint32
	Name       [32]byte
}

type drmModeGetConnector struct {
	EncodersPtr     uint64
	ModesPtr        uint64
	PropsPtr        uint64
	PropValuesPtr   uint64
	CountModes      uint32
	CountProps      uint32
	CountEncoders   uint32
	EncoderID       uint32
	ConnectorID     uint32
	ConnectorType   uint32
	ConnectorTypeID uint32
	Connection      uint32
	MMWidth         uint32
	MMHeight        uint32
	Subpixel        uint32
	Pad             uint32
}

type drmModeGetEncoder struct {
	EncoderID      uint32
	EncoderType    uint32
	CRTCID         uint32
	PossibleCRTCs  uint32
	PossibleClones uint32
}

type drmModeCreateDumb struct {
	Height uint32
	Width  uint32
	BPP    uint32
	Flags  uint32
	Handle uint32
	Pitch  uint32
	Size   uint64
}

type drmModeMapDumb struct {
	Handle uint32
	Pad    uint32
	Offset uint64
}

type drmModeDestroyDumb struct {
	Handle uint32
}

type drmModeFBCmd struct {
	FBID   uint32
	Width  uint32
	Height uint32
	Pitch  uint32
	BPP    uint32
	Depth  uint32
	Handle uint32
}

type drmModeCRTC struct {
	SetConnectorsPtr uint64
	CountConnectors  uint32
	CRTCID           uint32
	FBID             uint32
	X                uint32
	Y                uint32
	GammaSize        uint32
	ModeValid        uint32
	Mode             drmModeModeInfo
}

type drmModeFBDirtyCmd struct {
	FBID     uint32
	Flags    uint32
	Color    uint32
	NumClips uint32
	ClipsPtr uint64
}

type drmClipRect struct {
	X1 uint16
	Y1 uint16
	X2 uint16
	Y2 uint16
}

func drmModeName(raw [32]byte) string {
	if idx := bytes.IndexByte(raw[:], 0); idx >= 0 {
		return string(raw[:idx])
	}
	return string(raw[:])
}

func selectPreferredDRMMode(modes []drmModeModeInfo) drmModeModeInfo {
	if len(modes) == 0 {
		return drmModeModeInfo{}
	}
	best := modes[0]
	bestPref := best.Type&drmModeTypePreferred != 0
	bestArea := int(best.HDisplay) * int(best.VDisplay)
	for _, m := range modes[1:] {
		pref := m.Type&drmModeTypePreferred != 0
		area := int(m.HDisplay) * int(m.VDisplay)
		if (pref && !bestPref) || (pref == bestPref && area > bestArea) {
			best = m
			bestPref = pref
			bestArea = area
		}
	}
	return best
}

// writeAligned32 copies src into dst using 4-byte naturally aligned stores so
// writes into ARM64 write-combined/device-mapped DRM buffers never issue
// unaligned multi-word/SIMD accesses.
func writeAligned32(dst, src []byte) {
	n := min(len(dst), len(src))
	words := n / 4
	if words > 0 && uintptr(unsafe.Pointer(&dst[0]))%4 == 0 {
		dstWords := unsafe.Slice((*uint32)(unsafe.Pointer(&dst[0])), words)
		for i := 0; i < words; i++ {
			off := i * 4
			dstWords[i] = binary.LittleEndian.Uint32(src[off : off+4])
		}
		for i := words * 4; i < n; i++ {
			dst[i] = src[i]
		}
		return
	}
	for i := 0; i < n; i++ {
		dst[i] = src[i]
	}
}

// probeLinuxDRM inspects DRM/KMS connectors, CRTCs, and modes strictly read-only.
func probeLinuxDRM(path string) (string, error) {
	if path == "" {
		path = defaultDRMDevice
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	fd := f.Fd()

	var res drmModeCardRes
	if err := drmIoctl(fd, drmIoctlModeGetResources, unsafe.Pointer(&res)); err != nil {
		return "", fmt.Errorf("drm getresources: %w", err)
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "DRM %s: conns=%d crtcs=%d encs=%d fbs=%d limits=%dx%d..%dx%d\n",
		path, res.CountConns, res.CountCRTCs, res.CountEncoders, res.CountFBs,
		res.MinWidth, res.MinHeight, res.MaxWidth, res.MaxHeight)
	if res.CountConns == 0 {
		return sb.String(), nil
	}

	conns := make([]uint32, res.CountConns)
	crtcs := make([]uint32, max(1, int(res.CountCRTCs)))
	encs := make([]uint32, max(1, int(res.CountEncoders)))
	fbs := make([]uint32, max(1, int(res.CountFBs)))
	res.ConnectorIDPtr = uint64(uintptr(unsafe.Pointer(&conns[0])))
	if res.CountCRTCs > 0 {
		res.CRTCIDPtr = uint64(uintptr(unsafe.Pointer(&crtcs[0])))
	}
	if res.CountEncoders > 0 {
		res.EncoderIDPtr = uint64(uintptr(unsafe.Pointer(&encs[0])))
	}
	if res.CountFBs > 0 {
		res.FBIDPtr = uint64(uintptr(unsafe.Pointer(&fbs[0])))
	}
	err = drmIoctl(fd, drmIoctlModeGetResources, unsafe.Pointer(&res))
	runtime.KeepAlive(conns)
	runtime.KeepAlive(crtcs)
	runtime.KeepAlive(encs)
	runtime.KeepAlive(fbs)
	if err != nil {
		return "", fmt.Errorf("drm populate resources: %w", err)
	}
	fmt.Fprintf(&sb, "  CRTC IDs: %v\n", crtcs[:res.CountCRTCs])

	for _, cid := range conns {
		var conn drmModeGetConnector
		conn.ConnectorID = cid
		if err := drmIoctl(fd, drmIoctlModeGetConnector, unsafe.Pointer(&conn)); err != nil {
			fmt.Fprintf(&sb, "  conn[%d]: error %v\n", cid, err)
			continue
		}
		var modes []drmModeModeInfo
		if conn.CountModes > 0 {
			modes = make([]drmModeModeInfo, conn.CountModes)
			connEncs := make([]uint32, max(1, int(conn.CountEncoders)))
			conn.ModesPtr = uint64(uintptr(unsafe.Pointer(&modes[0])))
			if conn.CountEncoders > 0 {
				conn.EncodersPtr = uint64(uintptr(unsafe.Pointer(&connEncs[0])))
			}
			conn.CountProps = 0
			_ = drmIoctl(fd, drmIoctlModeGetConnector, unsafe.Pointer(&conn))
			runtime.KeepAlive(modes)
			runtime.KeepAlive(connEncs)
		}
		fmt.Fprintf(&sb, "  conn[%d]: type=%d.%d status=%d enc=%d mm=%dx%d modes=%d\n",
			cid, conn.ConnectorType, conn.ConnectorTypeID, conn.Connection, conn.EncoderID,
			conn.MMWidth, conn.MMHeight, len(modes))
		for i, m := range modes {
			fmt.Fprintf(&sb, "    mode[%d]: %dx%d@%dHz clock=%d type=0x%x flags=0x%x name=%q\n",
				i, m.HDisplay, m.VDisplay, m.VRefresh, m.Clock, m.Type, m.Flags, drmModeName(m.Name))
		}
	}
	return sb.String(), nil
}

func drmIoctl(fd uintptr, req uintptr, arg unsafe.Pointer) error {
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, req, uintptr(arg))
	if errno != 0 {
		return errno
	}
	return nil
}

// LinuxDRMBackend renders directly to a Linux DRM/KMS dumb buffer (/dev/dri/card0).
type LinuxDRMBackend struct {
	mu         sync.Mutex
	file       *os.File
	mem        []byte
	info       DisplayInfo
	connID     uint32
	crtcID     uint32
	fbID       uint32
	dumbHandle uint32
	mode       drmModeModeInfo
	buf        []byte // reused conversion buffer, guarded by mu
	prev       []byte // the last frame as RGB, to skip rows that did not change
	prevOK     bool   // prev holds what the panel shows

	convertTook time.Duration // the last flush, for ui perf
	copyTook    time.Duration
	flipTook    time.Duration
}

func openLinuxDRM(path string) (*LinuxDRMBackend, error) {
	if path == "" {
		path = defaultDRMDevice
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	fd := f.Fd()

	var res drmModeCardRes
	if err := drmIoctl(fd, drmIoctlModeGetResources, unsafe.Pointer(&res)); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("drm getresources: %w", err)
	}
	if res.CountConns == 0 || res.CountCRTCs == 0 {
		_ = f.Close()
		return nil, errors.New("drm device has no connectors or CRTCs")
	}

	conns := make([]uint32, res.CountConns)
	crtcs := make([]uint32, res.CountCRTCs)
	encs := make([]uint32, max(1, int(res.CountEncoders)))
	fbs := make([]uint32, max(1, int(res.CountFBs)))
	res.ConnectorIDPtr = uint64(uintptr(unsafe.Pointer(&conns[0])))
	res.CRTCIDPtr = uint64(uintptr(unsafe.Pointer(&crtcs[0])))
	if res.CountEncoders > 0 {
		res.EncoderIDPtr = uint64(uintptr(unsafe.Pointer(&encs[0])))
	}
	if res.CountFBs > 0 {
		res.FBIDPtr = uint64(uintptr(unsafe.Pointer(&fbs[0])))
	}
	if err := drmIoctl(fd, drmIoctlModeGetResources, unsafe.Pointer(&res)); err != nil {
		runtime.KeepAlive(conns)
		runtime.KeepAlive(crtcs)
		runtime.KeepAlive(encs)
		runtime.KeepAlive(fbs)
		_ = f.Close()
		return nil, fmt.Errorf("drm populate resources: %w", err)
	}
	runtime.KeepAlive(conns)
	runtime.KeepAlive(crtcs)
	runtime.KeepAlive(encs)
	runtime.KeepAlive(fbs)

	var chosenConn uint32
	var chosenCRTC uint32
	var chosenMode drmModeModeInfo
	var chosenType uint32
	found := false

	for _, cid := range conns {
		var conn drmModeGetConnector
		conn.ConnectorID = cid
		if err := drmIoctl(fd, drmIoctlModeGetConnector, unsafe.Pointer(&conn)); err != nil {
			continue
		}
		if conn.Connection != drmModeConnected || conn.CountModes == 0 {
			continue
		}
		modes := make([]drmModeModeInfo, conn.CountModes)
		connEncs := make([]uint32, max(1, int(conn.CountEncoders)))
		conn.ModesPtr = uint64(uintptr(unsafe.Pointer(&modes[0])))
		if conn.CountEncoders > 0 {
			conn.EncodersPtr = uint64(uintptr(unsafe.Pointer(&connEncs[0])))
		}
		// Zero props counts so kernel skips prop copy.
		conn.CountProps = 0
		err := drmIoctl(fd, drmIoctlModeGetConnector, unsafe.Pointer(&conn))
		runtime.KeepAlive(modes)
		runtime.KeepAlive(connEncs)
		if err != nil {
			continue
		}
		candMode := selectPreferredDRMMode(modes)
		var candCRTC uint32
		if conn.EncoderID != 0 {
			var enc drmModeGetEncoder
			enc.EncoderID = conn.EncoderID
			if drmIoctl(fd, drmIoctlModeGetEncoder, unsafe.Pointer(&enc)) == nil {
				if enc.CRTCID != 0 {
					candCRTC = enc.CRTCID
				} else if enc.PossibleCRTCs != 0 {
					for i, crtcID := range crtcs {
						if enc.PossibleCRTCs&(1<<uint(i)) != 0 {
							candCRTC = crtcID
							break
						}
					}
				}
			}
		}
		if candCRTC == 0 {
			candCRTC = crtcs[0]
		}
		if !found || (conn.ConnectorType == drmModeConnectorDSI && chosenType != drmModeConnectorDSI) {
			chosenConn = cid
			chosenMode = candMode
			chosenCRTC = candCRTC
			chosenType = conn.ConnectorType
			found = true
			if conn.ConnectorType == drmModeConnectorDSI {
				break
			}
		}
	}
	if !found {
		_ = f.Close()
		return nil, errors.New("no connected DRM display panel found")
	}

	create := drmModeCreateDumb{
		Width:  uint32(chosenMode.HDisplay),
		Height: uint32(chosenMode.VDisplay),
		BPP:    32,
	}
	if err := drmIoctl(fd, drmIoctlModeCreateDumb, unsafe.Pointer(&create)); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("drm create dumb: %w", err)
	}

	cleanupDumb := func() {
		d := drmModeDestroyDumb{Handle: create.Handle}
		_ = drmIoctl(fd, drmIoctlModeDestroyDumb, unsafe.Pointer(&d))
		_ = f.Close()
	}

	fbCmd := drmModeFBCmd{
		Width:  create.Width,
		Height: create.Height,
		Pitch:  create.Pitch,
		BPP:    32,
		Depth:  24,
		Handle: create.Handle,
	}
	if err := drmIoctl(fd, drmIoctlModeAddFB, unsafe.Pointer(&fbCmd)); err != nil {
		cleanupDumb()
		return nil, fmt.Errorf("drm addfb: %w", err)
	}

	mapReq := drmModeMapDumb{Handle: create.Handle}
	if err := drmIoctl(fd, drmIoctlModeMapDumb, unsafe.Pointer(&mapReq)); err != nil {
		fbID := fbCmd.FBID
		_ = drmIoctl(fd, drmIoctlModeRmFB, unsafe.Pointer(&fbID))
		cleanupDumb()
		return nil, fmt.Errorf("drm map dumb: %w", err)
	}

	mem, err := syscall.Mmap(int(fd), int64(mapReq.Offset), int(create.Size), syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_SHARED)
	if err != nil {
		fbID := fbCmd.FBID
		_ = drmIoctl(fd, drmIoctlModeRmFB, unsafe.Pointer(&fbID))
		cleanupDumb()
		return nil, fmt.Errorf("drm mmap: %w", err)
	}

	b := &LinuxDRMBackend{
		file:       f,
		mem:        mem,
		connID:     chosenConn,
		crtcID:     chosenCRTC,
		fbID:       fbCmd.FBID,
		dumbHandle: create.Handle,
		mode:       chosenMode,
		info: DisplayInfo{
			Backend:    "drm-kms",
			Device:     path,
			Width:      int(create.Width),
			Height:     int(create.Height),
			BitsPerPx:  32,
			LineLength: int(create.Pitch),
		},
	}
	if err := b.applyCRTC(false); err != nil {
		_ = b.Close()
		return nil, fmt.Errorf("drm setcrtc: %w", err)
	}
	return b, nil
}

func (d *LinuxDRMBackend) applyCRTC(blank bool) error {
	var crtc drmModeCRTC
	crtc.CRTCID = d.crtcID
	var connID uint32
	if !blank {
		connID = d.connID
		crtc.SetConnectorsPtr = uint64(uintptr(unsafe.Pointer(&connID)))
		crtc.CountConnectors = 1
		crtc.FBID = d.fbID
		crtc.ModeValid = 1
		crtc.Mode = d.mode
	}
	err := drmIoctl(d.file.Fd(), drmIoctlModeSetCRTC, unsafe.Pointer(&crtc))
	runtime.KeepAlive(&connID)
	return err
}

func (d *LinuxDRMBackend) Info() DisplayInfo {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.info
}

func (d *LinuxDRMBackend) Flush(c *Canvas) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	t0 := time.Now()
	stride := d.info.LineLength
	rows := c.Height
	if len(d.mem) >= stride*(c.Height-1)+c.Width*4 {
		// One pass from the canvas into the scan-out buffer; rows identical to
		// the last frame are left alone. The first frame, and the first after
		// the panel was blanked, writes everything.
		if len(d.prev) != len(c.Pixels) {
			d.prev, d.prevOK = make([]byte, len(c.Pixels)), false
		}
		if d.prevOK {
			rows = c.presentXRGB8888(d.mem, stride, d.prev)
		} else {
			rows = c.presentXRGB8888(d.mem, stride, nil)
			copy(d.prev, c.Pixels)
			d.prevOK = true
		}
	} else {
		d.buf = c.ConvertXRGB8888Into(d.buf, stride)
		writeAligned32(d.mem, d.buf)
	}
	t1 := time.Now()
	d.info.FramesDrawn++
	if rows == 0 {
		// Nothing changed: the panel already shows this frame.
		d.convertTook, d.copyTook, d.flipTook = t1.Sub(t0), 0, 0
		return nil
	}
	// Mark framebuffer dirty for MIPI DSI command-mode OLED panels (ignore ENOSYS).
	// The whole frame goes to the panel: a partial update has not been tried on it.
	clip := drmClipRect{
		X1: 0,
		Y1: 0,
		X2: uint16(d.info.Width),
		Y2: uint16(d.info.Height),
	}
	dirty := drmModeFBDirtyCmd{
		FBID:     d.fbID,
		NumClips: 1,
		ClipsPtr: uint64(uintptr(unsafe.Pointer(&clip))),
	}
	_ = drmIoctl(d.file.Fd(), drmIoctlModeDirtyFB, unsafe.Pointer(&dirty))
	runtime.KeepAlive(&clip)
	d.convertTook, d.copyTook, d.flipTook = t1.Sub(t0), 0, time.Since(t1)
	return nil
}

// lastFlush is how long the last flush spent converting the canvas and then
// writing it to the scan-out buffer and telling the panel (for `ui perf`).
func (d *LinuxDRMBackend) lastFlush() (convert, copied, flip time.Duration) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.convertTook, d.copyTook, d.flipTook
}

func (d *LinuxDRMBackend) SetBlank(blank bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.prevOK = false // whatever the panel shows after a blank must be written again
	err := d.applyCRTC(blank)
	if err == nil {
		// Blanked says what the panel does, not what was asked: after a failed
		// switch it keeps the old value, so the power manager sees the mismatch
		// and tries again.
		d.info.Blanked = blank
	}
	return err
}

func (d *LinuxDRMBackend) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	var errs []error
	if d.mem != nil {
		errs = append(errs, syscall.Munmap(d.mem))
		d.mem = nil
	}
	if d.file != nil {
		fd := d.file.Fd()
		if d.fbID != 0 {
			fbID := d.fbID
			_ = drmIoctl(fd, drmIoctlModeRmFB, unsafe.Pointer(&fbID))
			d.fbID = 0
		}
		if d.dumbHandle != 0 {
			destroy := drmModeDestroyDumb{Handle: d.dumbHandle}
			_ = drmIoctl(fd, drmIoctlModeDestroyDumb, unsafe.Pointer(&destroy))
			d.dumbHandle = 0
		}
		errs = append(errs, d.file.Close())
		d.file = nil
	}
	return errors.Join(errs...)
}
