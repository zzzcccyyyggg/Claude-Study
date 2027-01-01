package main

import (
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmproto"
)

func TestBuildLocalSyncProjectFiltersPrivateTrees(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "main.txt"), []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".git", "HEAD"), []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, ".ssh"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".ssh", "id"), []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "empty"), 0700); err != nil {
		t.Fatal(err)
	}
	src, err := buildLocalSyncProject(root, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(src.entries) != 2 || len(src.blobs) != 1 || src.bytes != 5 {
		t.Fatalf("entries=%#v blobs=%d bytes=%d", src.entries, len(src.blobs), src.bytes)
	}
	for _, e := range src.entries {
		if e.Path == ".git/HEAD" || e.Path == ".ssh/id" {
			t.Fatalf("private path leaked: %#v", e)
		}
	}
	if _, err := buildLocalSyncProject(filepath.Join(root, "main.txt"), false); err == nil {
		t.Fatal("accepted a file as project root")
	}
}

func TestBuildLocalSyncProjectRejectsSymlink(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "target")
	link := filepath.Join(root, "link")
	if err := os.WriteFile(target, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, err := buildLocalSyncProject(root, false); err == nil {
		t.Fatal("accepted a project symlink")
	}
}

func TestRunSyncSmallFileTransaction(t *testing.T) {
	root := t.TempDir()
	data := []byte("sync me")
	if err := os.WriteFile(filepath.Join(root, "a.txt"), data, 0600); err != nil {
		t.Fatal(err)
	}
	src, err := buildLocalSyncProject(root, false)
	if err != nil {
		t.Fatal(err)
	}
	var needed string
	for h := range src.blobs {
		needed = h
	}
	a, b := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer b.Close()
		if !answerSyncStatus(b) {
			return
		}
		for {
			m, err := proto.ReadMsg(b)
			if err != nil {
				return
			}
			var q vmproto.ProjectSyncRequest
			if m.T != "sync.project" || m.Decode(&q) != nil {
				return
			}
			var out vmproto.ProjectSyncResult
			switch q.Op {
			case "begin", "manifest", "abort":
			case "plan":
				out.Items = []vmproto.ProjectSyncItem{{Kind: "need", Value: needed}}
				out.Next, out.Done = 1, true
			case "blob":
				if q.Hash != needed || string(q.Data) != string(data) || !q.Final {
					return
				}
			case "commit":
				out.Done = true
			default:
				return
			}
			r, _ := proto.NewMsg("reply", m.ID, out)
			if proto.WriteMsg(b, r) != nil || q.Op == "commit" {
				return
			}
		}
	}()
	r := syncTestRoute(1)
	c := &client{conn: a, route: r.path(r.target)}
	if err := r.runSyncAt(c, []string{root}, true, syncStorage{root: t.TempDir(), slot: 1}); err != nil {
		t.Fatal(err)
	}
	c.close()
	<-done
}

func TestUploadSyncLargeUsesChunkProtocol(t *testing.T) {
	path := filepath.Join(t.TempDir(), "large.bin")
	data := make([]byte, station.InlineBytes+1)
	for i := range data {
		data[i] = byte(i)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	grant := syncPutReply{Xfer: "token", Conns: 1, Chunk: station.ChunkSize}
	open := func(token string, lane int) (net.Conn, error) {
		if token != grant.Xfer || lane != 0 {
			return nil, os.ErrInvalid
		}
		client, server := net.Pipe()
		go func() {
			defer server.Close()
			m, err := proto.ReadMsg(server)
			if err != nil || m.T != "xfer.pc" {
				return
			}
			for {
				m, err = proto.ReadMsg(server)
				if err != nil {
					return
				}
				switch m.T {
				case "chunk":
					var h proto.ChunkHdr
					if m.Decode(&h) != nil {
						return
					}
					buf := make([]byte, station.ChunkLength(int64(len(data)), h.I))
					if _, err := io.ReadFull(server, buf); err != nil {
						return
					}
					r, _ := proto.NewMsg("ok", 0, map[string]int{"i": h.I})
					if proto.WriteMsg(server, r) != nil {
						return
					}
				case "commit":
					r, _ := proto.NewMsg("ok", 0, struct{}{})
					_ = proto.WriteMsg(server, r)
					return
				default:
					return
				}
			}
		}()
		attach, _ := proto.NewMsg("xfer.pc", 0, proto.XferAttach{Xfer: token, N: lane})
		if err := proto.WriteMsg(client, attach); err != nil {
			client.Close()
			return nil, err
		}
		return client, nil
	}
	if err := uploadSyncLarge(path, int64(len(data)), grant, open); err != nil {
		t.Fatal(err)
	}
}
