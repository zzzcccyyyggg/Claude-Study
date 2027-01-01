package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"wscompute/proto"
	"wscompute/station"
)

func partialExample(t *testing.T) (*transferDestination, proto.GetReply, blockPlan, string) {
	t.Helper()
	name := filepath.Join(t.TempDir(), "out.bin")
	if err := os.WriteFile(name, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	d, err := localDestination(name, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.dir.Close() })
	m := proto.GetReply{MTime: time.Date(2026, 9, 11, 15, 0, 0, 700, time.UTC), Size: 10, Chunk: 4, Conns: 1, Xfer: "test"}
	plan, err := makeBlockPlan(m.Size, m.Chunk, m.Z)
	if err != nil {
		t.Fatal(err)
	}
	return d, m, plan, name
}

func requireLocalBytes(t *testing.T, name, value string) {
	t.Helper()
	b, e := os.ReadFile(name)
	if e != nil || !bytes.Equal(b, []byte(value)) {
		t.Fatalf("read %s = %q: %v", filepath.Base(name), b, e)
	}
}

func TestTransferPythonRecordNeedsFinalSum(t *testing.T) {
	d, m, _, name := partialExample(t)
	const contents = "0123456789"
	const remote = "素材/test.bin"
	// An actual Python json.dump style sidecar. All ranges are inclusive
	// and the old destination stays intact through unsuccessful attempts.
	const side = `{"path": "\u7d20\u6750/test.bin", "size": 10, "mtime": "2026-09-11T15:00:00.0000007Z", "chunk": 4, "done": [[0, 2]]}`
	for file, b := range map[string]string{name + partialSuffix: contents, name + partialSuffix + ".json": side} {
		if e := os.WriteFile(file, []byte(b), 0600); e != nil {
			t.Fatal(e)
		}
	}
	for _, lost := range []bool{true, false} {
		c, peers := streamPeers(t, 1)
		seen := make(chan string, 1)
		go func() {
			defer peers[0].Close()
			q, e := proto.ReadMsg(peers[0])
			if e != nil {
				seen <- e.Error()
				return
			}
			seen <- q.T
			if lost || q.T != "sum" {
				return
			}
			_ = transferFrame(peers[0], "progress", proto.Progress{Done: 9})
			_ = transferFrame(peers[0], "ok", proto.SumReply{Size: m.Size, Sha256: digestBytes([]byte(contents))})
		}()
		got, detail, e := receiveShared(c, d, remote, m)
		if q := <-seen; q != "sum" {
			t.Fatalf("instead of sum got %q, err %v", q, e)
		}
		if lost {
			if e == nil || !lostDataLane(e) {
				t.Fatal("missing sum must be retriable", e)
			}
			requireLocalBytes(t, name, "old")
			requireLocalBytes(t, name+partialSuffix, contents)
			requireLocalBytes(t, name+partialSuffix+".json", side)
		} else {
			if e != nil || got != digestBytes([]byte(contents)) || !strings.HasPrefix(detail, "0 B，") {
				t.Fatal(got, detail, e)
			}
			requireLocalBytes(t, name, contents)
			for _, suffix := range []string{partialSuffix, partialSuffix + ".json"} {
				if _, e := os.Lstat(name + suffix); !os.IsNotExist(e) {
					t.Fatal("leftover", suffix, e)
				}
			}
		}
	}
}

func TestTransferPartialRestartAndLock(t *testing.T) {
	d, m, plan, name := partialExample(t)
	x, e := beginPartial(d, "素材/data", m, plan)
	if e != nil {
		t.Fatal(e)
	}
	defer func() {
		if x.file != nil {
			x.file.Close()
		}
	}()
	if e = x.writeBlock(1, []byte("4567")); e != nil {
		t.Fatal(e)
	}
	if e = x.writeBlock(2, []byte("89")); e != nil {
		t.Fatal(e)
	}
	if rival, e := beginPartial(d, "素材/data", m, plan); e == nil {
		rival.file.Close()
		t.Fatal("two clients own the same partial")
	}
	if e = x.file.Close(); e != nil {
		t.Fatal(e)
	}
	x.file = nil
	raw, e := os.ReadFile(name + partialSuffix + ".json")
	var rec downloadRecord
	if e != nil || json.Unmarshal(raw, &rec) != nil || !slices.Equal(rec.Done, [][2]int{{1, 2}}) {
		t.Fatal(string(raw), e)
	}
	if e = os.Truncate(name+partialSuffix, 8); e != nil {
		t.Fatal(e)
	}
	y, e := beginPartial(d, "素材/data", m, plan)
	if e != nil {
		t.Fatal(e)
	}
	if !slices.Equal(y.done, []bool{false, true, false}) {
		t.Fatal("trusted missing bytes", y.done)
	}
	if e = y.file.Close(); e != nil {
		t.Fatal(e)
	}
	m.MTime = m.MTime.Add(time.Second)
	z, e := beginPartial(d, "素材/data", m, plan)
	if e != nil {
		t.Fatal(e)
	}
	defer z.file.Close()
	st, e := z.file.Stat()
	if e != nil || st.Size() != 0 || slices.Contains(z.done, true) {
		t.Fatal("stale state reused", e, z.done)
	}
	requireLocalBytes(t, name, "old")
}

