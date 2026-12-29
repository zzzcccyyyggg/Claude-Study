package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"wscompute/wxbridge"
)

func TestZoneStorageRestartAndInterruption(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "session")
	run := func(q zoneInput) row {
		t.Helper()
		in, e := json.Marshal(q)
		if e != nil {
			t.Fatal(e)
		}
		var w bytes.Buffer
		if e = runStored(t.Context(), bytes.NewReader(in), &w, dir); e != nil {
			t.Fatal(e)
		}
		var v row
		if e = json.Unmarshal(w.Bytes(), &v); e != nil {
			t.Fatal(e)
		}
		return v
	}
	message := func(id string) zoneInput {
		return zoneInput{Op: "message", Message: &wxbridge.Event{ID: id, Title: "主控", Side: "L", Text: "请检查"}}
	}
	id := run(message("m1"))["id"].(string)
	if run(message("m1"))["action"] != "drop" {
		t.Fatal("lost previous message IDs")
	}
	if r := run(zoneInput{Op: "act", Task: "自检", ID: id}); r["action"] != "completed" {
		t.Fatal(r)
	}
	first := run(zoneInput{Op: "peek"})
	if first["request"] != id || rowHash(run(zoneInput{Op: "peek"})) != rowHash(first) {
		t.Fatal(first)
	}
	run(zoneInput{Op: "ack", ID: first["id"].(string)})
	id = run(message("m2"))["id"].(string)
	// Simulate process loss after the durable pre-execution write but
	// before acknowledgement of the job. An unrelated queued turn survives.
	other := run(zoneInput{Op: "message", Message: &wxbridge.Event{ID: "m3", Title: "项目组(3)", Side: "L", Sender: "张三", Text: "@助手 另一个问题"}})
	s, e := wxbridge.OpenStore(dir)
	if e != nil {
		t.Fatal(e)
	}
	z, e := loadStored(t.Context(), s, false)
	if e != nil {
		t.Fatal(e)
	}
	if e = z.save(s, id); e != nil {
		t.Fatal(e)
	}
	z.close()
	s.Close()
	if r := run(zoneInput{Op: "act", ID: id, Task: "自检"}); r["action"] != "error" {
		t.Fatal("repeated interrupted task", r)
	}
	r := run(zoneInput{Op: "peek"})
	raw, _ := json.Marshal(r)
	if r["request"] != id || !strings.Contains(string(raw), "结果未知") {
		t.Fatal(r)
	}
	run(zoneInput{Op: "ack", ID: r["id"].(string)})
	if r = run(zoneInput{Op: "act", ID: other["id"].(string), Answer: "收到"}); r["action"] != "completed" {
		t.Fatal(r)
	}
	if r = run(zoneInput{Op: "peek"}); r["request"] != other["id"] {
		t.Fatal(r)
	}
}

func TestZoneStoreRejectsDamagedSession(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "session")
	if e := runStored(t.Context(), strings.NewReader(""), &bytes.Buffer{}, dir); e != nil {
		t.Fatal(e)
	}
	p := filepath.Join(dir, "session.json")
	for _, broken := range []string{"{", "{}", `{"snapshot":"bad"}`, ""} {
		if e := os.WriteFile(p, []byte(broken), 0600); e != nil {
			t.Fatal(e)
		}
		var dst bytes.Buffer
		if e := runStored(t.Context(), strings.NewReader(`{"op":"status"}`), &dst, dir); e == nil || dst.Len() != 0 {
			t.Fatal(e, dst.String())
		}
	}
	if e := os.Remove(p); e != nil {
		t.Fatal(e)
	}
	if e := runStored(t.Context(), strings.NewReader(""), &bytes.Buffer{}, dir); e == nil {
		t.Fatal("missing state accepted")
	}
}
