package vmagent

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"io/fs"
	"net"
	"os"
	"strings"
	"testing"
	"time"
	"wscompute/mux"
	"wscompute/station"
	"wscompute/vmproto"
)

type filePipe struct {
	context.Context
	*FolderService
	local, guest *mux.Session
}

func newFilePipe(t *testing.T, quota int64) *filePipe {
	t.Helper()
	area, _ := testArea(t, quota)
	f, e := OpenFolderService(area)
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	a, b := net.Pipe()
	p := &filePipe{ctx, f, mux.New(a, mux.Config{Initiator: true}), mux.New(b, mux.Config{})}
	t.Cleanup(func() { cancel(); p.local.Close(); p.guest.Close(); f.Close() })
	return p
}

func (p *filePipe) serve(handle func(*mux.Stream) error) <-chan error {
	done := make(chan error, 1)
	go func() {
		s, e := p.guest.Accept(p.Context)
		if e == nil {
			e = handle(s)
			s.Close()
		}
		done <- e
	}()
	return done
}
func (p *filePipe) wait(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case e := <-done:
		return e
	case <-p.Done():
		t.Fatal("file stream did not finish", p.Err())
		return p.Err()
	}
}
func TestStationFileRoundTrip(t *testing.T) {
	data := bytes.Repeat([]byte("内容\x00\xff"), 108123)
	p := newFilePipe(t, int64(len(data)))
	remote, _ := testArea(t, -1)
	serve := func(s *mux.Stream) error { return remote.ServeGuestFile(p.Context, s.Target(), s) }
	q := station.VMFileRequest{Guest: "/home/dev/目录/例子.bin", Path: "素材/输入.dat"}
	get := station.VMFileRequest{Guest: q.Guest}
	for _, content := range [][]byte{nil, data} {
		if e := p.desktop.WriteFile(q.Path, content, 0600); e != nil {
			t.Fatal(e)
		}
		done := p.serve(serve)
		sent, e := p.CopyStream(p.Context, p.local, true, q)
		if se := p.wait(t, done); e != nil || se != nil || sent.Bytes != int64(len(content)) || sent.Path != q.Guest || sent.Renamed {
			t.Fatal(sent, e, se)
		}
		got, e := remote.store.root.ReadFile("目录/例子.bin")
		if e != nil || !bytes.Equal(got, content) {
			t.Fatal(e, len(got))
		}
		if _, e = p.store.root.Lstat("目录/例子.bin"); !os.IsNotExist(e) {
			t.Fatal("guest data written in station tree", e)
		}
		done = p.serve(serve)
		rx, e := p.CopyStream(p.Context, p.local, false, get)
		if se := p.wait(t, done); e != nil || se != nil || rx.Bytes != sent.Bytes || rx.Renamed != (len(content) > 0) || !strings.HasPrefix(rx.Path, "成果/例子") {
			t.Fatal(rx, e, se)
		}
		got, e = p.desktop.ReadFile(rx.Path)
		if e != nil || !bytes.Equal(got, content) {
			t.Fatal(e, len(got))
		}
	}
	done := p.serve(serve)
	_, e := p.CopyStream(p.Context, p.local, false, get)
	p.wait(t, done)
	var ve *vmproto.Error
	if !errors.As(e, &ve) || ve.Code != "space" || p.AddedBytes() != int64(len(data)) {
		t.Fatal(e, p.AddedBytes())
	}
	done = p.serve(serve)
	_, e = p.CopyStream(p.Context, p.local, false, station.VMFileRequest{Guest: "/home/dev/missing"})
	if se := p.wait(t, done); se != nil || !errors.As(e, &ve) || ve.Code != "copy" {
		t.Fatal(e, se)
	}
	if got, e := p.desktop.ReadFile("成果/例子.bin"); e != nil || len(got) != 0 {
		t.Fatal(e, len(got))
	}
}

