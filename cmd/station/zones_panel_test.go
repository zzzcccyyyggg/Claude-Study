package main

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"strings"
	"testing"
	"wscompute/orca"
	"wscompute/wxbridge"
)

func interruptedFrame(t *testing.T, title string, lines []string) *panelInput {
	img := image.NewGray(image.Rect(0, 0, 1000, 800))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.Gray{Y: 232}), image.Point{}, draw.Src)
	head := wxbridge.OCRLine{X0: 340, Y0: 40, X1: 399, Y1: 60, Text: title, Score: .99}
	p := &panelInput{Header: []wxbridge.OCRLine{head}}
	for i, txt := range lines {
		if i > 0 {
			p.Evidence = append(p.Evidence, panelEvidence{Index: i, Copied: txt})
		}
		top := 120 + i*75
		draw.Draw(img, image.Rect(372, top, 535, top+42), image.White, image.Point{}, draw.Src)
		p.Lines = append(p.Lines, wxbridge.OCRLine{X0: 382, Y0: top + 12, X1: 488, Y1: top + 30, Text: txt, Score: .99})
	}
	var b bytes.Buffer
	if e := png.Encode(&b, img); e != nil {
		t.Fatal(e)
	}
	p.PNG = b.Bytes()
	return p
}

func TestZonePanelToQueue(t *testing.T) {
	f := startZoneFlow(t)
	// Only the new statement on the second screen has copy evidence.
	frame := func(title string, more bool) *panelInput {
		lines := []string{"上一条"}
		if more {
			lines = append(lines, "@codex 进度")
		}
		return interruptedFrame(t, title, lines)
	}
	obs := func(id string, p *panelInput) row {
		return f.step("observed", zoneInput{Op: "observe", ID: id, Panel: p})
	}
	if r := obs("old", frame("主控", false)); r["alignment"] != "first" || len(r["items"].([]row)) > 0 {
		t.Fatal(r)
	}
	if r := obs("near", frame("主机", true)); r["alignment"] != "unknown-peer" {
		t.Fatal(r)
	}
	p := frame("主控", true)
	r := obs("new", p)
	events := r["items"].([]row)
	if r["alignment"] != "overlap" || len(events) != 1 || events[0]["agent"] != "codex" || events[0]["action"] != "forward" {
		t.Fatal(r)
	}
	if len(obs("again", p)["items"].([]row)) != 0 {
		t.Fatal("screen repeated")
	}
	p.Evidence = append(p.Evidence, p.Evidence[0])
	f.refuse(zoneInput{Op: "observe", ID: "bad", Panel: p})
	p.PNG = []byte("bad")
	f.refuse(zoneInput{Op: "observe", ID: "bad", Panel: p})
	f.status(1)
}

func TestZoneLinkDirections(t *testing.T) {
	f := startZoneFlow(t)
	f.step("file-unlink", zoneInput{Op: "file-unlink"})
	file := wxbridge.Event{ID: "same", Side: "L", Title: "主控", Attachment: &wxbridge.Attachment{Name: "test.txt", Data: bytes.Repeat([]byte("abc"), 32768)}}
	f.message("drop", file)
	queue := &collectionFlow{t, f.z}
	confirmTextReply(queue, f.private("reply", "query", "/列表"))
	f.step("file-link", zoneInput{Op: "file-link"})
	f.message("buffer", file)
	f.private("buffer", "caption", "请打包")
	items := f.advance(4)
	if len(items) != 1 || items[0]["uploaded"] != 1 {
		t.Fatal(items)
	}
	id := items[0]["id"].(string)
	item := f.z.turns[id]
	if item.channel == nil || !bytes.Equal(item.inputs[0].Data, file.Attachment.Data) {
		t.Fatal("upload")
	}
	job := zoneInput{Op: "act", ID: id, Task: "ZIP打包"}
	f.step("file-unlink", zoneInput{Op: "file-unlink"})
	f.refuse(job)
	f.step("file-link", zoneInput{Op: "file-link"})
	f.step("completed", job)
	f.advance(3)
	peek := zoneInput{Op: "peek"}
	f.step("file-unlink", zoneInput{Op: "file-unlink"})
	f.refuse(peek)
	f.step("file-link", zoneInput{Op: "file-link"})
	got := f.step("outbox", peek)
	name := got["file"].(wxbridge.FileDecision).Name
	f.step("file-unlink", zoneInput{Op: "file-unlink"})
	ack := zoneInput{Op: "ack", ID: got["id"].(string)}
	f.refuse(ack)
	f.refuse(peek)
	denied := f.private("reply", "attempt", "/取 "+name)
	checkUnconfiguredClaim(t, denied)
	f.step("file-link", zoneInput{Op: "file-link"})
	if retry := f.step("outbox", peek); retry["id"] != ack.ID {
		t.Fatal("pending receipt changed during revocation", retry)
	}
	f.step("ack", ack)
	confirmTextReply(queue, denied)
	if r := f.private("reply", "claim", "/取 "+name); r["attachment"] == nil {
		t.Fatal(r)
	}
}

