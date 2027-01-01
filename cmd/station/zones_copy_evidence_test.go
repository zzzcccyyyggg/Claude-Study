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

func copyTextFrame(t *testing.T, id string, visible bool) zoneInput {
	t.Helper()
	img := image.NewGray(image.Rect(0, 0, 350, 150))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.Gray{Y: 232}), image.Point{}, draw.Src)
	p := &panelInput{Title: "主控"}
	if visible {
		draw.Draw(img, image.Rect(5, 20, 45, 60), image.Black, image.Point{}, draw.Src)
		draw.Draw(img, image.Rect(60, 20, 210, 90), image.White, image.Point{}, draw.Src)
		p.Evidence = []panelEvidence{{Index: 0, Copied: "@codex 请核对原稿"}}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	p.PNG = buf.Bytes()
	return zoneInput{Op: "observe", ID: id, Panel: p}
}

func copyTextMessage(id string, second bool) zoneInput {
	q := assistMessage(id, "")
	q.Message.Media, q.Message.OCR = true, "@codex 核对文字"
	if second {
		q.Message.Copied = q.Message.OCR
	}
	return q
}

// Receipts from the v34 copy handlers at f605049. The old second copy
// returned a file failure. A pixel-only block with a text copy retried.
func copyHistory34(t *testing.T, panel bool) *zoneHistory {
	t.Helper()
	qs := []zoneInput{copyTextMessage("old", false), copyTextMessage("old", true)}
	digests := []string{
		"d246fababbdb3fe62190f5de4e4b6822968c234e38cafd65c880e6c49d886c91",
		"b1d2b3fdc5a8f9e0da4daeeb3de61d2aae7a358cfc2a3a6d140d7e24d7046f83",
	}
	if panel {
		qs = []zoneInput{copyTextFrame(t, "before", false), copyTextFrame(t, "pixel", true)}
		digests = []string{
			"959e764aef99bcd2d441a8f33cba373af8db3bbc0bc3ada77e1251b693489df3",
			"1777221ad6e9fd6351d89ca1cfacc4dd3c7956733abc6afd7a43d4396429ff8b",
		}
	}
	h := &zoneHistory{Version: 1, QueueClock: true, Epoch: time.Unix(1700000000, 0).UTC()}
	for i, q := range qs {
		hash, err := hex.DecodeString(digests[i])
		if err != nil || len(hash) != 32 {
			t.Fatal("bad v34 receipt")
		}
		h.Events = append(h.Events, zoneRecord{Dispatch: true, Revision: 34, Request: q, Result: [32]byte(hash)})
	}
	return h
}

func TestZoneMediaCopyEvidenceUpgrade(t *testing.T) {
	for _, completed := range []bool{true, false} {
		h := copyHistory34(t, false)
		if !completed {
			h.Events = h.Events[:1]
		}
		prefix := nativeJSON(h.Events)
		f, err := replayConnectionHistory(t, h)
		if err != nil {
			t.Fatal(err)
		}
		id := "old"
		wait := 1500 * time.Millisecond
		if completed {
			if f.send(copyTextMessage("old", true), "drop")["reason"] != "duplicate" || f.z.sendCount() != 1 {
				t.Fatal("old file failure was executed again")
			}
			id = "next"
			f.send(copyTextMessage(id, false), "retry")
			wait += 1500 * time.Millisecond
		}
		f.restart()
		got := f.send(copyTextMessage(id, true), "forward")
		if got["agent"] != "codex" || got["body"] != "核对文字" ||
			got["inbound"].(wxbridge.Receipt).Copies != 2 || f.z.now.Sub(h.Epoch) != wait {
			t.Fatal(got, f.z.now.Sub(h.Epoch))
		}
		f.restart()
		if f.z.legacyV34 || !bytes.Equal(prefix, nativeJSON(f.z.history.Events[:len(h.Events)])) ||
			f.z.history.Events[len(h.Events)].Revision != zoneRevision || f.send(copyTextMessage(id, true), "drop")["reason"] != "duplicate" {
			t.Fatal("upgrade altered old records or replayed a completed copy")
		}
		records := f.z.history.Events
		records[len(records)-1].Revision = 34
		if _, err := replayConnectionHistory(t, f.z.history); err == nil {
			t.Fatal("accepted a revision downgrade")
		}
	}
}

func TestZoneMediaCopyEvidencePixelUpgrade(t *testing.T) {
	h := copyHistory34(t, true)
	prefix := nativeJSON(h.Events)
	f, err := replayConnectionHistory(t, h)
	if err != nil {
		t.Fatal(err)
	}
	rows := f.send(copyTextFrame(t, "reread", true), "observed")["items"].([]row)
	if len(rows) != 1 || rows[0]["reason"] != "pending" || rows[0]["to"] != "主控" ||
		!strings.Contains(rows[0]["text"].(string), "请核对原稿") || strings.Contains(rows[0]["text"].(string), "[图]") {
		t.Fatal(rows)
	}
	f.restart()
	if !bytes.Equal(prefix, nativeJSON(f.z.history.Events[:2])) ||
		len(f.send(copyTextFrame(t, "again", true), "observed")["items"].([]row)) != 0 {
		t.Fatal("pixel identity or old receipts changed")
	}
	got := f.send(assistMessage("confirm", "/确认"), "forward")
	if got["agent"] != "codex" || got["body"] != "请核对原稿" {
		t.Fatal(got)
	}
	f.restart()
	h.Events[1].Result[0] ^= 1
	if _, err := replayConnectionHistory(t, h); err == nil {
		t.Fatal("accepted altered v34 evidence")
	}
}

func TestZoneMediaCopyEvidenceEmptyFirst(t *testing.T) {
	for _, op := range []string{"message", "observe", "screen", "panel"} {
		t.Run(op, func(t *testing.T) {
			f := collectionStart(t, false)
			text := "@codex 核对文字"
			q := copyTextMessage("first", false)
			q.Message.RetryCopy = &text
			want := "forward"
			switch op {
			case "observe", "panel":
				p := copyTextFrame(t, "pixel", true)
				p.Panel.Evidence[0].Copied, p.Panel.Evidence[0].RetryCopy = "", &text
				q, want = p, "observed"
				if op == "panel" {
					q, want = zoneInput{Op: "bridge-tick", Tick: &bridgeTickInput{Panel: p.Panel}}, "bridge-tick"
				}
			case "screen":
				view := &bridgeView{Title: "主控", Rows: []wxbridge.Event{{Side: "L", OCR: text, RetryCopy: &text}}}
				q, want = zoneInput{Op: "bridge-tick", Tick: &bridgeTickInput{Screen: view}}, "bridge-tick"
			}
			got := f.send(q, want)
			if op == "message" && (got["body"] != "核对文字" || got["inbound"].(wxbridge.Receipt).CopyWaitMS != 1500) {
				t.Fatal(got)
			}
			f.restart()
			h := f.z.history
			if len(h.Events) != 1 || !h.Events[0].Request.retriesMissingCopy() {
				t.Fatal("missing copy not captured", got)
			}
			h.Events[0].Revision = 34
			if _, err := replayConnectionHistory(t, h); err == nil {
				t.Fatal("accepted a new observation under v34")
			}
		})
	}
}
