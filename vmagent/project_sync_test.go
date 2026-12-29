package vmagent

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"testing"
	"wscompute/vmproto"
)

func file(p, s string) entry {
	return entry{Path: p, Kind: "file", Hash: fmt.Sprintf("%x", sha256.Sum256([]byte(s))), Size: int64(len(s))}
}
func step(t *testing.T, m *MemoryProjects, q request, wantErr bool) result {
	t.Helper()
	q.Project = "project"
	q.ID = strings.Repeat("0", 32)
	r, err := m.Apply(q)
	if (err != nil) != wantErr {
		t.Fatalf("%s, error=%v wantErr=%v", q.Op, err, wantErr)
	}
	return r
}
func TestCommitRollbackAndReuse(t *testing.T) {
	var mem MemoryProjects
	apply := func(op string) result { return step(t, &mem, request{Op: op}, false) }
	f := file("a", "abc")
	apply("begin")
	step(t, &mem, request{Op: "manifest", Entries: []entry{f, file("copy", "abc")}}, false)
	plan := apply("plan")
	if !plan.Done || len(plan.Items) != 1 || plan.Items[0].Value != f.Hash {
		t.Fatal(plan)
	}
	step(t, &mem, request{Op: "commit"}, true)
	step(t, &mem, request{Op: "blob", Hash: f.Hash, Data: []byte("a")}, false)
	step(t, &mem, request{Op: "blob", Hash: f.Hash, Data: []byte("bc"), Offset: 2, Final: true}, true)
	step(t, &mem, request{Op: "blob", Hash: f.Hash, Data: []byte("bc"), Offset: 1, Final: true}, false)
	if _, yes := mem.Read("project", "a"); yes {
		t.Fatal("published before commit")
	}
	apply("commit")
	b, ok := mem.Read("project", "copy")
	if !ok || string(b) != "abc" {
		t.Fatal(string(b))
	}
	b[0] = 'x'
	apply("begin")
	step(t, &mem, request{Op: "manifest", Entries: []entry{file("b", "abc")}}, false)
	plan = apply("plan")
	if len(plan.Items) != 2 || plan.Items[0].Kind != "delete" || plan.Items[1].Kind != "delete" {
		t.Fatal(plan)
	}
	apply("abort")
	b, ok = mem.Read("project", "copy")
	if !ok || string(b) != "abc" {
		t.Fatal("lost old data")
	}
	apply("begin")
	bad := file("a", "new")
	step(t, &mem, request{Op: "manifest", Entries: []entry{bad}}, false)
	apply("plan")
	step(t, &mem, request{Op: "blob", Hash: bad.Hash, Data: []byte("err"), Final: true}, true)
	step(t, &mem, request{Op: "commit"}, true)
	apply("abort")
	if b, _ = mem.Read("project", "a"); string(b) != "abc" {
		t.Fatal("failed upload replaced data")
	}
	apply("begin")
	apply("plan")
	apply("commit")
	if _, ok = mem.Read("project", "copy"); ok {
		t.Fatal("deletion did not commit")
	}
}
func TestRejectInvalidManifest(t *testing.T) {
	var mem MemoryProjects
	q := request{Op: "plan", Project: "p", ID: strings.Repeat("1", 32)}
	if _, err := mem.Apply(q); !errors.Is(err, ErrExpired) {
		t.Fatal(err)
	}
	step(t, &mem, request{Op: "begin"}, false)
	f := file("a", "abc")
	step(t, &mem, request{Op: "manifest", Entries: []entry{f, f}}, true)
	step(t, &mem, request{Op: "manifest", Offset: 1, Entries: []entry{f}}, true)
	step(t, &mem, request{Op: "manifest", Entries: []entry{file("missing/a", "x")}}, false)
	step(t, &mem, request{Op: "plan"}, true)
	step(t, &mem, request{Op: "abort"}, false)
	step(t, &mem, request{Op: "begin"}, false)
	same := f
	same.Path = "b"
	same.Size = 123
	step(t, &mem, request{Op: "manifest", Entries: []entry{f, same}}, false)
	step(t, &mem, request{Op: "plan"}, true)
}
func TestPaginationAndModifiedContent(t *testing.T) {
	tx := projectTransaction{old: manifest{"old": file("old", "before")}, observed: manifest{"old": file("old", "manual change")}, entries: manifest{}}
	for i := 0; i < 25; i++ {
		p := fmt.Sprint(i)
		tx.entries[p] = file(p, p)
	}
	a, e := tx.page(0)
	if e != nil || a.Next != vmproto.MaxSyncPage || a.Done || a.Items[0].Kind != "delete" || a.Items[1].Kind != "backup" {
		t.Fatal(a, e)
	}
	b, e := tx.page(a.Next)
	if e != nil || b.Next != 27 || !b.Done || len(b.Items) != 3 {
		t.Fatal(b, e)
	}
	if _, e = tx.page(28); e == nil {
		t.Fatal("offset")
	}
}
