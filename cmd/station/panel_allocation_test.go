package main

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
)

// The two tabs use the same HTTP panel. The first one retains a valid
// calibration but cannot apply it to the next holder of the same ID.
func TestPanelHTTPAllocationReuse(t *testing.T) {
	p := calibrationHTTPFixture(t)
	// Only invalid OCR inputs are used here, so no interpreter is started.
	p.ocr = &localOCR{}
	const header = "X-Local-Allocation"
	const observePath = "/lab/recognize"
	call := func(path string, body any, want int, versions ...string) *httptest.ResponseRecorder {
		t.Helper()
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r := panelFixtureRequest(t, "POST", path, string(data))
		r.Header.Set("X-Local-Comm", "ws02")
		for _, v := range versions {
			r.Header.Add(header, v)
		}
		out := panelRecord(t, p, r, want)
		if want == 409 {
			var answer struct{ Error struct{ Code string } }
			if json.Unmarshal(out.Body.Bytes(), &answer) != nil || answer.Error.Code != "STALE_ALLOCATION" {
				t.Fatal("expected stale selection")
			}
		}
		return out
	}
	current := func() string {
		t.Helper()
		out := panelRecord(t, p, panelFixtureRequest(t, "POST", panelEventPath, "{\"op\":\"status\"}"), 200)
		version := out.Header().Get(header)
		if version == "" {
			t.Fatal("missing allocation")
		}
		return version
	}
	layout := zoneInput{Op: "calibration"}
	first := current()
	if call(panelEventPath, layout, 200).Header().Get(header) != first {
		t.Fatal("status and calibration disagree")
	}
	// Older clients still work on the first allocation.
	call(panelEventPath, calibrationExample(), 200)
	call(panelEventPath, layout, 200, first)
	call(panelEventPath, layout, 409, first, first)
	call(panelEventPath, layout, 409, "")
	call(observePath, row{}, 422, first)

	panelJSON(t, p, panelFixtureRequest(t, "POST", panelCollectionPath+"/ws02/destroy",
		"{\"name\":\"通讯区 1\",\"deleteHome\":true}"), 200, "", nil)
	panelJSON(t, p, panelFixtureRequest(t, "POST", panelCollectionPath,
		"{\"name\":\"通讯乙\",\"role\":\"comm\",\"target\":\"ws01\",\"contact\":\"主控\",\"orcalink\":true}"), 202, "", nil)
	second := current()
	if p.z.comm != "ws02" || first == second || p.z.activeCalibration() != nil {
		t.Fatal("number was not reused independently")
	}
	if call(panelEventPath, layout, 200).Header().Get(header) != second {
		t.Fatal("missing new allocation")
	}
	call(panelEventPath, layout, 409, first)
	for _, versions := range [][]string{nil, {first}, {first, second}, {second, second}, {""}} {
		call(panelEventPath, calibrationExample(), 409, versions...)
		call(observePath, row{}, 409, versions...)
	}
	if p.z.activeCalibration() != nil {
		t.Fatal("stale calibration committed")
	}
	call(panelEventPath, calibrationExample(), 200, second)
	call(observePath, row{}, 422, second)
	q := zoneInput{Op: "observe", ID: "reuse", Panel: calibrationPicture(t, "旧页面")}
	call(panelEventPath, q, 409, first)
	call(panelEventPath, q, 409)
	out := call(panelEventPath, q, 200, second)
	var got struct{ Alignment string }
	if json.Unmarshal(out.Body.Bytes(), &got) != nil || got.Alignment != "first" {
		t.Fatal("stale tab consumed the baseline")
	}
}
