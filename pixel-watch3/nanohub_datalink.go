//go:build linux

package main

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
	"syscall"
	"time"
)

const (
	nanohubInit       = 0xf1
	nanohubInitAck    = 0xf2
	nanohubDataStart  = 0xf3
	nanohubData       = 0xf4
	nanohubSync       = 0xf5
	nanohubDatagram   = 255
	nanohubMessageMax = 750
	nanohubRxCredits  = 8
)

type nanohubReassembly struct {
	want int
	data []byte
}

func (r *nanohubReassembly) consume(packet []byte) ([]byte, error) {
	if len(packet) < 2 || len(packet) > nanohubDatagram {
		return nil, errors.New("invalid nanohub data datagram length")
	}
	data := packet[1:]
	if packet[0] == nanohubDataStart {
		if r.want != 0 || len(data) < 3 {
			*r = nanohubReassembly{}
			return nil, errors.New("unexpected nanohub fragment start")
		}
		r.want = int(binary.LittleEndian.Uint16(data[:2]))
		data = data[2:]
		if r.want <= len(data) || r.want > nanohubMessageMax {
			*r = nanohubReassembly{}
			return nil, errors.New("invalid nanohub message length")
		}
	} else if packet[0] != nanohubData {
		return nil, errors.New("invalid nanohub data opcode")
	}
	if r.want == 0 {
		return data, nil
	}
	if len(data) > r.want-len(r.data) {
		*r = nanohubReassembly{}
		return nil, errors.New("nanohub message exceeds declared length")
	}
	r.data = append(r.data, data...)
	if len(r.data) < r.want {
		return nil, nil
	}
	message := r.data
	*r = nanohubReassembly{}
	return message, nil
}

func runDiagNanohubLink(out io.Writer, args []string) error {
	path := "/dev/nanohub_rpc0"
	if len(args) == 1 && (args[0] == "/dev/nanohub" || strings.HasPrefix(args[0], "/dev/nanohub_")) {
		path = args[0]
	} else if len(args) != 0 {
		return errors.New("usage: diag nanohub-link [/dev/nanohub_*]")
	}
	fd, err := syscall.Open(path, syscall.O_RDWR|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer syscall.Close(fd)
	writePacket := func(packet []byte) error {
		for {
			n, err := syscall.Write(fd, packet)
			if err == syscall.EINTR {
				continue
			}
			if err == nil && n != len(packet) {
				err = io.ErrShortWrite
			}
			return err
		}
	}
	var sid [2]byte
	if _, err := rand.Read(sid[:]); err != nil {
		return err
	}
	init := []byte{nanohubInit, sid[0], sid[1], nanohubRxCredits, byte(nanohubMessageMax & 0xff), byte(nanohubMessageMax >> 8)}
	if err := writePacket(init); err != nil {
		return fmt.Errorf("send nanohub init: %w", err)
	}
	fmt.Fprintf(out, "DataLink INIT sent to %s (sid=%04x)\n", path, binary.LittleEndian.Uint16(sid[:]))

	var acked, peerInit bool
	var peerSID uint16
	var reassembly nanohubReassembly
	var buffer [nanohubDatagram]byte
	received, messages := 0, 0
	for deadline := time.Now().Add(4 * time.Second); time.Now().Before(deadline) && received < 80; {
		n, err := syscall.Read(fd, buffer[:])
		if err == syscall.EINTR {
			continue
		}
		if err == syscall.EAGAIN || n == 0 && err == nil {
			time.Sleep(25 * time.Millisecond)
			continue
		}
		if err != nil {
			return fmt.Errorf("receive nanohub frame: %w", err)
		}
		packet := buffer[:n]
		received++
		switch packet[0] {
		case nanohubInit:
			if n != 6 {
				continue
			}
			newSID := binary.LittleEndian.Uint16(packet[1:3])
			if peerInit && peerSID != newSID {
				reassembly = nanohubReassembly{}
			}
			if err := writePacket([]byte{nanohubInitAck, packet[1], packet[2]}); err != nil {
				return fmt.Errorf("acknowledge nanohub peer: %w", err)
			}
			peerInit, peerSID = true, newSID
			fmt.Fprintf(out, "  RX INIT peer=%04x grant=%d max=%d\n", peerSID, packet[3], binary.LittleEndian.Uint16(packet[4:6]))
		case nanohubInitAck:
			if n == 3 && packet[1] == sid[0] && packet[2] == sid[1] {
				acked = true
				fmt.Fprintln(out, "  RX INIT_ACK matched")
			}
		case nanohubSync:
			if n == 2 {
				fmt.Fprintf(out, "  RX SYNC credits=%d\n", packet[1])
			}
		case nanohubDataStart, nanohubData:
			if !peerInit || !acked {
				continue
			}
			message, frameErr := reassembly.consume(packet)
			if err := writePacket([]byte{nanohubSync, 1}); err != nil {
				return fmt.Errorf("return nanohub credit: %w", err)
			}
			if frameErr != nil {
				fmt.Fprintf(out, "  RX malformed data: %v\n", frameErr)
				continue
			}
			if message != nil {
				messages++
				fmt.Fprintf(out, "  RX data message %d (%dB) hex=%x\n", messages, len(message), message[:min(len(message), 48)])
			}
		default:
			fmt.Fprintf(out, "  RX unframed datagram (%dB) hex=%x\n", n, packet[:min(n, 32)])
		}
	}
	fmt.Fprintf(out, "Nanohub DataLink %s summary: handshake=%v datagrams=%d data_msgs=%d\n", path, acked && peerInit, received, messages)
	if !acked || !peerInit {
		return errors.New("nanohub DataLink handshake incomplete")
	}
	return nil
}
