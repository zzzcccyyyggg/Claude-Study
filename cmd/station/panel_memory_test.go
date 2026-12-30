package main

import (
	"bytes"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"wscompute/wxbridge"
)

const panelMemoryPath = "/lab/memory"
const panelSample = `{"current":"3221225473","high":"2684354560","pressure":"full avg10=1.00 avg60=10.00 avg300=2.50 total=26"}`

func postPanelMemory(t *testing.T, p *localPanel, id, sample string) any {
	t.Helper()
	var r row
	panelJSON(t, p, panelFixtureRequest(t, "POST", panelMemoryPath, `{"id":"`+id+`","sample":`+sample+`}`), 200, "", &r)
	now, ok := r["memoryNow"]
	if len(r) != 2 || r["id"] != id || !ok {
		t.Fatal("unexpected memory response", r)
	}
	return now
}

func checkPanelMemory(t *testing.T, f *panelComputeFixture, id string, want any) {
	t.Helper()
	for _, item := range []row{f.list()[id], f.call("GET", "/"+id, "", 200)} {
		got, present := item["memoryNow"]
		if item["id"] != id || present != (want != nil) || !reflect.DeepEqual(got, want) {
			t.Fatalf("workspace %s: memoryNow present=%t value=%v, want %v", id, present, got, want)
		}
	}
}

