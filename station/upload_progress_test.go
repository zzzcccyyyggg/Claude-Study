package station

import (
	"bytes"
	"errors"
	"slices"
	"testing"

	"wscompute/vmproto"
)

func TestProjectUploadVerifiedBytes(t *testing.T) {
	const step = vmproto.MaxSyncInline
	for _, kind := range []string{"ok", "cancel", "changed", "truncated", "delivery-failed"} {
		t.Run(kind, func(t *testing.T) {
			data := bytes.Repeat([]byte("a"), 2*step+7)
			u := staged(t, data)
			if err := u.Put(0, data); err != nil {
				t.Fatal(err)
			}
			if kind == "changed" {
				if _, err := u.file.WriteAt([]byte{'X'}, step); err != nil {
					t.Fatal(err)
				}
			}
			if kind == "truncated" {
				if err := u.file.Truncate(step + 1); err != nil {
					t.Fatal(err)
				}
			}
			var checked []int64
			frames := 0
			stop := errors.New("cancelled")
			err := u.DeliverWithProgress(func(done int64) error {
				if frames != 0 {
					t.Fatal("checked after delivery")
				}
				checked = append(checked, done)
				if kind == "cancel" {
					return stop
				}
				return nil
			}, func(offset int64, chunk []byte, last bool) error {
				if len(checked) != 3 || offset != int64(frames)*step || last != (frames == 2) || !bytes.Equal(chunk, data[offset:offset+int64(len(chunk))]) {
					t.Fatal("invalid project data")
				}
				frames++
				if kind == "delivery-failed" {
					return stop
				}
				return nil
			})
			want := []int64{step, 2 * step, 2*step + 7}
			if kind == "cancel" || kind == "truncated" {
				want = want[:1]
			}
			if !slices.Equal(want, checked) {
				t.Fatalf("checked %v", checked)
			}
			expected := map[string]int{"ok": 3, "delivery-failed": 1}[kind]
			if frames != expected || (err == nil) != (kind == "ok") || errors.Is(err, stop) != (kind == "delivery-failed" || kind == "cancel") {
				t.Fatalf("%d frames: %v", frames, err)
			}
			if u.Deliver(func(int64, []byte, bool) error { t.Fatal("second delivery"); return nil }) == nil {
				t.Fatal("upload reopened")
			}
		})
	}
}
