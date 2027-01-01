package wxbridge

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
	"time"
)

func TestMediaRetryReturnsCopiedCaption(t *testing.T) {
	b := testBridge(t)
	s := &inboundTimedIntake{now: epoch}
	b.SetIntake(s)
	rows := []Event{{Side: "R", Text: "锚点"}}
	read := func() []Result {
		t.Helper()
		_, out, stopped, _, err := b.ObserveGuardedAt(s.now, s.now, "主控", rows, false, nil, -1)
		if err != nil || stopped {
			t.Fatal(err, stopped)
		}
		return out
	}
	read()
	rows = append(rows, Event{Side: "L", OCR: "a.txt", Fetch: &FetchInput{Kind: "file", Name: "a.txt", Data: []byte("a")}})
	if out := read(); len(out) != 1 || out[0].Action != "buffer" {
		t.Fatal(out)
	}
	s.now = epoch.Add(9 * time.Second)
	visible := s.now
	rows = append(rows, Event{ID: "a", Side: "L", OCR: "@codex 请整理", Media: true}, direct("补充说明"))
	if out := read(); len(out) != 1 || out[0].Action != "retry" {
		t.Fatal(out)
	}
	rows[2].ID, rows[2].Copied = "b", "@codex 请整理[微笑]"
	out := read()
	if len(out) != 2 || out[0].Action != "buffer" || out[0].Inbound == nil || out[0].Inbound.Copies != 2 ||
		out[0].Inbound.CopyWaitMS != 0 || len(out[0].Before) != 0 || out[1].Action != "buffer" ||
		len(s.tries) != 1 || s.now.Sub(visible) != 1500*time.Millisecond {
		t.Fatal(out, s)
	}
	if len(read()) != 0 || len(b.Flush(visible.Add(3*time.Second), false)) != 0 {
		t.Fatal("caption replayed or flushed before deadline")
	}
	got := b.Flush(visible.Add(3*time.Second+1), false)
	if len(got) != 1 || got[0].Body != "请整理\n补充说明 data/transfer/in/a.txt" || got[0].Thread != "ext-codex" ||
		!got[0].SeenAt.Equal(visible) || len(got[0].Attachments) != 1 {
		t.Fatal(got)
	}
}

func TestPixelOnlyBubbleCopyNeedsConfirmation(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 350, 150))
	paintPanel(img, img.Bounds(), panelBG)
	paintPanel(img, image.Rect(5, 20, 45, 60), color.Black)
	paintPanel(img, image.Rect(60, 20, 210, 90), color.White)
	items, err := ReadBubbles(img, nil, false)
	if err != nil || len(items) != 1 || !items[0].Media || len(items[0].Lines) != 0 {
		t.Fatal(items, err)
	}
	group := items[0].Event("项目组(3)")
	group.Sender, group.Copied = "张三", "@助手 不可用的群图片"
	if got := testBridge(t).HandleSelected(epoch, group); got.Reason != "group-media" || got.ReplyTo != "" {
		t.Fatal("a pixel-only group block must not reach copy confirmation", got)
	}
	for _, retry := range []bool{false, true} {
		b := testBridge(t)
		b.ObserveSelected(epoch, "主控", nil, false)
		ev := items[0].Event("主控")
		ev.ID = "capture-a"
		if retry {
			_, out := b.ObserveSelected(epoch, "主控", []Event{ev}, false)
			if len(out) != 1 || out[0].Action != "retry" {
				t.Fatal(out)
			}
			ev.ID = "capture-b"
		}
		ev.Copied = "@codex 请核对原稿"
		_, out := b.ObserveSelected(epoch.Add(2*time.Second), "主控", []Event{ev}, false)
		if len(out) != 1 || out[0].Reason != "pending" || out[0].ReplyTo != "主控" ||
			!strings.Contains(out[0].Reply, "请核对原稿") || strings.Contains(out[0].Reply, "[图]") {
			t.Fatal(retry, out)
		}
		raw, ok := b.ExportSeen("主控", false)
		if !ok || !bytes.Contains(raw, []byte(items[0].Text)) || bytes.Contains(raw, []byte("原稿")) {
			t.Fatal("screen identity was replaced by the clipboard", string(raw))
		}
		if _, repeated := b.ObserveSelected(epoch.Add(3*time.Second), "主控", []Event{ev}, false); len(repeated) != 0 {
			t.Fatal("repeated frame", repeated)
		}
		if r := b.HandleSelected(epoch.Add(4*time.Second), direct("/确认")); r.Body != "请核对原稿" || r.Agent != "codex" {
			t.Fatal(r)
		}
	}
}

