package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmagent"
	"wscompute/vmproto"
)

// Named attachment paths are exercised by a separate, guest-only test.
// The portable fixtures use only anonymous pipes.
type syncLaneFixture struct {
	t          *testing.T
	grant      syncPutReply
	data       []byte
	beforeOpen func() error
	onChunk    func(int, []byte) error
	onCommit   func() error
	wrongAck   bool

	wg                    sync.WaitGroup
	mu                    sync.Mutex
	chunks                []int
	zlib, commits, opened int
}

func (g *syncLaneFixture) open(token string, lane int) (net.Conn, error) {
	if token != g.grant.Xfer || lane < 0 || lane >= g.grant.Conns {
		return nil, errors.New("wrong lease or lane")
	}
	if g.beforeOpen != nil {
		if err := g.beforeOpen(); err != nil {
			return nil, err
		}
	}
	a, b := net.Pipe()
	g.opened++
	g.wg.Go(func() { g.serve(b, lane) })
	if err := transferFrame(a, "xfer.pc", proto.XferAttach{Xfer: token, N: lane}); err != nil {
		a.Close()
		return nil, err
	}
	return a, nil
}

func (g *syncLaneFixture) serve(b net.Conn, lane int) {
	defer b.Close()
	_ = b.SetDeadline(time.Now().Add(15 * time.Second))
	msg, err := proto.ReadMsg(b)
	var attach proto.XferAttach
	if err != nil || msg.T != "xfer.pc" || msg.ID != 0 || msg.Decode(&attach) != nil || attach.Xfer != g.grant.Xfer || attach.N != lane {
		g.t.Errorf("invalid attachment: %+v, %v", msg, err)
		return
	}
	for {
		m, err := proto.ReadMsg(b)
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrClosedPipe) {
			return
		}
		if err != nil || m.ID != 0 {
			g.t.Errorf("sync data frame: %+v %v", m, err)
			return
		}
		switch m.T {
		case "chunk":
			var h proto.ChunkHdr
			if m.Decode(&h) != nil || h.I < 0 || h.I*g.grant.Chunk >= len(g.data) {
				g.t.Errorf("bad chunk header %s", m.Body)
				return
			}
			start := h.I * g.grant.Chunk
			expected := g.data[start:min(len(g.data), start+g.grant.Chunk)]
			raw, err := decodeChunkData(b, h, len(expected))
			if err != nil || !bytes.Equal(raw, expected) || h.Sha256 != fmt.Sprintf("%x", sha256.Sum256(expected)) {
				g.t.Errorf("chunk %d does not match manifest: %v", h.I, err)
				return
			}
			g.mu.Lock()
			g.chunks = append(g.chunks, h.I)
			if h.Z == "zlib" {
				g.zlib++
			}
			g.mu.Unlock()
			if g.onChunk != nil {
				if err := g.onChunk(h.I, raw); err != nil {
					g.t.Errorf("data lane: %v", err)
					return
				}
			}
			index := h.I
			if g.wrongAck {
				index++
			}
			if transferFrame(b, "ok", map[string]int{"i": index}) != nil {
				return
			}
		case "commit":
			g.mu.Lock()
			g.commits++
			g.mu.Unlock()
			if g.onCommit != nil {
				if err := g.onCommit(); err != nil {
					g.t.Errorf("commit: %v", err)
					return
				}
			}
			if err := transferFrame(b, "progress", map[string]int{"done": len(g.data)}); err != nil {
				g.t.Errorf("progress: %v", err)
				return
			}
			_ = transferFrame(b, "ok", struct{}{})
			return
		default:
			g.t.Errorf("unexpected data operation %s", m.T)
			return
		}
	}
}

func TestSyncUploadNegotiationAndMissingBlocks(t *testing.T) {
	body := bytes.Repeat([]byte("A"), 4*minSyncChunk+109)
	file := syncTestFile(t, t.TempDir(), "input", body)
	for _, tc := range []struct {
		name       string
		codecs     []string
		have       [][2]int
		want       []int
		compressed bool
	}{
		{"raw", nil, [][2]int{{1, 1}, {3, 3}}, []int{0, 2, 4}, false},
		{"unknown", []string{"other"}, [][2]int{{0, 3}}, []int{4}, false},
		{"compressed", []string{"zlib"}, [][2]int{{1, 2}}, []int{0, 3, 4}, true},
		{"complete", []string{"zlib"}, [][2]int{{0, 4}}, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			grant := syncPutReply{Xfer: "fake", Conns: 2, Chunk: minSyncChunk, Have: tc.have, Z: tc.codecs}
			g := syncLaneFixture{t: t, grant: grant, data: body}
			err := uploadSyncLarge(file, int64(len(body)), grant, g.open)
			g.wg.Wait()
			slices.Sort(g.chunks)
			if err != nil || !slices.Equal(g.chunks, tc.want) || g.commits != 1 || g.opened != 2 ||
				(g.zlib > 0) != tc.compressed || tc.compressed && g.zlib != len(tc.want) {
				t.Fatalf("chunks %v compressed=%d joins=%d commits=%d: %v", g.chunks, g.zlib, g.opened, g.commits, err)
			}
		})
	}
}

