package main

import "testing"

func TestPanelRoutePinnedAcrossTabs(t *testing.T) {
	f := collectionStart(t, true)
	f.create(`{"name":"甲工作区"}`, "ws01")
	f.create(`{"name":"甲通讯区","role":"comm","target":"ws01"}`, "ws02")
	p := &localPanel{host: panelFixtureHost, z: f.z}
	old := p.allocationHeader()
	f.panel("POST", "/ws02/stop", "", 200)
	f.create(`{"name":"乙工作区"}`, "ws03")
	f.create(`{"name":"乙通讯区","role":"comm","target":"ws03"}`, "ws04")
	current := p.allocationHeader()
	before, clock := len(f.z.history.Events), f.z.now
	for _, body := range []string{
		`{"op":"message","message":{"id":"example","side":"L","title":"主控","text":"请检查"}}`,
		`{"op":"advance","seconds":123}`, `{"op":"dispatch-peek"}`, `{"op":"bridge-status"}`,
		`{"op":"ack","id":"a"}`, `{"op":"compute","task":"自检","mode":"background","id":"a"}`,
		`{"op":"runtime-status"}`,
	} {
		for _, headers := range [][2]string{{"ws02", old}, {"ws04", old}, {"ws02", current}, {"", ""}, {"", "0"}, {"ws04", ""}} {
			r := panelFixtureRequest(t, "POST", panelEventPath, body)
			if headers[0] != "" {
				r.Header.Set("X-Local-Comm", headers[0])
			}
			if headers[1] != "" {
				r.Header.Set("X-Local-Allocation", headers[1])
			}
			panelJSON(t, p, r, 409, "STALE_ROUTE", nil)
		}
	}
	if len(f.z.history.Events) != before || !f.z.now.Equal(clock) || len(f.z.turns) != 0 {
		t.Fatal("stale request changed the host")
	}
	r := panelFixtureRequest(t, "POST", panelEventPath, `{"op":"message","message":{"id":"example","side":"L","title":"主控","text":"@codex 请检查"}}`)
	r.Header.Set("X-Local-Comm", "ws04")
	r.Header.Set("X-Local-Allocation", current)
	panelJSON(t, p, r, 200, "", nil)
	f.status("ws03", "ws04", 1, true)
}
