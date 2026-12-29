// Code generated from compute-station 1.6.7 Go metadata by wire.py. DO NOT EDIT.
package proto

import (
	"reflect"
	"strconv"
	"testing"
)

func TestFolderWireLayout(t *testing.T) {
	if strconv.IntSize != 64 {
		t.Skip("amd64 sample")
	}
	for _, c := range []struct {
		v       any
		offsets []uintptr
	}{
		{PutReq{}, []uintptr{0, 16, 32, 40, 56, 64, 88}},
		{PutReply{}, []uintptr{0, 1, 8, 24, 40, 48, 56, 80}},
		{GetReq{}, []uintptr{0, 16, 24, 32}},
		{GetReply{}, []uintptr{0, 8, 32, 48, 72, 88, 96, 104}},
		{ChunkHdr{}, []uintptr{0, 8, 24, 40}},
		{Progress{}, []uintptr{0}},
		{SumReply{}, []uintptr{0, 16}},
		{SyncPut{}, []uintptr{0, 16, 32, 48, 56}},
		{VMPortRequest{}, []uintptr{0, 16}},
		{VMPortReply{}, []uintptr{0}},
	} {
		typ := reflect.TypeOf(c.v)
		if typ.NumField() != len(c.offsets) {
			t.Fatal(typ)
		}
		for i, off := range c.offsets {
			if f := typ.Field(i); f.Offset != off {
				t.Errorf("%s.%s at %d, expected %d", typ.Name(), f.Name, f.Offset, off)
			}
		}
	}
}
