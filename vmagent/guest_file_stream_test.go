package vmagent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type fixtureFileStream struct {
	in               *bytes.Reader
	out              bytes.Buffer
	refused          string
	confirmed, fin   bool
	onEnd, onConfirm func()
}

func newFixtureFile(b []byte) *fixtureFileStream { return &fixtureFileStream{in: bytes.NewReader(b)} }
func (s *fixtureFileStream) Confirm() error {
	if s.confirmed || s.refused != "" {
		return errors.New("duplicate open")
	}
	s.confirmed = true
	if s.onConfirm != nil {
		s.onConfirm()
	}
	return nil
}
func (s *fixtureFileStream) Refuse(message string) error {
	if s.confirmed || s.refused != "" {
		return errors.New("unexpected refusal")
	}
	s.refused = message
	return nil
}
func (s *fixtureFileStream) Read(p []byte) (int, error) {
	if !s.confirmed {
		return 0, errors.New("read before confirm")
	}
	n, e := s.in.Read(p[:min(len(p), 1031)])
	if e == io.EOF && s.onEnd != nil {
		s.onEnd()
	}
	return n, e
}
func (s *fixtureFileStream) Write(p []byte) (int, error) {
	if !s.confirmed || s.fin {
		return 0, errors.New("out of order write")
	}
	return s.out.Write(p)
}
func (s *fixtureFileStream) CloseWrite() error {
	if !s.confirmed || s.fin {
		return errors.New("out of order FIN")
	}
	s.fin = true
	return nil
}
func fixtureBody(payload []byte) []byte {
	sum := sha256.Sum256(payload)
	return append(bytes.Clone(payload), sum[:]...)
}
func noGuestStage(t *testing.T, home string) {
	t.Helper()
	items, e := os.ReadDir(filepath.Join(home, stateDir))
	if e != nil {
		t.Fatal(e)
	}
	for _, st := range items {
		if strings.HasPrefix(st.Name(), "work-") {
			t.Fatalf("staging leak %s", st.Name())
		}
	}
}
func TestGuestFileRoundTrip(t *testing.T) {
	f, home := testArea(t, 0)
	rel := "样例/one.dat"
	name := filepath.Join(home, filepath.FromSlash(rel))
	for i, data := range [][]byte{nil, bytes.Repeat([]byte{0, 3, 255, 59, 216}, 54321)} {
		target := fmt.Sprintf("put.atomic:%d:/home/dev/%s", len(data), rel)
		wire := fixtureBody(data)
		up := newFixtureFile(wire)
		if e := f.ServeGuestFile(t.Context(), target, up); e != nil {
			t.Fatal(e)
		}
		ack := fmt.Sprintf("{\"size\":%d}\n", len(data))
		if len(data) == 0 {
			ack = "{}\n"
		}
		if !up.confirmed || !up.fin || up.out.String() != ack {
			t.Fatal(up.refused, up.out.String())
		}
		got, e := os.ReadFile(name)
		if e != nil || !bytes.Equal(got, data) {
			t.Fatal(len(got), e)
		}
		if runtime.GOOS == "linux" {
			info, e := os.Stat(name)
			if e != nil || info.Mode().Perm() != []os.FileMode{0644, 0600}[i] {
				t.Fatal(info, e)
			}
			if e = os.Chmod(name, 0600); e != nil {
				t.Fatal(e)
			}
		}
		down := newFixtureFile(nil)
		down.onEnd = func() {
			if !down.fin {
				t.Fatal("expected FIN before checking peer EOF")
			}
		}
		if e = f.ServeGuestFile(t.Context(), "get.sized:/home/dev/"+rel, down); e != nil {
			t.Fatal(e)
		}
		if !down.confirmed || !down.fin || !bytes.Equal(down.out.Bytes(), append(binary.BigEndian.AppendUint64(nil, uint64(len(data))), wire...)) {
			t.Fatal(down.refused, down.out.Len())
		}
		noGuestStage(t, home)
	}
}
func TestGuestFileRefusal(t *testing.T) {
	f, home := testArea(t, -1)
	for op, want := range map[string]string{
		"put.atomic:-1:/home/dev/x": "bad size", "put.atomic:00:/home/dev/x": "bad size",
		"put.atomic:+1:/home/dev/x": "bad size", "put.atomic:8589934593:/home/dev/x": "bad size",
		"put.atomic:1:/home/dev/../x": "bad destination", "put.atomic:1:/home/dev/.pc/sync/盖掉之前/a": "bad destination",
		"get.sized:/home/dev/.pc/offline-station/x": "bad source", "get.sized:/home/dev/.wscompute-replay": "bad source",
		"get.sized:/home/dev/不存在": "invalid source file or size", "get.sized:/home/dev/项目": "invalid source file or size",
		"put.atomic:0:/home/dev/项目": "invalid destination file", "unsupported:input": "unknown target",
	} {
		s := newFixtureFile(nil)
		if e := f.ServeGuestFile(t.Context(), op, s); e != nil || s.confirmed || s.fin || s.refused != want || s.out.Len() != 0 {
			t.Fatal(op, s.refused, e)
		}
	}
	dir := filepath.Join(home, stateDir, "盖掉之前")
	if e := os.Mkdir(dir, 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(dir, "a"), []byte("old"), 0600); e != nil {
		t.Fatal(e)
	}
	s := newFixtureFile(nil)
	if e := f.ServeGuestFile(t.Context(), "get.sized:/home/dev/.pc/sync/盖掉之前/a", s); e != nil || !s.fin || !bytes.Equal(s.out.Bytes()[8:], fixtureBody([]byte("old"))) {
		t.Fatal(s.refused, e)
	}
	noGuestStage(t, home)
}

