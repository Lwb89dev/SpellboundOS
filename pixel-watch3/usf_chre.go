//go:build linux

package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

// The sensor hub's firmware also holds CHRE, Android's nanoapp runtime, with
// the stock nanoapps compiled in: heart rate once a second, car crash, falls,
// sleep... They start by themselves when the sensors come up, and keep the
// optical sensor (its green LEDs), the gyroscope and the rest sampling day and
// night for a Wear OS that is not there. The host may unload them: in RAM
// only, they are back after the hub restarts.
//
// Messages are Android's host_messages.fbs, carried by the ChreMsg service.
var chreMsgUUID = [16]byte{0x10, 0x04, 0x50, 0xdc, 0x8f, 0x40, 0x38, 0xd7, 0xe0, 0xaa, 0xed, 0xa3, 0x52, 0xa3, 0x5b, 0x03}

const (
	usfChreSend = 6

	chreAppListRequest  = 4
	chreAppListResponse = 5
	chreUnloadRequest   = 8
	chreUnloadResponse  = 9
	chreDumpRequest     = 12
	chreDumpData        = 13
	chreDumpResponse    = 14

	chreHostClient = 1
)

// chreMessage is a MessageContainer around one table, laid out by hand.
func chreMessage(kind byte, table []byte) []byte {
	le := binary.LittleEndian
	raw := make([]byte, 32)
	le.PutUint32(raw, 16)
	le.PutUint16(raw[4:], 10) // vtable: type, message, host address
	le.PutUint16(raw[6:], 12)
	le.PutUint16(raw[8:], 10)
	le.PutUint16(raw[10:], 4)
	le.PutUint16(raw[12:], 8)
	le.PutUint32(raw[16:], 12)
	le.PutUint32(raw[20:], 12+le.Uint32(table))
	le.PutUint16(raw[24:], chreHostClient)
	raw[26] = kind
	// The table's own root offset lies at 32 and is simply skipped over.
	return append(raw, table...)
}

func chreEmptyTable() []byte {
	raw := make([]byte, 12)
	binary.LittleEndian.PutUint32(raw, 8)
	binary.LittleEndian.PutUint16(raw[4:], 4)
	binary.LittleEndian.PutUint16(raw[6:], 4)
	binary.LittleEndian.PutUint32(raw[8:], 4)
	return raw
}

func chreUnloadTable(transaction uint32, app uint64) []byte {
	le := binary.LittleEndian
	raw := make([]byte, 40)
	le.PutUint32(raw, 16)
	le.PutUint16(raw[4:], 10) // vtable: transaction, app, allow system nanoapps
	le.PutUint16(raw[6:], 24)
	le.PutUint16(raw[8:], 4)
	le.PutUint16(raw[10:], 8)
	le.PutUint16(raw[12:], 16)
	le.PutUint32(raw[16:], 12)
	le.PutUint32(raw[20:], transaction)
	le.PutUint64(raw[24:], app)
	raw[32] = 1
	return raw
}

func (o usfObj) byteAt(slot int, missing byte) byte {
	soff, ok := o.u32(o.pos)
	if !ok {
		return missing
	}
	v := o.pos - int(int32(uint32(soff)))
	entry := 4 + 2*slot
	if v < 0 || v > len(o.raw)-2 || entry+2 > int(binary.LittleEndian.Uint16(o.raw[v:])) || v+entry+2 > len(o.raw) {
		return missing
	}
	off := int(binary.LittleEndian.Uint16(o.raw[v+entry:]))
	if off < 4 || o.pos+off >= len(o.raw) {
		return missing
	}
	return o.raw[o.pos+off]
}

func (o usfObj) u64(slot int) uint64 {
	p := o.field(slot)
	if p < 0 || p > len(o.raw)-8 {
		return 0
	}
	return binary.LittleEndian.Uint64(o.raw[p:])
}

func chreParse(raw []byte) (kind byte, table usfObj, ok bool) {
	root, ok := usfObjAt(raw, 0)
	if !ok {
		return 0, root, false
	}
	table, ok = usfObjAt(raw, root.field(1))
	return root.byteAt(0, 0), table, ok
}

type chreNanoapp struct {
	id      uint64
	version uint32
	enabled bool
	system  bool
}

type chreClient struct {
	u       *nanohubUSF
	handle  uint32
	next    uint32
	replies [][]byte
}

