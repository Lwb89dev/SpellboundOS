//go:build linux

package main

import (
	"strings"
	"testing"
)

func TestChreMessages(t *testing.T) {
	kind, table, ok := chreParse(chreMessage(chreUnloadRequest, chreUnloadTable(7, 0x476f6f676c001234)))
	if !ok || kind != chreUnloadRequest || table.num(0) != 7 || table.u64(1) != 0x476f6f676c001234 || table.byteAt(2, 0) != 1 {
		t.Fatalf("unload: %v %d %d %x", ok, kind, table.num(0), table.u64(1))
	}
	if table.pos%8 != 0 {
		t.Errorf("the 64-bit field is not aligned: table at %d", table.pos)
	}
	kind, table, ok = chreParse(chreMessage(chreAppListRequest, chreEmptyTable()))
	if !ok || kind != chreAppListRequest || table.field(0) >= 0 || table.byteAt(2, 1) != 1 {
		t.Fatalf("list: %v %d", ok, kind)
	}
	raw := chreMessage(chreUnloadRequest, chreUnloadTable(1, 2))
	for n := range raw {
		if _, table, ok := chreParse(raw[:n]); ok {
			table.u64(1)
			table.byteAt(2, 0)
		}
	}
}

func TestChreArguments(t *testing.T) {
	for _, in := range []string{"", "unload", "unload zz", "list x", "unload 1 zz"} {
		if err := runDiagChre(&strings.Builder{}, strings.Fields(in)); err == nil || !strings.HasPrefix(err.Error(), "usage:") {
			t.Errorf("%q accepted: %v", in, err)
		}
	}
}

func TestUSFOrphans(t *testing.T) {
	for _, c := range []struct {
		x    usfSampling
		want bool
	}{
		{usfSampling{sensor: "PPG Sensor"}, true},
		{usfSampling{sensor: "PPG Sensor", passive: true}, false},
		{usfSampling{sensor: "Continuous EDA"}, true},
		{usfSampling{sensor: "Accelerometer", latency: hrAlgoAccelLatency}, true},
		{usfSampling{sensor: "Accelerometer", latency: 500_000_000}, false}, // step counter
		{usfSampling{sensor: "Step Counter"}, false},
		{usfSampling{sensor: "GazeSensor"}, false},
	} {
		if got := usfOrphan(c.x); got != c.want {
			t.Errorf("%+v: orphan = %v", c.x, got)
		}
	}
}
