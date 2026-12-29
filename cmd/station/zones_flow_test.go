package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"wscompute/workspace"
	"wscompute/wxbridge"
)

type zoneFlow struct {
	t *testing.T
	z *zoneSession
}

func startZoneFlow(t *testing.T) zoneFlow {
	t.Helper()
	z, e := newZones()
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(z.close)
	z.now = time.Unix(1700000000, 0).UTC()
	return zoneFlow{t, z}
}
func (f zoneFlow) step(want string, q zoneInput) row {
	f.t.Helper()
	got, e := f.z.step(f.t.Context(), q)
	if e != nil || got["action"] != want {
		f.t.Fatalf("%s: want %s, got %#v, %v", q.Op, want, got, e)
	}
	return got
}
func (f zoneFlow) refuse(q zoneInput) {
	f.t.Helper()
	if got, e := f.z.step(f.t.Context(), q); e == nil || got != nil {
		f.t.Fatalf("%s accepted: %#v %v", q.Op, got, e)
	}
}
func (f zoneFlow) message(want string, m wxbridge.Event) row {
	f.t.Helper()
	return f.step(want, zoneInput{Op: "message", Message: &m})
}
func (f zoneFlow) private(want, id, text string) row {
	f.t.Helper()
	return f.message(want, wxbridge.Event{ID: id, Title: "主控", Side: "L", Text: text})
}
func (f zoneFlow) group(want, id, text string) row {
	f.t.Helper()
	return f.message(want, wxbridge.Event{ID: id, Title: "项目组(3)", Side: "L", Sender: "张三", Text: "@助手 " + text})
}
func (f zoneFlow) status(n int) row {
	f.t.Helper()
	s := f.step("status", zoneInput{Op: "status"})
	if s["pending"] != n {
		f.t.Fatalf("pending: want %d got %#v", n, s)
	}
	return s
}
func (f zoneFlow) advance(n int) []row {
	f.t.Helper()
	return f.step("flushed", zoneInput{Op: "advance", Seconds: n})["items"].([]row)
}

func TestZonesFlowRouteAndDedup(t *testing.T) {
	f := startZoneFlow(t)
	s := f.status(0)
	if s["work"] == s["comm"] || s["mode"] != "auto" || s["linked"] != true || s["slot"] != 1 {
		t.Fatal(s)
	}
	for _, event := range []wxbridge.Event{
		{ID: "unknown", Title: "陌生人", Side: "L", Text: "测试"},
		{ID: "own", Title: "主控", Side: "R", Text: "测试"},
		{ID: "member", Title: "项目组(3)", Sender: "访客", Side: "L", Text: "@助手 测试"},
		{ID: "no-at", Title: "项目组(3)", Sender: "张三", Side: "L", Text: "未提及"},
	} {
		f.message("drop", event)
	}
	f.status(0)
	for _, q := range []zoneInput{
		{Op: "message"}, {Op: "message", Message: &wxbridge.Event{Title: "主控", Side: "L", Text: "无编号"}},
		{Op: "message", Task: "自检", Message: &wxbridge.Event{ID: "same", Title: "主控", Side: "L", Text: "测试"}},
		{Op: "message", Answer: "越界", Message: &wxbridge.Event{ID: "same", Title: "主控", Side: "L", Text: "测试"}},
	} {
		f.refuse(q)
	}
	a := f.private("forward", "same", "@codex ZIP打包")
	if a["agent"] != "codex" || a["peer"] != "主控" || a["position"] != 1 || a["body"] != "ZIP打包" || a["work"] != s["work"] || a["comm"] != s["comm"] {
		t.Fatal(a)
	}
	if dup := f.private("drop", "same", "@codex ZIP打包"); dup["reason"] != "duplicate" {
		t.Fatal(dup)
	}
	b := f.group("forward", "same", "另一会话")
	if a["session"] == b["session"] || a["thread"] == b["thread"] || a["id"] == b["id"] || b["agent"] != "codex" || b["position"] != 1 || b["peer"] != "项目组" {
		t.Fatal(b)
	}
	// Exhaust the short chat-view cache. The queue must still identify the
	// same ingress message even when the UI has forgotten it.
	for i := 0; i < 51; i++ {
		f.private("reply", fmt.Sprintf("list-%d", i), "/列表")
	}
	dup := f.private("duplicate", "same", "@codex ZIP打包")
	if dup["id"] != a["id"] || len(f.z.slots) != 0 {
		t.Fatal(dup, "chat text selected a task")
	}
	f.status(2)
}