func TestSyncRejectsInvalidLeaseBeforeOpeningLane(t *testing.T) {
	for _, raw := range []string{`{"have":[[0]]}`, `{"have":[[0,1,2]]}`, `{"have":[[0,null]]}`, `{"have":[[true,0]]}`, `{"chunk":1,"chunk":65536}`} {
		var grant syncPutReply
		if json.Unmarshal([]byte(raw), &grant) == nil {
			t.Errorf("invalid lease accepted %s", raw)
		}
	}
	body := bytes.Repeat([]byte("X"), vmproto.MaxSyncInline+1)
	file := syncTestFile(t, t.TempDir(), "input", body)
	noDial := func(string, int) (net.Conn, error) {
		t.Fatal("invalid or completed grant opened a lane")
		return nil, os.ErrInvalid
	}
	for _, g := range []syncPutReply{{Conns: 1, Chunk: minSyncChunk}, {Xfer: "x", Chunk: minSyncChunk, Conns: 5},
		{Xfer: "x", Chunk: minSyncChunk - 1, Conns: 1}, {Xfer: "x", Chunk: station.ChunkSize + 1, Conns: 1},
		{Xfer: "x", Chunk: minSyncChunk, Conns: 1, Have: [][2]int{{0, 4}}},
		{Xfer: "x", Chunk: minSyncChunk, Conns: 1, Have: [][2]int{{2, 2}, {1, 1}}},
		{Xfer: "x", Chunk: minSyncChunk, Conns: 1, Have: [][2]int{{0, 2}, {2, 2}}}} {
		if err := uploadSyncLarge(file, int64(len(body)), g, noDial); err == nil {
			t.Errorf("invalid grant accepted %+v", g)
		}
	}
	for _, g := range []syncPutReply{{Done: true}, {Same: true}} {
		if err := uploadSyncLarge(file, int64(len(body)), g, noDial); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSyncUploadStopsOnMutationOrWrongAck(t *testing.T) {
	for _, when := range []string{"first-read", "later-read", "before-commit", "after-commit", "wrong-ack"} {
		t.Run(when, func(t *testing.T) {
			body := bytes.Repeat([]byte("A"), vmproto.MaxSyncInline+1)
			file := syncTestFile(t, t.TempDir(), "input", body)
			mutate := func(index int) error {
				f, err := os.OpenFile(file, os.O_WRONLY, 0)
				if err != nil {
					return err
				}
				defer f.Close()
				_, err = f.WriteAt([]byte("X"), int64(index*minSyncChunk))
				return err
			}
			grant := syncPutReply{Xfer: "synthetic", Conns: 1, Chunk: minSyncChunk}
			g := syncLaneFixture{t: t, data: body, grant: grant, wrongAck: when == "wrong-ack"}
			wantBlocks, wantCommits := 4, 0
			switch when {
			case "first-read":
				g.beforeOpen = func() error { return mutate(0) }
				wantBlocks = 0
			case "later-read":
				g.onChunk = func(i int, _ []byte) error {
					if i == 0 {
						return mutate(1)
					}
					return nil
				}
				wantBlocks = 1
			case "before-commit":
				g.onChunk = func(i int, _ []byte) error {
					if i == 3 {
						return mutate(0)
					}
					return nil
				}
			case "after-commit":
				g.onCommit = func() error { return mutate(0) }
				wantCommits = 1
			case "wrong-ack":
				wantBlocks = 1
			}
			err := uploadSyncLarge(file, int64(len(body)), grant, g.open)
			g.wg.Wait()
			if err == nil || len(g.chunks) != wantBlocks || g.commits != wantCommits {
				t.Fatalf("unexpected frames chunks=%v commits=%d: %v", g.chunks, g.commits, err)
			}
		})
	}
}

func runSyncControl(t *testing.T, args []string, reply func(proto.Msg) (any, error), open func(string, int) (net.Conn, error)) (string, error) {
	t.Helper()
	return runSyncControlAt(t, args, reply, open, syncStorage{root: t.TempDir(), slot: 1})
}

func runSyncControlAt(t *testing.T, args []string, reply func(proto.Msg) (any, error), open func(string, int) (net.Conn, error), store syncStorage) (string, error) {
	t.Helper()
	return runSyncControlOutputAt(t, args, reply, open, store, true)
}

func runSyncControlOutputAt(t *testing.T, args []string, reply func(proto.Msg) (any, error), open func(string, int) (net.Conn, error), store syncStorage, asJSON bool) (string, error) {
	t.Helper()
	a, b := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer b.Close()
		if !answerSyncStatus(b) {
			t.Error("expected status before project synchronization")
			return
		}
		for id := uint64(2); ; id++ {
			_ = b.SetDeadline(time.Now().Add(15 * time.Second))
			m, err := proto.ReadMsg(b)
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrClosedPipe) {
				return
			}
			if err != nil || m.ID != id {
				t.Errorf("bad control request %+v, %v", m, err)
				return
			}
			value, err := reply(m)
			if errors.Is(err, io.EOF) {
				return
			}
			kind := "reply"
			var refusal *remoteError
			if errors.As(err, &refusal) {
				value = proto.ErrorBody{Code: refusal.Code, Msg: refusal.Msg}
				kind = "error"
				err = nil
			}
			if err != nil {
				t.Errorf("control failed: %v", err)
				return
			}
			resp, err := proto.NewMsg(kind, m.ID, value)
			if err != nil || proto.WriteMsg(b, resp) != nil {
				t.Error("failed to send synthetic reply")
				return
			}
		}
	}()
	if open == nil {
		open = func(string, int) (net.Conn, error) { return nil, errors.New("unexpected data connection") }
	}
	r := syncTestRoute(store.slot)
	c := &client{conn: a, route: r.path(r.target), openLane: open}
	defer func() { c.close(); <-done }()
	return capturePCStdout(t, func() error { return r.runSyncAt(c, args, asJSON, store) })
}

