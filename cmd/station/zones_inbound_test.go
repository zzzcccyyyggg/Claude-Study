package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
	"wscompute/wxbridge"
)

func inboundMsg(id, name, data string, ready int) zoneInput {
	return zoneInput{Op: "message", Message: &wxbridge.Event{ID: id, Title: "主控", Side: "L", Fetch: &wxbridge.FetchInput{Kind: "file", Name: name, Data: []byte(data), ReadyMS: ready}}}
}
func (f *collectionFlow) inFlush(n int) []row {
	f.t.Helper()
	return f.send(zoneInput{Op: "advance", Seconds: n}, "flushed")["items"].([]row)
}

func TestInboundUploadBeforeCaption(t *testing.T) {
	f := collectionStart(t, false)
	start := f.z.now
	q := inboundMsg("first", "微信 文档.txt", "hello", 19999)
	got := f.send(q, "buffer")["inbound"].(wxbridge.Receipt)
	if got.Name != "文档.txt" || got.Attempts != 1 || got.Polls != 21 || got.ElapsedMS != 20000 || !start.Add(20*time.Second).Equal(f.z.now) {
		t.Fatal(got, f.z.now)
	}
	if body, err := f.z.inbox.Input(got.Name); err != nil || string(body) != "hello" || len(f.z.turns) != 0 {
		t.Fatal(body, err)
	}
	journal := f.z.fileJournals["主控"].Text(f.z.now)
	if !strings.Contains(journal, got.Name) {
		t.Fatal(journal)
	}
	if out := f.send(q, "drop"); out["reason"] != "duplicate" || !start.Add(20*time.Second).Equal(f.z.now) {
		t.Fatal(out)
	}
	if got := f.inFlush(10); len(got) != 0 {
		t.Fatal(got)
	}
	f.restart()
	f.send(dispatchMsg("caption", "@codex 请核对"), "buffer")
	if len(f.inFlush(3)) != 0 {
		t.Fatal("released at deadline")
	}
	rows := f.inFlush(1)
	if len(rows) != 1 || rows[0]["body"] != "请核对 data/transfer/in/文档.txt" || rows[0]["uploaded"] != 1 || f.z.fileJournals["主控"].Text(f.z.now) != journal {
		t.Fatal(rows)
	}
	f.restart()
}

func TestInboundRejectedEvidence(t *testing.T) {
	f := collectionStart(t, false)
	q := inboundMsg("off", "禁用.txt", "test", 1000)
	start := f.z.now
	f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
	if out := f.send(q, "reply"); out["reason"] != "not-configured" || out["inbound"].(wxbridge.Receipt).Polls != 0 {
		t.Fatal(out)
	}
	f.send(zoneInput{Op: "file-link"}, "file-link")
	q = inboundMsg("mixed", "资料.txt", "test", 1000)
	q.Message.Copied = "不能混入文字"
	if f.send(q, "drop")["reason"] != "mixed-input" {
		t.Fatal("accepted mixed input")
	}
	q = inboundMsg("own", "资料.txt", "test", 1000)
	q.Message.Side = "R"
	f.send(q, "drop")
	q = inboundMsg("group", "资料.txt", "test", 1000)
	q.Message.Side = "L"
	q.Message.Title = "项目组(3)"
	q.Message.Sender = "张三"
	q.Message.OCR = "@助手 文件"
	if out := f.send(q, "drop"); out["reason"] != "group-media" || !f.z.now.Equal(start) {
		t.Fatal(out)
	}
	for _, v := range []struct {
		data, why string
		wait      int
	}{{"abc", "not-downloaded", 20001}, {"", "empty", 0}, {"bad", "name-ext-mismatch", 0}, {"\x89PNG\r\n\x1a\n", "image", 0}} {
		a := inboundMsg(v.why, "hidden.png", v.data, v.wait)
		r := f.send(a, "reply")
		if r["reason"] != v.why || strings.Contains(r["text"].(string), "hidden") || r["inbound"].(wxbridge.Receipt).Attempts != 0 {
			t.Fatal(r)
		}
	}
	if !f.z.now.Equal(start.Add(20*time.Second)) || f.z.inbox != nil || len(f.inFlush(61)) > 0 {
		t.Fatal("rejected evidence had side effects")
	}
	f.restart()
}

