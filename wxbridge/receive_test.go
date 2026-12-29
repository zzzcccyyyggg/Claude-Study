package wxbridge

import (
	"bytes"
	"image"
	"image/png"
	"strings"
	"testing"
	"time"
)

type syntheticIntake struct {
	now  time.Time
	put  []string
	code string
}

func (s *syntheticIntake) Configured() bool { return true }
func (s *syntheticIntake) WaitForFile(ms int) time.Time {
	s.now = s.now.Add(time.Duration(ms) * time.Millisecond)
	return s.now
}
func (s *syntheticIntake) PutInbound(peer string, f Attachment) string {
	s.put = append(s.put, peer+"/"+f.Name)
	return s.code
}

func TestInboundFailedUploadDoesNotReserve(t *testing.T) {
	b := testBridge(t)
	s := &syntheticIntake{now: epoch, code: "unreachable"}
	b.SetIntake(s)
	e := direct("")
	e.Fetch = &FetchInput{Kind: "file", Name: "资料.txt", Data: []byte("test")}
	fail := b.Handle(epoch, e)
	if fail.Action != "reply" || fail.Reason != "unreachable" || strings.Contains(fail.Reply, "资料") || len(s.put) != 1 || len(b.Flush(epoch, true)) != 0 {
		t.Fatal(fail, s.put)
	}
	s.code = ""
	e.Fetch.Data = []byte("next")
	r := b.Handle(epoch, e)
	e.Fetch.Data[0] = 'x'
	if r.Action != "buffer" || r.Inbound.Name != "资料.txt" || r.Inbound.Attempts != 1 || len(s.put) != 2 || s.put[1] != s.put[0] {
		t.Fatal(r, s.put)
	}
	got := b.Flush(epoch, true)
	if len(got) != 1 || string(got[0].Attachments[0].Data) != "next" || !got[0].Staged[0] {
		t.Fatal(got)
	}
}

func TestInboundPictureClockAndSequence(t *testing.T) {
	b := testBridge(t)
	s := &syntheticIntake{now: epoch.UTC()}
	b.SetIntake(s)
	e := direct("")
	e.Fetch = &FetchInput{Kind: "file", Name: "失效.txt", Fault: "missing"}
	if r := b.Handle(epoch, e); r.Reason != "not-downloaded" {
		t.Fatal(r)
	}
	e.Fetch = &FetchInput{Kind: "file", Name: "空.txt", Data: []byte{}}
	if r := b.Handle(epoch, e); r.Reason != "empty" {
		t.Fatal(r)
	}
	var out bytes.Buffer
	if err := png.Encode(&out, image.NewRGBA(image.Rect(0, 0, 3, 5))); err != nil {
		t.Fatal(err)
	}
	e.Fetch = &FetchInput{Kind: "image", Name: "ignored.bin", Data: out.Bytes()}
	r := b.Handle(epoch, e)
	name := "img-" + epoch.UTC().Add(20*time.Second).Format("20060102-150405") + "-2.png"
	if r.Action != "buffer" || r.Inbound.Name != name || !r.Inbound.Prepared || r.Inbound.Polls != 0 || len(s.put) != 1 || s.put[0] != "主控/"+name {
		t.Fatal(r, s.put)
	}
	if len(b.Flush(epoch.Add(30*time.Second), false)) != 0 {
		t.Fatal("deadline must follow completion")
	}
	if got := b.Flush(epoch.Add(30*time.Second+1), false); len(got) != 1 || got[0].Body != "@data/transfer/in/"+name {
		t.Fatal(got)
	}
}
