//go:build linux

package main

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func TestUSFNestedRequest(t *testing.T) {
	payload := usfTable([]uint32{0}, 0, usfSensorManagerUUID[:])
	envelope := usfTable([]uint32{usfGetServer, 19, 1, 0}, 3, payload)
	request := usfTable([]uint32{usfRequest, 0}, 1, envelope)
	if len(request) > nanohubDatagram || usfUint32(request, 0) != usfRequest {
		t.Fatal("USF request does not fit the Nanohub transport")
	}
	message := usfVector(request, 1, 1)
	if usfUint32(message, 0) != usfGetServer || usfUint32(message, 1) != 19 || usfUint32(message, 2) != 1 {
		t.Fatalf("unexpected USF envelope: %x", message)
	}
	if got := usfVector(usfVector(message, 3, 1), 0, 1); !bytes.Equal(got, usfSensorManagerUUID[:]) {
		t.Fatalf("unexpected USF UUID: %x", got)
	}
	if usfVector(request[:len(request)-1], 1, 1) != nil {
		t.Fatal("truncated USF vector accepted")
	}
	binary.LittleEndian.PutUint32(request, ^uint32(0))
	if got := usfUint32(request, 0); got != 0 {
		t.Fatalf("invalid USF table returned type %d", got)
	}
}

func TestUSFFragmentationAndRegistryDiscovery(t *testing.T) {
	bigScript := bytes.Repeat([]byte("+/fac_cal/dev/ppg/0\n  gain=1.25\n"), 20)
	envelope := usfTable([]uint32{usfRegistryLoad, 7, 12, 0}, 3, usfTable([]uint32{0, 0, 0}, 0, append(bigScript, 0)))
	req := usfTable([]uint32{usfRequest, 0}, 1, envelope)
	if len(req) <= nanohubDatagram {
		t.Fatalf("expected oversized request > %d bytes, got %d", nanohubDatagram, len(req))
	}
	frags := usfBuildFragments(42, req)
	if len(frags) < 3 {
		t.Fatalf("expected >= 3 fragments, got %d", len(frags))
	}
	var reassembled []byte
	for idx, f := range frags {
		if len(f) > nanohubDatagram {
			t.Fatalf("fragment %d len=%d exceeds %d", idx, len(f), nanohubDatagram)
		}
		if usfUint32(f, 0) != usfFrag {
			t.Fatalf("fragment %d kind=%d want %d", idx, usfUint32(f, 0), usfFrag)
		}
		inner := usfVector(f, 1, 1)
		if usfUint32(inner, 0) != 42 || int(usfUint32(inner, 1)) != len(req) || int(usfUint32(inner, 2)) != len(reassembled) {
			t.Fatalf("fragment %d header mismatch: id=%d total=%d off=%d", idx, usfUint32(inner, 0), usfUint32(inner, 1), usfUint32(inner, 2))
		}
		reassembled = append(reassembled, usfVector(inner, 3, 1)...)
	}
	if !bytes.Equal(reassembled, req) {
		t.Fatal("reassembled USF fragments do not match original request")
	}

	tmp := t.TempDir()
	sub := filepath.Join(tmp, "append")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "b.reg"), []byte("+/b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "a.reg"), []byte("+/a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "ignore.txt"), []byte("nope"), 0o644); err != nil {
		t.Fatal(err)
	}
	found := collectUSFRegistryFiles([]string{tmp})
	if len(found) != 2 || filepath.Base(found[0]) != "a.reg" || filepath.Base(found[1]) != "b.reg" {
		t.Fatalf("unexpected collected .reg files: %v", found)
	}
}
