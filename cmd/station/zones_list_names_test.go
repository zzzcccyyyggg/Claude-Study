package main

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"testing"

	"wscompute/wxbridge"
)

func listNamesFixture(t *testing.T, group bool) (*collectionFlow, bridgeTickInput) {
	t.Helper()
	f := collectionStart(t, false)
	roster := `{"contacts":[{"name":"主控"},{"name":"file"}]}`
	title := "file"
	lines := []wxbridge.OCRLine{{X0: 76, Y0: 60, X1: 208, Y1: 80, Score: 1, Text: "ﬁle １２:０１"}}
	img := image.NewRGBA(image.Rect(0, 0, 240, 360))
	if group {
		roster = `{"contacts":[{"name":"主控"}],"groups":[{"name":"Team","self":"助手","members":["张三"],"agent":"codex"}]}`
		title = "Team(3)"
		lines[0].Text = "Team[٣] 昨天"
		lines = append(lines, wxbridge.OCRLine{X0: 76, Y0: 88, X1: 208, Y1: 108, Score: 1, Text: "[有人＠我]"})
	} else {
		// The private reader requires at least twelve badge pixels.
		for x := 8; x < 20; x++ {
			img.Set(x, 60, color.RGBA{R: 250, G: 81, B: 81, A: 255})
		}
	}
	var pic bytes.Buffer
	if err := png.Encode(&pic, img); err != nil {
		t.Fatal(err)
	}
	f.send(zoneInput{Op: "roster", Roster: json.RawMessage(roster)}, "roster")
	for _, peer := range []string{"主控", title} {
		if v := f.view(peer, "原记录"); v["selection"] != "prime" {
			t.Fatal(v)
		}
	}
	f.view("主控", "原记录")
	return f, bridgeTickInput{List: &bridgeList{PNG: pic.Bytes(), Lines: lines}}
}

func TestListNamesTickAndDelivery(t *testing.T) {
	for _, group := range []bool{false, true} {
		f, in := listNamesFixture(t, group)
		name, title, body := "file", "file", "私聊问题"
		if group {
			name, title, body = "Team", "Team(3)", "@助手 群聊问题"
		}
		out := f.tick(in)
		if out["selection"] != "switch-unread" || out["to"] != name || len(f.z.turns) != 0 {
			t.Fatal(group, out)
		}
		for i, e := range f.z.history.Events {
			if e.ListNames != (i == len(f.z.history.Events)-1) {
				t.Fatal("unexpected list history marker", i)
			}
		}
		f.restart()
		if f.z.legacyListNames || f.z.loop.current != name {
			t.Fatal("candidate not restored", group)
		}
		// A list observation alone cannot create an assistant turn.
		fresh := f.view(title, "原记录", body)["items"].([]row)
		if len(fresh) != 1 || fresh[0]["action"] != "forward" || fresh[0]["peer"] != name {
			t.Fatal(fresh)
		}
		f.restart()
		if again := f.view(title, "原记录", body)["items"].([]row); len(again) != 0 || len(f.z.turns) != 1 {
			t.Fatal("duplicate", again)
		}
	}
}

func TestListNamesLegacyReplay(t *testing.T) {
	for _, group := range []bool{false, true} {
		f, in := listNamesFixture(t, group)
		// Simulate the previous reader, then serialize its original format.
		f.z.legacyListNames = true
		if out := f.tick(in); out["selection"] == "switch-unread" {
			t.Fatal("old reader switched", group, out)
		}
		h := f.z.history
		i := len(h.Events) - 1
		h.Events[i].ListNames = false
		snapshot := func() []byte { return f.send(zoneInput{Op: "checkpoint"}, "checkpoint")["snapshot"].([]byte) }
		old := snapshot()
		if bytes.Contains(old, []byte(`"ListNames"`)) {
			t.Fatal("unexpected marker")
		}
		f.restart()
		if f.z.legacyListNames || !bytes.Equal(old, snapshot()) {
			t.Fatal("legacy reader leaked or changed old history")
		}
		in.ElapsedMS = 21000
		if out := f.tick(in); out["selection"] != "switch-unread" {
			t.Fatal("new reader not restored", group, out)
		}
		mixed := snapshot()
		if bytes.Count(mixed, []byte(`"ListNames":true`)) != 1 {
			t.Fatal("expected one new frame")
		}
		f.restart()
		if f.z.legacyListNames || !bytes.Equal(mixed, snapshot()) {
			t.Fatal("changed mixed history")
		}
		f.z.history.Events[i].ListNames = true
		if _, err := replayConnectionHistory(t, f.z.history); err == nil {
			t.Fatal("changed old selection accepted")
		}
	}
}

func TestListNamesRejectWrongMarker(t *testing.T) {
	f, in := listNamesFixture(t, false)
	f.tick(in)
	h := f.z.history
	last := len(h.Events) - 1
	reject := func(i int, marker bool) {
		t.Helper()
		prev := h.Events[i].ListNames
		h.Events[i].ListNames = marker
		if _, err := replayConnectionHistory(t, h); err == nil {
			t.Fatal("accepted wrong list marker", i, marker)
		}
		h.Events[i].ListNames = prev
	}
	reject(0, true)      // Roster event.
	reject(last-1, true) // A view without list evidence.
	reject(last, false)  // A switch which only the updated reader could make.
	// A pre-v18 recording may not claim the new behavior, even for an
	// ordinary spelling where both readers would choose the same peer.
	f, in2 := listNamesFixture(t, false)
	in2.List.Lines[0].Text = "file"
	f.tick(in2)
	h = f.z.history
	for i := range h.Events {
		h.Events[i].Revision = 17
	}
	last = len(h.Events) - 1
	h.Events[last].ListNames = false
	if _, err := replayConnectionHistory(t, h); err != nil {
		t.Fatal("pre-v18 baseline invalid", err)
	}
	reject(last, true)
}

func TestListNamesSkippedObservation(t *testing.T) {
	f, input := listNamesFixture(t, false)
	f.send(zoneInput{Op: "bridge-watch", Mode: "start"}, "bridge-watch")
	f.tick(bridgeTickInput{Window: "logged-out"})
	input.ElapsedMS = 999
	if out := f.tick(input); out["observed"] != false {
		t.Fatal(out)
	}
	events := f.z.history.Events
	last := events[len(events)-1]
	if last.ListNames || last.Request.Tick == nil || last.Request.Tick.List != nil || last.Request.Tick.ElapsedMS != 999 {
		t.Fatal("unread screen retained by watch")
	}
	f.restart()
}