func TestSyncTransactionSourceAndReceiptBoundaries(t *testing.T) {
	for _, when := range []string{"before-blob", "after-blob", "before-grant", "grant-return", "plan-overflow", "missing-done", "bad-backup", "dry"} {
		t.Run(when, func(t *testing.T) {
			root := t.TempDir()
			size := 10
			if when == "before-grant" || when == "grant-return" {
				size = vmproto.MaxSyncInline + 1
			}
			data := bytes.Repeat([]byte("A"), size)
			path := syncTestFile(t, root, "input", data)
			mutate := func() error { return os.WriteFile(path, bytes.Repeat([]byte("X"), size), 0600) }
			hash := fmt.Sprintf("%x", sha256.Sum256(data))
			var ops []string
			reply := func(m proto.Msg) (any, error) {
				if m.T == "sync.put" {
					ops = append(ops, "put")
					if when != "grant-return" {
						return nil, errors.New("unexpected grant")
					}
					return syncPutReply{Done: true}, mutate()
				}
				var q vmproto.ProjectSyncRequest
				if m.T != "sync.project" || m.Decode(&q) != nil || q.Validate() != nil {
					return nil, errors.New("bad request")
				}
				ops = append(ops, q.Op)
				var r vmproto.ProjectSyncResult
				switch q.Op {
				case "plan":
					r.Items = []vmproto.ProjectSyncItem{{Kind: "need", Value: hash}}
					if when == "plan-overflow" {
						for i := 0; i < vmproto.MaxSyncPage; i++ {
							r.Items = append(r.Items, vmproto.ProjectSyncItem{Kind: "backup", Value: fmt.Sprintf("p%d", i)})
						}
					}
					r.Done = true
					r.Next = int64(len(r.Items))
					if when == "before-blob" || when == "before-grant" {
						return r, mutate()
					}
				case "blob":
					if !bytes.Equal(data, q.Data) || !q.Final {
						return nil, errors.New("invalid inline content")
					}
					if when == "after-blob" {
						return r, mutate()
					}
				case "commit":
					if when == "bad-backup" {
						r.Done = true
						r.BackupDir = "/unexpected/place"
					}
				}
				return r, nil
			}
			args := []string{root}
			if when == "dry" {
				args = []string{"--试运行", "--", root}
			}
			out, err := runSyncControl(t, args, reply, nil)
			want := "begin manifest plan abort"
			switch when {
			case "after-blob":
				want = "begin manifest plan blob abort"
			case "grant-return":
				want = "begin manifest plan put abort"
			case "missing-done", "bad-backup":
				want = "begin manifest plan blob commit"
			}
			success := when == "dry" || when == "missing-done"
			if strings.Join(ops, " ") != want || (err == nil) != success || (out != "") != success {
				t.Fatalf("transaction %v, result=%q error=%v", ops, out, err)
			}
			if success {
				var report syncReport
				if json.Unmarshal([]byte(out), &report) != nil || report.Entries != 1 || report.Needed != 1 ||
					report.Bytes != int64(len(data)) || report.DryRun != (when == "dry") {
					t.Fatalf("wrong sync report: %q", out)
				}
			}
		})
	}
}