func TestInboundNamespaceAndBatch(t *testing.T) {
	f := collectionStart(t, false)
	for i := 1; i <= 10; i++ {
		if i == 4 || i == 9 {
			f.restart()
		}
		want := "buffer"
		if i == 10 {
			want = "reply"
		}
		event := inboundMsg(fmt.Sprint(i), "清单.txt", fmt.Sprint(i), 0)
		out := f.send(event, want)
		r := out["inbound"].(wxbridge.Receipt)
		if i <= 9 && (r.Name != wxbridge.InboundCandidate("清单.txt", i) || r.Attempts != i) {
			t.Fatal(i, out)
		}
		if i == 6 {
			old := out["before"].([]row)
			if len(old) != 1 || old[0]["attachments"] != 5 {
				t.Fatal(old)
			}
		}
		if i == 10 && (r.Name != "" || r.Attempts != 9 || out["reason"] != "name-taken") {
			t.Fatal(out)
		}
	}
	repeat := f.send(inboundMsg("repeat", "清单.txt", "9", 0), "buffer")
	if repeat["inbound"].(wxbridge.Receipt).Name != "清单-9.txt" {
		t.Fatal(repeat)
	}
	rows := f.inFlush(11)
	if len(rows) != 1 || rows[0]["attachments"] != 4 || strings.Count(rows[0]["body"].(string), "清单-9.txt") != 2 {
		t.Fatal(rows)
	}
	f.restart()
}

func TestInboundPrefixReplay(t *testing.T) {
	for _, pic := range []bool{false, true} {
		f := newInflightFixture(t)
		f.send(controlRoster("主控"), "roster")
		frame := func(n int) bridgeTickInput {
			data := inboundMsg("ignored", "临时.txt", "hello", 3001).Message.Fetch
			lines := []string{"已有记录", "文档下载", "正在处理", "后续说明"}
			q := bridgeTickInput{ElapsedMS: 1250}
			if pic {
				q.Panel = interruptedFrame(t, "主控", lines[:n])
				if n > 1 {
					q.Panel.Evidence[0] = panelEvidence{Index: 1, Fetch: data}
				}
			} else {
				q.Screen = loopView("主控", lines[:n]...)
				if n > 1 {
					q.Screen.Rows[1] = wxbridge.Event{OCR: lines[1], Side: "L", Fetch: data}
				}
			}
			return q
		}
		f.tick(frame(1))
		f.reopen(true)
		start := f.z.now
		out := f.tick(frame(3))
		if items := out["items"].([]row); len(items) < 2 || items[0]["action"] != "buffer" || items[1]["action"] != "buffer" {
			t.Fatal(out)
		}
		if !f.z.now.Equal(start.Add(5250 * time.Millisecond)) {
			t.Fatal(f.z.now, start)
		}
		f.reopen(false)
		if !f.z.now.Equal(start.Add(5250*time.Millisecond)) || len(f.z.turns) != 0 || f.z.inbox == nil {
			t.Fatal(pic, f.z.now, start)
		}
		f.reopen(true)
		if items := f.tick(frame(4))["items"].([]row); len(items) != 1 || items[0]["action"] != "buffer" {
			t.Fatal(items)
		}

		if rows := f.inFlush(4); len(rows) != 1 || rows[0]["body"] != "后续说明 @data/transfer/in/临时.txt" {
			t.Fatal(rows)
		}
		f.reopen(true)
	}
}

