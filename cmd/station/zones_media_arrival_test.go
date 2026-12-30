package main

import (
	"encoding/hex"
	"encoding/json"
	"testing"
	"time"
	"wscompute/wxbridge"
)

func mediaArrivalEvents() []zoneInput {
	rows := []wxbridge.Event{
		{Side: "R", Text: "上一条"},
		{Side: "L", OCR: "a.txt", Fetch: &wxbridge.FetchInput{Kind: "file", Name: "a.txt", Data: []byte("hello")}},
		{Side: "L", OCR: "/暂停", Media: true},
		{Side: "L", Text: "@codex 请打包"},
	}
	tick := func(n, ms int) zoneInput {
		return zoneInput{Op: "bridge-tick", Tick: &bridgeTickInput{ElapsedMS: ms,
			Screen: &bridgeView{Title: "主控", Rows: rows[:n]}}}
	}
	return []zoneInput{
		{Op: "roster", Roster: json.RawMessage(`{"contacts":[{"name":"主控","agent":"claude"}]}`)},
		tick(1, 500), tick(2, 500), tick(4, 9000), tick(4, 500), {Op: "advance", Seconds: 4},
	}
}

func TestZoneMediaArrivalHistory26(t *testing.T) {
	// Captured from the v26 offline stream. The old second frame split
	// one caption and its attachment into separate requests.
	hashes := []string{
		"3c96347c3525000b915316383d5f6518cc8c43b328a5483d4fe47fc9495b2519",
		"06d3eaba665e760ded681fd5ee75f815c8b58aeae5b5ac04b59cc15e3d70b8e6",
		"9b595036a121a8ec4d3f957cdf51d09ab6d5bf9c4492cafd56893408706db50c",
		"d42611d3b563bef0a9484cec5aa8a44cec2ec7fcd34f9768e8f6b97ed189b342",
		"ef88bbda138d1fc58f83628b4c42ea2b769f8baa7cc42120fb37cb18348489c1",
		"4f59bdcab95c06e72acee9152821006e912d143725bc0adb1922427dedb70512",
	}
	q := mediaArrivalEvents()
	for _, n := range []int{0, 4, 6} {
		h := &zoneHistory{Version: 1, Epoch: time.Unix(1700000000, 0).UTC(), QueueClock: true}
		for i := 0; i < n; i++ {
			raw, err := hex.DecodeString(hashes[i])
			if err != nil || len(raw) != 32 {
				t.Fatal(err)
			}
			h.Events = append(h.Events, zoneRecord{Revision: 26, Dispatch: true, Request: q[i], Result: [32]byte(raw)})
		}
		f, err := replayConnectionHistory(t, h)
		if err != nil {
			t.Fatal(n, err)
		}
		if n == 6 {
			if len(f.z.turns) != 2 {
				t.Fatal("old answers changed")
			}
			continue
		}
		for i := n; i < 4; i++ {
			f.send(q[i], q[i].Op)
		}
		f.restart()
		items := f.send(q[4], "bridge-tick")["items"].([]row)
		if len(items) != 2 || items[0]["reason"] != "not-fetched" || items[1]["action"] != "buffer" || len(f.z.turns) != 0 {
			t.Fatal(n, items)
		}
		f.restart()
		turns := f.send(q[5], "flushed")["items"].([]row)
		if len(turns) != 1 || turns[0]["body"] != "请打包 data/transfer/in/a.txt" || turns[0]["uploaded"] != 1 ||
			turns[0]["agent"] != "codex" || turns[0]["peer"] != "主控" {
			t.Fatal(n, turns)
		}
		f.restart()
		if again := f.send(q[4], "bridge-tick")["items"].([]row); len(again) != 0 || len(f.z.turns) != 1 {
			t.Fatal("duplicate", again)
		}
	}
}
