package main

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"reflect"
	"slices"
	"testing"
	"wscompute/wxbridge"
)

func calibrationExample() zoneInput {
	w := wxbridge.CalibrationWindow{X: 130, Y: -40, W: 800, H: 600}
	c := &calibrationInput{Window: &w}
	for _, p := range []wxbridge.CursorPoint{{415, -5}, {350, 30}, {908, 449}, {680, 503}, {240, -2}} {
		c.Tracks = append(c.Tracks, append([]wxbridge.CursorPoint{{0, 0}}, slices.Repeat([]wxbridge.CursorPoint{p}, 9)...))
	}
	return zoneInput{Op: "calibrate", Calibration: c}
}

func calibrationPicture(t *testing.T, items ...string) *panelInput {
	t.Helper()
	img := image.NewGray(image.Rect(0, 0, 800, 600))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.Gray{Y: 232}), image.Point{}, draw.Src)
	p := &panelInput{Header: []wxbridge.OCRLine{{X0: 260, Y0: 25, X1: 323, Y1: 44, Text: "主控", Score: .99}}}
	for i, s := range items {
		top := 100 + i*65
		draw.Draw(img, image.Rect(272, top, 451, top+41), image.White, image.Point{}, draw.Src)
		p.Lines = append(p.Lines, wxbridge.OCRLine{X0: 284, Y0: top + 10, X1: 433, Y1: top + 31, Text: s, Score: .99})
		p.Evidence = append(p.Evidence, panelEvidence{Index: i, Copied: s})
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	p.PNG = buf.Bytes()
	return p
}

func TestZoneCalibration(t *testing.T) {
	f := collectionStart(t, false)
	get := zoneInput{Op: "calibration"}
	if f.send(get, get.Op)["calibrated"] != false {
		t.Fatal("unexpected calibration")
	}
	first := zoneInput{Op: "observe", ID: "first", Panel: calibrationPicture(t, "已有气泡")}
	f.reject(first)
	entry := f.send(calibrationExample(), "calibrate")
	if entry["elapsed_ms"] != 16250 || entry["msg_bbox"] != ([4]int{350, 30, 908, 449}) {
		t.Fatal(entry)
	}
	old := f.send(get, get.Op)
	test := calibrationExample()
	test.Calibration.Tracks[0] = make([]wxbridge.CursorPoint, 361)
	f.reject(test)
	test = calibrationExample()
	test.ID = "unexpected"
	f.reject(test)
	move := zoneInput{Op: "calibration", Calibration: &calibrationInput{Window: &wxbridge.CalibrationWindow{X: -200, Y: 100, W: 800, H: 600}}}
	if v := f.send(move, move.Op); v["msg_bbox"] != ([4]int{20, 170, 578, 589}) {
		t.Fatal(v)
	}
	move.Calibration.Window.W++
	f.reject(move)
	if len(f.z.history.Events) != 1 || !reflect.DeepEqual(f.send(get, get.Op), old) {
		t.Fatal("failed update or query changed calibration")
	}
	if r := f.send(first, "observed"); r["alignment"] != "first" {
		t.Fatal(r)
	}
	f.restart()
	f.reject(zoneInput{Op: "observe", ID: "resized", Panel: interruptedFrame(t, "主控", []string{"已有气泡"})})
	next := zoneInput{Op: "bridge-tick", Tick: &bridgeTickInput{Panel: calibrationPicture(t, "已有气泡", "@codex 测试"), Failed: []string{"项目组"}}}
	out := f.send(next, next.Op)
	items := out["items"].([]row)
	if len(items) != 1 || items[0]["body"] != "测试" || items[0]["agent"] != "codex" {
		t.Fatal(out)
	}
	f.restart()
	if !reflect.DeepEqual(f.send(get, get.Op), old) || len(f.send(next, next.Op)["items"].([]row)) != 0 {
		t.Fatal("replayed screen")
	}
}

func TestZoneCalibrationIsolation(t *testing.T) {
	f := collectionStart(t, false)
	input := calibrationExample()
	f.send(input, "calibrate")
	f.panel("POST", "/ws02/stop", "", 200)
	f.create(`{"name":"工作乙"}`, "ws03")
	f.create(`{"name":"通讯乙","role":"comm","target":"ws03"}`, "ws04")
	q := zoneInput{Op: "calibration"}
	if f.send(q, q.Op)["calibrated"] != false {
		t.Fatal("shared calibration")
	}
	f.restart()
	f.panel("POST", "/ws04/stop", "", 200)
	f.panel("POST", "/ws02/start", "", 200)
	if s := f.send(q, q.Op); s["comm"] != "ws02" || s["calibrated"] != true {
		t.Fatal(s)
	}
	f.z.legacyStorage = true
	if f.z.activeCalibration() != nil {
		t.Fatal("legacy frame used a new layout")
	}
	f.reject(input)
	f.z.legacyStorage = false
	f.z.calibration.Points.Search = f.z.calibration.Points.MsgBR
	if f.send(q, q.Op)["calibrated"] != false {
		t.Fatal("invalid saved layout")
	}
	f.send(zoneInput{Op: "observe", ID: "default", Panel: interruptedFrame(t, "主控", []string{"首屏"})}, "observed")
}

func TestZoneCalibrationVersionFive(t *testing.T) {
	f := collectionStart(t, false)
	old := zoneInput{Op: "observe", ID: "v5", Panel: interruptedFrame(t, "主控", []string{"旧记录"})}
	f.send(old, "observed")
	f.z.history.Events[0].Revision = 5
	f.restart()
	f.send(calibrationExample(), "calibrate")
	live := zoneInput{Op: "observe", ID: "v6", Panel: calibrationPicture(t, "旧记录", "新消息")}
	if got := f.send(live, "observed"); got["alignment"] != "overlap" || len(got["items"].([]row)) != 1 {
		t.Fatal(got)
	}
	f.restart()
	if len(f.z.turns) != 1 || f.z.activeCalibration() == nil || len(f.z.history.Events) != 3 {
		t.Fatal("mixed version recovery")
	}
	f.reject(old)
}
