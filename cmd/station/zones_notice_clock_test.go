package main

import (
	"bytes"
	"encoding/hex"
	"testing"
	"time"
)

func noticeClockFrames(lateFirst bool) []bridgeTickInput {
	// Keep an outgoing anchor between the two empty bubbles. The second
	// private read scrolls the original top line out of view.
	first := loopView("主控", "历史记录", "", "定位行")
	first.Rows[2].Side = "R"
	next := loopView("主控", "", "定位行", "")
	next.Rows[1].Side = "R"
	frames := []bridgeTickInput{{Screen: loopView("主控", "历史记录")}, {Screen: loopView("项目组(3)", "旧记录")}}
	if lateFirst {
		return append(frames, bridgeTickInput{Screen: first, Moving: true}, bridgeTickInput{Screen: first, ElapsedMS: 5000}, bridgeTickInput{Screen: next, ElapsedMS: 56000})
	}
	return append(frames, bridgeTickInput{Screen: first}, bridgeTickInput{Screen: next, Moving: true, ElapsedMS: 59000}, bridgeTickInput{Screen: next, ElapsedMS: 2000})
}

func checkNoticeClock(t *testing.T, out row, reply bool) {
	t.Helper()
	items := out["items"].([]row)
	if len(items) != 1 || items[0]["reason"] != "no-text" || items[0]["peer"] != "主控" {
		t.Fatal("wrong bubble or owner", out)
	}
	item := items[0]
	if reply {
		if item["action"] != "reply" || item["to"] != "主控" || item["text"] != "收到一条认不出内容的消息（表情、语音、名片之类），没有转给智能体。要转的话请发文字、图片或文件" {
			t.Fatal("missing notice", item)
		}
	} else if item["action"] != "drop" || item["text"] != nil || item["to"] != nil {
		t.Fatal("unexpected notice", item)
	}
}

func TestNoticeClockStableRead(t *testing.T) {
	for _, late := range []bool{false, true} {
		f := collectionStart(t, false)
		frames := noticeClockFrames(late)
		for i, tick := range frames[:4] {
			out := f.tick(tick)
			if tick.Moving || i < 2 {
				if len(out["items"].([]row)) != 0 {
					t.Fatal("read unstable or baseline frame", out)
				}
			} else {
				checkNoticeClock(t, out, true)
			}
		}
		f.restart()
		checkNoticeClock(t, f.tick(frames[4]), !late)
		f.restart()
		if out := f.tick(bridgeTickInput{Screen: frames[4].Screen, ElapsedMS: 60000}); len(out["items"].([]row)) != 0 || len(f.z.turns) != 0 {
			t.Fatal("repeated or forwarded an unreadable bubble", out)
		}
	}
}

func TestNoticeClockManual(t *testing.T) {
	f := collectionStart(t, false)
	if out := f.view("主控", "", "历史记录"); len(out["items"].([]row)) != 0 {
		t.Fatal("baseline produced a notice", out)
	}
	f.view("项目组(3)", "旧记录")
	f.send(zoneInput{Op: "mode", Mode: "manual", Sequence: 1}, "mode")
	frames := noticeClockFrames(false)
	checkNoticeClock(t, f.tick(frames[2]), false)
	f.restart()
	f.send(zoneInput{Op: "mode", Mode: "auto", Sequence: 2}, "mode")
	if out := f.tick(frames[2]); len(out["items"].([]row)) != 0 {
		t.Fatal("reprocessed manual screen", out)
	}
	// An unreadable private bubble in manual mode must not consume a slot.
	checkNoticeClock(t, f.tick(bridgeTickInput{Screen: frames[4].Screen, ElapsedMS: 1}), true)
	f.restart()
	if len(f.z.turns) != 0 || len(f.z.dispatch.notes) != 1 {
		t.Fatal("forwarded unreadable input or replayed a notice")
	}
}

// Fixed station receipts captured with the first-change no-text clock.
func TestNoticeClockLegacy(t *testing.T) {
	for _, late := range []bool{false, true} {
		hashes := []string{
			"06d3eaba665e760ded681fd5ee75f815c8b58aeae5b5ac04b59cc15e3d70b8e6",
			"5a82816106346d32a6653cf74d7c972792378b20c81913d6cef9255b57fcd0f3",
			"5136547919d00dac1f47d68b4425526e704d372ade4df71c1e26db97b5bb9981",
			"5413d15e04b16c8dce795a7b5bdb3f6c67789cf4a4752aa671d74a3e9921e3a4",
			"3f50a112d70f14f637f7ba88b1e3f2c879a2844bc18f35fd5de9311c64017bb2",
		}
		cut := 4
		if late {
			hashes[2], hashes[3], hashes[4] = "abdf3cb2d117eb11e449aee37ed4da3fd825522c139d2fb0e5538e984a2e1df2", hashes[2], "d9eca5493d545593d2251e00d65a351af3eb00898a554b0e39b75a369e99f571"
			cut = 3
		}
		for _, rev := range []uint8{39, 40} {
			h := &zoneHistory{Version: 1, Epoch: time.Unix(1700000000, 0).UTC()}
			frames := noticeClockFrames(late)
			for i, tick := range frames {
				data, err := hex.DecodeString(hashes[i])
				if err != nil || len(data) != 32 {
					t.Fatal("invalid private fixture")
				}
				h.Events = append(h.Events, zoneRecord{Dispatch: true, Revision: rev, Request: zoneInput{Op: "bridge-tick", Tick: &tick}, Result: [32]byte(data)})
			}
			old, err := replayConnectionHistory(t, h)
			if err != nil {
				t.Fatal("old private notice no longer replays", rev, late, err)
			}
			want := 1
			if late {
				want = 2
			}
			if len(old.z.dispatch.notes) != want || len(old.z.turns) != 0 {
				t.Fatal("changed old notices", rev, late)
			}
			if late {
				// A notice already emitted under the previous revision keeps
				// its first-change deadline across an upgrade at the stable read.
				h.Events = h.Events[:4]
				g, err := replayConnectionHistory(t, h)
				if err != nil {
					t.Fatal(err)
				}
				checkNoticeClock(t, g.tick(frames[4]), true)
				g.restart()
			}
			// Upgrade while one frame is still moving and then reopen mixed history.
			h.Events = h.Events[:cut]
			prefix := nativeJSON(h.Events)
			f, err := replayConnectionHistory(t, h)
			if err != nil {
				t.Fatal(err)
			}
			if late {
				checkNoticeClock(t, f.tick(frames[3]), true)
			}
			checkNoticeClock(t, f.tick(frames[4]), !late)
			f.restart()
			if !bytes.Equal(prefix, nativeJSON(f.z.history.Events[:cut])) || f.z.history.Events[cut].Revision != zoneRevision {
				t.Fatal("private notice upgrade rewrote old receipts")
			}
		}
	}
}
