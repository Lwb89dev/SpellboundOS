//go:build linux

package main

import (
	"encoding/binary"
	"fmt"
	"strings"
	"testing"
)

func TestUSFStatsOnlyReads(t *testing.T) {
	const reset = 30
	if usfStatGetRows == reset || usfStatList == reset {
		t.Error("the reset request is in use")
	}
	for _, in := range []string{"reset all", "reset sampling_config", "get", "", "list all", "get --all", "get a;b"} {
		if err := runDiagUSFStats(&strings.Builder{}, strings.Fields(in)); err == nil || !strings.HasPrefix(err.Error(), "usage:") {
			t.Errorf("%q accepted: %v", in, err)
		}
	}
}

// usfTestTables appends a vector of tables to raw and links it from slot.
func usfTestTables(raw []byte, slot int, tables ...[]byte) []byte {
	raw = usfLinkVector(raw, slot, len(tables))
	at := len(raw)
	raw = append(raw, make([]byte, 4*len(tables))...)
	for i, table := range tables {
		raw = append(raw, make([]byte, -len(raw)&3)...)
		p := at + 4*i
		binary.LittleEndian.PutUint32(raw[p:], uint32(len(raw)-p)+binary.LittleEndian.Uint32(table))
		raw = append(raw, table...)
	}
	return raw
}

func TestUSFStatTables(t *testing.T) {
	name := usfTable([]uint32{5, 0}, 1, []byte("sensor\x00"))
	rate := usfTable([]uint32{10, 0}, 1, []byte("hz\x00"))
	val := func(b ...byte) []byte { return usfTable([]uint32{0}, 0, b) }
	row := usfTestTables(usfTable([]uint32{0}, -1, nil), 0, val('p', 'p', 'g', 0), val(0, 0, 0xc8, 0x41))
	reply := usfTestTables(usfTable([]uint32{0, 0, 1}, -1, nil), 0, name, rate)
	reply = usfTestTables(reply, 1, row)

	root, ok := usfObjAt(reply, 0)
	if !ok || root.num(2) != 1 {
		t.Fatalf("root: %v %v", ok, root.num(2))
	}
	cols, rows := root.tables(0), root.tables(1)
	if len(cols) != 2 || len(rows) != 1 || cols[0].text(1) != "sensor" || cols[1].num(0) != 10 {
		t.Fatalf("cols=%d rows=%d", len(cols), len(rows))
	}
	var got []string
	for i, v := range rows[0].tables(0) {
		got = append(got, usfStatValue(cols[i].num(0), v.bytes(0)))
	}
	if fmt.Sprint(got) != "[ppg 25]" {
		t.Fatalf("row = %v", got)
	}
	// A cut or damaged reply must be refused, never read past its end.
	for n := range reply {
		for _, raw := range [][]byte{reply[:n], append(append([]byte{}, reply[:n]...), append([]byte{0xff}, reply[n+1:]...)...)} {
			if o, ok := usfObjAt(raw, 0); ok {
				for slot := 0; slot < 3; slot++ {
					for _, x := range o.tables(slot) {
						x.text(0)
						for _, y := range x.tables(0) {
							y.bytes(0)
						}
					}
				}
			}
		}
	}
}
