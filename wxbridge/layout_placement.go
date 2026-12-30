package wxbridge

import "errors"

// LayoutObservation supplies synthetic content geometry after the first
// placement and, only if requested, a single correction. A zero window
// denotes an unreadable observation. No desktop or input API is involved.
type LayoutObservation struct {
	Found  bool              `json:"found"`
	First  CalibrationWindow `json:"first"`
	Second CalibrationWindow `json:"second"`
}

// LayoutPlacement reports the last measurement and the optional corrective
// move. ElapsedMS includes the simulated waits and any calibration samples.
type LayoutPlacement struct {
	Window     CalibrationWindow `json:"window"`
	Correction *CursorPoint      `json:"correction,omitempty"`
	ElapsedMS  int               `json:"elapsed_ms"`
}

func (o LayoutObservation) place(want CalibrationWindow) (LayoutPlacement, error) {
	if !o.Found {
		return LayoutPlacement{}, errors.New("没找到微信窗口：微信没在运行，或者窗口被最小化了")
	}
	if !want.valid() {
		return LayoutPlacement{}, errors.New("没法读到微信窗口的位置和大小")
	}
	// Activation and the first read-back have independent settling times.
	p := LayoutPlacement{Window: o.First, ElapsedMS: 300 + 600}
	if !o.First.valid() {
		p.Window = CalibrationWindow{}
		return p, nil
	}
	dx, dy := o.First.X-want.X, o.First.Y-want.Y
	if dx < -2 || dx > 2 || dy < -2 || dy > 2 {
		p.Correction = &CursorPoint{max(0, want.X-dx), max(0, want.Y-dy)}
		p.ElapsedMS += 600
		p.Window = o.Second
	}
	return p, nil
}

// Calibrate measures all five tracks relative to the actual content window.
// A minimum window size can make it larger than the requested dimensions.
func (o LayoutObservation) Calibrate(want CalibrationWindow, tracks [][]CursorPoint) (Calibration, LayoutPlacement, error) {
	placement, err := o.place(want)
	if err != nil {
		return Calibration{}, placement, err
	}
	saved, elapsed, err := Calibrate(placement.Window, tracks)
	placement.ElapsedMS += elapsed
	return saved, placement, err
}

// Prepare restores the saved calibration over the measured window. An
// absent calibration takes precedence over searching for a window.
func (o LayoutObservation) Prepare(saved Calibration) (CalibrationView, LayoutPlacement, error) {
	if !saved.Valid() {
		return CalibrationView{}, LayoutPlacement{}, errors.New("还没校准")
	}
	p, err := o.place(saved.Window)
	if err != nil {
		return CalibrationView{}, p, err
	}
	view, err := saved.Prepare(p.Window)
	return view, p, err
}
