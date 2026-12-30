package wxbridge

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestInboundReceiveSnapshot(t *testing.T) {
	base := InboundRead{Home: "/mock/home/", Path: "/mock/home/in/../稿件.txt", Resolved: "/mock/home/稿件.txt", Data: []byte("abc")}
	for _, tc := range []struct {
		path, resolved, reason string
	}{
		{base.Path, base.Resolved, ""},
		{"/mock/home//./稿件.txt", base.Resolved, ""},
		{"///mock/home/稿件.txt", base.Resolved, ""},
		{"//mock/home/稿件.txt", base.Resolved, "not-fetched"},
		{"稿件.txt", base.Resolved, "not-fetched"},
		{"/mock/home/link.txt", base.Resolved, "not-fetched"},
		{"/mock/home2/稿件.txt", "/mock/home2/稿件.txt", "not-fetched"},
		{"/mock/home/../稿件.txt", "/mock/稿件.txt", "not-fetched"},
		{"/mock/home", "/mock/home", "not-fetched"},
		{"/mock/home/a\x00.txt", "/mock/home/a\x00.txt", "not-fetched"},
		{"/mock/home/a:b.txt", "/mock/home/a:b.txt", "not-fetched"},
	} {
		f := base
		f.Path, f.Resolved = tc.path, tc.resolved
		in, err := f.Snapshot()
		if err != nil {
			t.Fatal(err)
		}
		got, err := Fetch(in, true)
		if err != nil || got.Reason != tc.reason || got.Polls != 1 {
			t.Fatal(tc, got, err)
		}
		if tc.reason == "" {
			if in.Name != "稿件.txt" || !bytes.Equal(in.Data, base.Data) {
				t.Fatal(in)
			}
			in.Data[0] = 'Z'
			if string(base.Data) != "abc" || string(got.Attachment.Data) != "abc" {
				t.Fatal("mutable observation")
			}
		} else if in.Name != "" || in.Data != nil || strings.Contains(got.Text, "稿件") {
			t.Fatal("refused snapshot disclosed metadata")
		}
	}
}

func TestInboundReceiveReadFailures(t *testing.T) {
	f := InboundRead{Path: "/mock/item.txt", Home: "/mock", Resolved: "/mock/item.txt"}
	for _, fault := range []string{"", "missing", "denied", "not-regular", "stat", "read", "close"} {
		f.Fault = fault
		in, err := f.Snapshot()
		switch fault {
		case "stat", "read", "close":
			if !errors.Is(err, ErrInboundIO) || in.Name != "" || in.Data != nil {
				t.Fatal(fault, in, err)
			}
		case "":
			if err != nil || in.Data == nil || len(in.Data) != 0 {
				t.Fatal("opened empty file treated as absent")
			}
		default:
			if err != nil || in.Fault != fault || in.Name != "" || in.Data != nil {
				t.Fatal(fault, in, err)
			}
		}
	}
	f.Fault = "unrecognized"
	if _, err := f.Snapshot(); err == nil {
		t.Fatal("invalid observation")
	}
	f.Fault = ""
	const limit = 20 << 20
	f.Size = limit + 1
	if in, err := f.Snapshot(); err != nil || in.Fault != "too-big" {
		t.Fatal("initial size ignored")
	}
	f.Size = 1
	f.Data = make([]byte, limit+1)
	if in, err := f.Snapshot(); err != nil || in.Fault != "too-big" || in.Data != nil {
		t.Fatal("growth during read")
	}
	f.Data = f.Data[:limit]
	if in, err := f.Snapshot(); err != nil || len(in.Data) != limit || in.Fault != "" {
		t.Fatal("exact limit refused")
	}
}

type inboundTimedIntake struct {
	now   time.Time
	delay time.Duration
	tries []string
	codes []string
	off   bool
}

func (s *inboundTimedIntake) Configured() bool { return !s.off }
func (s *inboundTimedIntake) WaitForFile(ms int) time.Time {
	s.now = s.now.Add(time.Duration(ms) * time.Millisecond)
	return s.now
}
func (s *inboundTimedIntake) PutInbound(peer string, a Attachment) string {
	s.now = s.now.Add(s.delay)
	s.tries = append(s.tries, peer+"/"+a.Name)
	if len(s.codes) == 0 {
		return ""
	}
	code := s.codes[0]
	s.codes = s.codes[1:]
	return code
}

