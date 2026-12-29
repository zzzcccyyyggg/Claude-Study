package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"testing"

	"wscompute/orca"
	"wscompute/wxbridge"
)

func restartSession(t *testing.T, dir string) (*zoneSession, *wxbridge.Store) {
	t.Helper()
	s, err := wxbridge.OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	z, err := loadStored(t.Context(), s, s.Created())
	if err != nil {
		t.Fatal(err)
	}
	z.store = s
	t.Cleanup(z.close)
	return z, s
}

func restartMessage(id, text string) zoneInput {
	return zoneInput{Op: "message", Message: &wxbridge.Event{ID: id, Title: "主控", Side: "L", Text: text}}
}

func TestZoneRestartPendingIntegrity(t *testing.T) {
	z, s := restartSession(t, t.TempDir())
	ask := func(q zoneInput) string {
		t.Helper()
		result, err := z.event(t.Context(), q)
		if err != nil || result["action"] != "forward" {
			t.Fatal(result, err)
		}
		return result["id"].(string)
	}
	original := ask(restartMessage("m1", "问题一"))
	unrelated := ask(zoneInput{Op: "message", Message: &wxbridge.Event{
		ID: "m2", Side: "L", Title: "项目组(3)", Sender: "张三", Text: "@助手 问题二"}})
	if err := z.save(s, original); err != nil {
		t.Fatal(err)
	}
	var intact savedZones
	if err := s.Load("session.json", &intact); err != nil {
		t.Fatal(err)
	}
	for _, pending := range []string{"", unrelated} {
		damaged := intact
		damaged.Pending = pending
		if err := s.Save("session.json", damaged); err != nil {
			t.Fatal(err)
		}
		if bad, err := loadStored(t.Context(), s, false); err != errRestore || bad != nil {
			t.Fatal("accepted changed fence", err)
		}
	}
	b, _ := json.Marshal(intact)
	duplicate := append([]byte(`{"version":2,`), b[1:]...)
	if err := s.Save("session.json", json.RawMessage(duplicate)); err != nil {
		t.Fatal(err)
	}
	if bad, err := loadStored(t.Context(), s, false); err != errRestore || bad != nil {
		t.Fatal("accepted duplicate field", err)
	}
	if err := s.Save("session.json", intact); err != nil {
		t.Fatal(err)
	}
	restored, err := loadStored(t.Context(), s, false)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.close()
	msg, ok := restored.queue.Peek()
	if !ok || msg.RequestID != original || !restored.queue.Ready(unrelated) || len(restored.slots) != 0 {
		t.Fatal("lost task attribution during recovery")
	}
}

func TestZoneRestartCapacityBeforeExecution(t *testing.T) {
	z, s := restartSession(t, t.TempDir())
	item, err := z.event(t.Context(), restartMessage("task", "仅限本地测试"))
	if err != nil {
		t.Fatal(err)
	}
	id := item["id"].(string)
	q := zoneInput{Op: "act", ID: id, Task: "自检"}
	for _, req := range []zoneInput{{Op: "status"}, {Op: "zone-status", Zone: "work"}} {
		for range historyCount + 1 {
			if _, err := z.event(t.Context(), req); err != nil {
				t.Fatal(err)
			}
		}
	}
	if len(z.history.Events) != 1 {
		t.Fatal("queries consumed history")
	}
	saved := z.history.used
	z.history.used = historyLimit - 1024
	if _, err = z.event(t.Context(), q); !errors.Is(err, errHistoryCapacity) {
		t.Fatal(err)
	}
	z.history.used = saved
	for len(z.history.Events) < historyCount {
		req := zoneInput{Op: "advance", Seconds: 1}
		if _, err = z.event(t.Context(), req); err != nil {
			t.Fatal(err)
		}
	}
	if err = z.save(s, ""); err != nil {
		t.Fatal(err)
	}
	if _, err = z.event(t.Context(), q); !errors.Is(err, errHistoryCapacity) {
		t.Fatal(err)
	}
	if z.fenced || len(z.slots) != 0 || !z.queue.Ready(id) {
		t.Fatal("started task without space for its result")
	}
	if err = z.save(s, id); !errors.Is(err, errHistoryCapacity) {
		t.Fatal("persisted an unrecoverable interruption", err)
	}
	restored, err := loadStored(t.Context(), s, false)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.close()
	if !restored.queue.Ready(id) || len(restored.slots) != 0 {
		t.Fatal("recovery changed the unsubmitted task")
	}
}

