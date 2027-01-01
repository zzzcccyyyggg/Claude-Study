package main

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"wscompute/wxbridge"
)

// The original private or group row remains visible when its owner confirms.
// The group's confirmation itself always arrives in the admin's private chat.
func confirmationClockView(group bool, reply string) *bridgeView {
	v := loopView("主控", "以前的私聊")
	if !group {
		v.Rows = append(v.Rows, wxbridge.Event{Side: "L", OCR: "本次问题"})
	} else if reply == "" {
		v = loopView("项目组(3)", "以前的群聊")
		v.Rows = append(v.Rows, wxbridge.Event{Side: "L", Sender: "张三", OCR: "@助手 本次问题"})
	}
	if reply != "" {
		v.Rows = append(v.Rows, wxbridge.Event{Side: "L", Text: reply})
	}
	return v
}

func pendingClockSetup(t *testing.T, group bool, delay int) *collectionFlow {
	t.Helper()
	f := collectionStart(t, false)
	f.view("主控", "以前的私聊")
	f.view("项目组(3)", "以前的群聊")
	screen := confirmationClockView(group, "")
	if delay > 0 {
		f.tick(bridgeTickInput{Moving: true, Screen: screen})
	}
	items := f.tick(bridgeTickInput{Screen: screen, ElapsedMS: delay})["items"].([]row)
	if len(items) != 1 || items[0]["reason"] != "pending" || items[0]["to"] != "主控" {
		t.Fatal("missing OCR prompt", items)
	}
	return f
}

func checkClockResult(f *collectionFlow, items []row, group, accept bool) {
	f.t.Helper()
	if len(items) != 1 {
		f.t.Fatal("expected a single confirmation decision", items)
	}
	item := items[0]
	if !accept {
		if item["action"] != "reply" || item["to"] != "主控" || item["text"] != "没有等确认的消息（10 分钟内有效，可能已经过期）" || len(f.z.turns) != 0 {
			f.t.Fatal("expired confirmation was forwarded", item)
		}
		return
	}
	peer, body := "主控", "本次问题"
	if group {
		peer, body = "项目组", "张三：本次问题"
	}
	if item["action"] != "forward" || item["peer"] != peer || item["body"] != body || len(f.z.turns) != 1 {
		f.t.Fatal("dropped or rerouted valid confirmation", item)
	}
}

func TestConfirmationClockBoundaries(t *testing.T) {
	for _, group := range []bool{false, true} {
		for _, elapsed := range []int{596000, 599999, 600000, 601000} {
			f := pendingClockSetup(t, group, 5000)
			reply := confirmationClockView(group, "/确认")
			f.tick(bridgeTickInput{Screen: reply, Moving: true, ElapsedMS: 595000})
			changed := f.z.now
			f.restart()
			items := f.tick(bridgeTickInput{Screen: reply, ElapsedMS: elapsed - 595000})["items"].([]row)
			checkClockResult(f, items, group, elapsed < 600000)
			if elapsed < 600000 {
				turn := f.z.turns[items[0]["id"].(string)]
				if turn == nil || !turn.dispatch.marks.Seen.Equal(changed) {
					t.Fatal("changed the original arrival timestamp", items)
				}
			}
			f.restart()
			again := f.send(assistMessage("again", "/确认"), "reply")
			if !strings.Contains(again["text"].(string), "没有等确认") {
				t.Fatal("confirmed twice", again)
			}
		}
	}
}

func TestConfirmationClockMigration(t *testing.T) {
	for _, group := range []bool{false, true} {
		f := pendingClockSetup(t, group, 5001)
		tree := turnsSnapshot(f)
		var pending struct {
			At            json.Number
			Group, Sender string
		}
		if err := json.Unmarshal(tree[nativeRoot+"pending.json"], &pending); err != nil || pending.At != "1700000005.001" ||
			(pending.Group == "项目组" && pending.Sender == "张三") != group {
			t.Fatal("wrong durable timestamp or owner", pending, err)
		}
		// A plain import, a portable host and a replaying host must all preserve
		// the original deadline. The prompt still belongs to the same admin.
		for _, g := range []*collectionFlow{nativeStoreFlow(t, nativeFresh(t, tree)), hostCycle(t, f, false), hostCycle(t, f, true)} {
			confirmHead(g, "confirm-prompt", "主控", "本次问题")
			g.restart()
			out := g.tick(bridgeTickInput{ElapsedMS: 599999, Screen: confirmationClockView(group, "/确认")})
			checkClockResult(g, out["items"].([]row), group, true)
			g.restart()
			if len(g.z.turns) != 1 {
				t.Fatal("lost confirmed work on reopen")
			}
		}
	}
}

