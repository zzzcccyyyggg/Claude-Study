package xfer

import (
	"bytes"
	"encoding/json"
	"io"
	"strconv"
	"strings"
	"testing"
)

func TestNamesAndCommandShapes(t *testing.T) {
	if got := EncodeName("中文 %+/~"); got != "%E4%B8%AD%E6%96%87%20%25%2B%2F~" {
		t.Fatal(got)
	}
	for _, name := range []string{"A+B %-.zip", "a\u00a0b", strings.Repeat("字", 40), "~", "x%2F", "🙂.txt"} {
		if got, err := decodeName(EncodeName(name)); err != "" || got != name {
			t.Fatal(name, got, err)
		}
	}
	if got, err := decodeName("100%xy"); err != "" || got != "100%xy" {
		t.Fatal(got, err)
	}
	for _, name := range []string{"", "..", ".dot", "a.", "a/b", "x\\y", "\x00", " x", "x\u3000", "x\u200dy", "x\u0378", "x\ue000", "a\x7f", strings.Repeat("字", 41), "\xff"} {
		if _, err := decodeName(EncodeName(name)); err != ErrBadName {
			t.Fatalf("%q: %v", name, err)
		}
	}
	if parseRequest("get "+strings.Repeat("a", 596)) == nil {
		t.Fatal("600 bytes")
	}
	for _, cmd := range []string{"", "ls  out", "ls out ", " ls out", "ls\tout", "get x\n", "get a+b", "get 中文", "get a/b", "get a b", "get", "put x y", "sweep 1 2", "ls elsewhere", "other arg", "get " + strings.Repeat("a", 597)} {
		if parseRequest(cmd) != nil {
			t.Fatalf("accepted invalid %q", cmd)
		}
	}
}

func TestBadUploadsAreInvisible(t *testing.T) {
	s := NewServer(nil)
	c := s.Client(permit)
	sha := digest([]byte("abc"))
	cases := []struct {
		cmd string
		err Error
	}{
		{"invalid verb", ErrBadRequest}, {"get %2F", ErrBadName}, {"get %C1%AF", ErrBadName},
		{"put .invalid 3 " + sha, ErrBadName},
		{"put x 0000000000001 " + sha, ErrBadSize},
		{"put x -1 " + sha, ErrBadSize},
		{"put x 26214401 " + sha, ErrTooBig},
		{"put x 3 " + strings.ToUpper(sha), ErrBadHash},
		{"put x 3 short", ErrBadHash},
		{"put x 3 " + digest(nil), ErrBadHash},
		{"put x 4 " + sha, ErrBadSize},
		{"sweep ten", ErrBadRequest},
	}
	for _, test := range cases {
		var wire bytes.Buffer
		s.serve(t.Context(), permit, test.cmd, strings.NewReader("abc"), &wire)
		if bytes.Count(wire.Bytes(), []byte("\n")) != 1 {
			t.Fatal("not a single header")
		}
		if _, _, err := readReply(&wire, false); err != test.err {
			t.Fatalf("%q: %v", test.cmd, err)
		}
		if len(s.in) != 0 {
			t.Fatal("failed upload kept bytes")
		}
	}
	// The original length is a read budget. A trailing byte is not part
	// of the stored file and this invocation accepts no subsequent command.
	in := strings.NewReader("abcX")
	var out bytes.Buffer
	s.serve(t.Context(), permit, "put x 0003 "+sha, in, &out)
	f, err := s.Input("x")
	if err != nil || string(f) != "abc" || in.Len() != 1 {
		t.Fatal(string(f), err, in.Len())
	}
	if result, err := c.Put(t.Context(), "x", f); err != nil || result != "exists-same" {
		t.Fatal(result, err)
	}
	var h map[string]any
	if json.Unmarshal(out.Bytes(), &h) != nil || h["ok"] != true || h["name"] != "x" || h["result"] != "stored" {
		t.Fatal(h)
	}
}

func TestInvalidReply(t *testing.T) {
	valid := `{"ok":true,"size":3,"sha256":"` + digest([]byte("abc")) + `"}` + "\n"
	for _, tc := range []struct {
		wire string
		err  Error
	}{
		{"", ErrUnreachable}, {"noise", ErrUnreachable}, {"\xff", ErrUnreachable},
		{"[]", ErrBadReply}, {`{"ok":1}`, ErrBadReply}, {`{"ok":null}`, ErrBadReply},
		{`{"ok":false,"err":"busy"}`, ErrBusy}, {`{"ok":false,"err":"internal text"}`, ErrBadReply},
		{`{"ok":false,"err":"not-configured"}`, ErrBadReply},
		{`{"ok":true,"size":-1}`, ErrBadReply},
		{valid + "ab", ErrBadReply}, {valid + "abcd", ErrBadReply}, {valid + "xyz", ErrBadReply},
		{strings.Repeat("z", 256<<10), ErrBadReply},
	} {
		if _, data, err := readReply(strings.NewReader(tc.wire), true); err != tc.err || data != nil {
			t.Fatal(err)
		}
	}
	if _, data, err := readReply(strings.NewReader(valid+"abc"), true); err != nil || string(data) != "abc" {
		t.Fatal(data, err)
	}
}

type meter struct {
	bytes.Buffer
	peakRead, peakWrite int
	reads, writes       int
}

func (m *meter) Read(p []byte) (int, error) {
	m.reads++
	m.peakRead = max(m.peakRead, len(p))
	return m.Buffer.Read(p)
}
func (m *meter) Write(p []byte) (int, error) {
	m.writes++
	m.peakWrite = max(m.peakWrite, len(p))
	return m.Buffer.Write(p)
}

func TestFramingAndChunks(t *testing.T) {
	s := NewServer(nil)
	payload := bytes.Repeat([]byte{0, 1, '\n'}, ChunkSize+1)
	var in, out meter
	in.Buffer.Write(payload)
	cmd := "put item " + strconv.Itoa(len(payload)) + " " + digest(payload)
	s.serve(t.Context(), permit, cmd, &in, io.Discard)
	if in.reads != 4 || in.peakRead != ChunkSize {
		t.Fatal(in.reads, in.peakRead)
	}
	if err := s.Publish("item", payload); err != nil {
		t.Fatal(err)
	}
	s.serve(t.Context(), permit, "get item", nil, &out)
	if out.writes != 5 || out.peakWrite != ChunkSize {
		t.Fatal(out.writes, out.peakWrite)
	}
	_, received, err := readReply(&out, true)
	if err != nil || !bytes.Equal(received, payload) {
		t.Fatal(err, len(received))
	}
}