func TestZoneRestartSensitiveInputs(t *testing.T) {
	z, s := restartSession(t, t.TempDir())
	const sample = "密码为合成示例"
	qs := []zoneInput{
		restartMessage("a", sample),
		restartMessage("structured", `{"password":"synthetic"}`),
		{Op: "status", Message: &wxbridge.Event{Copied: sample}},
		{Op: "message", Message: &wxbridge.Event{ID: "b", Side: "L", Title: "主控", OCR: sample}},
		{Op: "message", Message: &wxbridge.Event{ID: "c", Side: "L", Title: "主控", Notified: sample}},
		{Op: "message", Message: &wxbridge.Event{ID: "d", Side: "L", Title: "主控", Attachment: &wxbridge.Attachment{Name: "demo.txt", Data: []byte(sample)}}},
		{Op: "message", Message: &wxbridge.Event{ID: "e", Side: "L", Title: "主控", Attachment: &wxbridge.Attachment{Name: "data.json", Data: []byte(`{"password":"synthetic"}`)}}},
		{Op: "observe", Panel: &panelInput{Lines: []wxbridge.OCRLine{{Text: sample}}}},
		{Op: "observe", Panel: &panelInput{Evidence: []panelEvidence{{Copied: sample}}}},
		{Op: "act", Params: []string{sample}},
		{Op: "backend", Backend: &orca.Frame{Envelope: json.RawMessage(`{"extra":"密码为合成示例","extra":"clean"}`)}},
		{Op: "roster", Roster: json.RawMessage(`{"nested":{"password":"synthetic"}}`)},
		{Op: "admin", Admin: &adminInput{Argv: []string{sample}}},
		{Op: "admin", Admin: &adminInput{Payload: json.RawMessage(`{"password":"synthetic"}`)}},
	}
	for i, q := range qs {
		if _, err := z.event(t.Context(), q); err != errHistorySensitive {
			t.Fatalf("case %d: %v", i, err)
		}
	}
	if !sensitiveRecord(zoneRecord{Outcome: &recordedJob{Job: labTask{File: &labFile{Data: []byte(sample)}}}}) {
		t.Fatal("unfiltered output")
	}
	// The same credential warning must be recognised in legacy Chinese text.
	marked := []byte{0xc3, 0xdc, 0xc2, 0xeb, 0x3a, 0x20, 'd', 'e', 'm', 'o', '1', '2', '3', '4'}
	if !restrictedContent(marked) || restrictedContent([]byte{0xd6, 0xd0, 0xce, 0xc4}) {
		t.Fatal("GB18030 inspection")
	}
	wide := append([]byte("password"), 0xa3, 0xba, 'd', 'e', 'm', 'o')
	if !restrictedAttachment("note.txt", wide) || !restrictedAttachment("note.txt", []byte("password：demo")) {
		t.Fatal("outbound and storage must both reject a full-width separator")
	}
	damaged := append(marked, 0x81)
	for _, ext := range []string{"txt", "MD", "jSoN", "csv", "log"} {
		name := "sample.part." + ext
		q := zoneInput{Op: "message", Message: &wxbridge.Event{ID: "bad", Side: "L", Title: "主控",
			Attachment: &wxbridge.Attachment{Name: name, Data: damaged}}}
		if _, err := z.event(t.Context(), q); err != errHistorySensitive {
			t.Fatalf("malformed %s input reached history: %v", ext, err)
		}
		file := &labFile{Name: name, Data: damaged}
		if !sensitiveRecord(zoneRecord{Outcome: &recordedJob{Job: labTask{File: file}}}) {
			t.Fatalf("unfiltered malformed %s output", ext)
		}
		if !restrictedAttachment(name, []byte("ok\x00tail")) || restrictedAttachment(name, []byte{0xd6, 0xd0, 0xce, 0xc4}) {
			t.Fatalf("inconsistent %s text classification", ext)
		}
	}
	archive := []byte{'P', 'K', 3, 4, 0, 0xff}
	in := zoneInput{Op: "message", Message: &wxbridge.Event{Attachment: &wxbridge.Attachment{Name: "sample.txt.zip", Data: archive}}}
	out := zoneRecord{Outcome: &recordedJob{Job: labTask{File: &labFile{Name: "sample.txt.zip", Data: archive}}}}
	if sensitiveEvent(in) || sensitiveRecord(out) {
		t.Fatal("non-text binary treated as malformed text")
	}
	invalid, err := z.event(t.Context(), zoneInput{Op: "admin", Admin: &adminInput{Argv: []string{"invalid-command"}}})
	if err != nil || invalid["ok"] != false {
		t.Fatal(invalid, err)
	}
	if z.history.full || len(z.history.Events) != 0 || len(z.turns) != 0 {
		t.Fatal("rejected input mutated session")
	}
	if err = z.save(s, ""); err != nil {
		t.Fatal(err)
	}
	restored, err := loadStored(t.Context(), s, false)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.close()
	if len(restored.history.Events) != 0 {
		t.Fatal("rejected event reached disk")
	}
}

