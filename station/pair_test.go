package station

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io/fs"
	"reflect"
	"strings"
	"testing"
	"time"
)

const pairTestType = "application/octet-stream"
const pairTestURL = "/api/pair?name=%E9%85%8D%E5%AF%B9.lcs"
const pairTestApply = pairTestURL + "&apply=1"

func syntheticPair(t *testing.T, id, zone, label string, expires time.Time) []byte {
	t.Helper()
	b, e := json.Marshal(map[string]any{"fixture": "offline-v1", "pairId": id, "zone": zone, "label": label, "expires": expires})
	if e != nil {
		t.Fatal(e)
	}
	return b
}

type pairZipItem struct {
	name string
	data []byte
	mode fs.FileMode
}

func pairTestArchive(t *testing.T, items ...pairZipItem) []byte {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, item := range items {
		h := &zip.FileHeader{Name: item.name, Method: zip.Store}
		h.SetMode(item.mode)
		w, e := z.CreateHeader(h)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = w.Write(item.data); e != nil {
			t.Fatal(e)
		}
	}
	if e := z.Close(); e != nil {
		t.Fatal(e)
	}
	return buf.Bytes()
}
func TestPairMemberBoundaries(t *testing.T) {
	atLimit := bytes.Repeat([]byte("x"), pairLimit)
	large := append(bytes.Clone(atLimit), 'x')
	good := pairZipItem{"demo/配对.LCS", atLimit, 0600}
	hidden := pairZipItem{".ignored.lcs", []byte("ignored"), 0600}
	extra := pairZipItem{"notes.txt", []byte("note"), 0644}
	packed := pairTestArchive(t, extra, good, hidden)
	for _, blob := range [][]byte{atLimit, packed} {
		b, e := pairMember(blob, false)
		if e != nil || !bytes.Equal(b, atLimit) {
			t.Fatal(len(b), e)
		}
	}
	if _, e := pairMember(packed, true); e == nil {
		t.Fatal("mac accepted ZIP")
	}
	corrupt := bytes.Clone(packed)
	n := bytes.Index(corrupt, atLimit)
	if n < 0 {
		t.Fatal("missing test member")
	}
	corrupt[n] ^= 1
	for name, blob := range map[string][]byte{
		"empty": nil, "raw over limit": large, "container over limit": make([]byte, (64<<20)+1),
		"bad zip": []byte("PK\x03\x04broken"), "crc": corrupt,
		"hidden only": pairTestArchive(t, extra, hidden),
		"multiple":    pairTestArchive(t, good, pairZipItem{"b.lcs", []byte("other"), 0600}),
		"large":       pairTestArchive(t, pairZipItem{"a.lcs", large, 0600}),
		"link":        pairTestArchive(t, pairZipItem{"a.lcs", []byte("inert"), fs.ModeSymlink | 0777}),
		"parent":      pairTestArchive(t, pairZipItem{"../a.lcs", atLimit, 0600}),
		"backslash":   pairTestArchive(t, pairZipItem{"demo\\a.lcs", atLimit, 0600}),
	} {
		if _, e := pairMember(blob, false); e == nil {
			t.Fatal(name)
		}
	}
}

