package main

import (
	"bytes"
	"encoding/hex"
	"strings"
	"testing"
	"time"
)

func groupNamesRoster(self string, members ...string) zoneInput {
	return zoneInput{Op: "roster", Roster: nativeJSON(row{
		"contacts": []row{{"name": "主控"}},
		"groups":   []row{{"name": "项目组", "self": self, "members": members, "agent": "codex"}},
	})}
}

func groupNamesMessage(id, name, text string) zoneInput {
	q := hostGroupMessage(id)
	q.Message.Sender, q.Message.Text = name, text
	return q
}

func oldGroupNamesSteps() []zoneInput {
	return []zoneInput{
		groupNamesRoster("助手", "@张三", "李四"),
		groupNamesMessage("plain", "张三", "@助手 新成员"),
		groupNamesMessage("old", "@张三", "@助手 旧成员"),
		groupNamesMessage("stable", "李四", "@助手 保留成员"),
	}
}

// Captured at f605049. @张三 was a literal sender. 张三 did not match.
func TestZoneGroupNamesRevision34(t *testing.T) {
	digests := []string{
		"b29877b97cf337805c5907ef02c3ca09090cec589dc80ccee035414d2e89aaad",
		"3577f2e13f4be1e7622a5ff2a44e8b38643a6efa1289a29dcc932b789d43db46",
		"44abd00915f45fd7153543821bbd1cf1c3eaee6a451e47a7a5879465cae66868",
		"75d9e66b179916b1d9beb9ef99568681afe4a46b2c3364f319786e53f675d7d9",
	}
	h := &zoneHistory{Version: 1, QueueClock: true, Epoch: time.Unix(1700000000, 0).UTC()}
	steps := oldGroupNamesSteps()
	for i, q := range steps {
		hash, err := hex.DecodeString(digests[i])
		if err != nil || len(hash) != 32 {
			t.Fatal("bad v34 group fixture")
		}
		h.Events = append(h.Events, zoneRecord{Dispatch: true, Revision: 34, Request: q, Result: [32]byte(hash)})
	}
	prefix := nativeJSON(h.Events)
	f, err := replayConnectionHistory(t, h)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.z.turns) != 2 || !f.z.literalNames || !f.z.chatRoutes().StoredPeer("ws02", "ws01", "项目组", "@张三") ||
		f.z.chatRoutes().StoredPeer("ws02", "ws01", "项目组", "张三") {
		t.Fatal("legacy sender was relabeled")
	}
	f.send(groupNamesMessage("blocked", "张三", "@助手 未安装新名单"), "drop")
	f.restart()
	if _, err := f.z.nativeSnapshot(); err == nil {
		t.Fatal("exported a literal member as a current native queue")
	}
	g := hostCycle(t, f, true)
	if len(g.z.turns) != 2 || !g.z.needsGroupUpgrade() || !g.z.chatRoutes().StoredPeer("ws02", "ws01", "项目组", "@张三") {
		t.Fatal("transcript backup lost a literal owner")
	}
	before := f.z.roster
	if r := f.send(steps[0], "roster"); r["discarded"] != 1 || f.z.literalNames || f.z.roster != before {
		t.Fatal(r, f.z.roster)
	}
	f.restart()
	if len(f.z.turns) != 1 || !bytes.Equal(prefix, nativeJSON(f.z.history.Events[:len(steps)])) {
		t.Fatal("old receipt changed or wrong number of owners retained")
	}
	if _, err := f.z.nativeSnapshot(); err != nil {
		t.Fatal("new roster still blocks native export", err)
	}
	for _, turn := range f.z.turns {
		if turn.member != "李四" || !f.z.permitted(turn) {
			t.Fatal("unrelated queue owner lost")
		}
	}
	for _, note := range f.z.dispatch.notes {
		if note.member != "李四" {
			t.Fatal("old notice moved to another member")
		}
	}
	f.send(groupNamesMessage("wrong", "@张三", "@助手 旧身份"), "drop")
	got := f.send(groupNamesMessage("ok", "张三", "@助手 新成员"), "forward")
	if got["body"] != "张三：新成员" || got["thread"] != "ext-codex-g1" {
		t.Fatal(got)
	}
	f.restart()
}

func TestZoneGroupNamesQueueAndColdRestore(t *testing.T) {
	f := collectionStart(t, false)
	q := groupNamesRoster("＠@助手", "@张三", "＠李四")
	f.send(q, "roster")
	before := f.z.roster
	for _, name := range []string{"＠@助手", "@张三", "＠李四"} {
		if !strings.Contains(before, name) {
			t.Fatal("operator spelling overwritten", before)
		}
	}
	f.send(groupNamesMessage("spoof", "@张三", "@助手 伪造"), "drop")
	result := f.send(hostGroupMessage("plain"), "forward")
	if result["body"] != "张三：群任务" || result["thread"] != "ext-codex-g1" {
		t.Fatal(result)
	}
	f.send(groupNamesMessage("other", "李四", "@助手 /状态"), "reply")
	pending := groupNamesMessage("ask", "张三", "")
	pending.Message.OCR = "@助手 确认归属"
	if prompt := f.send(pending, "reply"); prompt["to"] != "主控" || prompt["reason"] != "pending" {
		t.Fatal(prompt)
	}
	f.restart()
	for _, bad := range []zoneInput{
		groupNamesRoster("助手", "@张三", "张三"), groupNamesRoster("＠", "张三"),
		groupNamesRoster("@助手", "@"), groupNamesRoster("@助手", "＠ALICE", "Alice"),
	} {
		f.reject(bad)
		if f.z.roster != before || len(f.z.turns) != 1 {
			t.Fatal("invalid grant changed the active route")
		}
	}
	for _, backup := range []bool{false, true} {
		g := hostCycle(t, f, backup)
		if g.z.roster != before || len(g.z.turns) != 1 || len(g.z.dispatch.notes) != len(f.z.dispatch.notes) {
			t.Fatal("cold restore lost the roster, member or notice", g.z.roster)
		}
		for _, turn := range g.z.turns {
			if turn.member != "张三" || !g.z.permitted(turn) {
				t.Fatal("wrong queue owner")
			}
		}
		g.restart()
		got := g.send(assistMessage("confirm", "/确认"), "forward")
		if got["body"] != "张三：确认归属" {
			t.Fatal(got)
		}
	}
	if r := f.send(controlRoster("主控", "张三", "李四"), "roster"); r["discarded"] != 0 || len(f.z.turns) != 1 {
		t.Fatal(r)
	}
	if r := f.send(groupNamesRoster("@助手", "＠李四"), "roster"); r["discarded"] != 1 || len(f.z.turns) != 0 {
		t.Fatal(r)
	}
	f.restart()
	f.send(assistMessage("cancelled", "/确认"), "reply")
	for _, note := range f.z.dispatch.notes {
		if note.member == "张三" {
			t.Fatal("withdrawn notice survived")
		}
	}
}