func TestZonesFlowHeadAndReplies(t *testing.T) {
	f := startZoneFlow(t)
	first := f.private("forward", "a", "@codex 第一条")
	second := f.private("forward", "b", "@codex 第二条")
	group := f.group("forward", "g", "群聊")
	ia, ib, ig := first["id"].(string), second["id"].(string), group["id"].(string)
	if second["position"] != 2 || first["session"] != second["session"] {
		t.Fatal(second)
	}
	for _, q := range []zoneInput{
		{Op: "act", ID: ib, Task: "自检"}, {Op: "act", ID: ib, Answer: "提前回答"},
		{Op: "act", ID: ia}, {Op: "act", ID: ia, Task: "自检", Answer: "冲突"},
		{Op: "act", ID: ia, Answer: "a\x00b"}, {Op: "act", ID: ia, Answer: strings.Repeat("a", 65537)},
	} {
		f.refuse(q)
	}
	if len(f.z.slots) != 0 || !f.z.queue.Ready(ia) || !f.z.queue.Ready(ig) {
		t.Fatal("rejected request affected another turn")
	}
	f.step("completed", zoneInput{Op: "act", ID: ig, Answer: "群内回复"})
	if got := f.step("recovered", zoneInput{Op: "recover"}); got["pending"] != 3 || !f.z.queue.Ready(ia) || f.z.queue.Ready(ib) || f.z.queue.Ready(ig) {
		t.Fatal("queue recovery lost a reply or reordered pending requests", got)
	}
	f.step("completed", zoneInput{Op: "act", ID: ia, Answer: strings.Repeat("测", 5000)})
	f.step("completed", zoneInput{Op: "act", ID: ib, Answer: "私聊回复"})
	f.refuse(zoneInput{Op: "act", ID: ia, Answer: "重复"})
	f.status(3)
	next, ok := f.z.queue.Peek()
	if !ok {
		t.Fatal("missing pending reply")
	}
	f.refuse(zoneInput{Op: "ack", ID: next.ID})
	for i, id := range []string{ig, ia, ib} {
		peek := zoneInput{Op: "peek"}
		got := f.step("outbox", peek)
		if got["request"] != id || !reflect.DeepEqual(got, f.step("outbox", peek)) || got["attachment"] != nil {
			t.Fatal("mixed or unstable reply", id)
		}
		parts := got["parts"].([]string)
		switch i {
		case 0:
			if got["to"] != "项目组" || !slices.Equal(parts, []string{"张三：群内回复"}) {
				t.Fatal(got)
			}
		case 1:
			if got["to"] != "主控" || got["truncated"] != true || len(parts) != 3 {
				t.Fatal("long response")
			}
			for _, part := range parts {
				if !strings.HasPrefix(part, "[codex ") || utf8.RuneCountInString(part) > 1500 {
					t.Fatal("bad segmentation")
				}
			}
		case 2:
			if got["to"] != "主控" || !slices.Equal(parts, []string{"[codex] 私聊回复"}) {
				t.Fatal(got)
			}
		}
		f.refuse(zoneInput{Op: "ack", ID: id})
		ack := zoneInput{Op: "ack", ID: got["id"].(string)}
		f.step("ack", ack)
		f.refuse(ack)
		f.status(2 - i)
	}
	f.refuse(zoneInput{Op: "peek"})
}

