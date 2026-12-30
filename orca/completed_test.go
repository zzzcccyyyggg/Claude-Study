package orca

import (
	"bytes"
	"strings"
	"testing"
)

func TestCompletedRestoreKeepsPending(t *testing.T) {
	b := New()
	head, err := b.Submit("ws01", "ext-codex", "codex", "下一问")
	if err != nil {
		t.Fatal(err)
	}
	a, err := b.RestoreCompleted("ws01", "ext-codex", "codex", "上一问答复")
	if err != nil || a.RequestID == head.ID || a.Session != head.Session || a.Kind != "answer" {
		t.Fatal(a, err)
	}
	c, err := b.RestoreCompleted("ws01", "other", "codex", "另一条答复")
	if err != nil || a.Session == c.Session || a.ID == c.ID {
		t.Fatal(c, err)
	}
	raw, err := b.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	g, err := Restore(raw)
	if err != nil {
		t.Fatal(err)
	}
	if next, ok := g.Peek(); !ok || next != a || g.Ack(c.ID) || !g.Ack(a.ID) || g.Ack(a.ID) {
		t.Fatal(next)
	}
	if next, ok := g.Peek(); !ok || next != c || !g.Ack(c.ID) {
		t.Fatal(next)
	}
	if _, ok := g.Peek(); ok {
		t.Fatal("extra reply")
	}
	if _, ok := g.Progress(a.RequestID); ok {
		t.Fatal("replayed the previous request")
	}
	if p := g.Pending(); len(p) != 1 || p[0] != head {
		t.Fatal(p)
	}
}

func TestCompletedRestoreRejected(t *testing.T) {
	b := New()
	if err := b.SetAvailable("stopped", false); err != nil {
		t.Fatal(err)
	}
	before, _ := b.Snapshot()
	for _, v := range [][4]string{
		{"ws01", "", "claude", "body"}, {"ws01", "peer", "", "body"}, {"", "peer", "claude", "body"},
		{"ws01", "peer", "claude", " "}, {"ws01", "peer", "claude", "x\x00x"},
		{"ws01", "peer", "claude", strings.Repeat("z", textLimit+1)}, {"stopped", "peer", "claude", "body"},
	} {
		if _, err := b.RestoreCompleted(v[0], v[1], v[2], v[3]); err == nil {
			t.Fatal("accepted invalid reply")
		}
	}
	after, _ := b.Snapshot()
	if !bytes.Equal(before, after) {
		t.Fatal("rejected reply allocated a session or sequence")
	}
}

func TestCompletedRestoreUncertainNext(t *testing.T) {
	b := New()
	a, err := b.RestoreCompleted("ws01", "ext-codex", "codex", "已完成")
	if err != nil {
		t.Fatal(err)
	}
	head, err := b.Submit("ws01", "ext-codex", "codex", "已开始发送")
	if err != nil || !b.Begin(head.ID) {
		t.Fatal(err)
	}
	raw, err := b.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	g, err := Restore(raw)
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := g.Peek(); !ok || v != a || !g.Ack(a.ID) {
		t.Fatal(v)
	}
	if v, ok := g.Peek(); !ok || v.RequestID != head.ID || v.Kind != "error" || !g.Ack(v.ID) {
		t.Fatal(v)
	}
	if _, ok := g.Peek(); ok || len(g.Pending()) != 0 {
		t.Fatal("retried an uncertain submission")
	}
}