func retryBubble(id string) Event {
	return Event{Side: "L", Title: "主控", Media: true, OCR: "/暂停", ID: id}
}

func retryPNG(t *testing.T) *FetchInput {
	t.Helper()
	var img bytes.Buffer
	if err := png.Encode(&img, image.NewRGBA(image.Rect(0, 0, 4, 6))); err != nil {
		t.Fatal(err)
	}
	return &FetchInput{Kind: "image", Data: img.Bytes()}
}

func checkCopyRetry(t *testing.T, got Result) {
	t.Helper()
	if got.Action != "retry" || got.Reason != "media-copy" || got.Body != "" || got.Reply != "" ||
		got.Inbound == nil || *got.Inbound != (Receipt{Copies: 1, CopyWaitMS: 1500}) {
		t.Fatal(got, got.Inbound)
	}
}

func TestMediaCopyRetryClockAndUpload(t *testing.T) {
	for _, together := range []bool{false, true} {
		b := testBridge(t)
		s := &inboundTimedIntake{now: epoch.UTC(), delay: 2 * time.Second}
		b.SetIntake(s)
		e := retryBubble("photo")
		expected := 1500
		if !together {
			checkCopyRetry(t, b.HandleSelected(s.now, e))
			if len(s.tries) != 0 || s.now != epoch.UTC().Add(1500*time.Millisecond) || b.serial != 0 {
				t.Fatal("first miss performed a transfer", s)
			}
			expected = 0
		}
		e.Fetch, e.Retried = retryPNG(t), true
		item := b.HandleSelected(s.now, e)
		name := "img-" + epoch.UTC().Add(1500*time.Millisecond).Format("20060102-150405") + "-1.png"
		if item.Action != "buffer" || item.Inbound == nil || item.Inbound.Copies != 2 ||
			item.Inbound.CopyWaitMS != expected || item.Inbound.ElapsedMS != 0 ||
			!item.Inbound.Prepared || item.Inbound.Name != name || s.now != epoch.UTC().Add(3500*time.Millisecond) ||
			len(s.tries) != 1 || s.tries[0] != "主控/"+name {
			t.Fatal(item, item.Inbound, s)
		}
		if dup := b.HandleSelected(s.now, e); dup.Reason != "duplicate" || len(s.tries) != 1 {
			t.Fatal(dup, s)
		}
		if len(b.Flush(s.now.Add(10*time.Second), false)) != 0 {
			t.Fatal("caption window started before upload completion")
		}
		caption := b.Handle(s.now.Add(10*time.Second), direct("@codex 请打包"))
		out := b.Flush(s.now.Add(14*time.Second), false)
		if caption.Action != "buffer" || len(out) != 1 || out[0].Body != "请打包 data/transfer/in/"+name ||
			len(out[0].Attachments) != 1 || !out[0].Staged[0] || b.Mode() != "auto" {
			t.Fatal(caption, out)
		}
	}
}