func TestPairPanelRequestAndPreview(t *testing.T) {
	ui, now := testVMUI()
	p := PairPanel{}
	expires := now.Add(time.Hour)
	sample := syntheticPair(t, "qa-a", "zone-1", "  测试站  ", expires)
	packed := pairTestArchive(t, pairZipItem{"demo.LCS", sample, 0600})
	for _, tc := range []struct {
		method, url, mime string
		status            int
	}{
		{"POST", "/api/unknown", pairTestType, 404}, {"GET", pairTestURL, pairTestType, 405},
		{"POST", pairTestURL, "application/json", 415}, {"POST", pairTestURL, "broken;", 415},
		{"POST", "/api/pair", pairTestType, 400}, {"POST", pairTestURL + "&extra=bad", pairTestType, 400},
		{"POST", pairTestURL + "&name=two.lcs", pairTestType, 400},
		{"POST", pairTestApply + "&apply=1", pairTestType, 400},
		{"POST", pairTestApply + "&extra=a", pairTestType, 400},
		{"POST", "/api/pair?name=../a.lcs", pairTestType, 400},
		{"POST", "/api/pair?name=%ZZ", pairTestType, 400},
	} {
		r := p.Handle(now, ui, tc.method, tc.url, tc.mime, sample)
		if r.Status != tc.status || tc.status == 405 && r.Header["Allow"] != "POST" || p.receipt != nil {
			t.Fatal(tc, r)
		}
	}
	for _, tc := range []struct {
		url  string
		data []byte
	}{
		{pairTestURL, sample}, {pairTestURL + "&apply=0", sample}, {"/api/pair?name=bundle.zip", packed},
	} {
		v := fieldsOf(t, p.Handle(now, ui, "POST", tc.url, "Application/Octet-Stream; charset=utf-8", tc.data))
		if v["pairId"] != "qa-a" || v["zone"] != "zone-1" || v["label"] != "测试站" || v["forever"] != nil || p.receipt != nil || p.staged.PairID != "" || ui.ConnectionEpoch() != 0 {
			t.Fatal(v)
		}
	}
	if r := p.Handle(now, nil, "POST", pairTestApply, pairTestType, sample); r.Status != 503 {
		t.Fatal(r)
	}
	p.Mac = true
	for _, tc := range []struct {
		url  string
		data []byte
		want int
	}{
		{"/api/pair?name=demo.zip", sample, 400}, {pairTestURL, packed, 400}, {"/api/pair?name=demo.LCS", sample, 200},
	} {
		if r := p.Handle(now, ui, "POST", tc.url, pairTestType, tc.data); r.Status != tc.want {
			t.Fatal(r)
		}
	}
}
func TestPairPanelSchemaAndExpiry(t *testing.T) {
	ui, now := testVMUI()
	p := PairPanel{}
	end := now.Add(time.Minute)
	good := syntheticPair(t, "qa-sample", "zone", "label", end)
	for _, bad := range [][]byte{
		nil, []byte("[]"), []byte("{}"), append(bytes.Clone(good), good...),
		bytes.Replace(good, []byte("offline-v1"), []byte("other"), 1),
		bytes.Replace(good, []byte("\"zone\":"), []byte("\"zone\":\"other\",\"zone\":"), 1),
		bytes.Replace(good, []byte("{"), []byte("{\"unexpected\":true,"), 1),
		syntheticPair(t, "invalid", "zone", "", end),
		syntheticPair(t, "qa-sample", "../bad", "", end),
		syntheticPair(t, "qa-sample", "zone", "", time.Time{}),
		syntheticPair(t, "qa-sample", "zone", "", now),
		syntheticPair(t, "qa-sample", "zone", "", now.Add(-time.Second)),
	} {
		if r := p.Handle(now, ui, "POST", pairTestApply, pairTestType, bad); r.Status != 400 || p.receipt != nil {
			t.Fatal(r)
		}
	}
	far := time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC)
	for _, label := range []string{"a.b", "bad:path", "x/y", "x\\y", "a\nb", strings.Repeat("字", 41), strings.Repeat("站", 40)} {
		r := fieldsOf(t, p.Handle(now, ui, "POST", pairTestURL, pairTestType, syntheticPair(t, "qa-a", "demo", label, far)))
		if r["forever"] != true || (r["label"] != nil) != (label == strings.Repeat("站", 40)) {
			t.Fatal(r)
		}
	}
}
func TestPairPanelCommitAndLateEvents(t *testing.T) {
	ui, now := testVMUI()
	ui.Status.Account = "previous"
	fieldsOf(t, ui.Handle(now, "POST", "/api/vm/start", []byte("{}")))
	ui.Activity = GuestActivity{Jobs: 1}
	ui.Work = []ControlActivity{{Kind: "native", Name: "fixture", State: "running"}}
	p := PairPanel{}
	stage := func(id, zone, label string, end time.Time) VMUIReply {
		return p.Handle(now, ui, "POST", pairTestApply, pairTestType, syntheticPair(t, id, zone, label, end))
	}
	view := func() map[string]any { return fieldsOf(t, p.Decorate(ui.Handle(now, "GET", "/api/state", nil))) }
	if v := view(); v["can_switch"] != true || v["pair"] != nil {
		t.Fatal(v)
	}
	if p.Complete(now, ui, "qa-first", true).Status != 409 {
		t.Fatal("accepted unsolicited completion")
	}
	fieldsOf(t, stage("qa-first", "work-a", "A", now.Add(time.Hour)))
	pending := view()["pair"].(map[string]any)
	if pending["pending"] != true || pending["ok"] != false || pending["pairId"] != "qa-first" || ui.Status.Account != "previous" {
		t.Fatal(pending)
	}
	if stage("qa-other", "work-b", "B", now.Add(time.Hour)).Status != 409 || p.Complete(now, ui, "qa-other", true).Status != 409 || p.Complete(now, nil, "qa-first", true).Status != 409 {
		t.Fatal("pending overwritten")
	}
	r := fieldsOf(t, p.Complete(now, ui, "qa-first", true))
	if r["ok"] != true || r["user"] != "work-a" || r["pending"] != nil || view()["label"] != "A" || ui.ConnectionEpoch() != 1 {
		t.Fatal(r)
	}
	if ui.Power.State() != "off" || len(ui.Work) != 0 || ui.Activity.busy() || !ui.Status.Paired || ui.Status.Online || len(ui.Status.Allowed) != 0 || len(ui.Status.Effective) != 0 || ui.Status.Account != "work-a" {
		t.Fatal(ui.Status, ui.Activity, ui.Work)
	}
	if p.Complete(now, ui, "qa-first", true).Status != 409 {
		t.Fatal("duplicate completion")
	}
	for _, code := range []string{"network", "expired", "stale"} {
		id := "qa-" + code
		end := now.Add(time.Minute)
		fieldsOf(t, stage(id, "work-b", "B", end))
		completion := now
		if code == "expired" {
			completion = end
		}
		if code == "stale" {
			fieldsOf(t, ui.Handle(now, "POST", "/api/connection", []byte("{\"disconnected\":true}")))
			completion = end
		}
		before := ui.ConnectionEpoch()
		got := fieldsOf(t, p.Complete(completion, ui, id, code != "network"))
		if got["code"] != code || got["ok"] != false || got["pending"] != nil || ui.ConnectionEpoch() != before || ui.Status.Account != "work-a" || view()["label"] != "A" || p.staged.PairID != "" {
			t.Fatal(code, got)
		}
	}
	for _, r := range []VMUIReply{uiError(400, "invalid"), uiJSON(map[string]any{"settings": true}), {Status: 200, Body: []byte("invalid")}} {
		if !reflect.DeepEqual(p.Decorate(r), r) {
			t.Fatal("unrelated response changed")
		}
	}
}
