package orca

import "testing"

func TestDiscardKeepsOtherRequestsRepliesAndDedup(t *testing.T) {
	b := New()
	admit := func(token, peer string) Receipt {
		t.Helper()
		v, err := b.SubmitOnce(token, "area", peer, "codex", "msg "+token)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	a := admit("a", "keep")
	b1 := admit("b", "remove")
	c := admit("c", "keep")
	for _, q := range []Receipt{a, b1, c} {
		if err := b.Complete(q.ID, "answer "+q.ID); err != nil {
			t.Fatal(err)
		}
	}
	d := admit("d", "remove")
	e := admit("e", "remove")
	if !b.Begin(d.ID) || b.Ready(e.ID) {
		t.Fatal("queue admission")
	}
	head, ok := b.Peek()
	if !ok || b.Discard(head.ID) || !b.Discard(b1.ID) || b.Discard(b1.ID) || !b.Discard(d.ID) || !b.Ready(e.ID) || b.Complete(d.ID, "late") == nil {
		t.Fatal("discard")
	}
	raw, err := b.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	b, err = Restore(raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{a.ID, c.ID} {
		r, ok := b.Peek()
		if !ok || r.RequestID != id || !b.Ack(r.ID) {
			t.Fatal(r)
		}
	}
	if _, ok := b.Peek(); ok || !b.Ready(e.ID) {
		t.Fatal("other route changed")
	}
	for token, id := range map[string]string{"b": b1.ID, "d": d.ID} {
		v := admit(token, "remove")
		if !v.Duplicate || v.ID != id {
			t.Fatal(v)
		}
	}
}