func TestMediaCopyRetryFailurePreservesBatch(t *testing.T) {
	for _, split := range []bool{false, true} {
		b := testBridge(t)
		s := &syntheticIntake{now: epoch}
		b.SetIntake(s)
		old := direct("")
		old.Attachment = &Attachment{Name: "已上传.txt", Data: []byte("old")}
		if got := b.Handle(s.now, old); got.Action != "buffer" {
			t.Fatal(got)
		}
		e := retryBubble("missing")
		wait := 1500
		if split {
			checkCopyRetry(t, b.Handle(s.now, e))
			wait = 0
		} else {
			e.Retried = true
		}
		r := b.Handle(s.now, e)
		if r.Action != "reply" || r.Reason != "not-fetched" || r.ReplyTo != e.Title ||
			r.Reply != "这个图片或文件没取到，没有转过去，请重发" || r.Inbound == nil ||
			*r.Inbound != (Receipt{Copies: 2, CopyWaitMS: wait}) || s.now != epoch.Add(1500*time.Millisecond) {
			t.Fatal(r, r.Inbound, s)
		}
		e.Fetch = retryPNG(t)
		if got := b.Handle(s.now, e); got.Reason != "duplicate" || len(s.put) != 1 || b.Mode() != "auto" {
			t.Fatal(got, s)
		}
		b.Handle(s.now, direct("仅说明"))
		out := b.Flush(s.now.Add(4*time.Second), false)
		if len(out) != 1 || out[0].Body != "仅说明 @data/transfer/in/已上传.txt" ||
			len(out[0].Attachments) != 1 || string(out[0].Attachments[0].Data) != "old" {
			t.Fatal(out)
		}
	}
}

func TestMediaCopyRetryScreenOrder(t *testing.T) {
	for _, label := range []string{"", "/暂停"} {
		b := testBridge(t)
		s := &syntheticIntake{now: epoch}
		b.SetIntake(s)
		rows := []Event{{Side: "R", Text: "旧气泡"}}
		observe := func() []Result {
			_, result, stopped, _, err := b.ObserveGuardedAt(s.now, epoch, "主控", rows, false, nil, -1)
			if err != nil || stopped {
				t.Fatal(stopped, err)
			}
			return result
		}
		observe()
		rows = append(rows, retryBubble("capture-a-1"), direct("@codex 只交一次"))
		rows[1].OCR = label
		got := observe()
		if len(got) != 1 || got[0].BubbleIndex != 1 {
			t.Fatal(got)
		}
		checkCopyRetry(t, got[0])
		rows[1].ID, rows[1].Fetch = "capture-b-1", retryPNG(t)
		got = observe()
		if len(got) != 2 || got[0].Action != "buffer" || got[0].Inbound.Copies != 2 ||
			got[0].Inbound.CopyWaitMS != 0 || got[1].Action != "buffer" || got[1].BubbleIndex != 2 {
			t.Fatal(got)
		}
		rows[1].ID = "capture-c-1"
		if len(observe()) != 0 || len(s.put) != 1 {
			t.Fatal("repeated frame consumed twice")
		}
		out := b.Flush(s.now.Add(4*time.Second), false)
		if len(out) != 1 || out[0].Body != "只交一次 data/transfer/in/"+got[0].Inbound.Name {
			t.Fatal(out)
		}
	}
}

func TestMediaCopyRetryIdentity(t *testing.T) {
	b := testBridge(t)
	// Direct events always use their exact ID, irrespective of spelling.
	first, next := retryBubble("capture-a-1"), retryBubble("capture-b-1")
	checkCopyRetry(t, b.HandleSelected(epoch, first))
	checkCopyRetry(t, b.HandleSelected(epoch, next))
	peer := next
	peer.Title = "Me"
	checkCopyRetry(t, b.HandleSelected(epoch, peer))
	checkCopyRetry(t, b.HandleSelected(epoch, next))
	// A change of row or OCR creates a distinct first attempt.
	rows := []Event{{Side: "R", Text: "anchor"}}
	b.ObserveSelected(epoch, "主控", rows, false)
	screen := func() {
		t.Helper()
		_, got := b.ObserveSelected(epoch, "主控", rows, false)
		if len(got) != 1 {
			t.Fatal(got)
		}
		checkCopyRetry(t, got[0])
	}
	rows = append(rows, first)
	screen()
	rows[1].OCR = "[图] 002"
	screen()
	rows = []Event{rows[0], {Side: "R", Text: "新位置"}, rows[1]}
	screen()
	rows[2].ID = "capture-new-2"
	_, got := b.ObserveSelected(epoch, "主控", rows, false)
	if len(got) != 1 || got[0].Reason != "not-fetched" || got[0].Inbound.Copies != 2 {
		t.Fatal(got)
	}
}