// Use the reconstructed VM transaction and the station's real disk-backed
// upload verifier. The shim between them only exchanges synthetic pipe frames.
func TestSyncDiskRoundTrip(t *testing.T) {
	root := filepath.Join(t.TempDir(), "example")
	base, spool := t.TempDir(), t.TempDir()
	data := bytes.Repeat([]byte("fixture"), 45000)
	syncTestFile(t, root, "large", data)
	syncTestFile(t, root, "large-copy", data)
	syncTestFile(t, root, "small", []byte("hello"))
	disk, err := vmagent.OpenDiskProjects(base)
	if err != nil {
		t.Fatal(err)
	}
	defer disk.Close()
	for round := 0; round < 2; round++ {
		var batch *station.ProjectUpload
		var registration proto.SyncPut
		g := syncLaneFixture{t: t, data: data, grant: syncPutReply{Xfer: "lease", Conns: 1, Chunk: station.ChunkSize, Z: []string{"zlib"}}}
		g.onChunk = func(i int, data []byte) error { return batch.Put(i, data) }
		g.onCommit = func() error {
			return batch.Deliver(func(off int64, data []byte, final bool) error {
				_, err := disk.Apply(vmproto.ProjectSyncRequest{Op: "blob", Project: registration.Project, ID: registration.ID,
					Hash: registration.SHA256, Data: data, Offset: off, Final: final})
				return err
			})
		}
		reply := func(m proto.Msg) (any, error) {
			switch m.T {
			case "sync.project":
				var q vmproto.ProjectSyncRequest
				if err := m.Decode(&q); err != nil {
					return nil, err
				}
				return disk.Apply(q)
			case "sync.put":
				fields, valid := exactPCFields(m.Body, "project", "id", "sha256", "size")
				if !valid || len(fields) != 4 || batch != nil || m.Decode(&registration) != nil || registration.Size != int64(len(data)) {
					return nil, errors.New("unexpected reservation")
				}
				want, err := disk.Apply(vmproto.ProjectSyncRequest{Op: "want", Project: registration.Project, ID: registration.ID, Hash: registration.SHA256})
				if err != nil || want.Size != registration.Size {
					return nil, errors.New("wrong reservation size")
				}
				batch, err = station.NewProjectUpload(spool, registration.Size, registration.SHA256)
				return g.grant, err
			}
			return nil, errors.New("unexpected command")
		}
		out, err := runSyncControl(t, []string{root}, reply, g.open)
		g.wg.Wait()
		if batch != nil {
			batch.Close()
		}
		var report syncReport
		if err != nil || json.Unmarshal([]byte(out), &report) != nil || report.Path != "/home/dev/项目/example" ||
			report.Entries != 3 || report.Needed != 2*(1-round) || g.commits != 1-round || g.zlib != 1-round || disk.SyncActive() {
			t.Fatalf("round %d: %q commits=%d zlib=%d active=%t: %v", round, out, g.commits, g.zlib, disk.SyncActive(), err)
		}
	}
	for _, leaf := range []string{"large", "large-copy"} {
		copy, err := os.ReadFile(filepath.Join(base, "项目", "example", leaf))
		if err != nil || !bytes.Equal(data, copy) {
			t.Errorf("wrong content for %q: %v", leaf, err)
		}
	}
}

