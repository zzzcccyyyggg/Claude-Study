package wxbridge

import (
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"strings"
)

// The initial observation does not count as a movement.
const (
	CaptureTickMS      = 250
	CaptureStillMS     = 2000
	CaptureTimeoutMS   = 90000
	calibrationPauseMS = 1000
)

type CursorPoint [2]int

// Arrays decoded directly into [2]int silently pad and truncate.
func (p *CursorPoint) UnmarshalJSON(raw []byte) error {
	var pair []*int
	if json.Unmarshal(raw, &pair) != nil || len(pair) != 2 || pair[0] == nil || pair[1] == nil {
		return errors.New("坐标应包含两个整数")
	}
	*p = CursorPoint{*pair[0], *pair[1]}
	return nil
}

func (p CursorPoint) point() image.Point { return image.Pt(p[0], p[1]) }

type CalibrationWindow struct {
	X int `json:"x"`
	Y int `json:"y"`
	W int `json:"w"`
	H int `json:"h"`
}

func (w CalibrationWindow) valid() bool {
	return w.X >= -1<<26 && w.X <= 1<<26 && w.Y >= -1<<26 && w.Y <= 1<<26 &&
		w.W > 0 && w.W <= 8192 && w.H > 0 && w.H <= 8192 && w.W*w.H <= 8000000 &&
		validBounds(image.Rect(w.X, w.Y, w.X+w.W, w.Y+w.H))
}

type CalibrationPoints struct {
	Title  CursorPoint `json:"title"`
	MsgTL  CursorPoint `json:"msg_tl"`
	MsgBR  CursorPoint `json:"msg_br"`
	Input  CursorPoint `json:"input"`
	Search CursorPoint `json:"search"`
}

type Calibration struct {
	Window CalibrationWindow `json:"window"`
	Points CalibrationPoints `json:"points"`
}

func CapturePoint(track []CursorPoint) (CursorPoint, int, error) {
	const ticks = CaptureTimeoutMS / CaptureTickMS
	if len(track) == 0 || len(track) > ticks+1 {
		return CursorPoint{}, 0, errors.New("校准轨迹长度无效")
	}
	movedAt := 0
	for i := 1; i < len(track); i++ {
		if track[i] != track[i-1] {
			movedAt = i
		} else if movedAt != 0 && (i-movedAt)*CaptureTickMS >= CaptureStillMS {
			return track[i], i * CaptureTickMS, nil
		}
	}
	elapsed := (len(track) - 1) * CaptureTickMS
	if elapsed < CaptureTimeoutMS {
		return CursorPoint{}, elapsed, errors.New("校准采样不足，尚未确认停稳")
	}
	return CursorPoint{}, elapsed, errors.New("90 秒内没有等到鼠标停住（要先把鼠标移过去，再让它停 2 秒不动）")
}

func (p CalibrationPoints) check() error {
	tl, br := p.MsgTL, p.MsgBR
	var issues []string
	if tl[0] >= br[0] || tl[1] >= br[1] {
		issues = append(issues, "消息区的左上角要在右下角的左上方")
	}
	if p.Title[1] >= tl[1] {
		issues = append(issues, "标题要在消息区的上面（右边聊天窗口最顶上那一行），你指的位置在消息区的下面，像是指到了左边的会话列表")
	} else if p.Title[0] < tl[0]-150 {
		issues = append(issues, "标题要在右边的聊天窗口里，你指的位置太靠左，像是指到了左边的会话列表")
	}
	if p.Input[1] <= br[1] {
		issues = append(issues, "输入框要在消息区的下面")
	}
	if p.Search[0] >= tl[0] {
		issues = append(issues, "搜索框在左边的会话列表上面，要在消息区的左边")
	}
	if len(issues) > 0 {
		return errors.New(strings.Join(issues, "；"))
	}
	return nil
}

