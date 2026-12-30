package main

import (
	"bytes"
	"encoding/hex"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"strings"
	"testing"
	"time"

	"wscompute/wxbridge"
)

// The first two receipts were captured with a48d983 -offline-zones-log.
// That bridge replied immediately, then consumed the duplicate.
func TestZoneMediaHistory25(t *testing.T) {
	h := &zoneHistory{Version: 1, QueueClock: true, Epoch: time.Unix(1700000000, 0).UTC()}
	q := assistMessage("slow", "")
	q.Message.Media, q.Message.OCR = true, "/停"
	for _, hash := range []string{
		"0f627787662bca4263ab4e70212737836d60ddb1c804faad460934d5e0f633d1",
		"c3197ca46449bbe8ecd6ac53fbe4f7257c031d899ec912a60cafcc31b0e09118",
	} {
		raw, err := hex.DecodeString(hash)
		if err != nil || len(raw) != 32 {
			t.Fatal("bad revision 25 fixture")
		}
		h.Events = append(h.Events, zoneRecord{Revision: 25, Dispatch: true, Request: q, Result: [32]byte(raw)})
	}
	f, err := replayConnectionHistory(t, h)
	if err != nil {
		t.Fatal(err)
	}
	if !f.z.now.Equal(h.Epoch) || f.send(q, "drop")["reason"] != "duplicate" {
		t.Fatal("old failure retried on upgrade")
	}
	next := assistMessage("later", "")
	next.Message.Media, next.Message.OCR = true, "/停"
	r := f.send(next, "retry")
	if r["reason"] != "media-copy" || r["text"] != nil || f.z.now.Sub(h.Epoch) != 1500*time.Millisecond {
		t.Fatal(r)
	}
	f.restart()
	r = f.send(next, "reply")
	if r["reason"] != "not-fetched" || r["text"] != wxbridge.InboundError("not-fetched") ||
		f.z.now.Sub(h.Epoch) != 1500*time.Millisecond || f.send(next, "drop")["reason"] != "duplicate" {
		t.Fatal(r)
	}
	f.restart()
	state := f.send(zoneInput{Op: "status"}, "status")
	if state["mode"] != "auto" || state["notices"] != 2 || state["pending"] != 0 {
		t.Fatal(state)
	}
	events := f.z.history.Events
	if events[1].Revision != 25 || events[2].Revision != zoneRevision {
		t.Fatal("version transition missing")
	}
	events[len(events)-1].Revision = 25
	if _, err := replayConnectionHistory(t, f.z.history); err == nil {
		t.Fatal("accepted a version downgrade")
	}
}

// Give the second bubble a two-tone border. Use actual pixel classification
// and a misleading OCR command, followed by a separately copied caption.
func mediaCopyPanel(t *testing.T) *panelInput {
	t.Helper()
	frame := interruptedFrame(t, "主控", []string{"上一条", "/暂停", "@codex 只处理附件"})
	src, err := png.Decode(bytes.NewReader(frame.PNG))
	if err != nil {
		t.Fatal(err)
	}
	img := image.NewGray(src.Bounds())
	draw.Draw(img, img.Bounds(), src, image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(372, 195, 453, 237), image.NewUniform(color.Gray{Y: 58}), image.Point{}, draw.Src)
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	frame.PNG = buf.Bytes()
	frame.Evidence[0].Copied = ""
	return frame
}

func TestZoneMediaIdenticalPixels(t *testing.T) {
	for _, compact := range []bool{false, true} {
		f := collectionStart(t, false)
		f.send(controlRoster("主控"), "roster")
		tick := func(p *panelInput) []row {
			return f.tick(bridgeTickInput{Panel: p, ElapsedMS: 500})["items"].([]row)
		}
		tick(interruptedFrame(t, "主控", []string{"上一条"}))
		p := mediaCopyPanel(t)
		frame, err := f.z.decodePanel("media", p)
		if err != nil || len(frame.events) != 3 || !frame.events[1].Media || frame.events[2].Media {
			t.Fatal("unexpected synthetic classification", err)
		}
		at := f.z.now
		if !compact {
			got := tick(p)
			if len(got) != 1 || got[0]["action"] != "retry" || got[0]["reason"] != "media-copy" || len(f.z.turns) != 0 {
				t.Fatal("lost uncommitted suffix", got)
			}
			f.restart()
		}
		p = mediaCopyPanel(t)
		p.Evidence[0].Fetch = &wxbridge.FetchInput{Kind: "file", Name: "合成.png", Data: p.PNG, ReadyMS: 2100}
		p.Evidence[0].Retried = compact
		got := tick(p)
		want := 2
		if compact {
			want++ // One read includes both the copy wait and the download.
		}
		if len(got) != want || got[0]["action"] != "buffer" || got[1]["action"] != "buffer" {
			t.Fatal(got)
		}
		in := got[0]["inbound"].(wxbridge.Receipt)
		expected := 5500 * time.Millisecond
		if compact {
			expected -= 500 * time.Millisecond
		}
		if in.Copies != 2 || in.Name != "合成.png" || in.ElapsedMS != 3000 || in.Attempts != 1 || f.z.now.Sub(at) != expected {
			t.Fatal(in, f.z.now.Sub(at))
		}
		f.restart()
		// The caption was already visible on the upload frame. Its three
		// seconds run from that frame. Equality does not flush the split
		// case until the following tick. The combined case already ran 4.5s.
		turns := append(got[2:], tick(p)...)
		if len(turns) != 1 || turns[0]["action"] != "forward" || turns[0]["agent"] != "codex" || turns[0]["uploaded"] != 1 ||
			!strings.HasPrefix(turns[0]["body"].(string), "只处理附件 ") || strings.Contains(turns[0]["body"].(string), "/暂停") {
			t.Fatal(turns)
		}
		f.restart()
		if rows := tick(p); len(rows) != 0 {
			t.Fatal("committed suffix replayed", rows)
		}
		f.status("ws01", "ws02", 1, true)
	}
}

func TestZoneMediaMixedEvidence(t *testing.T) {
	f := collectionStart(t, false)
	p := mediaCopyPanel(t)
	bad := zoneInput{Op: "observe", ID: "mixed", Panel: p}
	v := &p.Evidence[0]
	v.Fetch = &wxbridge.FetchInput{Kind: "image", Data: p.PNG}
	v.Retried = true
	v.Copied = "extra"
	f.reject(bad)
	v.Copied = ""
	v.Notified = "extra"
	f.reject(bad)
	v.Notified = ""
	v.Index = 0
	f.reject(bad)
	if len(f.z.history.Events) != 0 {
		t.Fatal("ambiguous evidence changed history")
	}
}
