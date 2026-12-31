package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wscompute/wxbridge"
)

type downloadFixture struct {
	t     *testing.T
	dir   string
	p     *localPanel
	store *wxbridge.Store
}

func newDownloadFixture(t *testing.T) *downloadFixture {
	f := &downloadFixture{t: t, dir: filepath.Join(t.TempDir(), "session")}
	t.Cleanup(f.close)
	f.reopen()
	return f
}

func (f *downloadFixture) close() {
	if f.p != nil {
		f.p.z.close()
		f.store.Close()
		f.p = nil
	}
}

func (f *downloadFixture) reopen() {
	f.t.Helper()
	f.close()
	s, e := wxbridge.OpenStore(f.dir)
	if e != nil {
		f.t.Fatal(e)
	}
	z, e := loadStoredHost(f.t.Context(), s, s.Created(), false)
	if e != nil {
		s.Close()
		f.t.Fatal(e)
	}
	z.store = s
	f.store = s
	f.p = &localPanel{host: panelFixtureHost, z: z}
}

func (f *downloadFixture) send(q zoneInput, action string) row {
	f.t.Helper()
	out, e := f.p.z.persistEvent(f.t.Context(), q)
	if e != nil || out["action"] != action {
		f.t.Fatalf("%s: %v %v", q.Op, e, out)
	}
	return out
}

// Use the two actual station tasks and the ordinary durable private replies.
func (f *downloadFixture) stage(prefix, task string) (string, labFile) {
	f.t.Helper()
	f.send(zoneInput{Op: "advance", Seconds: 5}, "flushed")
	for i, file := range []wxbridge.Attachment{
		{Name: "销量.csv", Data: []byte("门店,件数\n甲,4\n乙,2\n")},
		{Name: "门店.json", Data: []byte(`[{"门店":"甲","区域":"东区"},{"门店":"乙","区域":"西区"}]`)},
	} {
		q := dispatchMsg(fmt.Sprintf("%s-%d", prefix, i), "")
		q.Message.Attachment = &file
		f.send(q, "buffer")
	}
	f.send(dispatchMsg(prefix+"-request", task), "buffer")
	flushed := f.send(zoneInput{Op: "advance", Seconds: 4}, "flushed")["items"].([]row)
	if len(flushed) != 1 || flushed[0]["action"] != "forward" {
		f.t.Fatal(flushed)
	}
	id := flushed[0]["id"].(string)
	ack := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
	f.send(zoneInput{Op: "ack", ID: ack["id"].(string)}, "ack")
	f.send(zoneInput{Op: "assistant", ID: id, Assistant: &assistantInput{}}, "assistant")
	run := zoneInput{Op: "compute", Task: task, ID: id, Mode: "background"}
	if task == "表格查询" {
		run.Params = []string{panelJoin}
	}
	job := f.send(run, "submitted")
	f.send(zoneInput{Op: "wait", ID: job["job"].(string)}, "completed")
	f.send(zoneInput{Op: "assistant", ID: id, Assistant: &assistantInput{UseResult: true}}, "assistant")
	f.send(zoneInput{Op: "advance", Seconds: 3}, "flushed")
	out := f.send(zoneInput{Op: "dispatch-peek"}, "outbox")
	if out["to"] != "主控" || out["request"] != id {
		f.t.Fatal(out)
	}
	if task == "表格查询" {
		file := *out["attachment"].(*labFile)
		if !strings.Contains(string(file.Data), "东区,4") {
			f.t.Fatal(string(file.Data))
		}
		return out["id"].(string), file
	}
	f.send(zoneInput{Op: "ack", ID: out["id"].(string)}, "ack")
	name := out["file"].(wxbridge.FileDecision).Name
	r := f.send(dispatchMsg(prefix+"-get", "/取 "+name), "reply")
	file := *r["attachment"].(*labFile)
	z, err := zip.NewReader(bytes.NewReader(file.Data), int64(len(file.Data)))
	if err != nil || len(z.File) != 2 {
		f.t.Fatal(err)
	}
	return r["receipt"].(string), file
}

func (f *downloadFixture) request(peer, id string) *http.Request {
	raw, e := json.Marshal(panelDownloadRequest{Peer: peer, ID: id})
	if e != nil {
		f.t.Fatal(e)
	}
	req := panelFixtureRequest(f.t, "POST", "/lab/download", string(raw))
	req.Header.Set("X-Local-Comm", f.p.z.comm)
	req.Header.Set("X-Local-Allocation", f.p.allocationHeader())
	return req
}

type downloadView struct {
	ID, To, Name, Kind string
	Size, Index        int
	Parts              []string
	Attachment         *labFile
	Items              []downloadView
}

func (f *downloadFixture) read(id string) downloadView {
	f.t.Helper()
	var out downloadView
	n, now := len(f.p.z.history.Events), f.p.z.now
	panelJSON(f.t, f.p, f.request("主控", id), 200, "", &out)
	if n != len(f.p.z.history.Events) || !now.Equal(f.p.z.now) {
		f.t.Fatal("read changed history or clock")
	}
	return out
}

func (f *downloadFixture) check(id, kind string, file labFile) downloadView {
	f.t.Helper()
	v := f.read(id)
	if v.To != "主控" || v.ID != id || v.Kind != kind || v.Name != file.Name || v.Size != len(file.Data) || v.Attachment == nil || v.Attachment.Name != file.Name || !bytes.Equal(v.Attachment.Data, file.Data) || v.Parts == nil {
		f.t.Fatal("unexpected download", v)
	}
	return v
}

