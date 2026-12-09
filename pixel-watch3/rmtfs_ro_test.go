//go:build linux

package main

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func TestFindMCUFirmwarePayloadOffset(t *testing.T) {
	var buf bytes.Buffer
	writeChunk := func(magic string, ver uint32, payload []byte) {
		var hdr [16]byte
		copy(hdr[0:4], magic)
		binary.LittleEndian.PutUint32(hdr[4:8], ver)
		binary.LittleEndian.PutUint64(hdr[8:16], uint64(len(payload)))
		buf.Write(hdr[:])
		buf.Write(payload)
	}
	writeChunk("TKDB", 1, make([]byte, 128))
	writeChunk("MNFT", 1, make([]byte, 48))
	expectedOff := uint64(buf.Len())
	// Append ARM Cortex-M33 vector table (SP=0x20010800, Reset=0x00475F35).
	var vec [8]byte
	binary.LittleEndian.PutUint32(vec[0:4], 0x20010800)
	binary.LittleEndian.PutUint32(vec[4:8], 0x00475F35)
	buf.Write(vec[:])

	path := filepath.Join(t.TempDir(), "mcu_luna_evt1_5.bin")
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	off, chunks, err := findMCUFirmwarePayloadOffset(path)
	if err != nil {
		t.Fatal(err)
	}
	if off != expectedOff {
		t.Fatalf("expected payload offset %d, got %d (chunks=%v)", expectedOff, off, chunks)
	}
	if len(chunks) != 2 {
		t.Fatalf("expected 2 container chunks, got %v", chunks)
	}
}

func TestRmtfsRAMBackingZeroEMMCWrites(t *testing.T) {
	shm := make([]byte, 4096)
	backing := newRmtfsRAMBacking(0x88000000, shm)
	// Seed a read-only partition image directly in RAM overlay.
	partBuf := make([]byte, 4096)
	copy(partBuf[512:520], []byte("MODEMFS1"))
	backing.partData["modemst1"] = partBuf

	// 1. OPEN /boot/modem_fs1
	openResp := backing.handleQMI(1, qmiRmtfsOpenReq, map[uint8][]byte{
		0x01: []byte("/boot/modem_fs1"),
	}, nil)
	_, _, msgID, tlvs, err := parseQMIMessage(openResp)
	if err != nil || msgID != qmiRmtfsOpenReq {
		t.Fatalf("OPEN parse failed: msg=0x%x err=%v", msgID, err)
	}
	if res, code, ok := parseQMILocResult(tlvs); !ok || res != 0 || code != 0 {
		t.Fatalf("OPEN failed: res=%d code=%d ok=%v", res, code, ok)
	}
	cid := binary.LittleEndian.Uint32(tlvs[0x10])
	if cid != 1 {
		t.Fatalf("expected caller_id=1, got %d", cid)
	}

	// 2. ALLOC_BUFF returns physical shm base 0x88000000
	allocResp := backing.handleQMI(2, qmiRmtfsAllocBuffReq, map[uint8][]byte{
		0x01: tlvs[0x10],
		0x02: {0x00, 0x10, 0x00, 0x00},
	}, nil)
	_, _, _, aTLVs, err := parseQMIMessage(allocResp)
	if err != nil {
		t.Fatal(err)
	}
	if gotAddr := binary.LittleEndian.Uint64(aTLVs[0x10]); gotAddr != 0x88000000 {
		t.Fatalf("expected alloc addr 0x88000000, got 0x%x", gotAddr)
	}

	// 3. READ IOVEC (sector 1 -> shm offset 0, 1 sector)
	var iovec [1 + 12]byte
	iovec[0] = 1
	binary.LittleEndian.PutUint32(iovec[1:5], 1)   // sector 1 (offset 512)
	binary.LittleEndian.PutUint32(iovec[5:9], 0)   // shm offset 0
	binary.LittleEndian.PutUint32(iovec[9:13], 1)  // 1 sector
	readResp := backing.handleQMI(3, qmiRmtfsRWIovecReq, map[uint8][]byte{
		0x01: tlvs[0x10],
		0x02: {0}, // READ
		0x03: iovec[:],
	}, nil)
	_, _, _, rTLVs, err := parseQMIMessage(readResp)
	if err != nil {
		t.Fatal(err)
	}
	if res, code, ok := parseQMILocResult(rTLVs); !ok || res != 0 || code != 0 {
		t.Fatalf("READ IOVEC failed: res=%d code=%d", res, code)
	}
	if string(shm[0:8]) != "MODEMFS1" {
		t.Fatalf("expected MODEMFS1 in shm, got %q", string(shm[0:8]))
	}

	// 4. WRITE IOVEC absorbed strictly in RAM overlay
	copy(shm[0:8], []byte("RAMWRITE"))
	writeResp := backing.handleQMI(4, qmiRmtfsRWIovecReq, map[uint8][]byte{
		0x01: tlvs[0x10],
		0x02: {1}, // WRITE
		0x03: iovec[:],
	}, nil)
	_, _, _, wTLVs, err := parseQMIMessage(writeResp)
	if err != nil {
		t.Fatal(err)
	}
	if res, code, ok := parseQMILocResult(wTLVs); !ok || res != 0 || code != 0 {
		t.Fatalf("WRITE IOVEC failed: res=%d code=%d", res, code)
	}
	if string(backing.partData["modemst1"][512:520]) != "RAMWRITE" {
		t.Fatalf("expected RAM-COW update in overlay, got %q", string(backing.partData["modemst1"][512:520]))
	}
}