func TestZonesFlowModeStatusStop(t *testing.T) {
	f := startZoneFlow(t)
	one := f.private("forward", "one", "第一条")["id"].(string)
	two := f.private("forward", "two", "第二条")["id"].(string)
	g := f.group("forward", "three", "群内待办")["id"].(string)
	f.step("mode", zoneInput{Op: "mode", Mode: "manual", Sequence: 8})
	for _, seq := range []uint64{7, 8} {
		f.refuse(zoneInput{Op: "mode", Mode: "auto", Sequence: seq})
	}
	f.refuse(zoneInput{Op: "mode", Mode: "invalid", Sequence: 9})
	f.private("drop", "paused", "暂停中")
	f.refuse(zoneInput{Op: "act", ID: one, Answer: "暂停期间"})
	if s := f.status(3); s["mode"] != "manual" {
		t.Fatal(s)
	}
	f.step("mode", zoneInput{Op: "mode", Mode: "auto", Sequence: 9})
	check := func(id, text string, n int) {
		t.Helper()
		v := f.private("reply", id, text)
		if v["pending"] != n || v["to"] != "主控" {
			t.Fatal(v)
		}
	}
	check("status", "/状态", 2)
	check("group-status", "/状态 项目组", 1)
	f.step("completed", zoneInput{Op: "act", ID: one, Answer: "已完成"})
	check("stop", "/停", 1)
	f.refuse(zoneInput{Op: "act", ID: two, Answer: "已取消"})
	check("private-empty", "/状态", 0)
	check("group-stop", "/停 项目组", 1)
	f.refuse(zoneInput{Op: "act", ID: g, Answer: "已取消"})
	f.status(1)
	ready := f.step("outbox", zoneInput{Op: "peek"})
	if ready["request"] != one {
		t.Fatal("stop erased an already completed response")
	}
	f.step("ack", zoneInput{Op: "ack", ID: ready["id"].(string)})
	f.status(0)
}

func TestZonesFlowRevocationAndPendingDelivery(t *testing.T) {
	f := startZoneFlow(t)
	request := f.group("forward", "queued", "待确认")
	q := zoneInput{Op: "act", ID: request["id"].(string), Answer: "群聊结果"}
	f.step("unlinked", zoneInput{Op: "unlink"})
	f.refuse(q)
	if s := f.status(1); s["linked"] != false {
		t.Fatal(s)
	}
	f.step("linked", zoneInput{Op: "link"})
	contacts := []workspace.Contact{{Name: "主控", Agent: "claude"}}
	member := func(name string) {
		t.Helper()
		if e := f.z.manager.SetContacts(f.z.comm, contacts, []workspace.Group{{Name: "项目组", Self: "助手", Members: []string{name}, Agent: "codex"}}); e != nil {
			t.Fatal(e)
		}
	}
	member("其他成员")
	f.refuse(q)
	member("张三")
	f.step("completed", q)
	peek := zoneInput{Op: "peek"}
	member("其他成员")
	f.refuse(peek)
	member("张三")
	before := f.step("outbox", peek)
	ack := zoneInput{Op: "ack", ID: before["id"].(string)}
	member("其他成员")
	f.refuse(ack)
	f.refuse(peek)
	member("张三")
	f.step("unlinked", zoneInput{Op: "unlink"})
	f.refuse(peek)
	f.refuse(ack)
	f.step("linked", zoneInput{Op: "link"})
	f.step("mode", zoneInput{Op: "mode", Mode: "manual", Sequence: 1})
	f.refuse(peek)
	f.refuse(ack)
	f.step("mode", zoneInput{Op: "mode", Mode: "auto", Sequence: 2})
	if after := f.step("outbox", peek); !reflect.DeepEqual(before, after) {
		t.Fatal("permission changes rerouted a pending result")
	}
	f.step("ack", ack)
	f.status(0)
}