func TestPanelDownloadReopen(t *testing.T) {
	f := newDownloadFixture(t)
	if r := f.read(""); r.Items == nil || len(r.Items) != 0 {
		t.Fatal(r)
	}
	a, first := f.stage("first", "ZIP打包")
	b, second := f.stage("second", "ZIP打包")
	c, csv := f.stage("third", "表格查询")
	for i := 0; i < 2; i++ {
		list := f.read("").Items
		if len(list) != 3 || list[0].ID != a || list[1].ID != b || list[2].ID != c {
			t.Fatal(list)
		}
		for _, item := range list {
			if item.Attachment != nil || item.Parts != nil || item.To != "" {
				t.Fatal("list included private bytes or reply", item)
			}
		}
		f.check(b, "zip", second)
		f.check(a, "zip", first)
		v := f.check(c, "csv", csv)
		if v.Index != 0 || len(v.Parts) == 0 {
			t.Fatal(v)
		}
		f.reopen()
	}
	// A restart between the text and the file must not resend the text.
	v := f.check(c, "csv", csv)
	for i, part := range v.Parts {
		f.send(zoneInput{Op: "advance", Seconds: 5}, "flushed")
		before := wxbridge.ChatRow{Side: "L", Text: "前文"}
		evidence := wxbridge.ChatEvidence{Title: v.To, Before: []wxbridge.ChatRow{before}, Checks: []wxbridge.ChatCheck{{After: []wxbridge.ChatRow{before, {Side: "R", Text: part}}}}}
		f.send(zoneInput{Op: "drain", ID: c, Index: i, Delivery: []wxbridge.ChatEvidence{evidence}}, "drained")
	}
	f.reopen()
	remaining := f.check(c, "csv", csv)
	if remaining.Index != len(v.Parts) || len(remaining.Parts) != 0 {
		t.Fatal(remaining)
	}
	for _, id := range []string{b, c, a} {
		item := f.read(id)
		f.send(zoneInput{Op: "advance", Seconds: 5}, "flushed")
		result := f.send(zoneInput{Op: "drain", ID: id, Index: item.Index, Delivery: []wxbridge.ChatEvidence{{Title: "主控", Checks: []wxbridge.ChatCheck{{Changed: true, Cleared: true}}}}}, "drained")
		if result["status"] != "sent" || result["done"] != true {
			t.Fatal(result)
		}
		panelJSON(t, f.p, f.request("主控", id), 409, "PRECONDITION", nil)
		f.reopen()
		panelJSON(t, f.p, f.request("主控", id), 409, "PRECONDITION", nil)
	}
	if list := f.read("").Items; len(list) != 0 {
		t.Fatal(list)
	}
}

func TestPanelDownloadGuard(t *testing.T) {
	empty := emptyPanelFixture(t)
	panelJSON(t, empty, panelFixtureRequest(t, "POST", "/lab/download", `{"peer":"主控"}`), 409, "STALE_ROUTE", nil)
	f := newDownloadFixture(t)
	a, first := f.stage("first", "ZIP打包")
	c, csv := f.stage("second", "表格查询")
	for _, key := range []string{"X-Local-Comm", "X-Local-Allocation"} {
		for _, what := range []string{"missing", "stale", "duplicate"} {
			r := f.request("主控", a)
			switch what {
			case "missing":
				r.Header.Del(key)
			case "stale":
				r.Header.Set(key, "stale")
			case "duplicate":
				r.Header.Add(key, r.Header.Get(key))
			}
			panelJSON(t, f.p, r, 409, "STALE_ROUTE", nil)
		}
	}
	r := f.request("主控", a)
	r.Header.Set("Origin", "http://elsewhere.invalid")
	panelJSON(t, f.p, r, 403, "LOCAL_REQUEST_REQUIRED", nil)
	for _, body := range []string{`{}`, `{"peer":"主控","path":"file"}`, `{"peer":"主控","id":2}`} {
		r := panelFixtureRequest(t, "POST", "/lab/download", body)
		r.Header.Set("X-Local-Comm", f.p.z.comm)
		r.Header.Set("X-Local-Allocation", f.p.allocationHeader())
		panelJSON(t, f.p, r, 400, "BAD_REQUEST", nil)
	}
	for _, name := range []string{"另一位", "项目组"} {
		for _, id := range []string{"", a, c} {
			panelJSON(t, f.p, f.request(name, id), 409, "PRECONDITION", nil)
		}
	}
	for _, id := range []string{first.Name, csv.Name, "../../example", a + "x"} {
		panelJSON(t, f.p, f.request("主控", id), 409, "PRECONDITION", nil)
	}
	f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
	f.reopen()
	for _, id := range []string{"", a, c} {
		panelJSON(t, f.p, f.request("主控", id), 409, "PRECONDITION", nil)
	}
	f.send(zoneInput{Op: "file-link"}, "file-link")
	f.check(a, "zip", first)
	f.check(c, "csv", csv)
	// A roster change that keeps both peers authorized still cannot move
	// the old primary's replies to the new one.
	f.send(turnsRoster("另一位", "主控"), "roster")
	f.reopen()
	for _, id := range []string{a, c} {
		for _, peer := range []string{"另一位", "主控"} {
			panelJSON(t, f.p, f.request(peer, id), 409, "PRECONDITION", nil)
		}
	}
	var emptyList downloadView
	panelJSON(t, f.p, f.request("另一位", ""), 200, "", &emptyList)
	if len(emptyList.Items) != 0 {
		t.Fatal(emptyList)
	}
	f.send(turnsRoster("主控", "另一位"), "roster")
	f.check(a, "zip", first)
	f.check(c, "csv", csv)
	f.p.z.now = f.p.z.now.Add(25 * time.Hour)
	if list := f.read("").Items; len(list) != 0 {
		t.Fatal(list)
	}
}