func TestMediaCopyRetryExpiryAndReset(t *testing.T) {
	for _, cause := range []string{"timeout", "backward", "pause", "mode", "request", "disconnect", "roster", "new"} {
		t.Run(cause, func(t *testing.T) {
			b := testBridge(t)
			e := retryBubble("one")
			checkCopyRetry(t, b.HandleSelected(epoch, e))
			now := epoch
			switch cause {
			case "timeout":
				now = now.Add(time.Minute)
			case "backward":
				now = now.Add(-time.Second)
			case "pause":
				b.PauseCommand([]string{"on"}, "")
				b.PauseCommand([]string{"off"}, "")
			case "mode":
				b.SetMode("manual", 1)
				b.SetMode("auto", 2)
			case "request":
				b.ApplyModeRequest("manual", 1, "")
				b.ApplyModeRequest("auto", 2, "")
			case "disconnect":
				b.SetReady(false)
				b.SetReady(true)
			case "roster":
				if err := b.ReloadControl([]byte(sampleControl)); err != nil {
					t.Fatal(err)
				}
			case "new":
				b = testBridge(t)
			}
			checkCopyRetry(t, b.HandleSelected(now, e))
			if r := b.HandleSelected(now.Add(time.Minute-1), e); r.Reason != "not-fetched" {
				t.Fatal(r)
			}
		})
	}
}

func TestMediaCopyRetryBypass(t *testing.T) {
	b := testBridge(t)
	s := &syntheticIntake{now: epoch}
	b.SetIntake(s)
	e := retryBubble("group")
	e.Title, e.Sender = "项目组（3）", "张三"
	if r := b.Handle(epoch, e); r.Reason != "group-media" {
		t.Fatal(r)
	}
	b.SetMode("manual", 1)
	if r := b.Handle(epoch, retryBubble("paused")); r.Reason != "paused" {
		t.Fatal(r)
	}
	b.SetMode("auto", 2)
	b.SetLegacyMediaRetry(true)
	if r := b.Handle(epoch, retryBubble("old")); r.Action != "reply" || r.Reason != "" || r.Inbound != nil {
		t.Fatal(r)
	}
	b.SetLegacyMediaRetry(false)
	bad := retryBubble("damaged")
	bad.Fetch = &FetchInput{Kind: "image", Data: []byte("\x89PNG\r\n\x1a\nnot a real picture")}
	if r := b.Handle(epoch, bad); r.Action != "reply" || r.Inbound == nil || r.Inbound.Copies != 0 ||
		r.Reason == "" || strings.Contains(r.Reply, "/暂停") {
		t.Fatal(r)
	}
	bad.ID, bad.Fetch = "denied", &FetchInput{Kind: "file", Name: "文件.txt", Fault: "denied"}
	if r := b.Handle(epoch, bad); r.Action != "reply" || r.Reason != "not-fetched" ||
		r.Inbound.Copies != 0 || r.Inbound.Polls != 1 {
		t.Fatal(r)
	}
	if r := b.Handle(epoch, direct("普通文字")); r.Action != "forward" || r.Body != "普通文字" {
		t.Fatal(r)
	}
	if len(s.put) != 0 || s.now != epoch || b.mediaRetry != nil {
		t.Fatal(s, b.mediaRetry)
	}
}
