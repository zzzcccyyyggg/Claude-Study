package orca

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestOutputDeadlineAndBaseline(t *testing.T) {
	var p OutputPoller
	now := time.Unix(0, 0)
	file := FileMeta{"first.txt", 1, 1}
	list := []FileMeta{file}
	if !p.Due(now) {
		t.Fatal("initial poll skipped")
	}
	for i, wait := range []int{10, 30, 60, 120, 300, 300} {
		code := "busy"
		if i > 1 {
			code = "timeout"
		}
		r := p.Poll(now, list, code)
		if !r.Polled || r.Report != (i == 0 || i == 2) || r.Baseline || r.Failures != i+1 || r.Next.Sub(now) != time.Duration(wait)*time.Second {
			t.Fatal(i, r)
		}
		now = r.Next
		early := now.Add(-time.Nanosecond)
		if p.Due(early) || p.Poll(early, nil, "").Polled || !p.Due(now) {
			t.Fatal("deadline")
		}
	}
	r := p.Poll(now, list, "not-configured")
	if r.Report || r.Baseline || r.Failures != 6 || r.Next.Sub(now) != 10*time.Second {
		t.Fatal(r)
	}
	r = p.Poll(r.Next, list, "")
	if !r.Baseline || r.Failures != 0 || len(r.Ready) != 0 {
		t.Fatal(r)
	}
	if _, err := p.Finish(file, []byte("A"), ""); err != ErrNotReady {
		t.Fatal(err)
	}
	r = p.Poll(r.Next, list, "timeout")
	if !r.Report || r.Failures != 1 {
		t.Fatal(r)
	}
	more := append(list, FileMeta{"new.txt", 1, 2})
	r = p.Poll(r.Next, more, "")
	if r.Baseline || len(r.Ready) > 0 {
		t.Fatal(r)
	}
	r = p.Poll(r.Next, nil, "busy")
	r = p.Poll(r.Next, more, "")
	if len(r.Ready) != 1 || r.Ready[0] != more[1] {
		t.Fatal(r)
	}
}

func TestOutputFetchAndContent(t *testing.T) {
	var p OutputPoller
	r := p.Poll(time.Unix(0, 0), nil, "")
	file := FileMeta{"test.txt", 1, 1}
	poll := func(want int) {
		t.Helper()
		r = p.Poll(r.Next, []FileMeta{file}, "")
		if len(r.Ready) != want {
			t.Fatalf("ready=%v want %d", r.Ready, want)
		}
	}
	finish := func(code, data, want string, tries int) {
		t.Helper()
		got, e := p.Finish(file, []byte(data), code)
		if e != nil || got != (OutputResult{want, tries}) {
			t.Fatal(got, e)
		}
		if p.Skip(file) != ErrNotReady {
			t.Fatal("accepted a second completion")
		}
	}
	poll(0)
	poll(1)
	finish("busy", "", "retry", 1)
	file.ModifiedNS++
	poll(0)
	poll(1)
	finish("timeout", "", "retry", 2)
	poll(1)
	finish("timeout", "", "failed", 3)
	poll(0)
	for _, code := range []string{"too-big", "not-found"} {
		file.ModifiedNS++
		poll(0)
		poll(1)
		finish(code, "", "failed", 1)
		poll(0)
	}
	file.ModifiedNS++
	poll(0)
	poll(1)
	if _, e := p.Finish(file, nil, ""); e != ErrInvalid {
		t.Fatal(e)
	}
	finish("", "A", "new", 0)
	file.ModifiedNS++
	poll(0)
	poll(1)
	finish("", "A", "duplicate", 0)
	file.ModifiedNS++
	poll(0)
	poll(1)
	finish("", "B", "new", 0)
	file.Name = "different.txt"
	poll(0)
	poll(1)
	finish("", "A", "new", 0)
	file.ModifiedNS++
	if err := p.Remember(file, []byte("Z")); err != nil {
		t.Fatal(err)
	}
	poll(0)
	file.ModifiedNS++
	poll(0)
	poll(1)
	finish("", "Z", "duplicate", 0)
}

func TestOutputOrderingAndLimits(t *testing.T) {
	var p OutputPoller
	r := p.Poll(time.Time{}, nil, "")
	items := []FileMeta{{"z", 0, 8}, {"a", 0, 1}, {"b", 0, 1}, {"d", 0, 1}, {"c", 0, 1}, {"e", 0, 1}, {"same", 0, 0}, {"same", 0, 1}}
	for _, name := range []string{".hidden", "../file", "a/b", "a\\b", "name\n", strings.Repeat("a", 201)} {
		f := FileMeta{name, 0, 0}
		if p.Remember(f, nil) != ErrInvalid {
			t.Fatal(name)
		}
		items = append(items, f)
	}
	r = p.Poll(r.Next, items, "")
	r = p.Poll(r.Next, items, "")
	if len(r.Ready) != 5 {
		t.Fatal(r)
	}
	for i, f := range r.Ready {
		if f.Name != string("abcde"[i]) || p.Skip(f) != nil {
			t.Fatal(f)
		}
	}
	r = p.Poll(r.Next, items, "")
	if len(r.Ready) != 1 || r.Ready[0].Name != "z" {
		t.Fatal(r)
	}
	for i := 0; i < historyLimit; i++ {
		if err := p.Remember(FileMeta{Name: fmt.Sprint(i)}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if len(p.ledger) != historyLimit || p.known(items[1]) {
		t.Fatal("entry eviction failed")
	}
	r = p.Poll(r.Next, items[1:2], "")
	if len(r.Ready) != 0 {
		t.Fatal("eviction skipped stability check")
	}
	r = p.Poll(r.Next, items[1:2], "")
	if len(r.Ready) != 1 {
		t.Fatal(r)
	}
}
