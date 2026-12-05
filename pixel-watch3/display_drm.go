//go:build linux

package main

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"syscall"
	"unsafe"
)

const (
	defaultDRMDevice = "/dev/dri/card0"

	drmModeConnected = 1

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

func drmIoctl(fd uintptr, req uintptr, arg unsafe.Pointer) error {
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, req, uintptr(arg))
	if errno != 0 {
		return errno
	}
	return nil
}

// LinuxDRMBackend renders directly to a Linux DRM/KMS dumb buffer (/dev/dri/card0).
type LinuxDRMBackend struct {
	mu          sync.Mutex
	file        *os.File
	mem         []byte
	info        DisplayInfo
	connID      uint32
	crtcID      uint32
	fbID        uint32
	dumbHandle  uint32
	mode        drmModeModeInfo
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
		_ = f.Close()
		return nil, fmt.Errorf("drm populate resources: %w", err)
	}

	var chosenConn uint32
	var chosenCRTC uint32
	var chosenMode drmModeModeInfo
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
		if err := drmIoctl(fd, drmIoctlModeGetConnector, unsafe.Pointer(&conn)); err != nil {
			continue
		}
		chosenConn = cid
		chosenMode = modes[0]
		if conn.EncoderID != 0 {
			var enc drmModeGetEncoder
			enc.EncoderID = conn.EncoderID
			if drmIoctl(fd, drmIoctlModeGetEncoder, unsafe.Pointer(&enc)) == nil && enc.CRTCID != 0 {
				chosenCRTC = enc.CRTCID
			}
		}
		if chosenCRTC == 0 {
			chosenCRTC = crtcs[0]
		}
		found = true
		break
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
	if !blank {
		connID := d.connID
		crtc.SetConnectorsPtr = uint64(uintptr(unsafe.Pointer(&connID)))
		crtc.CountConnectors = 1
		crtc.FBID = d.fbID
		crtc.ModeValid = 1
		crtc.Mode = d.mode
	}
	return drmIoctl(d.file.Fd(), drmIoctlModeSetCRTC, unsafe.Pointer(&crtc))
}

func (d *LinuxDRMBackend) Info() DisplayInfo {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.info
}

func (d *LinuxDRMBackend) Flush(c *Canvas) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	frame := c.ConvertXRGB8888(d.info.LineLength)
	n := min(len(frame), len(d.mem))
	copy(d.mem[:n], frame[:n])
	// Mark framebuffer dirty for MIPI DSI command-mode OLED panels (ignore ENOSYS).
	dirty := drmModeFBDirtyCmd{FBID: d.fbID}
	_ = drmIoctl(d.file.Fd(), drmIoctlModeDirtyFB, unsafe.Pointer(&dirty))
	d.info.FramesDrawn++
	return nil
}

func (d *LinuxDRMBackend) SetBlank(blank bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	err := d.applyCRTC(blank)
	d.info.Blanked = blank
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