func TestZonesFlowStationRoundTrip(t *testing.T) {
	f := startZoneFlow(t)
	for _, n := range []int{-1, 0, 3601} {
		f.refuse(zoneInput{Op: "advance", Seconds: n})
	}
	raw := []byte("offline test\n")
	event := wxbridge.Event{ID: "file", Side: "L", Title: "主控", Attachment: &wxbridge.Attachment{Name: "文件.txt", Data: slices.Clone(raw)}}
	f.message("buffer", event)
	if r := f.message("drop", event); r["reason"] != "duplicate" {
		t.Fatal(r)
	}
	f.private("buffer", "caption", "@codex 打包")
	if len(f.advance(2)) != 0 {
		t.Fatal("attachment batch released too soon")
	}
	rows := f.advance(2)
	if len(rows) != 1 || rows[0]["action"] != "forward" || rows[0]["attachments"] != 1 || rows[0]["agent"] != "codex" {
		t.Fatal(rows)
	}
	q := zoneInput{Op: "act", ID: rows[0]["id"].(string), Task: "ZIP打包", Slot: 2}
	f.refuse(q) // Explicit slot cannot bypass the current single-station choice.
	f.refuse(zoneInput{Op: "select", Slot: 9})
	f.step("selected", zoneInput{Op: "select", Slot: 2})
	f.step("unlinked", zoneInput{Op: "unlink"})
	f.refuse(q)
	if len(f.z.slots) != 0 {
		t.Fatal("rejected request opened a station")
	}
	f.step("linked", zoneInput{Op: "link"})
	result := f.step("completed", q)
	trace := result["requests"].([]string)
	if result["slot"] != 2 || result["job"] == "" || len(trace) < 3 || !slices.Equal(trace[:2], []string{"put", "run"}) || trace[len(trace)-1] != "get" {
		t.Fatal(result)
	}
	count := f.z.slots[2].seq
	f.refuse(q)
	if f.z.slots[2].seq != count {
		t.Fatal("duplicate task reached the gateway")
	}
	peek := zoneInput{Op: "peek"}
	f.step("waiting", peek)
	f.advance(2)
	f.step("waiting", peek)
	f.advance(1)
	r := f.step("outbox", peek)
	if r["request"] != q.ID || r["to"] != "主控" || !reflect.DeepEqual(r, f.step("outbox", peek)) {
		t.Fatal("attachment rerouted")
	}
	offered, ok := r["file"].(wxbridge.FileDecision)
	if !ok || offered.Status != "offered" || offered.Name == "" || r["attachment"] != nil {
		t.Fatal("ZIP exposed before explicit retrieval", r["file"])
	}
	if restored := f.step("recovered", zoneInput{Op: "recover"}); restored["pending"] != 1 || !reflect.DeepEqual(r, f.step("outbox", peek)) {
		t.Fatal("pending offer changed on recovery")
	}
	f.step("ack", zoneInput{Op: "ack", ID: r["id"].(string)})
	received := f.private("reply", "retrieve", "/取 "+offered.Name)
	got, ok := received["attachment"].(*labFile)
	if !ok || received["to"] != "主控" || got.Name != offered.Name || len(got.Data) != offered.Size {
		t.Fatal("explicit file retrieval failed", received["file"])
	}
	z, e := zip.NewReader(bytes.NewReader(got.Data), int64(len(got.Data)))
	if e != nil || len(z.File) != 1 || z.File[0].Name != "文件.txt" {
		t.Fatal("unexpected archive", e)
	}
	fd, e := z.File[0].Open()
	if e != nil {
		t.Fatal(e)
	}
	data, e := io.ReadAll(fd)
	fd.Close()
	if e != nil || !bytes.Equal(data, raw) {
		t.Fatal("missing source bytes", e)
	}
	if again := f.private("reply", "retrieve-again", "/取 "+offered.Name); again["attachment"] != nil || f.z.slots[2].seq != count {
		t.Fatal("retrieval replayed the task or delivered the file twice")
	}
	f.status(0)
}

