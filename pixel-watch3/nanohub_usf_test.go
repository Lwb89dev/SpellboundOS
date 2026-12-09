//go:build linux

package main

import (
	"bytes"
	"encoding/binary"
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
