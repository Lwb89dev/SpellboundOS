//go:build linux

package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// Pure-Go strictly zero-eMMC-write Qualcomm RMTFS (QMI_RMTFS_SVC = 14) server.
//
// Serves Qualcomm MSS modem EFS partitions (modemst1, modemst2, fsg, fsc) to
// remoteproc1 (6080000.remoteproc-mss) so standalone GNSS (QMI_LOC = 16) can
// boot cleanly without hitting an EFS timeout SSR.
//
// SAFETY INVARIANT: Every block partition is opened strictly O_RDONLY and
// copied into a bounded RAM overlay. Any modem write IOVEC is absorbed in RAM
// ONLY — ZERO bytes are ever written to eMMC.

const (
	qmiRmtfsOpenReq        = uint16(0x0001)
	qmiRmtfsCloseReq       = uint16(0x0002)
	qmiRmtfsRWIovecReq     = uint16(0x0003)
	qmiRmtfsAllocBuffReq   = uint16(0x0004)
	qmiRmtfsGetDevErrorReq = uint16(0x0005)

	rmtfsSectorSize    = 512
	rmtfsMaxPartBytes  = 16 << 20 // 16 MiB cap per partition in RAM
)

var rmtfsPathToPartname = map[string]string{
	"/boot/modem_fs1": "modemst1",
	"/boot/modem_fs2": "modemst2",
	"/boot/modem_fsg": "fsg",
	"/boot/modem_fsc": "fsc",
	"/boot/modem_fsb": "fsg",
}

type rmtfsIOVecEntry struct {
	SectorAddr   uint32
	DataOffset   uint32
	NumSectors   uint32
}

func parseRmtfsIOVecList(raw []byte) ([]rmtfsIOVecEntry, error) {
	if len(raw) < 1 {
		return nil, errors.New("empty iovec list")
	}
	count := int(raw[0])
	if 1+count*12 > len(raw) {
		return nil, fmt.Errorf("truncated iovec list: count=%d len=%d", count, len(raw))
	}
	entries := make([]rmtfsIOVecEntry, count)
	off := 1
	for i := 0; i < count; i++ {
		entries[i] = rmtfsIOVecEntry{
			SectorAddr: binary.LittleEndian.Uint32(raw[off : off+4]),
			DataOffset: binary.LittleEndian.Uint32(raw[off+4 : off+8]),
			NumSectors: binary.LittleEndian.Uint32(raw[off+8 : off+12]),
		}
		off += 12
	}
	return entries, nil
}

type rmtfsRAMBacking struct {
	mu       sync.Mutex
	nextID   uint32
	partData map[string][]byte // partname -> RAM copy-on-write buffer
	handles  map[uint32]string // caller_id -> partname
	shmBase  uint64            // physical address of rmtfs UIO region
	shmMem   []byte            // mmapped /dev/uioN shared memory
	readOps  uint64
	writeOps uint64
}

func newRmtfsRAMBacking(shmBase uint64, shmMem []byte) *rmtfsRAMBacking {
	return &rmtfsRAMBacking{
		nextID:   1,
		partData: make(map[string][]byte),
		handles:  make(map[uint32]string),
		shmBase:  shmBase,
		shmMem:   shmMem,
	}
}

