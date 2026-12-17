//go:build linux

package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// The sensor hub's statistics service, as the stock usf_stats tool uses it:
// read from libusf.so, since that tool does not run here. Message 30 on the
// same service resets the counters: it must never be sent from here.
var usfStatUUID = [16]byte{0xcf, 0x79, 0xf8, 0xea, 0xee, 0x43, 0x47, 0x40, 0x53, 0x52, 0x20, 0xb6, 0xb9, 0x73, 0xfe, 0xbf}

const (
	usfStatGetRows = 2
	usfStatList    = 29
	usfStatMaxRows = 512
)

var usfStatsName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 _.:/-]{0,63}$`)

// usfObj is one table inside a FlatBuffer; unlike usfField it also follows
// nested tables, whose vtables may lie anywhere in the message.
type usfObj struct {
	raw []byte
	pos int
}

func (o usfObj) u32(p int) (int, bool) {
	if p < 0 || p > len(o.raw)-4 {
		return 0, false
	}
	return int(binary.LittleEndian.Uint32(o.raw[p:])), true
}

// usfObjAt follows the offset stored at p.
func usfObjAt(raw []byte, p int) (usfObj, bool) {
	o := usfObj{raw: raw}
	off, ok := o.u32(p)
	if !ok || off < 4 || off > len(raw)-p-4 {
		return o, false
	}
	o.pos = p + off
	return o, true
}

func (o usfObj) field(slot int) int {
	soff, ok := o.u32(o.pos)
	if !ok {
		return -1
	}
	v := o.pos - int(int32(uint32(soff)))
	if v < 0 || v > len(o.raw)-4 {
		return -1
	}
	size, entry := int(binary.LittleEndian.Uint16(o.raw[v:])), 4+2*slot
	if entry+2 > size || v+entry+2 > len(o.raw) {
		return -1
	}
	off := int(binary.LittleEndian.Uint16(o.raw[v+entry:]))
	if off < 4 || o.pos+off > len(o.raw)-4 {
		return -1
	}
	return o.pos + off
}

func (o usfObj) num(slot int) int {
	n, _ := o.u32(o.field(slot))
	return n
}

func (o usfObj) bytes(slot int) []byte {
	vec, ok := usfObjAt(o.raw, o.field(slot))
	if !ok {
		return nil
	}
	n, _ := o.u32(vec.pos)
	if n > len(o.raw)-vec.pos-4 {
		return nil
	}
	return o.raw[vec.pos+4 : vec.pos+4+n]
}

func (o usfObj) text(slot int) string { return strings.TrimRight(string(o.bytes(slot)), "\x00") }

func (o usfObj) tables(slot int) []usfObj {
	vec, ok := usfObjAt(o.raw, o.field(slot))
	if !ok {
		return nil
	}
	n, _ := o.u32(vec.pos)
	if n > (len(o.raw)-vec.pos-4)/4 {
		return nil
	}
	var list []usfObj
	for i := 0; i < n; i++ {
		t, ok := usfObjAt(o.raw, vec.pos+4+4*i)
		if !ok {
			return nil
		}
		list = append(list, t)
	}
	return list
}

// usfStatValue prints one cell by the type of its column (UsfStatType).
func usfStatValue(kind int, b []byte) string {
	le := binary.LittleEndian
	switch {
	case kind == 5:
		return strings.TrimRight(string(b), "\x00")
	case kind == 1 && len(b) >= 4:
		return strconv.FormatUint(uint64(le.Uint32(b)), 10)
	case kind == 2 && len(b) >= 4:
		return strconv.FormatInt(int64(int32(le.Uint32(b))), 10)
	case kind == 6 && len(b) >= 4:
		return fmt.Sprintf("0x%x", le.Uint32(b))
	case kind == 10 && len(b) >= 4:
		return strconv.FormatFloat(float64(math.Float32frombits(le.Uint32(b))), 'g', 6, 32)
	case kind == 7 && len(b) >= 8:
		return fmt.Sprintf("0x%x", le.Uint64(b))
	case kind == 4 && len(b) >= 8:
		return strconv.FormatInt(int64(le.Uint64(b)), 10)
	case (kind == 3 || kind == 8 || kind == 9) && len(b) >= 8:
		return strconv.FormatUint(le.Uint64(b), 10)
	}
	return fmt.Sprintf("?%d:%x", kind, b)
}

type usfStatClient struct {
	u      *nanohubUSF
	handle uint32
}

func (c usfStatClient) names() ([]string, error) {
	reply, err := c.u.request(usfStatList, c.handle, nil)
	if err != nil {
		return nil, err
	}
	root, ok := usfObjAt(reply, 0)
	if !ok {
		return nil, errors.New("bad list of tables")
	}
	var names []string
	for _, t := range root.tables(0) {
		names = append(names, t.text(0))
	}
	return names, nil
}

// rows hands the column names and then every row of a table to each.
func (c usfStatClient) rows(name string, head func([]string), each func([]string)) error {
	for start := 0; start < usfStatMaxRows; {
		reply, err := c.u.request(usfStatGetRows, c.handle,
			usfTable([]uint32{0, 1, uint32(start), 0}, 0, append([]byte(name), 0)))
		if err != nil {
			return err
		}
		root, ok := usfObjAt(reply, 0)
		if !ok {
			return errors.New("bad table")
		}
		cols, rows, total := root.tables(0), root.tables(1), root.num(2)
		if start == 0 {
			var names []string
			for _, col := range cols {
				names = append(names, col.text(1))
			}
			head(names)
		}
		for _, row := range rows {
			var cells []string
			for i, val := range row.tables(0) {
				kind := 0
				if i < len(cols) {
					kind = cols[i].num(0)
				}
				cells = append(cells, usfStatValue(kind, val.bytes(0)))
			}
			each(cells)
		}
		start += len(rows)
		if len(rows) == 0 || start >= total {
			return nil
		}
	}
	return nil
}

func (c usfStatClient) print(out io.Writer, name string) error {
	fmt.Fprintf(out, "[%s]\n", name)
	line := func(cells []string) { fmt.Fprintln(out, strings.Join(cells, " | ")) }
	return c.rows(name, line, line)
}

// usfSampling is one row of the hub's sampling_config table: a sensor being
// sampled for one client.
type usfSampling struct {
	sensor, client string
	id             uint32
	passive        bool // only listens when somebody else keeps the sensor on
	period         time.Duration
	latency        time.Duration
}

func (c usfStatClient) samplings() ([]usfSampling, error) {
	var list []usfSampling
	col := map[string]int{}
	err := c.rows("sampling_config", func(names []string) {
		for i, name := range names {
			col[name] = i
		}
	}, func(cells []string) {
		cell := func(name string) string {
			if i, ok := col[name]; ok && i < len(cells) {
				return cells[i]
			}
			return ""
		}
		id, err := strconv.ParseUint(cell("id"), 10, 32)
		if err != nil || cell("sensor_name") == "" {
			return
		}
		period, _ := strconv.ParseInt(cell("period_ns"), 10, 64)
		latency, _ := strconv.ParseInt(cell("max_latency_ns"), 10, 64)
		list = append(list, usfSampling{sensor: cell("sensor_name"), client: cell("client_name"), id: uint32(id),
			passive: cell("passive") != "0", period: time.Duration(period), latency: time.Duration(latency)})
	})
	return list, err
}

// stopSampling ends a sampling by its id, whoever asked for it. The hub never
// answers a stop, as in fitnessSession.stop.
func (s *fitnessSession) stopSampling(x usfSampling) error {
	sensor, ok := s.sensors[strings.ToLower(x.sensor)]
	if !ok {
		return fmt.Errorf("USF sensor %q not found", x.sensor)
	}
	_, err := s.u.requestWithin(usfStopSampling, sensor.handle, usfTable([]uint32{x.id}, -1, nil), usfStopReplyWait)
	if errors.Is(err, syscall.ETIMEDOUT) {
		err = nil
	}
	return err
}

// runDiagUSFStop stops samplings by id (first column after the name in
// diag usf-stats get sampling_config), to find out who keeps a sensor on.
func runDiagUSFStop(out io.Writer, args []string) error {
	want := map[uint32]bool{}
	for _, a := range args {
		id, err := strconv.ParseUint(a, 10, 32)
		if err != nil {
			want = nil
			break
		}
		want[uint32(id)] = true
	}
	if len(want) == 0 {
		return errors.New("usage: diag usf-stop <sampling id>...")
	}
	release := usfAcquireExclusive()
	defer release()
	sess, err := openFitnessSession(false)
	if err != nil {
		return err
	}
	defer sess.close()
	c := usfStatClient{u: sess.u}
	if c.handle, err = sess.u.getServer(usfStatUUID); err != nil {
		return err
	}
	list, err := c.samplings()
	if err != nil {
		return err
	}
	for _, x := range list {
		if want[x.id] {
			fmt.Fprintf(out, "stop %d %s (%s): %v\n", x.id, x.sensor, x.client, sess.stopSampling(x))
		}
	}
	return nil
}

// runDiagUSFStats prints the sensor hub's own tables, among them which
// sensors are sampling and for whom: the way to see whether the hub keeps
// the optical sensor (and its green LEDs) on after a heart-rate window.
// The fitness session is closed meanwhile and opened again after.
func runDiagUSFStats(out io.Writer, args []string) error {
	list := len(args) == 1 && args[0] == "list"
	if !list && (len(args) != 2 || args[0] != "get" || !usfStatsName.MatchString(args[1])) {
		return errors.New("usage: diag usf-stats list | get all | get <table>")
	}
	release := usfAcquireExclusive()
	defer release()
	sess, err := openFitnessSession(false)
	if err != nil {
		return err
	}
	defer sess.close()
	c := usfStatClient{u: sess.u}
	if c.handle, err = sess.u.getServer(usfStatUUID); err != nil {
		return err
	}
	names := []string{}
	if list || args[1] == "all" {
		if names, err = c.names(); err != nil {
			return err
		}
	} else {
		names = append(names, args[1])
	}
	for _, name := range names {
		if list {
			fmt.Fprintln(out, name)
		} else if err := c.print(out, name); err != nil {
			fmt.Fprintf(out, "%s: %v\n", name, err)
		}
	}
	return nil
}
