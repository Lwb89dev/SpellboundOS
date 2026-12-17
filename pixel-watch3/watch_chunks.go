//go:build linux

package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"sync"

	"dev.spellboundfit/watch/watchapps"
)

const (
	msgChunk    = 0x70
	msgChunkAck = 0x71

	chunkHeaderLen   = 11 // transferID(u16) + kind(u8) + index(u16) + total(u16) + crc32(u32)
	maxChunkDataLen  = maxPayload - chunkHeaderLen
	maxTransferBytes = 256 * 1024
	// A transfer is announced by its first chunk, so without a cap a peer could
	// open 65536 of them and have the watch hold 256 KiB for each.
	maxActiveTransfers = 4

	chunkKindApp = 0x25 // a signed app (watchapps.EncodeBundle), up to 2 MiB
)

// ChunkTransfer holds a completed reassembled multi-chunk payload (watch face, GPX, map, etc.).
type ChunkTransfer struct {
	TransferID uint16
	Kind       byte
	Data       []byte
}

type chunkAssembly struct {
	transferID uint16
	kind       byte
	total      uint16
	expected   uint16
	wantCRC32  uint32
	buf        []byte
	order      uint64 // when the transfer was opened, to evict the oldest
}

// ChunkReassembler reassembles ordered/resumable MSG_CHUNK frames with CRC32 verification.
type ChunkReassembler struct {
	mu      sync.Mutex
	active  map[uint16]*chunkAssembly
	counter uint64
}

func newChunkReassembler() *ChunkReassembler {
	return &ChunkReassembler{active: make(map[uint16]*chunkAssembly)}
}

// FeedChunk processes one MSG_CHUNK payload, returning (nextExpectedChunk, completedTransferOrNil, err).
func (r *ChunkReassembler) FeedChunk(payload []byte) (uint16, *ChunkTransfer, error) {
	if len(payload) < chunkHeaderLen {
		return 0, nil, errors.New("chunk payload too short")
	}
	transferID := binary.LittleEndian.Uint16(payload[0:2])
	kind := payload[2]
	index := binary.LittleEndian.Uint16(payload[3:5])
	total := binary.LittleEndian.Uint16(payload[5:7])
	wantCRC := binary.LittleEndian.Uint32(payload[7:11])
	data := payload[11:]
	if total == 0 || index >= total {
		return 0, nil, errors.New("invalid chunk index or total")
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	asm, ok := r.active[transferID]
	if !ok {
		if index != 0 {
			return 0, nil, errors.New("missing initial chunk 0")
		}
		for len(r.active) >= maxActiveTransfers {
			r.evictOldestLocked()
		}
		r.counter++
		asm = &chunkAssembly{
			transferID: transferID,
			kind:       kind,
			total:      total,
			wantCRC32:  wantCRC,
			order:      r.counter,
		}
		r.active[transferID] = asm
	}
	if asm.kind != kind || asm.total != total || asm.wantCRC32 != wantCRC {
		delete(r.active, transferID)
		return 0, nil, errors.New("chunk metadata mismatch")
	}
	if index < asm.expected {
		// Idempotent retransmission for resume support.
		return asm.expected, nil, nil
	}
	if index != asm.expected {
		return asm.expected, nil, errors.New("out-of-order chunk")
	}
	limit := maxTransferBytes
	if kind == chunkKindApp {
		limit = watchapps.MaxBundleBytes
	} else if kind == chunkKindNavMap {
		limit = maxNavMapBytes
	}
	if len(asm.buf)+len(data) > limit {
		delete(r.active, transferID)
		return 0, nil, fmt.Errorf("chunk transfer exceeds %d KiB limit", limit>>10)
	}
	asm.buf = append(asm.buf, data...)
	asm.expected++

	if asm.expected == asm.total {
		delete(r.active, transferID)
		if crc32.ChecksumIEEE(asm.buf) != asm.wantCRC32 {
			return 0, nil, errors.New("chunk transfer CRC32 mismatch")
		}
		return asm.expected, &ChunkTransfer{
			TransferID: asm.transferID,
			Kind:       asm.kind,
			Data:       asm.buf,
		}, nil
	}
	return asm.expected, nil, nil
}

// evictOldestLocked drops the transfer that was opened first.
func (r *ChunkReassembler) evictOldestLocked() {
	var oldestID uint16
	var oldest uint64
	found := false
	for id, asm := range r.active {
		if !found || asm.order < oldest {
			oldestID, oldest, found = id, asm.order, true
		}
	}
	if found {
		delete(r.active, oldestID)
	}
}

func encodeChunkAck(transferID, nextExpected uint16, complete bool) []byte {
	out := make([]byte, 5)
	binary.LittleEndian.PutUint16(out[0:2], transferID)
	binary.LittleEndian.PutUint16(out[2:4], nextExpected)
	if complete {
		out[4] = 1
	}
	return out
}