func (r *rmtfsRAMBacking) loadPartitionRO(partName string) ([]byte, error) {
	if buf, ok := r.partData[partName]; ok {
		return buf, nil
	}
	dev := findBlockDeviceByPartname(partName)
	if dev == "" {
		// Fallback to empty 2 MiB zeroed RAM image if optional partition (e.g. fsc) is absent.
		buf := make([]byte, 2<<20)
		r.partData[partName] = buf
		return buf, nil
	}
	// STRICTLY READ-ONLY open — never O_RDWR or O_WRONLY.
	f, err := os.OpenFile(dev, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	size, err := f.Seek(0, 2)
	if err != nil || size <= 0 {
		size = 4 << 20
	}
	if size > rmtfsMaxPartBytes {
		size = rmtfsMaxPartBytes
	}
	if _, err := f.Seek(0, 0); err != nil {
		return nil, err
	}
	buf := make([]byte, size)
	n, err := f.Read(buf)
	if err != nil && n == 0 {
		return nil, err
	}
	r.partData[partName] = buf
	return buf, nil
}

func (r *rmtfsRAMBacking) handleQMI(txnID, msgID uint16, tlvs map[uint8][]byte, logs *RingLog) []byte {
	okResult := make([]byte, 4)
	errResult := func(code uint16) []byte {
		b := make([]byte, 4)
		binary.LittleEndian.PutUint16(b[0:2], 1)
		binary.LittleEndian.PutUint16(b[2:4], code)
		return b
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	switch msgID {
	case qmiRmtfsOpenReq:
		reqPath := ""
		if raw, ok := tlvs[0x01]; ok {
			reqPath = strings.TrimRight(string(raw), "\x00")
		}
		partName, ok := rmtfsPathToPartname[reqPath]
		if !ok {
			partName = strings.TrimPrefix(filepath.Base(reqPath), "modem_")
		}
		if _, err := r.loadPartitionRO(partName); err != nil {
			if logs != nil {
				logs.Log("warn", "rmtfs-ro", "OPEN %q (%s) failed: %v", reqPath, partName, err)
			}
			return buildQMIMessage(0x02, txnID, qmiRmtfsOpenReq, []qmiTLV{{Type: 0x02, Value: errResult(0x01)}})
		}
		cid := r.nextID
		r.nextID++
		r.handles[cid] = partName
		cidBuf := make([]byte, 4)
		binary.LittleEndian.PutUint32(cidBuf, cid)
		if logs != nil {
			logs.Log("info", "rmtfs-ro", "OPEN %q -> part=%s (RO RAM-COW) caller_id=%d", reqPath, partName, cid)
		}
		return buildQMIMessage(0x02, txnID, qmiRmtfsOpenReq, []qmiTLV{
			{Type: 0x02, Value: okResult},
			{Type: 0x10, Value: cidBuf},
		})

	case qmiRmtfsCloseReq:
		if raw, ok := tlvs[0x01]; ok && len(raw) >= 4 {
			cid := binary.LittleEndian.Uint32(raw[:4])
			delete(r.handles, cid)
		}
		return buildQMIMessage(0x02, txnID, qmiRmtfsCloseReq, []qmiTLV{
			{Type: 0x02, Value: okResult},
		})

	case qmiRmtfsAllocBuffReq:
		addrBuf := make([]byte, 8)
		binary.LittleEndian.PutUint64(addrBuf, r.shmBase)
		if logs != nil {
			logs.Log("info", "rmtfs-ro", "ALLOC_BUFF -> shm_phys=0x%x size=%d", r.shmBase, len(r.shmMem))
		}
		return buildQMIMessage(0x02, txnID, qmiRmtfsAllocBuffReq, []qmiTLV{
			{Type: 0x02, Value: okResult},
			{Type: 0x10, Value: addrBuf},
		})

	case qmiRmtfsRWIovecReq:
		if len(tlvs[0x01]) < 4 || len(tlvs[0x02]) < 1 {
			return buildQMIMessage(0x02, txnID, qmiRmtfsRWIovecReq, []qmiTLV{{Type: 0x02, Value: errResult(0x30)}})
		}
		cid := binary.LittleEndian.Uint32(tlvs[0x01][:4])
		direction := tlvs[0x02][0] // 0 = read from storage into shm, 1 = write from shm into RAM overlay
		partName, ok := r.handles[cid]
		if !ok {
			return buildQMIMessage(0x02, txnID, qmiRmtfsRWIovecReq, []qmiTLV{{Type: 0x02, Value: errResult(0x29)}})
		}
		partBuf := r.partData[partName]
		iovecs, err := parseRmtfsIOVecList(tlvs[0x03])
		if err != nil {
			return buildQMIMessage(0x02, txnID, qmiRmtfsRWIovecReq, []qmiTLV{{Type: 0x02, Value: errResult(0x30)}})
		}
		for _, iv := range iovecs {
			pOff := uint64(iv.SectorAddr) * rmtfsSectorSize
			nBytes := uint64(iv.NumSectors) * rmtfsSectorSize
			mOff := uint64(iv.DataOffset)
			if r.shmBase > 0 && mOff >= r.shmBase {
				mOff -= r.shmBase
			}
			if pOff+nBytes > uint64(len(partBuf)) || mOff+nBytes > uint64(len(r.shmMem)) {
				return buildQMIMessage(0x02, txnID, qmiRmtfsRWIovecReq, []qmiTLV{{Type: 0x02, Value: errResult(0x30)}})
			}
			if direction == 0 {
				copy(r.shmMem[mOff:mOff+nBytes], partBuf[pOff:pOff+nBytes])
				r.readOps++
			} else {
				// Copy-on-write into RAM buffer ONLY; never touches eMMC.
				copy(partBuf[pOff:pOff+nBytes], r.shmMem[mOff:mOff+nBytes])
				r.writeOps++
			}
		}
		return buildQMIMessage(0x02, txnID, qmiRmtfsRWIovecReq, []qmiTLV{
			{Type: 0x02, Value: okResult},
		})

	case qmiRmtfsGetDevErrorReq:
		stBuf := make([]byte, 4)
		return buildQMIMessage(0x02, txnID, qmiRmtfsGetDevErrorReq, []qmiTLV{
			{Type: 0x02, Value: okResult},
			{Type: 0x10, Value: stBuf},
		})

	default:
		return buildQMIMessage(0x02, txnID, msgID, []qmiTLV{{Type: 0x02, Value: errResult(0x5e)}})
	}
}

func discoverRmtfsUIO() (devPath string, physAddr uint64, size uint64, err error) {
	entries, err := os.ReadDir("/sys/class/uio")
	if err != nil {
		return "", 0, 0, fmt.Errorf("read /sys/class/uio: %w", err)
	}
	for _, e := range entries {
		dir := filepath.Join("/sys/class/uio", e.Name())
		name := strings.ToLower(readAttribute(dir, "name"))
		if !strings.Contains(name, "rmtfs") {
			continue
		}
		addrStr := readAttribute(filepath.Join(dir, "maps", "map0"), "addr")
		sizeStr := readAttribute(filepath.Join(dir, "maps", "map0"), "size")
		addr, aErr := strconv.ParseUint(addrStr, 0, 64)
		sz, sErr := strconv.ParseUint(sizeStr, 0, 64)
		if aErr != nil || sErr != nil || sz == 0 {
			continue
		}
		return "/dev/" + e.Name(), addr, sz, nil
	}
	return "", 0, 0, errors.New("no rmtfs UIO device found under /sys/class/uio")
}

var (
	rmtfsMu      sync.Mutex
	rmtfsStarted bool
	rmtfsInfo    string
)

func ensureRMTFSStarted(logs *RingLog) (string, error) {
	rmtfsMu.Lock()
	defer rmtfsMu.Unlock()
	if rmtfsStarted {
		return rmtfsInfo, nil
	}
	devPath, physAddr, size, err := discoverRmtfsUIO()
	if err != nil {
		return "", err
	}
	uioF, err := os.OpenFile(devPath, os.O_RDWR, 0)
	if err != nil {
		return "", fmt.Errorf("open %s: %w", devPath, err)
	}
	shmMem, err := syscall.Mmap(int(uioF.Fd()), 0, int(size), syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_SHARED)
	if err != nil {
		_ = uioF.Close()
		return "", fmt.Errorf("mmap %s (%d bytes): %w", devPath, size, err)
	}

	fd, local, err := qrtrOpenSocket()
	if err != nil {
		_ = syscall.Munmap(shmMem)
		_ = uioF.Close()
		return "", err
	}
	ctrl := sockaddrQRTR{
		Family: afQIPCRTR,
		Node:   local.Node,
		Port:   qrtrPortCtrl,
	}
	// QMI_RMTFS_SVC = 14, version = 1, instance = 0 -> QRTR inst = (0 << 8) | 1 = 1.
	if err := qrtrSendTo(fd, ctrl, encodeQRTRCtrlNewServer(qmiSvcRMTFS, 1, local.Node, local.Port)); err != nil {
		_ = syscall.Close(fd)
		_ = syscall.Munmap(shmMem)
		_ = uioF.Close()
		return "", fmt.Errorf("rmtfs-ro register QMI_RMTFS_SVC: %w", err)
	}
	saLen := uint32(unsafe.Sizeof(local))
	_, _, _ = syscall.Syscall(syscall.SYS_GETSOCKNAME, uintptr(fd), uintptr(unsafe.Pointer(&local)), uintptr(unsafe.Pointer(&saLen)))

	backing := newRmtfsRAMBacking(physAddr, shmMem)
	rmtfsStarted = true
	rmtfsInfo = fmt.Sprintf("rmtfs-ro LIVE (svc=%d inst=1 node=%d port=%d uio=%s phys=0x%x size=%dB zero-emmc-writes)",
		qmiSvcRMTFS, local.Node, local.Port, devPath, physAddr, size)

	go func() {
		defer uioF.Close()
		defer syscall.Munmap(shmMem)
		defer syscall.Close(fd)
		buf := make([]byte, 8192)
		for {
			n, src, rErr := qrtrRecvFrom(fd, buf, 2*time.Second)
			if rErr != nil {
				if errors.Is(rErr, syscall.EAGAIN) || errors.Is(rErr, syscall.EWOULDBLOCK) {
					continue
				}
				return
			}
			if src.Port == qrtrPortCtrl || n < 7 {
				continue
			}
			_, txnID, msgID, tlvs, pErr := parseQMIMessage(buf[:n])
			if pErr != nil {
				continue
			}
			resp := backing.handleQMI(txnID, msgID, tlvs, logs)
			if len(resp) > 0 {
				_ = qrtrSendTo(fd, src, resp)
			}
		}
	}()
	return rmtfsInfo, nil
}