func TestZonesFlowJSONLines(t *testing.T) {
	raw := strings.Join([]string{
		"{\"op\":\"message\",\"unknown\":true}",
		"{\"op\":\"message\"}",
		"{\"op\":\"unknown\"}",
		"{\"op\":\"status\"}",
	}, "\n")
	var out bytes.Buffer
	if err := runZones(t.Context(), strings.NewReader(raw), &out); err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(&out)
	for _, action := range []string{"error", "error", "error", "status"} {
		var got row
		if err := dec.Decode(&got); err != nil || got["action"] != action {
			t.Fatal(got, err)
		}
	}
	if err := dec.Decode(new(row)); err != io.EOF {
		t.Fatal("unexpected extra output")
	}
}

func TestZonesFlowRevokedContactCannotManage(t *testing.T) {
	f := startZoneFlow(t)
	for i, roster := range []string{
		`{"contacts":[{"name":"主控","agent":"claude"},{"name":"主机","agent":"claude"}]}`,
		`{"contacts":[{"name":"主控","agent":"claude"}]}`,
	} {
		f.step("roster", zoneInput{Op: "roster", Roster: json.RawMessage(roster)})
		if i == 0 {
			f.message("reply", wxbridge.Event{ID: "old", Title: "主机", Side: "L", Text: "/帮助"})
		}
	}
	f.z.offers = []zoneOffer{{work: f.z.work, peer: "主控", file: wxbridge.Attachment{Name: "资料.txt", Data: []byte("hello")}, at: f.z.now}}
	for _, command := range []string{"/文件", "/取 资料.txt", "/暂停", "/停"} {
		f.message("drop", wxbridge.Event{ID: "retired-" + command, Title: "主机", Side: "L", Text: command})
	}
	if len(f.z.offers) != 1 || f.z.wechat.Mode() != "auto" {
		t.Fatal("near match consumed another recipient's file or paused the bridge")
	}
	id := f.private("forward", "n1", "需要保留的请求")["id"].(string)
	if e := f.z.manager.SetContacts(f.z.comm, []workspace.Contact{{Name: "替代联系人", Agent: "claude"}}, nil); e != nil {
		t.Fatal(e)
	}
	for _, command := range []string{"/状态", "/停", "/暂停"} {
		got, e := f.z.step(t.Context(), zoneInput{Op: "message", Message: &wxbridge.Event{ID: "removed-" + command, Title: "主控", Side: "L", Text: command}})
		if e == nil && got["action"] != "drop" {
			t.Errorf("removed contact could use %q: %#v", command, got)
		}
	}
	if !f.z.queue.Ready(id) || f.z.wechat.Mode() != "auto" {
		t.Fatal("removed contact changed queue or mode")
	}
}

func TestZonesFlowPauseDoesNotLoseBatch(t *testing.T) {
	f := startZoneFlow(t)
	f.message("buffer", wxbridge.Event{ID: "buffered", Title: "主控", Side: "L", Attachment: &wxbridge.Attachment{Name: "保存.txt", Data: []byte("keep\n")}})
	f.private("buffer", "caption", "文件校验")
	paused := f.private("reply", "pause", "/暂停")
	if f.z.wechat.Mode() != "manual" {
		t.Fatal(paused)
	}
	for _, r := range f.z.queue.Pending() {
		f.refuse(zoneInput{Op: "act", ID: r.ID, Task: "文件校验"})
	}
	f.private("reply", "resume", "/继续")
	f.advance(12)
	pending := f.z.queue.Pending()
	if len(pending) != 1 || len(f.z.turns[pending[0].ID].inputs) != 1 {
		t.Fatalf("pre-pause batch was lost or duplicated: pause=%#v pending=%d", paused, len(pending))
	}
}
