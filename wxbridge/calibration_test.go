package wxbridge

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestCapturePoint(t *testing.T) {
	a, b := CursorPoint{7, 8}, CursorPoint{9, 10}
	ticks := func(x CursorPoint, n int) []CursorPoint { return slices.Repeat([]CursorPoint{x}, n) }
	for _, tc := range []struct {
		samples  []CursorPoint
		accepted CursorPoint
		ms       int
		reason   string
	}{
		{append([]CursorPoint{a}, ticks(b, 9)...), b, 2250, ""},
		{append(append([]CursorPoint{a}, ticks(b, 8)...), ticks(a, 9)...), a, 4250, ""},
		{append(ticks(a, 352), ticks(b, 9)...), b, 90000, ""},
		{append(ticks(a, 353), ticks(b, 8)...), CursorPoint{}, 90000, "90 秒"},
		{ticks(a, 361), CursorPoint{}, 90000, "90 秒"},
		{ticks(a, 362), CursorPoint{}, 0, "长度"},
		{append([]CursorPoint{a}, ticks(b, 8)...), CursorPoint{}, 2000, "不足"},
		{nil, CursorPoint{}, 0, "长度"},
	} {
		got, ms, err := CapturePoint(tc.samples)
		if got != tc.accepted || ms != tc.ms || (err == nil) != (tc.reason == "") || err != nil && !strings.Contains(err.Error(), tc.reason) {
			t.Fatal(len(tc.samples), got, ms, err)
		}
	}
	for _, wire := range []string{"[]", "[1]", "[1,2,3]", "[null,4]", "[1,2.5]", "null"} {
		var point CursorPoint
		if json.Unmarshal([]byte(wire), &point) == nil {
			t.Fatal(wire)
		}
	}
}

func TestCalibrationGeometry(t *testing.T) {
	w := CalibrationWindow{-40, 100, 800, 600}
	tracks := [][]CursorPoint{}
	for _, p := range []CursorPoint{{30, 106}, {180, 166}, {744, 588}, {450, 669}, {30, 120}} {
		tracks = append(tracks, append([]CursorPoint{{}}, slices.Repeat([]CursorPoint{p}, 9)...))
	}
	c, ms, err := Calibrate(w, tracks)
	if err != nil || ms != 16250 || !c.Valid() || c.Points.Title != (CursorPoint{70, 6}) {
		t.Fatal(c, ms, err)
	}
	v, err := c.Prepare(CalibrationWindow{200, -60, 800, 600})
	if err != nil || v.TitleBox != ([4]int{200, -60, 530, -34}) || v.MessageBox != ([4]int{420, 6, 984, 428}) || v.Absolute.Input != (CursorPoint{690, 509}) {
		t.Fatal(v, err)
	}
	if _, err = c.Prepare(CalibrationWindow{200, -60, 802, 600}); err == nil {
		t.Fatal("accepted resize")
	}
	if _, _, err = Calibrate(w, tracks[:4]); err == nil {
		t.Fatal("missing search point")
	}
	for i := range tracks[0][1:] {
		tracks[0][i+1][0]--
	}
	if c, _, err = Calibrate(w, tracks); err == nil || c.Valid() || !strings.Contains(err.Error(), "太靠左") {
		t.Fatal(c, err)
	}
	tracks[2] = append([]CursorPoint{{}}, slices.Repeat([]CursorPoint{{760, 400}}, 9)...)
	if c, _, err = Calibrate(w, tracks); err == nil || c.Valid() || !strings.Contains(err.Error(), "不在") {
		t.Fatal(c, err)
	}
}