func TestPanelMemoryReadings(t *testing.T) {
	f := newPanelComputeFixture(t, false)
	checkPanelMemory(t, f, "ws01", nil)
	for _, tc := range []struct {
		sample    string
		used, avg float64
		high      any
	}{
		{strings.Replace(panelSample, "10.00", "9.99", 1), 3072, 9.99, float64(2560)},
		{panelSample, 3072, 10, float64(2560)},
		{strings.Replace(panelSample, "2684354560", "max", 1), 3072, 10, nil},
		{strings.Replace(panelSample, "3221225473", "17592186044416", 1), 16777216, 10, float64(2560)},
		{strings.Replace(panelSample, "2684354560", "17592186044416", 1), 3072, 10, float64(16777216)},
	} {
		want := row{"usedMB": tc.used, "highMB": tc.high, "fullAvg60": tc.avg, "fullAvg300": 2.5}
		if got := postPanelMemory(t, f.p, "ws01", tc.sample); !reflect.DeepEqual(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
		checkPanelMemory(t, f, "ws01", want)
	}
	checkPanelMemory(t, f, "ws02", nil)
	if _, ok := f.call("GET", "/ws01/compute", "", 200)["memoryNow"]; ok {
		t.Fatal("memory leaked to compute endpoint")
	}
	// An ordinary zone request does not inherit the HTTP presentation.
	for _, path := range []string{panelCollectionPath, panelCollectionPath + "/ws01"} {
		r := f.p.z.panelAPI(&panelRequest{Method: "GET", Path: path})
		if r["ok"] != true {
			t.Fatal(r)
		}
		items, ok := r["data"].([]row)
		if !ok {
			items = []row{r["data"].(row)}
		}
		for _, item := range items {
			if _, ok := item["memoryNow"]; ok {
				t.Fatal("memory appeared in stdin projection")
			}
		}
	}
}

func TestPanelMemoryClear(t *testing.T) {
	f := newPanelComputeFixture(t, false)
	for _, sample := range []string{
		"null", `{"high":"max"}`,
		strings.Replace(panelSample, "3221225473", "bad", 1),
		strings.Replace(panelSample, "10.00", "100.01", 1),
		strings.Replace(panelSample, "3221225473", "17592187092992", 1),
		strings.Replace(panelSample, "2684354560", "17592187092992", 1),
	} {
		if postPanelMemory(t, f.p, "ws01", panelSample) == nil {
			t.Fatal("missing baseline")
		}
		if postPanelMemory(t, f.p, "ws01", sample) != nil {
			t.Fatal("invalid reading survived:", sample)
		}
		checkPanelMemory(t, f, "ws01", nil)
	}
}

func TestPanelMemoryRejectedRequests(t *testing.T) {
	f := newPanelComputeFixture(t, false)
	p := f.p
	want := postPanelMemory(t, p, "ws01", panelSample)
	const clear = `{"id":"ws01","sample":null}`
	for _, bad := range []string{
		`{"id":"ws01"}`, `{"Id":"ws01","sample":null}`, `{"id":"ws09","sample":null}`,
		`{"id":"ws01","sample":null,"extra":true}`, `{"id":"ws01","\u0069d":"ws01","sample":null}`,
		`{"id":"ws01","sample":null,"sample":null}`, clear + clear,
		`{"id":"ws01","sample":{}}`, `{"id":"ws01","sample":[]}`, `{"id":"ws01","sample":{"Current":"0"}}`,
		`{"id":"ws01","sample":{"current":1}}`, `{"id":"ws01","sample":{"high":null}}`,
		`{"id":"ws01","sample":{"high":"max","high":"0"}}`, `{"id":"ws01","sample":{"path":"unused"}}`,
		`{"id":"ws01","sample":{"current":"` + string([]byte{0xff}) + `"}}`,
		`{"id":"ws01","sample":{"pressure":"` + strings.Repeat("x", 8192) + `"}}`, clear + strings.Repeat(" ", 64<<10),
	} {
		panelJSON(t, p, panelFixtureRequest(t, "POST", panelMemoryPath, bad), 400, "BAD_REQUEST", nil)
	}
	panelJSON(t, p, panelFixtureRequest(t, "POST", panelMemoryPath, `{"id":"ws02","sample":null}`), 409, "PRECONDITION", nil)
	panelJSON(t, p, panelFixtureRequest(t, "POST", panelMemoryPath, `{"id":"ws08","sample":null}`), 404, "NOT_FOUND", nil)
	panelJSON(t, p, panelFixtureRequest(t, "GET", panelMemoryPath, ""), 404, "NOT_FOUND", nil)
	for _, key := range []string{"Origin", "Content-Type", "X-Local-Panel"} {
		req := panelFixtureRequest(t, "POST", panelMemoryPath, clear)
		req.Header.Del(key)
		panelJSON(t, p, req, 403, "LOCAL_REQUEST_REQUIRED", nil)
	}
	p.storeFailed = true
	panelJSON(t, p, panelFixtureRequest(t, "POST", panelMemoryPath, clear), 503, "STORE_FAILED", nil)
	p.storeFailed = false
	checkPanelMemory(t, f, "ws01", want)
}

func TestPanelMemoryLifecycle(t *testing.T) {
	f := newPanelComputeFixture(t, true)
	const create = `{"name":"甲","cpus":1,"memoryMB":2048}`
	f.call("POST", "", create, 202)
	f.call("POST", "", `{"name":"乙","cpus":1,"memoryMB":2048}`, 202)
	first := postPanelMemory(t, f.p, "ws01", panelSample)
	second := postPanelMemory(t, f.p, "ws02", strings.Replace(panelSample, "3221225473", "0", 1))
	f.call("POST", "/ws01/destroy", `{"name":"不匹配","deleteHome":true}`, 400)
	checkPanelMemory(t, f, "ws01", first)
	f.call("POST", "/ws01/stop", `{}`, 200)
	panelJSON(t, f.p, panelFixtureRequest(t, "POST", panelMemoryPath, `{"id":"ws01","sample":`+panelSample+`}`), 409, "PRECONDITION", nil)
	f.call("POST", "/ws01/start", `{}`, 200)
	checkPanelMemory(t, f, "ws01", nil)
	postPanelMemory(t, f.p, "ws01", panelSample)
	f.call("POST", "/ws01/destroy", `{"name":"甲","deleteHome":true}`, 200)
	f.call("POST", "", create, 202)
	checkPanelMemory(t, f, "ws01", nil)
	checkPanelMemory(t, f, "ws02", second)
}

func TestPanelMemoryTransient(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "session")
	for round := range 2 {
		func() {
			s, err := wxbridge.OpenStore(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			z, err := loadStoredHost(t.Context(), s, s.Created(), true)
			if err != nil {
				t.Fatal(err)
			}
			defer z.close()
			z.store = s
			p := &localPanel{z: z, host: panelFixtureHost}
			defer p.stopComputeCache()
			f := &panelComputeFixture{t: t, p: p}
			if round == 1 {
				checkPanelMemory(t, f, "ws01", nil)
				return
			}
			f.call("POST", "", `{"name":"临时观测"}`, 202)
			before, err := s.ReadBytes("session.json")
			if err != nil {
				t.Fatal(err)
			}
			n := len(z.history.Events)
			got := postPanelMemory(t, p, "ws01", panelSample)
			checkPanelMemory(t, f, "ws01", got)
			after, err := s.ReadBytes("session.json")
			if err != nil || len(z.history.Events) != n || !bytes.Equal(before, after) {
				t.Fatal("memory changed the durable history", err)
			}
		}()
	}
}