func TestSyncRetryOnlyExplicitRateRefusal(t *testing.T) {
	rate := pcReply("error", `{"code":"busy","msg":"每秒请求过多，请稍后再试"}`)
	ok := pcReply("reply", `{"done":true}`)
	for _, tc := range []struct {
		name    string
		replies []proto.Msg
		success bool
	}{
		{"two pauses then success", []proto.Msg{rate, rate, ok}, true},
		{"limit", []proto.Msg{rate, rate, rate}, false},
		{"unrelated busy", []proto.Msg{pcReply("error", `{"code":"busy","msg":"同时在途的请求太多"}`)}, false},
		{"wrong code", []proto.Msg{pcReply("error", `{"code":"disabled","msg":"每秒请求过多，请稍后再试"}`)}, false},
		{"extra punctuation", []proto.Msg{pcReply("error", `{"code":"busy","msg":"每秒请求过多，请稍后再试。"}`)}, false},
		{"contradictory flags", []proto.Msg{pcReply("error", `{"code":"busy","msg":"每秒请求过多，请稍后再试","done":true}`)}, false},
		{"duplicate code", []proto.Msg{pcReply("error", `{"code":"disabled","code":"busy","msg":"每秒请求过多，请稍后再试"}`)}, false},
		{"reply for another message", []proto.Msg{{T: "error", ID: 4, Body: rate.Body}}, false},
		{"lost acknowledgement", []proto.Msg{rate, {T: "disconnect"}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := pcFixture{t: t, replies: tc.replies}
			c, err := f.dial("synthetic")
			if err != nil {
				t.Fatal(err)
			}
			var pauses []time.Duration
			pause := func(d time.Duration) { pauses = append(pauses, d) }
			q := vmproto.ProjectSyncRequest{Op: "commit", Project: "demo", ID: strings.Repeat("a", 32)}
			var result vmproto.ProjectSyncResult
			err = syncRequest(c, "sync.project", q, &result, 31*time.Minute, pause)
			c.close()
			calls := f.verify()
			if (err == nil) != tc.success || result.Done != tc.success || len(pauses) != len(tc.replies)-1 {
				t.Fatalf("retry result %+v, pauses %v, error %v", result, pauses, err)
			}
			original, _ := json.Marshal(q)
			for i, call := range calls {
				if call["t"] != "sync.project" || !bytes.Equal(call["body"].(json.RawMessage), original) ||
					(i > 0 && pauses[i-1] != time.Second) {
					t.Fatalf("changed request or delay: %v, %v", calls, pauses)
				}
			}
		})
	}
}

func TestSyncDiskPagesDryRunAndBackup(t *testing.T) {
	root := filepath.Join(t.TempDir(), "sample")
	base := t.TempDir()
	disk, err := vmagent.OpenDiskProjects(base)
	if err != nil {
		t.Fatal(err)
	}
	defer disk.Close()
	count := vmproto.MaxSyncPage + 3
	for i := 0; i < count; i++ {
		syncTestFile(t, root, fmt.Sprintf("file-%02d", i), []byte(fmt.Sprintf("value-%d", i)))
	}
	for round := 0; round < 3; round++ {
		var manifests, plans []int64
		reply := func(m proto.Msg) (any, error) {
			var q vmproto.ProjectSyncRequest
			if m.T != "sync.project" || m.Decode(&q) != nil {
				return nil, errors.New("expected project frame")
			}
			switch q.Op {
			case "manifest":
				manifests = append(manifests, q.Offset)
			case "plan":
				plans = append(plans, q.Offset)
			}
			return disk.Apply(q)
		}
		leaf := "file-00"
		guest := filepath.Join(base, "项目", "sample", leaf)
		args := []string{root}
		if round == 1 {
			if err := os.Remove(filepath.Join(root, leaf)); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(guest, []byte("guest edit"), 0600); err != nil {
				t.Fatal(err)
			}
			args = append(args, "--试运行")
		}
		out, err := runSyncControl(t, args, reply, nil)
		var report syncReport
		if err != nil || json.Unmarshal([]byte(out), &report) != nil || disk.SyncActive() || !slices.Equal(manifests, []int64{0, vmproto.MaxSyncPage}) {
			t.Fatalf("round %d manifests=%v output=%q: %v", round, manifests, out, err)
		}
		if round == 0 {
			if !slices.Equal(plans, []int64{0, vmproto.MaxSyncPage}) || report.Needed != count {
				t.Fatalf("plan pages %v, report %+v", plans, report)
			}
			continue
		}
		if report.Needed != 0 || !slices.Equal(report.Deletes, []string{leaf}) || !slices.Equal(report.Backups, []string{leaf}) {
			t.Fatalf("wrong change plan %+v", report)
		}
		if round == 1 {
			got, err := os.ReadFile(guest)
			if !report.DryRun || report.BackupDir != "" || err != nil || string(got) != "guest edit" {
				t.Fatalf("dry run changed the guest: %+v %v", report, err)
			}
			continue
		}
		if _, err := os.Stat(guest); !os.IsNotExist(err) {
			t.Fatalf("old leaf still present: %v", err)
		}
		rel, ok := strings.CutPrefix(report.BackupDir, "/home/dev/")
		if !ok || !filepath.IsLocal(rel) {
			t.Fatalf("invalid backup path %q", report.BackupDir)
		}
		got, err := os.ReadFile(filepath.Join(base, filepath.FromSlash(rel), leaf))
		if err != nil || string(got) != "guest edit" {
			t.Fatalf("backup did not preserve edited content: %v", err)
		}
	}
}
