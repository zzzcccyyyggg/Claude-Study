package main

import (
	"fmt"
	"testing"
	"wscompute/workspace"
)

func panelPortAt(t *testing.T, z *zoneSession, id string, want int) {
	t.Helper()
	r, ok := z.manager.Get(id)
	if !ok || r.Port != want {
		t.Fatalf("%s port %d, want %d", id, r.Port, want)
	}
}

func TestPanelPortHTTP(t *testing.T) {
	p := emptyPanelFixture(t)
	send := func(path, body string, status int) {
		t.Helper()
		r := panelFixtureRequest(t, "POST", panelCollectionPath+path, body)
		panelRecord(t, p, r, status)
	}
	send("", `{"name":"演示工作区"}`, 202)
	panelPortAt(t, p.z, "ws01", 6768)
	send("/ws01/stop", "", 400)
	send("/ws01/port", " ", 400)
	send("/ws01/port", "", 200)
	panelPortAt(t, p.z, "ws01", 6769)
	send("/ws01/port", "{}", 200)
	panelPortAt(t, p.z, "ws01", 6768)
	send("/ws01/port", `{"port":"6775"}`, 200)
	send("/ws01/port", `{"port":7775}`, 400)
	send("/ws01/port", `{"port":null}`, 400)
	send("/ws01/port", `{"port":6768,"port":6769}`, 400)
	send("/ws02/port", "{}", 404)
	panelPortAt(t, p.z, "ws01", 6775)
}

func TestPanelPortAutomaticReplay(t *testing.T) {
	for group := 0; group < 4; group++ {
		t.Run(fmt.Sprint(group), func(t *testing.T) {
			f := collectionStart(t, false)
			base := 6768 + 1000*group
			portAdmin(f, fmt.Sprintf(`{"portGroup":%d,"reservedPorts":[%d,%d]}`, group, base+2, base+4), true, "port-group")
			before := len(f.z.history.Events)
			for _, body := range []string{"", "null", "{}", `{"note":1}`} {
				f.panel("POST", "/ws01/port", body, 200)
				if len(f.z.history.Events) != before+1 {
					t.Fatal("missing port change")
				}
				before++
				f.restart()
				panelPortAt(t, f.z, "ws02", base+1)
				want := base + 3
				if body == "null" || body == `{"note":1}` {
					want = base
				}
				panelPortAt(t, f.z, "ws01", want)
				rec, _ := f.z.manager.Get("ws02")
				if !rec.Link.Enabled || rec.Link.Paired {
					t.Fatal("port change left an obsolete pairing")
				}
			}
		})
	}
}
func TestPanelPortExhaustedAndBusy(t *testing.T) {
	f := collectionStart(t, false)
	portAdmin(f, `{"portGroup":0,"reservedPorts":[6770,6771,6772,6773,6774,6775]}`, true, "port-group")
	before := len(f.z.history.Events)
	v := f.panel("POST", "/ws01/port", "{}", 409)
	if v["code"] != "NO_RESOURCE" || len(f.z.history.Events) != before {
		t.Fatal(v)
	}
	panelPortAt(t, f.z, "ws01", 6768)
	g := newPairFlow(t, &pairFixture{Results: []string{"retry", "ok"}})
	before = len(g.z.history.Events)
	v = g.panel("POST", "/ws02/port", "{}", 409)
	if v["code"] != "BUSY" || len(g.z.history.Events) != before {
		t.Fatal(v)
	}
	elapsePair(g, 10)
	g.panel("POST", "/ws02/port", "{}", 200)
	g.restart()
	panelPortAt(t, g.z, "ws02", 6770)
	if rec, _ := g.z.manager.Get("ws02"); rec.Role != workspace.Comm || rec.Link == nil || !rec.Link.Paired {
		t.Fatal("communication role or link changed")
	}
}