func TestGuestFileAcceptsExactMaximumBeforeStreaming(t *testing.T) {
	f, home := testArea(t, -1)
	ctx, cancel := context.WithCancel(t.Context())
	s := newFixtureFile(nil)
	s.onConfirm = cancel
	// The exact 8 GiB boundary is accepted by the protocol parser. Cancel
	// immediately after confirmation so the test does not allocate or stream
	// an 8 GiB fixture, while still proving that 8 GiB is not rejected as a
	// bad-size request.
	err := f.ServeGuestFile(ctx, "put.atomic:8589934592:/home/dev/max.bin", s)
	if !errors.Is(err, context.Canceled) || !s.confirmed || s.refused != "" || s.fin {
		t.Fatalf("exact maximum was not admitted before streaming: err=%v refused=%q confirmed=%v fin=%v", err, s.refused, s.confirmed, s.fin)
	}
	noGuestStage(t, home)
}
func TestGuestFileRejectInvalidTrailer(t *testing.T) {
	f, home := testArea(t, -1)
	if e := f.store.root.WriteFile("input", []byte("old"), 0600); e != nil {
		t.Fatal(e)
	}
	good := fixtureBody([]byte("data"))
	bad := bytes.Clone(good)
	bad[7] ^= 0xff
	for _, wire := range [][]byte{nil, good[:3], good[:len(good)-1], bad, append(bytes.Clone(good), 0)} {
		s := newFixtureFile(wire)
		e := f.ServeGuestFile(t.Context(), "put.atomic:4:/home/dev/input", s)
		if e == nil || !s.confirmed || s.fin || s.out.Len() != 0 {
			t.Fatal(e, s.out.String())
		}
		got, e := f.store.root.ReadFile("input")
		if e != nil || string(got) != "old" {
			t.Fatal(string(got), e)
		}
		noGuestStage(t, home)
	}
	illegal := newFixtureFile([]byte{1})
	if e := f.ServeGuestFile(t.Context(), "get.sized:/home/dev/input", illegal); e == nil || !illegal.fin {
		t.Fatal("download accepted peer payload")
	}
}
func TestGuestFileConflictsAndCancellation(t *testing.T) {
	f, home := testArea(t, -1)
	set := func(name, text string) {
		t.Helper()
		if e := f.store.root.WriteFile(name, []byte(text), 0600); e != nil {
			t.Fatal(e)
		}
	}
	const upload = "put.atomic:3:/home/dev/target"
	for _, initial := range []bool{false, true} {
		if initial {
			set("target", "old")
		}
		s := newFixtureFile(fixtureBody([]byte("new")))
		s.onEnd = func() { set("target", "concurrent edit") }
		e := f.ServeGuestFile(t.Context(), upload, s)
		if e != nil || !s.fin || s.out.String() != "{\"err\":\"cannot commit file\"}\n" {
			t.Fatal(e, s.out.String())
		}
		if got, e := f.store.root.ReadFile("target"); e != nil || string(got) != "concurrent edit" {
			t.Fatal(string(got), e)
		}
		noGuestStage(t, home)
	}
	c, stop := context.WithCancel(t.Context())
	s := newFixtureFile(fixtureBody([]byte("new")))
	s.onEnd = stop
	if e := f.ServeGuestFile(c, upload, s); !errors.Is(e, context.Canceled) || s.fin {
		t.Fatal(e)
	}
	if got, e := f.store.root.ReadFile("target"); e != nil || string(got) != "concurrent edit" {
		t.Fatal(string(got), e)
	}
	noGuestStage(t, home)
	set("file", "abc")
	get := newFixtureFile(nil)
	get.onConfirm = func() { set("file", "different") }
	if e := f.ServeGuestFile(t.Context(), "get.sized:/home/dev/file", get); e == nil || get.fin || get.out.Len() > 8+3 {
		t.Fatal(e, get.out.Len())
	}
}
