package main

import (
	"bytes"
	"encoding/hex"
	"strings"
	"testing"
	"time"
	"wscompute/wxbridge"
)

func groupClockFrames(lateStart bool) []bridgeTickInput {
	title := "项目组(3)"
	first := loopView(title, "旧记录", "@助手 甲题", "@助手 乙题", "@助手 丙题")
	next := loopView(title, "旧记录", "@助手 甲题", "@助手 乙题", "@助手 丙题", "@助手 丁题")
	out := []bridgeTickInput{{Screen: loopView("主控", "旧消息")}, {Screen: loopView(title, "旧记录")}}
	if lateStart {
		return append(out, bridgeTickInput{Screen: first, Moving: true}, bridgeTickInput{Screen: first, ElapsedMS: 5000}, bridgeTickInput{Screen: next, ElapsedMS: 56000})
	}
	return append(out, bridgeTickInput{Screen: first}, bridgeTickInput{Screen: next, Moving: true, ElapsedMS: 59000}, bridgeTickInput{Screen: next, ElapsedMS: 2000})
}

func checkGroupClock(f *collectionFlow, out row, late bool) {
	f.t.Helper()
	items := out["items"].([]row)
	if len(items) != 1 {
		f.t.Fatal("missing final group row", out)
	}
	last := items[0]
	if late {
		if last["action"] != "reply" || last["reason"] != "rate" || last["to"] != "项目组" || last["text"] != "张三：说得太快了，这条没收，过一分钟再发" || len(f.z.turns) != 3 {
			f.t.Fatal("let the fourth message through too soon", last)
		}
		return
	}
	if last["action"] != "forward" || last["body"] != "张三：丁题" || len(f.z.turns) != 4 {
		f.t.Fatal("dropped the fourth message", last)
	}
	turn := f.z.turns[last["id"].(string)]
	if turn == nil || !turn.dispatch.marks.Seen.Equal(f.z.now.Add(-2*time.Second)) {
		f.t.Fatal("changed group arrival time")
	}
}

func TestGroupClockStableRead(t *testing.T) {
	for _, late := range []bool{false, true} {
		f := collectionStart(t, false)
		frames := groupClockFrames(late)
		for _, tick := range frames[:4] {
			f.tick(tick)
		}
		f.restart()
		checkGroupClock(f, f.tick(frames[4]), late)
		f.restart()
		if again := f.tick(frames[4]); len(again["items"].([]row)) != 0 {
			t.Fatal("reprocessed the same group screen", again)
		}
	}
}

func TestGroupClockSameFrame(t *testing.T) {
	f := collectionStart(t, false)
	f.send(controlRoster("主控", "张三", "李四"), "roster")
	for _, tick := range groupClockFrames(false)[:3] {
		f.tick(tick)
	}
	// Reacquiring Li's missed copy takes one simulated second. Zhang's
	// following bubble is first visible at 59s but processed at exactly 60s.
	screen := groupClockFrames(false)[2].Screen
	text := "@助手 另一位成员"
	screen.Rows = append(screen.Rows, wxbridge.Event{Side: "L", Sender: "李四", OCR: text, RetryCopy: &text},
		wxbridge.Event{Side: "L", Sender: "张三", Text: "@助手 丁题"})
	at := f.z.now.Add(59 * time.Second)
	items := f.tick(bridgeTickInput{Screen: screen, ElapsedMS: 59000})["items"].([]row)
	if len(items) != 2 || items[0]["body"] != "李四：另一位成员" || items[1]["body"] != "张三：丁题" || !f.z.now.Equal(at.Add(time.Second)) {
		t.Fatal("limit ignored earlier copy or crossed members", items, f.z.now)
	}
	for _, item := range items {
		if !f.z.turns[item["id"].(string)].dispatch.marks.Seen.Equal(at) {
			t.Fatal("changed arrival time")
		}
	}
	f.restart()
	if len(f.z.turns) != 5 {
		t.Fatal("lost same-frame group work")
	}
}

// Fixed receipts from the arrival-based implementation. No OCR confirmation,
// real clock, GUI or external agent participates in these two sequences.
func TestGroupClockLegacy(t *testing.T) {
	for _, late := range []bool{false, true} {
		hashes := []string{
			"06d3eaba665e760ded681fd5ee75f815c8b58aeae5b5ac04b59cc15e3d70b8e6",
			"5a82816106346d32a6653cf74d7c972792378b20c81913d6cef9255b57fcd0f3",
			"b13bbfbc259b86c681b59d5bca9c96b896508ec87fb049c7fce66528dc3b89f4",
			"d6d7ad67bb7e124fce8bc2552fedca4d7a6bb4a0ad5aecdedf98b764da6b9662",
			"20567d8d6a714a4d4fc7b791d66d4e703339a58358282ccd91e64ee99e5f9864",
		}
		if late {
			hashes[2], hashes[3], hashes[4] = "abdf3cb2d117eb11e449aee37ed4da3fd825522c139d2fb0e5538e984a2e1df2", hashes[2], "02c223c0d66a1f0256e5e55f07e5a1d92aecfdf5081fe5047e80589f7693a176"
		}
		for _, rev := range []uint8{39, 40} {
			h := &zoneHistory{Version: 1, Epoch: time.Unix(1700000000, 0).UTC()}
			frames := groupClockFrames(late)
			for i, tick := range frames {
				data, err := hex.DecodeString(hashes[i])
				if err != nil || len(data) != 32 {
					t.Fatal("invalid group fixture")
				}
				h.Events = append(h.Events, zoneRecord{Dispatch: true, Revision: rev, Request: zoneInput{Op: "bridge-tick", Tick: &tick}, Result: [32]byte(data)})
			}
			old, err := replayConnectionHistory(t, h)
			if err != nil {
				t.Fatal("legacy replay failed", rev, late, err)
			}
			if (len(old.z.turns) == 4) != late || !late && !strings.Contains(old.z.dispatch.notes[len(old.z.dispatch.notes)-1].text, "说得太快了") {
				t.Fatal("changed legacy decisions", rev, late)
			}
			// Upgrade between a moving frame and its stable read. Earlier
			// observations retain their actual saved rate-limit timestamps.
			cut := 4
			if late {
				cut = 3
			}
			h.Events = h.Events[:cut]
			prefix := nativeJSON(h.Events)
			f, err := replayConnectionHistory(t, h)
			if err != nil {
				t.Fatal(err)
			}
			var out row
			for _, tick := range frames[cut:] {
				out = f.tick(tick)
			}
			checkGroupClock(f, out, late)
			f.restart()
			if !bytes.Equal(prefix, nativeJSON(f.z.history.Events[:cut])) || f.z.history.Events[cut].Revision != zoneRevision {
				t.Fatal("group upgrade rewrote old receipts")
			}
		}
	}
}
