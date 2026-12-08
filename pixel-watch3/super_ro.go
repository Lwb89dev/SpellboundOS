//go:build linux

package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

const (
	lpGeometryOffset = 4096
	lpGeometryMagic  = 0x616c4467 // "gDla"
	lpHeaderMagic    = 0x414C5030 // "0PLA"
	lpSectorSize     = 512

	loopCtlGetFree = 0x4C82
	loopSetFD      = 0x4C00
	loopClrFD      = 0x4C01
	loopSetStatus64 = 0x4C04
	loFlagsReadOnly = 1
)

// LPPartitionExtent describes a read-only linear extent inside Android's super partition.
type LPPartitionExtent struct {
	Name        string
	OffsetBytes uint64
	SizeBytes   uint64
}

type lpTableDesc struct {
	Offset     uint32
	NumEntries uint32
	EntrySize  uint32
}

// parseLPMetadata parses Android dynamic partition metadata (liblp v10) strictly read-only.
func parseLPMetadata(superPath string) ([]LPPartitionExtent, error) {
	f, err := os.OpenFile(superPath, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var geom [64]byte
	if _, err := f.ReadAt(geom[:], lpGeometryOffset); err != nil {
		return nil, fmt.Errorf("read lp geometry: %w", err)
	}
	if binary.LittleEndian.Uint32(geom[0:4]) != lpGeometryMagic {
		return nil, fmt.Errorf("invalid lp geometry magic: 0x%x", binary.LittleEndian.Uint32(geom[0:4]))
	}
	metaMaxSize := binary.LittleEndian.Uint32(geom[40:44])
	if metaMaxSize < 512 || metaMaxSize > 4*1024*1024 {
		return nil, fmt.Errorf("implausible lp metadata max size: %d", metaMaxSize)
	}

	// Primary metadata begins immediately after the two 4096-byte geometry blocks (offset 8192).
	const primaryMetaOff = 8192
	meta := make([]byte, metaMaxSize)
	if _, err := f.ReadAt(meta, primaryMetaOff); err != nil {
		return nil, fmt.Errorf("read lp metadata: %w", err)
	}
	if binary.LittleEndian.Uint32(meta[0:4]) != lpHeaderMagic {
		return nil, fmt.Errorf("invalid lp metadata header magic: 0x%x", binary.LittleEndian.Uint32(meta[0:4]))
	}
	headerSize := binary.LittleEndian.Uint32(meta[8:12])
	tablesSize := binary.LittleEndian.Uint32(meta[44:48])
	if int(headerSize)+int(tablesSize) > len(meta) {
		return nil, errors.New("lp metadata tables exceed buffer")
	}

	readDesc := func(off int) lpTableDesc {
		return lpTableDesc{
			Offset:     binary.LittleEndian.Uint32(meta[off : off+4]),
			NumEntries: binary.LittleEndian.Uint32(meta[off+4 : off+8]),
			EntrySize:  binary.LittleEndian.Uint32(meta[off+8 : off+12]),
		}
	}
	// LpMetadataHeader v10 layout:
	// 0:magic(4) 4:major(2) 6:minor(2) 8:header_size(4) 12:header_checksum(32)
	// 44:tables_size(4) 48:tables_checksum(32) 80:partitions(12) 92:extents(12)
	partDesc := readDesc(80)
	extDesc := readDesc(92)
	if partDesc.EntrySize < 52 || extDesc.EntrySize < 24 {
		return nil, errors.New("invalid lp table entry sizes")
	}

	tables := meta[headerSize : headerSize+tablesSize]
	var out []LPPartitionExtent
	for i := uint32(0); i < partDesc.NumEntries; i++ {
		pOff := int(partDesc.Offset + i*partDesc.EntrySize)
		if pOff+int(partDesc.EntrySize) > len(tables) {
			break
		}
		p := tables[pOff : pOff+int(partDesc.EntrySize)]
		nameBytes := p[0:36]
		if nul := bytes.IndexByte(nameBytes, 0); nul >= 0 {
			nameBytes = nameBytes[:nul]
		}
		name := strings.TrimSpace(string(nameBytes))
		firstExt := binary.LittleEndian.Uint32(p[40:44])
		numExt := binary.LittleEndian.Uint32(p[44:48])
		if name == "" || numExt == 0 {
			continue
		}
		// Use the first linear extent (vendor_dlkm / vendor are contiguous on stock factory images).
		eOff := int(extDesc.Offset + firstExt*extDesc.EntrySize)
		if eOff+int(extDesc.EntrySize) > len(tables) {
			continue
		}
		e := tables[eOff : eOff+int(extDesc.EntrySize)]
		numSectors := binary.LittleEndian.Uint64(e[0:8])
		targetType := binary.LittleEndian.Uint32(e[8:12])
		targetData := binary.LittleEndian.Uint64(e[12:20])
		if targetType != 0 || numSectors == 0 { // 0 == LP_TARGET_TYPE_LINEAR
			continue
		}
		out = append(out, LPPartitionExtent{
			Name:        name,
			OffsetBytes: targetData * lpSectorSize,
			SizeBytes:   numSectors * lpSectorSize,
		})
	}
	return out, nil
}

// Linux struct loop_info64 (232 bytes, uapi/linux/loop.h).
type loopInfo64 struct {
	Device         uint64
	Inode          uint64
	Rdevice        uint64
	Offset         uint64
	Sizelimit      uint64
	Number         uint32
	EncryptType    uint32
	EncryptKeySize uint32
	Flags          uint32
	FileName       [64]byte
	CryptName      [64]byte
	EncryptKey     [32]byte
	Init           [2]uint64
}

// mountSuperPartitionRO attaches an Android super logical partition via a
// strictly read-only loop device (O_RDONLY + LO_FLAGS_READ_ONLY + MS_RDONLY).
func mountSuperPartitionRO(superPath, partName, mountPoint string) (string, error) {
	extents, err := parseLPMetadata(superPath)
	if err != nil {
		return "", err
	}
	var match *LPPartitionExtent
	for i := range extents {
		if extents[i].Name == partName {
			match = &extents[i]
			break
		}
	}
	if match == nil {
		return "", fmt.Errorf("logical partition %q not found in %s", partName, superPath)
	}

	if err := os.MkdirAll(mountPoint, 0o755); err != nil {
		return "", err
	}
	ctl, err := os.OpenFile("/dev/loop-control", os.O_RDWR, 0)
	if err != nil {
		return "", fmt.Errorf("open /dev/loop-control: %w", err)
	}
	defer ctl.Close()

	idx, _, errno := syscall.Syscall(syscall.SYS_IOCTL, ctl.Fd(), loopCtlGetFree, 0)
	if errno != 0 {
		return "", fmt.Errorf("LOOP_CTL_GET_FREE: %w", errno)
	}
	loopPath := fmt.Sprintf("/dev/loop%d", int(idx))

	loopF, err := os.OpenFile(loopPath, os.O_RDONLY, 0)
	if err != nil {
		return "", fmt.Errorf("open %s: %w", loopPath, err)
	}
	defer loopF.Close()

	backF, err := os.OpenFile(superPath, os.O_RDONLY, 0)
	if err != nil {
		return "", fmt.Errorf("open %s ro: %w", superPath, err)
	}
	defer backF.Close()

	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, loopF.Fd(), loopSetFD, backF.Fd()); errno != 0 {
		return "", fmt.Errorf("LOOP_SET_FD %s: %w", loopPath, errno)
	}
	var info loopInfo64
	info.Offset = match.OffsetBytes
	info.Sizelimit = match.SizeBytes
	info.Flags = loFlagsReadOnly
	copy(info.FileName[:], partName)
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, loopF.Fd(), loopSetStatus64, uintptr(unsafe.Pointer(&info))); errno != 0 {
		_, _, _ = syscall.Syscall(syscall.SYS_IOCTL, loopF.Fd(), loopClrFD, 0)
		return "", fmt.Errorf("LOOP_SET_STATUS64 %s: %w", loopPath, errno)
	}

	flags := uintptr(syscall.MS_RDONLY | syscall.MS_NOSUID | syscall.MS_NODEV)
	var mountErr error
	for _, fsType := range []string{"ext4", "ext2", "erofs"} {
		mountErr = syscall.Mount(loopPath, mountPoint, fsType, flags, "")
		if mountErr == nil {
			return loopPath, nil
		}
	}
	_, _, _ = syscall.Syscall(syscall.SYS_IOCTL, loopF.Fd(), loopClrFD, 0)
	return "", fmt.Errorf("mount %s (%s) ro at %s: %w", loopPath, partName, mountPoint, mountErr)
}

