// Code generated from compute-station 1.6.7 Go metadata by wire.py. DO NOT EDIT.
package station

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
		{Entry{}, []uintptr{0, 16, 24, 32, 56}},
		{PathReq{}, []uintptr{0, 16}},
		{MoveReq{}, []uintptr{0, 16}},
		{LsReply{}, []uintptr{0, 16, 24, 48}},
		{RmReply{}, []uintptr{0}},
		{DuReply{}, []uintptr{0, 16, 24, 32, 40}},
		{PutRecord{}, []uintptr{0, 8, 24, 40, 48, 64, 72}},
		{HashEntry{}, []uintptr{0, 8, 16, 32, 40}},
		{JobInfo{}, []uintptr{0, 16, 32, 48, 64, 80}},
		{TaskResult{}, []uintptr{0, 8, 16, 24, 32, 40, 48, 56, 64, 72, 80, 88}},
		{ArchiveDigest{}, []uintptr{0, 16}},
		{OutputFile{}, []uintptr{0, 16}},
		{UnpackedArchive{}, []uintptr{0, 16, 24}},
		{CSVOverview{}, []uintptr{0, 8}},
		{CSVStats{}, []uintptr{0, 8}},
		{CSVColumnStats{}, []uintptr{0, 16, 32, 40, 48, 56, 64}},
		{CSVQuery{}, []uintptr{0, 8, 32}},
		{ScriptResult{}, []uintptr{0, 8, 24, 40, 56, 64, 72}},
		{VideoInfo{}, []uintptr{0, 8, 16, 24}},
		{VideoFrame{}, []uintptr{0, 16, 24}},
		{LoudnessResult{}, []uintptr{0, 8, 16, 24}},
		{ScriptCommand{}, []uintptr{0, 16}},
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