func TestInboundReceiveCompletionClock(t *testing.T) {
	b := testBridge(t)
	s := &inboundTimedIntake{now: epoch, delay: 4 * time.Second, codes: []string{"exists-different", "exists-different"}}
	b.SetIntake(s)
	e := direct("")
	e.Fetch = &FetchInput{Kind: "file", Name: "微信 资料.汇总.TXT", Data: []byte("mock"), ReadyMS: 1500}
	got := b.Handle(epoch, e)
	if got.Action != "buffer" || got.Inbound.ElapsedMS != 2000 || got.Inbound.Attempts != 3 ||
		!slices.Equal(s.tries, []string{"主控/资料.汇总.txt", "主控/资料.汇总-2.txt", "主控/资料.汇总-3.txt"}) {
		t.Fatal(got, s.tries)
	}
	if s.now != epoch.Add(14*time.Second) || len(b.Flush(s.now.Add(10*time.Second), false)) != 0 {
		t.Fatal("caption window began too early")
	}
	row := b.Flush(s.now.Add(10*time.Second+1), false)
	if len(row) != 1 || row[0].Body != "@data/transfer/in/资料.汇总-3.txt" || !row[0].Staged[0] {
		t.Fatal(row)
	}
}

func TestInboundReceiveChannelStates(t *testing.T) {
	b := testBridge(t)
	e := direct("")
	e.Fetch = &FetchInput{Kind: "file", Name: "记录.txt", Data: []byte("hello"), ReadyMS: 20000}
	r := b.Handle(epoch, e)
	if r.Reason != "not-configured" || r.Reply != "收到了图片或文件，但这个微信桥没有接上文件通道，没有转过去" || r.Inbound.Polls != 0 {
		t.Fatal(r)
	}
	s := &inboundTimedIntake{now: epoch, off: true}
	b.SetIntake(s)
	r = b.Handle(epoch, e)
	if r.Reason != "not-configured" || r.Reply != InboundError("not-configured") || s.now != epoch || r.Inbound.Polls != 0 {
		t.Fatal(r)
	}
	s.off = false
	s.codes = []string{"exists-different", "not-configured"}
	r = b.Handle(epoch, e)
	if r.Action != "reply" || r.Reason != "not-configured" || r.Inbound.Attempts != 2 || r.Inbound.Name != "" ||
		r.Inbound.Polls != 21 || len(b.Flush(s.now, true)) != 0 || b.serial != 1 {
		t.Fatal(r)
	}
}

func TestInboundReceiveConflictAndBatch(t *testing.T) {
	b := testBridge(t)
	s := &inboundTimedIntake{now: epoch}
	b.SetIntake(s)
	e := direct("")
	e.Fetch = &FetchInput{Kind: "file", Name: "a.txt", Data: []byte("a")}
	if r := b.Handle(epoch, e); r.Action != "buffer" {
		t.Fatal(r)
	}
	first, _ := b.ExportBatch("主控", false)
	for range 9 {
		s.codes = append(s.codes, "exists-different")
	}
	e.Fetch.Name = "b.txt"
	r := b.Handle(epoch, e)
	if r.Reason != "name-taken" || r.Inbound.Attempts != 9 || s.tries[9] != "主控/b-9.txt" {
		t.Fatal(r, s.tries)
	}
	next, _ := b.ExportBatch("主控", false)
	if !bytes.Equal(first, next) {
		t.Fatal("failed upload changed an earlier batch")
	}
	for range 4 {
		if r = b.Handle(epoch, e); r.Action != "buffer" || len(r.Before) != 0 {
			t.Fatal(r)
		}
	}
	r = b.Handle(epoch, e)
	if len(r.Before) != 1 || len(r.Before[0].Attachments) != 5 || len(b.Flush(epoch, true)) != 1 {
		t.Fatal("sixth file did not begin a second batch")
	}
}
