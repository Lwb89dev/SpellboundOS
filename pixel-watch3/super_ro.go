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

	loopCtlGetFree  = 0x4C82
	loopSetFD       = 0x4C00
	loopClrFD       = 0x4C01
	loopSetStatus64 = 0x4C04
	loFlagsReadOnly = 1

	dmIoctlSize    = 312
	dmVersionMajor = 4
	dmVersionMinor = 0
	dmVersionPatch = 0
	dmReadOnlyFlag = 1 << 0

	dmDevCreate  = 0xC138FD03 // _IOWR(0xFD, 0x03, struct dm_ioctl)
	dmDevRemove  = 0xC138FD04 // _IOWR(0xFD, 0x04, struct dm_ioctl)
	dmDevSuspend = 0xC138FD06 // _IOWR(0xFD, 0x06, struct dm_ioctl)
	dmTableLoad  = 0xC138FD09 // _IOWR(0xFD, 0x09, struct dm_ioctl)
)

// LPExtent is a single contiguous linear sector range inside Android's super partition.
type LPExtent struct {
	TargetSector uint64
	NumSectors   uint64
}

// LPPartitionExtent describes a read-only logical partition inside Android's super partition.
type LPPartitionExtent struct {
	Name        string
	OffsetBytes uint64
	SizeBytes   uint64
	Extents     []LPExtent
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
	slotCount := binary.LittleEndian.Uint32(geom[44:48])
	if metaMaxSize < 512 || metaMaxSize > 4*1024*1024 {
		return nil, fmt.Errorf("implausible lp metadata max size: %d", metaMaxSize)
	}
	if slotCount == 0 || slotCount > 4 {
		slotCount = 2
	}

	// Android liblp super layout:
	//   0..4095     reserved (4096B)
	//   4096..8191  primary LpMetadataGeometry (4096B)
	//   8192..12287 backup  LpMetadataGeometry (4096B)
	//   12288+      primary LpMetadataHeader slots (slot 0, slot 1, ...)
	const primaryMetaOff = 12288
	var out []LPPartitionExtent
	seen := make(map[string]bool)
	var lastErr error
	for slot := uint32(0); slot < slotCount; slot++ {
		metaOff := int64(primaryMetaOff) + int64(slot)*int64(metaMaxSize)
		meta := make([]byte, metaMaxSize)
		if _, err := f.ReadAt(meta, metaOff); err != nil {
			lastErr = fmt.Errorf("read lp metadata slot %d: %w", slot, err)
			continue
		}
		if binary.LittleEndian.Uint32(meta[0:4]) != lpHeaderMagic {
			lastErr = fmt.Errorf("invalid lp metadata header magic at slot %d (off=%d): 0x%x",
				slot, metaOff, binary.LittleEndian.Uint32(meta[0:4]))
			continue
		}
		headerSize := binary.LittleEndian.Uint32(meta[8:12])
		tablesSize := binary.LittleEndian.Uint32(meta[44:48])
		if int(headerSize)+int(tablesSize) > len(meta) {
			lastErr = errors.New("lp metadata tables exceed buffer")
			continue
		}

		readDesc := func(off int) lpTableDesc {
			return lpTableDesc{
				Offset:     binary.LittleEndian.Uint32(meta[off : off+4]),
				NumEntries: binary.LittleEndian.Uint32(meta[off+4 : off+8]),
				EntrySize:  binary.LittleEndian.Uint32(meta[off+8 : off+12]),
			}
		}
		partDesc := readDesc(80)
		extDesc := readDesc(92)
		if partDesc.EntrySize < 52 || extDesc.EntrySize < 24 {
			lastErr = errors.New("invalid lp table entry sizes")
			continue
		}

		tables := meta[headerSize : headerSize+tablesSize]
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
			if name == "" || numExt == 0 || seen[name] {
				continue
			}
			var exts []LPExtent
			var totalSectors uint64
			for k := uint32(0); k < numExt; k++ {
				eOff := int(extDesc.Offset + (firstExt+k)*extDesc.EntrySize)
				if eOff+int(extDesc.EntrySize) > len(tables) {
					break
				}
				e := tables[eOff : eOff+int(extDesc.EntrySize)]
				numSectors := binary.LittleEndian.Uint64(e[0:8])
				targetType := binary.LittleEndian.Uint32(e[8:12])
				targetData := binary.LittleEndian.Uint64(e[12:20])
				if targetType != 0 || numSectors == 0 {
					continue
				}
				exts = append(exts, LPExtent{TargetSector: targetData, NumSectors: numSectors})
				totalSectors += numSectors
			}
			if len(exts) == 0 {
				continue
			}
			seen[name] = true
			out = append(out, LPPartitionExtent{
				Name:        name,
				OffsetBytes: exts[0].TargetSector * lpSectorSize,
				SizeBytes:   totalSectors * lpSectorSize,
				Extents:     exts,
			})
		}
	}
	if len(out) == 0 && lastErr != nil {
		return nil, lastErr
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

// createDMLinearRO builds a strictly read-only device-mapper linear block device
// spanning multiple non-contiguous super extents (e.g., OTA-updated vendor_b).
func createDMLinearRO(superPath string, part LPPartitionExtent) (string, error) {
	ctl, err := os.OpenFile("/dev/mapper/control", os.O_RDWR, 0)
	if err != nil {
		return "", fmt.Errorf("open /dev/mapper/control: %w", err)
	}
	defer ctl.Close()

	initHdr := func(buf []byte, flags uint32) {
		clear(buf[:dmIoctlSize])
		binary.LittleEndian.PutUint32(buf[0:4], dmVersionMajor)
		binary.LittleEndian.PutUint32(buf[4:8], dmVersionMinor)
		binary.LittleEndian.PutUint32(buf[8:12], dmVersionPatch)
		binary.LittleEndian.PutUint32(buf[12:16], uint32(len(buf))) // data_size
		binary.LittleEndian.PutUint32(buf[16:20], dmIoctlSize) // data_start
		binary.LittleEndian.PutUint32(buf[28:32], flags)       // flags
		copy(buf[48:176], part.Name)
	}

	// 1. DM_DEV_CREATE (remove any stale entry first)
	hdr := make([]byte, dmIoctlSize)
	initHdr(hdr, 0)
	_, _, _ = syscall.Syscall(syscall.SYS_IOCTL, ctl.Fd(), dmDevRemove, uintptr(unsafe.Pointer(&hdr[0])))
	initHdr(hdr, dmReadOnlyFlag)
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, ctl.Fd(), dmDevCreate, uintptr(unsafe.Pointer(&hdr[0]))); errno != 0 {
		return "", fmt.Errorf("DM_DEV_CREATE %s: %w", part.Name, errno)
	}
	devNum := binary.LittleEndian.Uint64(hdr[40:48])
	minor := uint32((devNum & 0xFF) | ((devNum >> 12) & 0xFFFFFF00))

	// 2. DM_TABLE_LOAD with DM_READONLY_FLAG and one "linear" target per extent
	var tableBuf bytes.Buffer
	var logicalStart uint64
	for i, ext := range part.Extents {
		params := fmt.Sprintf("%s %d\x00", superPath, ext.TargetSector)
		specLen := 40 + len(params)
		alignedLen := (specLen + 7) &^ 7
		spec := make([]byte, alignedLen)
		binary.LittleEndian.PutUint64(spec[0:8], logicalStart)
		binary.LittleEndian.PutUint64(spec[8:16], ext.NumSectors)
		binary.LittleEndian.PutUint32(spec[16:20], 0) // status
		if i < len(part.Extents)-1 {
			binary.LittleEndian.PutUint32(spec[20:24], uint32(alignedLen)) // next
		}
		copy(spec[24:40], "linear")
		copy(spec[40:], params)
		tableBuf.Write(spec)
		logicalStart += ext.NumSectors
	}

	loadBuf := make([]byte, dmIoctlSize+tableBuf.Len())
	initHdr(loadBuf, dmReadOnlyFlag)
	binary.LittleEndian.PutUint32(loadBuf[20:24], uint32(len(part.Extents))) // target_count
	copy(loadBuf[dmIoctlSize:], tableBuf.Bytes())
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, ctl.Fd(), dmTableLoad, uintptr(unsafe.Pointer(&loadBuf[0]))); errno != 0 {
		return "", fmt.Errorf("DM_TABLE_LOAD %s (%d extents): %w", part.Name, len(part.Extents), errno)
	}

	// 3. DM_DEV_SUSPEND (with flags=0 resumes & activates the loaded table)
	initHdr(hdr, 0)
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, ctl.Fd(), dmDevSuspend, uintptr(unsafe.Pointer(&hdr[0]))); errno != 0 {
		return "", fmt.Errorf("DM_DEV_SUSPEND(resume) %s: %w", part.Name, errno)
	}

	dmPath := fmt.Sprintf("/dev/dm-%d", minor)
	if _, err := os.Stat(dmPath); err != nil {
		// Create block node if devtmpfs hasn't materialized it yet.
		major := uint32((devNum >> 8) & 0xFFF)
		_ = syscall.Mknod(dmPath, syscall.S_IFBLK|0o600, int((major<<8)|minor))
	}
	return dmPath, nil
}

// mountSuperPartitionRO attaches an Android super logical partition via a
// strictly read-only loop device (1 extent) or dm-linear (>1 extents) + MS_RDONLY.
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

	flags := uintptr(syscall.MS_RDONLY | syscall.MS_NOSUID | syscall.MS_NODEV)
	if len(match.Extents) > 1 {
		dmPath, err := createDMLinearRO(superPath, *match)
		if err != nil {
			return "", err
		}
		var mountErr error
		for _, fsType := range []string{"ext4", "ext2", "erofs"} {
			mountErr = syscall.Mount(dmPath, mountPoint, fsType, flags, "")
			if mountErr == nil {
				return fmt.Sprintf("%s (%d extents)", dmPath, len(match.Extents)), nil
			}
		}
		return "", fmt.Errorf("mount %s (%s, %d extents) ro at %s: %w", dmPath, partName, len(match.Extents), mountPoint, mountErr)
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
		// Point kernel firmware_class loader at /vendor/firmware so cs40l26/touch/etc. load cleanly.
		_ = os.WriteFile("/sys/module/firmware_class/parameters/path", []byte("/vendor/firmware"), 0o644)
	}
	return summary, nil
}