func newChreClient(u *nanohubUSF) (*chreClient, error) {
	handle, err := u.getServer(chreMsgUUID)
	if err != nil {
		return nil, fmt.Errorf("CHRE service: %w", err)
	}
	c := &chreClient{u: u, handle: handle}
	u.onChre = func(raw []byte) {
		if len(c.replies) < 256 {
			c.replies = append(c.replies, append([]byte(nil), raw...))
		}
	}
	return c, nil
}

func (c *chreClient) close() { c.u.onChre = nil }

// ask sends a message and hands the answers to each until it returns true.
func (c *chreClient) ask(msg []byte, wait time.Duration, each func(kind byte, t usfObj) bool) error {
	c.replies = nil
	if _, err := c.u.request(usfChreSend, c.handle, msg); err != nil {
		return err
	}
	for deadline := time.Now().Add(wait); ; {
		for len(c.replies) > 0 {
			raw := c.replies[0]
			c.replies = c.replies[1:]
			if kind, t, ok := chreParse(raw); ok && each(kind, t) {
				return nil
			}
		}
		kind, payload, err := c.u.receiveRaw(deadline)
		if err != nil {
			return fmt.Errorf("CHRE: %w", err)
		}
		if kind == usfCompact && c.u.keepSamples && len(c.u.pending) < usfMaxPending {
			c.u.pending = append(c.u.pending, payload)
		}
	}
}

func (c *chreClient) list() ([]chreNanoapp, error) {
	var apps []chreNanoapp
	err := c.ask(chreMessage(chreAppListRequest, chreEmptyTable()), 3*time.Second, func(kind byte, t usfObj) bool {
		if kind != chreAppListResponse {
			return false
		}
		for _, a := range t.tables(0) {
			apps = append(apps, chreNanoapp{id: a.u64(0), version: uint32(a.num(1)), enabled: a.byteAt(2, 1) != 0, system: a.byteAt(3, 0) != 0})
		}
		return true
	})
	return apps, err
}

func (c *chreClient) unload(app uint64) error {
	c.next++
	id, done := c.next, false
	err := c.ask(chreMessage(chreUnloadRequest, chreUnloadTable(id, app)), 5*time.Second, func(kind byte, t usfObj) bool {
		if kind != chreUnloadResponse || uint32(t.num(0)) != id {
			return false
		}
		done = t.byteAt(1, 0) != 0
		return true
	})
	if err == nil && !done {
		err = errors.New("the hub refused to unload it")
	}
	return err
}

// runDiagChre lists the nanoapps in the sensor hub, prints CHRE's own state,
// or unloads nanoapps until the hub restarts.
func runDiagChre(out io.Writer, args []string) error {
	usage := errors.New("usage: diag chre list | dump | unload <app id>...")
	if len(args) == 0 || (args[0] == "unload") != (len(args) > 1) {
		return usage
	}
	var ids []uint64
	for _, a := range args[1:] {
		id, err := strconv.ParseUint(strings.TrimPrefix(a, "0x"), 16, 64)
		if err != nil {
			return usage
		}
		ids = append(ids, id)
	}
	release := usfAcquireExclusive()
	defer release()
	sess, err := openFitnessSession(false)
	if err != nil {
		return err
	}
	defer sess.close()
	c, err := newChreClient(sess.u)
	if err != nil {
		return err
	}
	defer c.close()
	switch args[0] {
	case "list":
		apps, err := c.list()
		for _, a := range apps {
			fmt.Fprintf(out, "%016x v%d.%d.%d enabled=%v system=%v\n", a.id, a.version>>24, a.version>>16&0xff, a.version&0xffff, a.enabled, a.system)
		}
		return err
	case "dump":
		return c.ask(chreMessage(chreDumpRequest, chreEmptyTable()), 5*time.Second, func(kind byte, t usfObj) bool {
			if kind == chreDumpData {
				io.WriteString(out, t.text(0))
			}
			return kind == chreDumpResponse
		})
	case "unload":
		for _, id := range ids {
			if err := c.unload(id); err != nil {
				fmt.Fprintf(out, "%016x: %v\n", id, err)
				continue
			}
			fmt.Fprintf(out, "%016x unloaded\n", id)
		}
		return nil
	}
	return usage
}
