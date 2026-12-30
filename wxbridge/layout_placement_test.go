package wxbridge

import (
	"image"
	"slices"
	"strings"
	"testing"
)

func TestLayoutPlacementCalibrate(t *testing.T) {
	want := CalibrationWindow{10, 40, 800, 600}
	actual := CalibrationWindow{-30, 52, 1000, 800}
	obs := LayoutObservation{true, CalibrationWindow{25, 68, 1000, 800}, actual}
	var tracks [][]CursorPoint
	for _, p := range []CursorPoint{{330, 51}, {324, 84}, {970, 654}, {660, 712}, {150, 52}} {
		pt := CursorPoint{actual.X + p[0], actual.Y + p[1]}
		tracks = append(tracks, append([]CursorPoint{{0, 0}}, slices.Repeat([]CursorPoint{pt}, 9)...))
	}
	saved, move, err := obs.Calibrate(want, tracks)
	if err != nil || move.Window != actual || saved.Window != actual || saved.Layout() != DefaultLayout() ||
		move.Correction == nil || *move.Correction != (CursorPoint{0, 12}) || move.ElapsedMS != 17750 {
		t.Fatal(saved, move, err)
	}
	tracks[3] = slices.Repeat([]CursorPoint{{1, 1}}, 361)
	bad, move, err := obs.Calibrate(want, tracks)
	if err == nil || !strings.HasPrefix(err.Error(), "90 秒") || bad != (Calibration{}) || move.ElapsedMS != 101250 {
		t.Fatal(bad, move, err)
	}
}

func TestLayoutPlacementPrepare(t *testing.T) {
	saved := Calibration{
		CalibrationWindow{50, 70, 1000, 800},
		CalibrationPoints{CursorPoint{330, 51}, CursorPoint{324, 84}, CursorPoint{970, 654}, CursorPoint{660, 712}, CursorPoint{150, 52}},
	}
	for _, tc := range []struct {
		first   CalibrationWindow
		correct bool
	}{
		{CalibrationWindow{52, 68, 1000, 800}, false},
		{CalibrationWindow{47, 71, 1000, 800}, true},
		{CalibrationWindow{51, 73, 1000, 800}, true},
	} {
		obs := LayoutObservation{true, tc.first, CalibrationWindow{-20, -50, 1000, 800}}
		view, p, err := obs.Prepare(saved)
		if err != nil || (p.Correction != nil) != tc.correct {
			t.Fatal(p, err)
		}
		if tc.correct {
			if view.Window != obs.Second || p.ElapsedMS != 1500 || view.MessageBox != ([4]int{304, 34, 950, 604}) {
				t.Fatal(p, view)
			}
		} else if view.Window != obs.First || p.ElapsedMS != 900 {
			t.Fatal(p, view)
		}
	}
	for _, tc := range []struct {
		obs   LayoutObservation
		saved Calibration
		want  string
		ms    int
	}{
		{LayoutObservation{}, Calibration{}, "还没校准", 0},
		{LayoutObservation{}, saved, "没找到微信窗口", 0},
		{LayoutObservation{Found: true}, saved, "读不到", 900},
		{LayoutObservation{Found: true, First: CalibrationWindow{60, 70, 1000, 800}}, saved, "读不到", 1500},
		{LayoutObservation{Found: true, First: CalibrationWindow{50, 70, 999, 800}}, saved, "现在 999x800", 900},
	} {
		v, move, err := tc.obs.Prepare(tc.saved)
		if err == nil || !strings.Contains(err.Error(), tc.want) || v != (CalibrationView{}) || move.ElapsedMS != tc.ms {
			t.Fatal(tc, v, move, err)
		}
	}
}

func TestLayoutPlacementTitleEdge(t *testing.T) {
	w := CalibrationWindow{20, -20, 60, 40}
	saved := Calibration{w, CalibrationPoints{CursorPoint{10, 35}, CursorPoint{9, 36}, CursorPoint{59, 37}, CursorPoint{0, 38}, CursorPoint{1, 1}}}
	v, _, err := (LayoutObservation{Found: true, First: w}).Prepare(saved)
	if err != nil || v.TitleBox != ([4]int{20, -5, 80, 35}) {
		t.Fatal(v, err)
	}
	// The reported box follows the calibration rule. An image reader still
	// clips the rectangle to the bytes actually present in the image.
	title, _, err := saved.Layout().Regions(image.Rect(20, -20, 80, 20))
	if err != nil || title != image.Rect(20, -5, 80, 20) {
		t.Fatal(title, err)
	}
}