func TestInboundGuardNested(t *testing.T) {
	for _, data := range [][]byte{nil, {}, []byte("demo"), []byte(`{"password":"synthetic"}`)} {
		sensitive := bytes.Contains(data, []byte("password"))
		in := &wxbridge.FetchInput{Name: "sample.txt", Kind: "file", Data: data}
		e := wxbridge.Event{Fetch: in}
		p := &panelInput{Evidence: []panelEvidence{{Fetch: in}}}
		screen := &bridgeTickInput{Screen: &bridgeView{Rows: []wxbridge.Event{e}}}
		for _, q := range []zoneInput{
			{Message: &e}, {Panel: p}, {Tick: &bridgeTickInput{Panel: p}}, {Tick: screen},
			{Interrupted: &interruptedInput{Panel: p}}, {Interrupted: &interruptedInput{Tick: screen}},
			{Interrupted: &interruptedInput{Tick: &bridgeTickInput{Panel: p}}},
		} {
			before, _ := json.Marshal(q)
			if sensitiveEvent(q) != sensitive {
				t.Fatal(string(before))
			}
			after, _ := json.Marshal(q)
			if !bytes.Equal(before, after) {
				t.Fatal("screening mutated evidence")
			}
		}
	}
}

func TestInboundSeparateAllocations(t *testing.T) {
	f := collectionStart(t, true)
	for _, p := range []struct{ w, c, data string }{{"ws01", "ws02", "A"}, {"ws03", "ws04", "B"}} {
		f.create(`{"name":"工作`+p.data+`"}`, p.w)
		f.create(`{"name":"通讯`+p.data+`","role":"comm","target":"`+p.w+`"}`, p.c)
		f.send(zoneInput{Op: "file-link"}, "file-link")
		out := f.send(inboundMsg("same", "相同.txt", p.data, 0), "buffer")
		if out["inbound"].(wxbridge.Receipt).Name != "相同.txt" {
			t.Fatal(out)
		}
		if p.data == "A" {
			f.panel("POST", "/ws02/stop", "", 200)
		}
	}
	f.restart()
	if f.z.routes["ws02"].inbox == f.z.routes["ws04"].inbox {
		t.Fatal("namespace shared")
	}
	for id, s := range map[string]string{"ws02": "A", "ws04": "B"} {
		got, err := f.z.routes[id].inbox.Input("相同.txt")
		if err != nil || string(got) != s {
			t.Fatal(err, got)
		}
	}
}

func TestInboundRevokedAfterUpload(t *testing.T) {
	f := collectionStart(t, false)
	f.send(inboundMsg("first", "报告.txt", "data", 0), "buffer")
	f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
	f.restart()
	rows := f.inFlush(11)
	if len(rows) != 1 || rows[0]["reason"] != "file-transfer" || len(f.z.turns) != 0 {
		t.Fatal(rows)
	}
	f.send(zoneInput{Op: "file-link"}, "file-link")
	if got := f.inFlush(1); len(got) != 0 {
		t.Fatal(got)
	}
	f.send(inboundMsg("second", "报告.txt", "data", 0), "buffer")
	if got := f.inFlush(11); len(got) != 1 || got[0]["uploaded"] != 1 {
		t.Fatal(got)
	}
	f.restart()
}

func TestInboundAmbiguousCopy(t *testing.T) {
	f := newInflightFixture(t)
	e := wxbridge.Event{ID: "snap", Title: "主控", Side: "L", OCR: "file", Attachment: &wxbridge.Attachment{Name: "样本.txt", Data: []byte("example")}}
	for i := range 2 {
		v := e
		if i == 0 {
			v.Copied = "说明"
		} else {
			v.Notified = "说明"
		}
		f.reject(zoneInput{Op: "message", Message: &v})
		v.Title, v.ID = "", ""
		f.reject(zoneInput{Op: "bridge-tick", Tick: &bridgeTickInput{Screen: &bridgeView{Title: "主控", Rows: []wxbridge.Event{v}}}})
	}
	if f.z.inbox != nil || len(f.z.history.Events) != 0 || f.stored().Incoming != nil {
		t.Fatal("rejection changed intake state")
	}
	f.send(zoneInput{Op: "message", Message: &e}, "buffer")
	f.reopen(true)
	f.send(dispatchMsg("caption", "说明"), "buffer")
	if rows := f.inFlush(4); len(rows) != 1 || rows[0]["body"] != "说明 @data/transfer/in/样本.txt" {
		t.Fatal(rows)
	}
}