func TestTransferPartialChecksumRejectsWrongFile(t *testing.T) {
	for _, mode := range []string{"sum", "size", "registered"} {
		t.Run(mode, func(t *testing.T) {
			d, m, plan, name := partialExample(t)
			x, e := beginPartial(d, "成果/data", m, plan)
			if e != nil {
				t.Fatal(e)
			}
			defer func() {
				if x.file != nil {
					x.file.Close()
				}
			}()
			for i, s := range []string{"0123", "4567", "89"} {
				if e = x.writeBlock(i, []byte(s)); e != nil {
					t.Fatal(e)
				}
			}
			want := digestBytes([]byte("0123456789"))
			reg, remote, n := want, want, m.Size
			switch mode {
			case "sum":
				remote = digestBytes([]byte("wrong"))
			case "size":
				n++
			case "registered":
				reg = digestBytes([]byte("wrong"))
			}
			if _, e = x.finish(reg, remote, &n); e == nil {
				t.Fatal("accepted mismatch")
			}
			requireLocalBytes(t, name, "old")
			for _, suffix := range []string{partialSuffix, partialSuffix + ".json"} {
				if _, e := os.Lstat(name + suffix); !os.IsNotExist(e) {
					t.Fatal("bad partial retained", suffix, e)
				}
			}
		})
	}
}

func TestTransferPartialConflicts(t *testing.T) {
	for _, kind := range []string{"target", "occupied", "bad-record", "hardlink", "record-link", "dir"} {
		t.Run(kind, func(t *testing.T) {
			d, m, plan, name := partialExample(t)
			part, side := name+partialSuffix, name+partialSuffix+".json"
			var e error
			switch kind {
			case "target":
				if e = os.WriteFile(name, []byte("another writer"), 0600); e != nil {
					t.Fatal(e)
				}
				if _, e = d.writeBytes(d.leaf, d.initial, []byte("new")); e == nil {
					t.Fatal("overwrote changed target")
				}
				requireLocalBytes(t, name, "another writer")
				return
			case "occupied":
				e = os.WriteFile(part, []byte("retain"), 0600)
			case "bad-record":
				e = os.WriteFile(side, []byte("{invalid"), 0600)
			case "hardlink":
				x, err := beginPartial(d, "成果/data", m, plan)
				if err != nil {
					t.Fatal(err)
				}
				x.file.Close()
				e = os.Link(part, name+".linked")
			case "record-link":
				e = os.Link(name, side)
			case "dir":
				e = os.Mkdir(part, 0700)
			}
			if e != nil {
				t.Fatal(e)
			}
			if x, e := beginPartial(d, "成果/data", m, plan); e == nil {
				x.file.Close()
				t.Fatal("accepted conflict")
			}
			requireLocalBytes(t, name, "old")
			if kind == "occupied" {
				requireLocalBytes(t, part, "retain")
			}
			if kind == "bad-record" {
				requireLocalBytes(t, side, "{invalid")
			}
		})
	}
	dir := t.TempDir()
	name := filepath.Join(dir, "late")
	d, e := localDestination(name, false)
	if e != nil {
		t.Fatal(e)
	}
	defer d.dir.Close()
	if e = os.WriteFile(name, []byte("external"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = d.writeBytes(d.leaf, d.initial, []byte("download")); e == nil {
		t.Fatal("overwrote late target")
	}
	requireLocalBytes(t, name, "external")
}

func TestTransferBudgetAndList(t *testing.T) {
	b := newGetBudget(false)
	if b.maxBytes() != 100000000 || b.reserve(99999999) != nil || b.maxBytes() != 1 || b.reserve(2) == nil || b.reserve(1) != nil || b.maxBytes() != 1 || b.reserve(1) == nil || b.reserve(0) != nil {
		t.Fatal(b)
	}
	if u := newGetBudget(true); u.maxBytes() != 0 || u.reserve(8<<30) != nil || u.reserve(-1) == nil {
		t.Fatal(u)
	}
	for _, tc := range []struct {
		name string
		body map[string]any
		ok   bool
	}{
		{"missing size", map[string]any{"dir": true, "entries": []any{map[string]any{"name": "a"}, map[string]any{"name": "b", "size": 0}, map[string]any{"name": "c", "size": -1}}}, true},
		{"case collision", map[string]any{"dir": true, "entries": []station.Entry{{Name: "a", Size: 1}, {Name: "A", Size: 1}}}, false},
		{"different path", map[string]any{"dir": true, "path": "other"}, false},
		{"truncated", map[string]any{"dir": true, "truncated": true}, false},
		{"no directory", map[string]any{"dir": false}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := serveOne(t, func(q proto.Msg) proto.Msg { m, _ := proto.NewMsg("reply", q.ID, tc.body); return m })
			defer c.close()
			files, e := walkSharedTree(c, "素材")
			if (e == nil) != tc.ok || tc.ok && (!slices.Equal(files.files, []treeEntry{{"b", 0}}) || !slices.Equal(files.skipped, []string{"a", "c"})) {
				t.Fatal(files, e)
			}
		})
	}
	root := filepath.Join(t.TempDir(), "no-download")
	c := serveOne(t, func(q proto.Msg) proto.Msg {
		m, _ := proto.NewMsg("reply", q.ID, station.LsReply{Dir: true, Entries: []station.Entry{{Name: "a", Size: 99999999}, {Name: "b", Size: 2}}})
		return m
	})
	defer c.close()
	var remote *remoteError
	e := runGet(c, []string{"-r", "素材", root}, false)
	if !errors.As(e, &remote) || remote.Code != "toolarge" {
		t.Fatal(e)
	}
	if _, e = os.Lstat(root); !os.IsNotExist(e) {
		t.Fatal("created an over-budget tree", e)
	}
}

func TestTransferNoCrossLaneAfterTransportLoss(t *testing.T) {
	opens := 0
	c := &client{openLane: func(token string, n int) (net.Conn, error) { opens++; return nil, io.EOF }}
	e := c.fileStreams("token", 2, []int{}, nil, func(net.Conn) error { t.Fatal("unexpected finalization"); return nil })
	if e == nil || !lostDataLane(e) || opens != 2 {
		t.Fatal(e, opens)
	}
}
