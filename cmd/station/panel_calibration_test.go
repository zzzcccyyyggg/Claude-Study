package main

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"wscompute/wxbridge"
)

func calibrationHTTPFixture(t *testing.T) *localPanel {
	t.Helper()
	z, err := newZones()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(z.close)
	return &localPanel{host: panelFixtureHost, z: z}
}

func calibrationPost(t *testing.T, p *localPanel, q zoneInput, status int, comm ...string) row {
	t.Helper()
	body, err := json.Marshal(q)
	if err != nil {
		t.Fatal(err)
	}
	return calibrationRequest(t, p, string(body), status, comm...)
}

func calibrationRequest(t *testing.T, p *localPanel, body string, status int, comm ...string) row {
	t.Helper()
	req := panelFixtureRequest(t, "POST", panelEventPath, body)
	for _, id := range comm {
		req.Header.Add("X-Local-Comm", id)
	}
	var out row
	panelJSON(t, p, req, status, "", &out)
	return out
}

func TestPanelHTTPCalibrationAndObservation(t *testing.T) {
	p := calibrationHTTPFixture(t)
	const comm = "ws02"
	query := zoneInput{Op: "calibration"}
	if r := calibrationPost(t, p, query, 200, comm); r["calibrated"] != false || r["comm"] != comm {
		t.Fatal(r)
	}
	first := zoneInput{Op: "observe", ID: "baseline", Panel: calibrationPicture(t, "已有气泡")}
	calibrationPost(t, p, first, 409, comm) // 800 x 600 is not the default window size.
	saved := calibrationPost(t, p, calibrationExample(), 200, comm)
	if saved["elapsed_ms"] != float64(16250) {
		t.Fatal(saved)
	}
	stored := calibrationPost(t, p, query, 200, comm)
	if stored["calibrated"] != true || !reflect.DeepEqual(stored["points"], saved["points"]) {
		t.Fatal(stored)
	}
	invalid := calibrationExample()
	invalid.Calibration.Tracks[2] = invalid.Calibration.Tracks[1]
	calibrationPost(t, p, invalid, 409, comm)
	if !reflect.DeepEqual(stored, calibrationPost(t, p, query, 200, comm)) {
		t.Fatal("failed update changed the saved layout")
	}
	before := calibrationPost(t, p, first, 200, comm)
	if before["alignment"] != "first" || before["bubbles"] != float64(1) || len(before["items"].([]any)) != 0 {
		t.Fatal(before)
	}
	next := zoneInput{Op: "observe", ID: "next", Panel: calibrationPicture(t, "已有气泡", "@codex 合成任务")}
	// A stale tab must not consume another communication area's new screen.
	calibrationPost(t, p, next, 409, "ws04")
	body, err := json.Marshal(next)
	if err != nil {
		t.Fatal(err)
	}
	reply := calibrationRequest(t, p, strings.Repeat(" ", 70<<10)+string(body), 200, comm)
	items := reply["items"].([]any)
	if reply["alignment"] != "overlap" || len(items) != 1 {
		t.Fatal(reply)
	}
	forwarded := items[0].(map[string]any)
	if forwarded["action"] != "forward" || forwarded["agent"] != "codex" || forwarded["body"] != "合成任务" {
		t.Fatal(reply)
	}
	next.ID = "duplicate"
	if again := calibrationPost(t, p, next, 200, comm); len(again["items"].([]any)) != 0 {
		t.Fatal(again)
	}
}

func TestPanelHTTPCalibrationBoundaries(t *testing.T) {
	p := calibrationHTTPFixture(t)
	const comm = "ws02"
	query := zoneInput{Op: "calibration"}
	observation := zoneInput{Op: "observe", ID: "blocked", Panel: calibrationPicture(t, "测试")}
	for _, q := range []zoneInput{query, calibrationExample(), observation} {
		for _, headers := range [][]string{nil, {""}, {"ws04"}, {comm, comm}, {comm, "ws04"}} {
			calibrationPost(t, p, q, 409, headers...)
		}
		q.Mode = "forbidden"
		calibrationPost(t, p, q, 400, comm)
	}
	for _, edit := range []func(*panelInput){
		func(v *panelInput) { v.Title = "主控" },
		func(v *panelInput) { v.Header = nil },
		func(v *panelInput) { v.PNG = nil },
		func(v *panelInput) { v.PNG = make([]byte, (2<<20)+1) },
		func(v *panelInput) {
			v.Evidence[0].Fetch = &wxbridge.FetchInput{Kind: "image", Data: []byte("synthetic")}
		},
	} {
		q := observation
		q.Panel = calibrationPicture(t, "测试")
		edit(q.Panel)
		calibrationPost(t, p, q, 400, comm)
	}
	calibrationPost(t, p, zoneInput{Op: "status", Panel: observation.Panel}, 400, comm)
	calibrationPost(t, p, zoneInput{Op: "status", Calibration: calibrationExample().Calibration}, 400, comm)
	calibrationRequest(t, p, strings.Repeat(" ", 65<<10)+"{\"op\":\"calibration\"}", 400, comm)
	calibrationRequest(t, p, strings.Repeat(" ", 3<<20)+"{\"op\":\"observe\"}", 400, comm)
	if p.z.activeCalibration() != nil || len(p.z.turns) != 0 {
		t.Fatal("rejected requests changed the session")
	}
}
