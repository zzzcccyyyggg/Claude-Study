package main

import (
	"reflect"
	"wscompute/wxbridge"
)

type calibrationInput struct {
	Window *wxbridge.CalibrationWindow `json:"window,omitempty"`
	Tracks [][]wxbridge.CursorPoint    `json:"tracks,omitempty"`
}

func (z *zoneSession) activeCalibration() *wxbridge.Calibration {
	if !z.legacyStorage && z.calibration != nil && z.calibration.Valid() {
		return z.calibration
	}
	return nil
}

func (z *zoneSession) calibrationEvent(q zoneInput) (row, error) {
	if z.legacyStorage || z.wechat == nil || !reflect.DeepEqual(q, zoneInput{Op: q.Op, Calibration: q.Calibration}) {
		return nil, errNoTurn
	}
	in := q.Calibration
	saved := z.activeCalibration()
	out := row{"action": q.Op, "comm": z.comm, "calibrated": false}
	switch q.Op {
	case "calibrate":
		if in == nil || in.Window == nil {
			return nil, errNoTurn
		}
		c, elapsed, err := wxbridge.Calibrate(*in.Window, in.Tracks)
		if err != nil {
			return nil, err
		}
		saved = &c
		out["elapsed_ms"] = elapsed
	case "calibration":
		if in != nil && (in.Window == nil || in.Tracks != nil) {
			return nil, errNoTurn
		}
		if saved == nil {
			if in != nil {
				_, err := (wxbridge.Calibration{}).Prepare(*in.Window)
				return nil, err
			}
			return out, nil
		}
	default:
		return nil, errNoTurn
	}
	window := saved.Window
	if in != nil {
		window = *in.Window
	}
	view, err := saved.Prepare(window)
	if err != nil {
		return nil, err
	}
	if q.Op == "calibrate" {
		z.calibration = saved
		z.loop.cycle.Primed()
		z.loop.snapshot = nil
	}
	out["calibrated"], out["window"], out["points"] = true, view.Window, saved.Points
	out["absolute"], out["title_bbox"], out["msg_bbox"] = view.Absolute, view.TitleBox, view.MessageBox
	out["numbers"] = saved.Numbers()
	return out, nil
}