func findSuperDevice() string {
	parts := discoverBootPartitions("/dev/block/by-name", "/dev/block/bootdevice/by-name")
	if len(parts) == 0 {
		parts = discoverSysBlockPartitions("/sys/block")
	}
	for _, p := range parts {
		if p.Name == "super" {
			return p.Target
		}
	}
	return "/dev/mmcblk0p80"
}

func activeSlotSuffix() string {
	raw, err := os.ReadFile("/proc/cmdline")
	if err == nil {
		if s := parseSlotSuffix(string(raw)); s != "" {
			return s
		}
	}
	// Fallback: check which vendor_dlkm_<slot> exists in super.
	exts, err := parseLPMetadata(findSuperDevice())
	if err == nil {
		for _, e := range exts {
			if e.Name == "vendor_dlkm_b" {
				return "_b"
			}
		}
		for _, e := range exts {
			if e.Name == "vendor_dlkm_a" {
				return "_a"
			}
		}
	}
	return "_b"
}

func isMountPoint(path string) bool {
	raw, err := os.ReadFile("/proc/mounts")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[1] == path {
			return true
		}
	}
	return false
}

func mountStockVendorRO() (summary []string, err error) {
	superDev := findSuperDevice()
	slot := activeSlotSuffix()
	targets := []struct {
		part string
		mnt  string
	}{
		{"vendor_dlkm" + slot, "/vendor_dlkm"},
		{"vendor" + slot, "/vendor"},
	}
	for _, t := range targets {
		if isMountPoint(t.mnt) {
			entries, _ := os.ReadDir(t.mnt)
			summary = append(summary, fmt.Sprintf("%s already mounted (%d entries)", t.mnt, len(entries)))
			continue
		}
		loopPath, mErr := mountSuperPartitionRO(superDev, t.part, t.mnt)
		if mErr != nil {
			return summary, fmt.Errorf("%s -> %s: %w", t.part, t.mnt, mErr)
		}
		entries, _ := os.ReadDir(t.mnt)
		summary = append(summary, fmt.Sprintf("%s (%s) mounted RO at %s (%d entries)", t.part, loopPath, t.mnt, len(entries)))
	}
	// Convenience symlink /vendor_dlkm/lib/modules if only /vendor/lib/modules exists or vice versa.
	if _, err := os.Stat("/vendor_dlkm/lib/modules"); err == nil {
		mods, _ := os.ReadDir("/vendor_dlkm/lib/modules")
		summary = append(summary, fmt.Sprintf("vendor_dlkm modules: %d", len(mods)))
	}
	if _, err := os.Stat(filepath.Join("/vendor/firmware", "BCM4381A1_SIP.hcd")); err == nil {
		summary = append(summary, "found /vendor/firmware/BCM4381A1_SIP.hcd")
	}
	return summary, nil
}