// Calibrate consumes five independent tracks in title, top-left, bottom-right,
// input, search order. Failure never exposes an incomplete set of points.
func Calibrate(w CalibrationWindow, tracks [][]CursorPoint) (Calibration, int, error) {
	if !w.valid() {
		return Calibration{}, 0, errors.New("没法读到微信窗口的位置和大小")
	}
	if len(tracks) != 5 {
		return Calibration{}, 0, errors.New("请依次提供五条校准轨迹")
	}
	var points CalibrationPoints
	elapsed := 0
	for i, dest := range []*CursorPoint{&points.Title, &points.MsgTL, &points.MsgBR, &points.Input, &points.Search} {
		p, ms, err := CapturePoint(tracks[i])
		elapsed += ms
		if err != nil {
			return Calibration{}, elapsed, err
		}
		if !p.point().In(image.Rect(w.X, w.Y, w.X+w.W, w.Y+w.H)) {
			return Calibration{}, elapsed, fmt.Errorf("鼠标 (%d,%d) 不在微信窗口里，重新校准", p[0], p[1])
		}
		*dest = CursorPoint{p[0] - w.X, p[1] - w.Y}
		elapsed += calibrationPauseMS
	}
	if err := points.check(); err != nil {
		return Calibration{}, elapsed, err
	}
	return Calibration{Window: w, Points: points}, elapsed, nil
}

func (c Calibration) Layout() ChatLayout {
	p := c.Points
	return ChatLayout{Size: image.Pt(c.Window.W, c.Window.H), Title: p.Title.point(), MsgTL: p.MsgTL.point(), MsgBR: p.MsgBR.point(), Input: p.Input.point(), Search: p.Search.point()}
}

func (c Calibration) Valid() bool {
	if !c.Window.valid() {
		return false
	}
	l := c.Layout()
	_, _, err := l.Regions(image.Rectangle{Max: l.Size})
	return err == nil
}

type CalibrationView struct {
	Window     CalibrationWindow `json:"window"`
	Absolute   CalibrationPoints `json:"absolute"`
	TitleBox   [4]int            `json:"title_bbox"`
	MessageBox [4]int            `json:"msg_bbox"`
}

func (c Calibration) Prepare(w CalibrationWindow) (CalibrationView, error) {
	if !c.Valid() {
		return CalibrationView{}, errors.New("还没校准")
	}
	if !w.valid() || w.W != c.Window.W || w.H != c.Window.H {
		size := "读不到"
		if w.valid() {
			size = fmt.Sprintf("%dx%d", w.W, w.H)
		}
		return CalibrationView{}, fmt.Errorf("微信窗口大小变了（现在 %s，校准时 %dx%d），需要重新校准", size, c.Window.W, c.Window.H)
	}
	p := c.Points
	for _, v := range []*CursorPoint{&p.Title, &p.MsgTL, &p.MsgBR, &p.Input, &p.Search} {
		v[0] += w.X
		v[1] += w.Y
	}
	return CalibrationView{
		Window: w, Absolute: p,
		TitleBox:   [4]int{max(w.X, p.Title[0]-260), max(w.Y, p.Title[1]-20), min(w.X+w.W, p.Title[0]+260), p.Title[1] + 20},
		MessageBox: [4]int{p.MsgTL[0], p.MsgTL[1], p.MsgBR[0], p.MsgBR[1]},
	}, nil
}

func (c Calibration) Numbers() map[string]any {
	if !c.Valid() {
		return nil
	}
	w, h := c.Window.W, c.Window.H
	p := c.Points
	out := map[string]any{"window": map[string]int{"w": w, "h": h}}
	for k, pt := range map[string]CursorPoint{"title": p.Title, "msg_tl": p.MsgTL, "msg_br": p.MsgBR, "input": p.Input, "search": p.Search} {
		out[k] = map[string]any{"x": pt[0], "y": pt[1], "fromRight": w - pt[0], "fromBottom": h - pt[1], "xRatio": threePlaces(float64(pt[0]) / float64(w)), "yRatio": threePlaces(float64(pt[1]) / float64(h))}
	}
	return out
}