func TestZoneNoExportOfSuppressedTurn(t *testing.T) {
	f := startZoneFlow(t)
	f.z.history = &zoneHistory{Version: 1, Epoch: f.z.now}
	id := f.private("forward", "m", "测试")["id"].(string)
	secret := "密码为四个汉字"
	if _, err := f.z.event(t.Context(), zoneInput{Op: "act", ID: id, Answer: secret}); err != nil {
		t.Fatal(err)
	}
	out := f.step("outbox", zoneInput{Op: "peek"})
	enc, _ := json.Marshal(out)
	if strings.Contains(string(enc), secret) || !strings.Contains(string(enc), "暂缓投递") {
		t.Fatal(string(enc))
	}
	if _, err := f.z.history.checkpoint(); err == nil {
		t.Fatal("exported sensitive reply")
	}
	if !sensitiveEvent(zoneInput{Backend: &orca.Frame{Kind: "after", Envelope: json.RawMessage(`{"ok":true,"result":{"terminal":{"tail":["密码为四个汉字"]}}}`)}}) {
		t.Fatal("exported sensitive screen")
	}
}

// Interrupt while accepting a column of incoming messages. Resuming the
// same capture ID must submit the unseen tail with its original position.
func TestInputFrameRecoveryCommitsOnlyPrefix(t *testing.T) {
	z, s := restartSession(t, t.TempDir())
	ctx := t.Context()
	f := &collectionFlow{t, z}
	frame := func(id string, n int) zoneInput {
		lines := []string{"历史气泡", "确认昨天状态", "计划未来活动", "测试最新文字"}
		return zoneInput{Op: "observe", ID: id, Panel: interruptedFrame(t, "主控", lines[:n])}
	}
	f.send(frame("base", 1), "observed")
	if err := z.save(s, ""); err != nil {
		t.Fatal(err)
	}
	live := f.send(frame("new", 3), "observed")
	if len(live["items"].([]row)) != 2 {
		t.Fatal(live)
	}
	var marked savedZones
	if err := s.Load("session.json", &marked); err != nil || marked.Incoming == nil || marked.Incoming.Bubble != 2 || marked.Incoming.Mark.Text != "计划未来活动" {
		t.Fatal(marked.Incoming, err)
	}
	restored, err := loadStored(ctx, s, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(restored.close)
	f.z = restored
	if len(restored.turns) != 1 || len(restored.dispatch.notes) != 2 {
		t.Fatal(restored.turns, restored.dispatch.notes)
	}
	first := restored.queue.Pending()[0]
	if !strings.Contains(first.Text, "确认昨天状态") {
		t.Fatal(first)
	}
	notice := restored.dispatch.notes[1]
	if notice.kind != "restarted" || notice.to != "主控" || !strings.Contains(notice.text, "计划未来活动") {
		t.Fatal(notice)
	}
	persisted, err := loadStored(ctx, s, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(persisted.close)
	if len(persisted.dispatch.notes) != 2 || persisted.dispatch.notes[1].id != notice.id {
		t.Fatal(persisted.dispatch.notes)
	}
	f.z = persisted
	got := f.send(frame("new", 4), "observed")["items"].([]row)
	if len(got) != 1 || got[0]["action"] != "forward" || !strings.Contains(got[0]["body"].(string), "测试最新文字") {
		t.Fatal(got)
	}
	if duplicate := f.send(frame("other", 4), "observed")["items"].([]row); len(duplicate) != 0 {
		t.Fatal(duplicate)
	}
	f.restart()
	if len(f.z.queue.Pending()) != 2 {
		t.Fatal(f.z.queue.Pending())
	}
}