func TestZoneRestartPanelRecording(t *testing.T) {
	req := zoneInput{Op: "panel-api"}
	for _, test := range []struct {
		result row
		skip   bool
	}{
		{row{"ok": false, "completed": 0}, true},
		{row{"ok": false, "completed": 1}, false},
		{row{"ok": false}, false},
		{row{"ok": true, "completed": 0}, false},
	} {
		if failedWithoutChanges(req, test.result) != test.skip {
			t.Fatal(test.result)
		}
	}
	if !restrictedJSON([]byte(`{"op":"panel-api","api":{"method":"POST","path":"/test","body":{"nested":{"password":"synthetic"}}}}`)) {
		t.Fatal("unfiltered panel payload")
	}
}

type interruptedOutput struct{}

func (interruptedOutput) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestZoneRestartLostOutput(t *testing.T) {
	dir := t.TempDir()
	step := func(q zoneInput, lost bool) row {
		t.Helper()
		in, err := json.Marshal(q)
		if err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		var w io.Writer = &buf
		if lost {
			w = interruptedOutput{}
		}
		err = runStored(t.Context(), bytes.NewReader(in), w, dir)
		if lost {
			if !errors.Is(err, io.ErrClosedPipe) {
				t.Fatal(err)
			}
			return nil
		}
		if err != nil {
			t.Fatal(err)
		}
		var reply row
		if err = json.Unmarshal(buf.Bytes(), &reply); err != nil {
			t.Fatal(err)
		}
		return reply
	}
	q := restartMessage("lost", "处理这条合成消息")
	id := step(q, false)["id"].(string)
	job := zoneInput{Op: "act", ID: id, Task: "自检"}
	step(job, true)
	if step(job, false)["action"] != "error" {
		t.Fatal("repeated completed job")
	}
	peek := step(zoneInput{Op: "peek"}, false)
	if peek["request"] != id {
		t.Fatal(peek)
	}
	ack := zoneInput{Op: "ack", ID: peek["id"].(string)}
	step(ack, true)
	if step(ack, false)["action"] != "error" || step(zoneInput{Op: "peek"}, false)["action"] != "error" {
		t.Fatal("acknowledged reply reappeared")
	}
	if step(q, false)["action"] != "drop" {
		t.Fatal("message resubmitted")
	}
}