func TestStationFileCopyStreamNormalizesNilContext(t *testing.T) {
	p := newFilePipe(t, -1)
	remote, _ := testArea(t, -1)
	q := station.VMFileRequest{Path: "素材/test", Guest: "/home/dev/test"}
	if e := p.desktop.WriteFile(q.Path, []byte("nil-context"), 0600); e != nil {
		t.Fatal(e)
	}
	done := p.serve(func(s *mux.Stream) error {
		return remote.ServeGuestFile(p.Context, s.Target(), s)
	})
	got, e := p.CopyStream(nil, p.local, true, q)
	if se := p.wait(t, done); e != nil || se != nil || got.Path != q.Guest || got.Bytes != int64(len("nil-context")) {
		t.Fatalf("nil context stream=%+v err=%v serve=%v", got, e, se)
	}
}
func TestStationFileInvalidDownloads(t *testing.T) {
	p := newFilePipe(t, -1)
	q := station.VMFileRequest{Guest: "/home/dev/CON.txt"}
	head := func(n uint64) []byte { return binary.BigEndian.AppendUint64(nil, n) }
	good := append(head(3), fixtureBody([]byte("abc"))...)
	bad := bytes.Clone(good)
	bad[8] ^= 1
	for _, tc := range []struct {
		buf  []byte
		code string
	}{
		{good[:7], ""}, {good[:9], ""}, {good[:len(good)-1], ""}, {bad, "checksum"}, {append(bytes.Clone(good), 0), "checksum"},
		{head(^uint64(0)), "size"}, {head(station.MaxVMFileBytes + 1), "size"}, {head(station.ConfirmFileBytes + 1), "confirm"}, {good, "ok"},
	} {
		done := p.serve(func(s *mux.Stream) error {
			if s.Target() != "get.sized:"+q.Guest {
				return errors.New("unexpected target")
			}
			if e := s.Confirm(); e != nil {
				return e
			}
			if !cleanStreamEnd(s) {
				return errors.New("expected initial FIN")
			}
			if e := sendFileBytes(s, tc.buf); e != nil {
				return e
			}
			return s.CloseWrite()
		})
		got, e := p.CopyStream(p.Context, p.local, false, q)
		se := p.wait(t, done)
		entries, err := fs.ReadDir(p.desktop.FS(), "成果")
		if err != nil {
			t.Fatal(err)
		}
		if tc.code == "ok" {
			if e != nil || se != nil || !got.Renamed || got.Path != "成果/_CON.txt" || len(entries) != 1 || p.AddedBytes() != 3 {
				t.Fatal(got, e, se, entries)
			}
			continue
		}
		var v *vmproto.Error
		if e == nil || tc.code != "" && (!errors.As(e, &v) || v.Code != tc.code) || len(entries) != 0 || p.AddedBytes() != 0 {
			t.Fatal(tc.code, e, entries, se)
		}
	}
}
func TestStationFilePutAck(t *testing.T) {
	p := newFilePipe(t, -1)
	q := station.VMFileRequest{Path: "素材/test", Guest: "/home/dev/test"}
	if e := p.desktop.WriteFile(q.Path, []byte("abc"), 0600); e != nil {
		t.Fatal(e)
	}
	const ok = "{\"size\":3}\n"
	for _, ack := range []string{"", "{}", " {\"size\":3}", ok + "{}", "{\"size\":3,\"err\":\"no\"}", ok + strings.Repeat(" ", 4097-len(ok)), ok + strings.Repeat(" ", 4096-len(ok)), ok} {
		done := p.serve(func(s *mux.Stream) error {
			if s.Target() != "put.atomic:3:"+q.Guest {
				return errors.New("unexpected target")
			}
			if e := s.Confirm(); e != nil {
				return e
			}
			b, e := io.ReadAll(s)
			if e != nil || !bytes.Equal(b, fixtureBody([]byte("abc"))) {
				return errors.New("bad upload body")
			}
			if e = sendFileBytes(s, []byte(ack)); e != nil {
				return e
			}
			return s.CloseWrite()
		})
		_, e := p.CopyStream(p.Context, p.local, true, q)
		se := p.wait(t, done)
		pass := ack == ok || len(ack) == 4096
		if (e == nil) != pass || pass && se != nil {
			t.Fatal(len(ack), e, se)
		}
	}
}
func TestStationFileCancelledOrChanged(t *testing.T) {
	p := newFilePipe(t, -1)
	ctx, cancel := context.WithCancel(p.Context)
	defer cancel()
	q := station.VMFileRequest{Guest: "/home/dev/test"}
	done := p.serve(func(s *mux.Stream) error {
		if e := s.Confirm(); e != nil {
			return e
		}
		if !cleanStreamEnd(s) {
			return errors.New("expected download FIN")
		}
		if e := sendFileBytes(s, binary.BigEndian.AppendUint64(nil, 100)); e != nil {
			return e
		}
		cancel()
		return nil
	})
	_, e := p.CopyStream(ctx, p.local, false, q)
	if se := p.wait(t, done); !errors.Is(e, context.Canceled) || se != nil {
		t.Fatal(e, se)
	}
	if items, e := fs.ReadDir(p.desktop.FS(), "成果"); e != nil || len(items) != 0 || p.AddedBytes() != 0 {
		t.Fatal(items, e)
	}
	q.Path = "素材/original"
	if e = p.desktop.WriteFile(q.Path, []byte("original"), 0600); e != nil {
		t.Fatal(e)
	}
	done = p.serve(func(s *mux.Stream) error {
		if e := p.desktop.WriteFile(q.Path, []byte("longer file"), 0600); e != nil {
			return e
		}
		if e := s.Confirm(); e != nil {
			return e
		}
		got, e := io.ReadAll(s)
		if e == nil || len(got) > 8 {
			return errors.New("changed upload got valid trailer")
		}
		return nil
	})
	_, e = p.CopyStream(p.Context, p.local, true, q)
	if se := p.wait(t, done); !errors.Is(e, errFolderChanged) || se != nil {
		t.Fatal(e, se)
	}
}
