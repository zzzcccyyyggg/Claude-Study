// Field offsets recovered from the amd64 Go descriptors, independently of Go source tags.
package station

import (
	"reflect"
	"strconv"
	"testing"
)

func TestDesktopFieldOffsets(t *testing.T) {
	if strconv.IntSize != 64 {
		t.Skip("64-bit layouts")
	}
	for _, row := range []struct {
		v       any
		offsets []uintptr
	}{
		{Settings{}, []uintptr{0, 24, 25, 26, 27, 28, 32, 40, 48, 56}},
		{Status{}, []uintptr{0, 1, 8, 24, 48, 72, 96, 104, 120}},
		{NativeCommand{}, []uintptr{0, 16, 40, 64, 72}},
		{VMResourcePatch{}, []uintptr{0, 8, 16, 24, 32}},
		{VMResourceState{}, []uintptr{0, 16, 32, 40, 48, 56, 64, 72, 80, 88, 96, 104, 112, 113, 120}},
		{VMConfigView{}, []uintptr{0, 136, 152, 160, 176, 192, 208}},
		{VMFileRequest{}, []uintptr{0, 16, 32, 48}},
		{VMFileResult{}, []uintptr{0, 16, 24}},
	} {
		typ := reflect.TypeOf(row.v)
		if typ.NumField() != len(row.offsets) {
			t.Fatal(typ, typ.NumField(), len(row.offsets))
		}
		for i, want := range row.offsets {
			if f := typ.Field(i); f.Offset != want {
				t.Errorf("%v.%s offset %d want %d", typ, f.Name, f.Offset, want)
			}
		}
	}
}
