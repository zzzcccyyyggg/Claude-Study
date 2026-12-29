package wxbridge

import (
	"fmt"
	"testing"
	"time"
)

func TestBatchHoldForceAndClock(t *testing.T) {
	b := testBridge(t)
	put := func() {
		t.Helper()
		if r := b.HandleSelected(epoch, fileEvent("a.txt", "sample")); r.Action != "buffer" {
			t.Fatal(r)
		}
	}
	put()
	if got := b.FlushPending(epoch.Add(12*time.Second), false, true); len(got) != 0 {
		t.Fatal(got)
	}
	// Reading the screen took time. Its first visible change was within the window.
	if r := b.HandleSelected(epoch.Add(9*time.Second), direct("@codex 读一下")); r.Action != "buffer" {
		t.Fatal(r)
	}
	if got := b.FlushPending(epoch.Add(59*time.Second), false, true); len(got) != 0 {
		t.Fatal(got)
	}
	got := b.FlushPending(epoch.Add(time.Minute), false, true)
	if len(got) != 1 || got[0].Body != "读一下 data/transfer/in/a.txt" || got[0].Thread != "ext-codex" {
		t.Fatal(got)
	}
	b = testBridge(t)
	put()
	b.SetReady(false)
	if got := b.FlushPending(epoch, true, true); len(got) != 0 {
		t.Fatal(got)
	}
	b.SetReady(true)
	if got := b.FlushPending(epoch, true, true); len(got) != 1 {
		t.Fatal(got)
	}
	put()
	if got := b.FlushPending(epoch.Add(11*time.Second), false, false); len(got) != 1 {
		t.Fatal(got)
	}
}

func TestBatchBlocksOnlyItsOwnModelChange(t *testing.T) {
	b := testBridge(t)
	other := fileEvent("other.txt", "b")
	other.Title = "Me"
	b.HandleSelected(epoch, other)
	r := b.HandleSelected(epoch, direct("/模型 first"))
	if len(r.Before) != 1 || r.Before[0].Peer != "Me" || r.Model != "first" {
		t.Fatal(r)
	}
	b.HandleSelected(epoch, fileEvent("note.txt", "a"))
	b.HandleSelected(epoch, direct("@codex 读一下"))
	b.HandleSelected(epoch, direct("@claude"))
	r = b.HandleSelected(epoch, direct("/模型 second"))
	if len(r.Before) != 1 || r.Before[0].Thread != "ext-codex" || r.Model != "second" {
		t.Fatal(r)
	}
	b.HandleSelected(epoch, fileEvent("same.txt", "c"))
	r = b.HandleSelected(epoch, direct("/模型 third"))
	if len(r.Before) != 1 || r.Before[0].Thread != r.Thread || r.Model != "second" {
		t.Fatal(r)
	}
}

func TestBatchDistinctOwnersAndReauthorization(t *testing.T) {
	b := testBridge(t)
	b.ObserveSelected(epoch, "主控", []Event{direct("锚")}, false)
	b.HandleSelected(epoch, fileEvent("a.txt", "a"))
	other := fileEvent("b.txt", "b")
	other.Title = "Me"
	b.HandleSelected(epoch, other)
	b.HandleSelected(epoch, direct("说明甲"))
	if err := b.ReloadControl([]byte(`{"contacts":[{"name":"Me","agent":"codex"}]}`)); err != nil {
		t.Fatal(err)
	}
	if err := b.ReloadControl([]byte(sampleControl)); err != nil {
		t.Fatal(err)
	}
	how, rr := b.ObserveSelected(epoch, "主控", []Event{direct("锚"), direct("撤权期间")}, false)
	if how != "first" || len(rr) != 0 {
		t.Fatal(how, rr)
	}
	if r := b.HandleSelected(epoch, direct("已恢复")); r.Body != "已恢复" {
		t.Fatal(r)
	}
	r := b.HandleSelected(epoch, direct("/状态"))
	if len(r.Before) != 1 || r.Before[0].Peer != "Me" || r.Before[0].Body != "data/transfer/in/b.txt" {
		t.Fatal(r)
	}
}

func TestBatchScreenTruncatesOnlyCommittedHistory(t *testing.T) {
	b := testBridge(t)
	screen := []Event{direct("锚")}
	b.ObserveSelected(epoch, "主控", screen, false)
	for i := range 70 {
		screen = append(screen, direct(fmt.Sprint(i)))
	}
	how, rr := b.ObserveSelected(epoch, "主控", screen, false)
	if how != "overlap" || len(rr) != 70 || rr[0].Body != "0" || rr[69].Body != "69" {
		t.Fatal(how, len(rr))
	}
	if len(b.admin.screen) != 50 || b.admin.screen[0].text != "20" {
		t.Fatal(b.admin.screen)
	}
	if how, rr := b.ObserveSelected(epoch, "主控", screen, false); how != "overlap" || len(rr) != 0 {
		t.Fatal(how, len(rr))
	}
	screen[0].Side = "?"
	if how, rr := b.ObserveSelected(epoch, "主控", screen, false); how != "invalid" || len(rr) != 0 {
		t.Fatal(how, len(rr))
	}
	if len(b.admin.screen) != 50 || b.admin.screen[0].text != "20" {
		t.Fatal("invalid screen changed baseline")
	}
}

func TestSlotRetentionSeparatesPrivateAndGroup(t *testing.T) {
	for _, group := range []bool{false, true} {
		raw := func(name string, opposite bool) []byte {
			primary, secondary := name, "起始"
			if group {
				primary, secondary = secondary, primary
			}
			private, groups := "", ""
			if opposite || !group {
				private = fmt.Sprintf(`{"name":%q}`, primary)
			}
			if opposite || group {
				groups = fmt.Sprintf(`{"name":%q,"members":["甲"],"self":"助手"}`, secondary)
			}
			return []byte(fmt.Sprintf(`{"contacts":[%s],"groups":[%s]}`, private, groups))
		}
		b, err := NewFromControl(raw("起始", false))
		if err != nil {
			t.Fatal(err)
		}
		for i := range 64 {
			if err := b.ReloadControl(raw(fmt.Sprintf("路由%d", i), true)); err != nil {
				t.Fatal(err)
			}
		}
		slots := &b.privateSlots
		want := "-66"
		if group {
			slots = &b.groupSlots
			want = "-g66"
		}
		if len(slots.ids) != 64 || slots.ids["起始"] != 0 {
			t.Fatal(slots)
		}
		if err := b.ReloadControl(raw("起始", false)); err != nil {
			t.Fatal(err)
		}
		if b.routes[0].suffix != want {
			t.Fatal(b.routes[0].suffix)
		}
	}
}