func TestConfirmationClockAfterFile(t *testing.T) {
	for _, pendingFirst := range []bool{false, true} {
		f := collectionStart(t, false)
		f.view("主控", "以前的私聊")
		f.view("项目组(3)", "以前的群聊")
		rows := loopView("主控", "以前的私聊")
		elapsed := 0
		if pendingFirst {
			rows = confirmationClockView(false, "")
			f.tick(bridgeTickInput{Screen: rows})
			// The final screen's appended rows must not mutate the stored seed.
			rows = confirmationClockView(false, "")
			elapsed = 599000
		}
		attachment := wxbridge.Event{Side: "L", OCR: "材料.txt", Fetch: &wxbridge.FetchInput{Kind: "file", Name: "材料.txt", Data: []byte("example"), ReadyMS: 2000}}
		last := wxbridge.Event{Side: "L", OCR: "请核对"}
		if pendingFirst {
			last = wxbridge.Event{Side: "L", Text: "/确认"}
		}
		rows.Rows = append(rows.Rows, attachment, last)
		items := f.tick(bridgeTickInput{Screen: rows, ElapsedMS: elapsed})["items"].([]row)
		if len(items) != 2 || items[0]["action"] != "buffer" || items[0]["inbound"].(wxbridge.Receipt).ElapsedMS != 2000 {
			t.Fatal("unexpected earlier download", items)
		}
		if pendingFirst {
			checkClockResult(f, items[1:], false, false)
		} else {
			raw, ok := f.z.wechat.ExportPending("主控", false, f.z.now)
			var pending struct{ At json.Number }
			if !ok || json.Unmarshal(raw, &pending) != nil || pending.At != "1700000002" {
				t.Fatal("earlier file wait not counted", pending)
			}
		}
		f.restart()
	}
}

// The digests were captured before separating the confirmation clock.
// These fixtures do not enter the lost-screen or compute receipt branches.
func TestConfirmationClockLegacy(t *testing.T) {
	for _, rev := range []uint8{39, 40} {
		for _, latePrompt := range []bool{false, true} {
			h := &zoneHistory{Version: 1, Epoch: time.Unix(1700000000, 0).UTC()}
			add := func(screen *bridgeView, ms int, moving bool, digest string) {
				data, err := hex.DecodeString(digest)
				if err != nil || len(data) != 32 {
					t.Fatal("invalid confirmation fixture")
				}
				q := zoneInput{Op: "bridge-tick", Tick: &bridgeTickInput{Screen: screen, ElapsedMS: ms, Moving: moving}}
				h.Events = append(h.Events, zoneRecord{Dispatch: true, Revision: rev, Request: q, Result: [32]byte(data)})
			}
			add(loopView("主控", "以前的私聊"), 0, false, "06d3eaba665e760ded681fd5ee75f815c8b58aeae5b5ac04b59cc15e3d70b8e6")
			add(loopView("项目组(3)", "以前的群聊"), 0, false, "5a82816106346d32a6653cf74d7c972792378b20c81913d6cef9255b57fcd0f3")
			pending, reply := confirmationClockView(false, ""), confirmationClockView(false, "/确认")
			const prompt = "d28764951f360052d6eb3894e9beffe8e3b1e745b616e924e47d3b39a0cde8e4"
			if latePrompt {
				add(pending, 0, true, "abdf3cb2d117eb11e449aee37ed4da3fd825522c139d2fb0e5538e984a2e1df2")
				add(pending, 5000, false, prompt)
				add(reply, 596000, false, "d406462d70a8ffe087a8e2fe8084039d01f990b5b866e6bf0a91fe565b8be7f1")
			} else {
				add(pending, 0, false, prompt)
				add(reply, 599000, true, "5413d15e04b16c8dce795a7b5bdb3f6c67789cf4a4752aa671d74a3e9921e3a4")
				add(reply, 2000, false, "0d39b5dee4fe966120117cdd01ed38a7c2c120ea189fc7a3662b8280774f0c96")
			}
			old, err := replayConnectionHistory(t, h)
			if err != nil {
				t.Fatal("old confirmation no longer replays", rev, latePrompt, err)
			}
			if (len(old.z.turns) == 0) != latePrompt {
				t.Fatal("changed recorded decision", rev, latePrompt)
			}
			// A pending prompt already created under v40 keeps its saved deadline.
			// A screen still moving on upgrade must resolve at the new stable read.
			last := h.Events[4].Request
			h.Events = h.Events[:4]
			prefix := nativeJSON(h.Events)
			f, err := replayConnectionHistory(t, h)
			if err != nil {
				t.Fatal(err)
			}
			result := f.send(last, "bridge-tick")
			checkClockResult(f, result["items"].([]row), false, false)
			f.restart()
			if !bytes.Equal(prefix, nativeJSON(f.z.history.Events[:4])) || f.z.history.Events[4].Revision != zoneRevision {
				t.Fatal("changed history across upgrade")
			}
		}
	}
}
