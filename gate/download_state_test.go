package gate

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"wscompute/station"
)

const (
	downloadFilename = "接收.zip"
	downloadRemote   = "成果/sample.zip"
	// The old PC emitted escaped Unicode, RFC3339 modification time,
	// and a pair of inclusive indices per span in its JSON sidecar.
	oldDownloadSidecar = `{"path": "\u6210\u679c/sample.zip", "size": 8388629, "mtime": "2025-01-02T03:04:05.100+08:00", "chunk": 8388608, "done": [[0, 1]]}`
)

func diskDownloadState(t *testing.T, dir string) *LocalDownloadState {
	t.Helper()
	s, err := OpenLocalDownload(dir, downloadFilename)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func writeDownloadFixture(t *testing.T, name string, data []byte) {
	t.Helper()
	if err := os.WriteFile(name, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func checkDownloadFile(t *testing.T, name string, data []byte) {
	t.Helper()
	got, err := os.ReadFile(name)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatal(filepath.Base(name), len(got), len(data), err)
	}
}

func TestDownloadStateOriginalSidecar(t *testing.T) {
	dir := t.TempDir()
	part := filepath.Join(dir, downloadFilename+".传输中")
	const size = station.ChunkSize + 21
	stamp := time.Date(2025, 1, 1, 19, 4, 5, 100000000, time.UTC)
	data := bytes.Repeat([]byte("a"), size)
	copy(data[station.ChunkSize:], "distinct last chunk")
	writeDownloadFixture(t, part, data)
	writeDownloadFixture(t, part+".json", []byte(oldDownloadSidecar))
	load := func(mtime time.Time, wantCount int, wantBytes int64) *LocalDownloadState {
		t.Helper()
		s := diskDownloadState(t, dir)
		if err := s.prepareLocked(downloadRemote, size, mtime); err != nil {
			t.Fatal(err)
		}
		if n, sz := s.Progress(); n != wantCount || sz != wantBytes {
			t.Fatalf("expected %d blocks, %d bytes, got %d, %d", wantCount, wantBytes, n, sz)
		}
		return s
	}
	s := load(stamp, 2, size)
	if !bytes.Equal(s.blocks[0], data[:station.ChunkSize]) || !bytes.Equal(s.blocks[1], data[station.ChunkSize:]) {
		t.Fatal("recovered the wrong byte ranges")
	}
	load(stamp.Add(time.Nanosecond), 0, 0)
	load(time.Time{}, 0, 0)
	if err := os.Truncate(part, size-1); err != nil {
		t.Fatal(err)
	}
	// A recorded span alone cannot confirm the truncated final block.
	s = load(stamp, 1, station.ChunkSize)
	if err := s.storeBlock(1, data[station.ChunkSize:]); err != nil {
		t.Fatal(err)
	}
	checkDownloadFile(t, part, data)
	raw, err := os.ReadFile(part + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var rec downloadRecord
	if json.Unmarshal(raw, &rec) != nil || rec.Path != downloadRemote || rec.Size != size || rec.Chunk != station.ChunkSize || !rec.Modified.Equal(stamp) || !slices.Equal(rec.Done, [][2]int{{0, 1}}) {
		t.Fatal("invalid persisted sidecar", string(raw))
	}
	if err := os.Truncate(part, station.ChunkSize-1); err != nil {
		t.Fatal(err)
	}
	load(stamp, 0, 0)
	if err := os.Remove(part); err != nil {
		t.Fatal(err)
	}
	load(stamp, 0, 0)
}

func TestDownloadStateRangeValidation(t *testing.T) {
	for _, done := range []string{
		"[[0]]", "[[0,1,2]]", "[[]]", "[null]", "[[null,0]]", "[[0,null]]", "[[false,1]]", `[["0",0]]`,
		"[[-1,0]]", "[[0,3]]", "[[1,0]]", "[[0,1],[1,2]]", "[[2,2],[0,0]]", "[[0,0],[0,0]]", "[[0,0],[1,1],[2,2],[3,3]]",
	} {
		raw := strings.Replace(oldDownloadSidecar, "[[0, 1]]", done, 1)
		if _, ok := parseDownloadRecord([]byte(raw), &downloadRecord{}, 3); ok {
			t.Fatal("invalid closed ranges accepted", done)
		}
	}
	for _, raw := range []string{
		`{"done":[]}`, oldDownloadSidecar + `{}`, oldDownloadSidecar[:len(oldDownloadSidecar)-1],
		strings.Replace(oldDownloadSidecar, "{", `{"done":[],`, 1),
		strings.Replace(oldDownloadSidecar, "{", `{"extra":1,`, 1),
	} {
		if _, ok := parseDownloadRecord([]byte(raw), &downloadRecord{}, 3); ok {
			t.Fatal("bad record accepted", raw)
		}
	}
	raw := strings.Replace(oldDownloadSidecar, "[[0, 1]]", "[[0,0],[2,2]]", 1)
	if have, ok := parseDownloadRecord([]byte(raw), &downloadRecord{}, 3); !ok || !slices.Equal(have, []bool{true, false, true}) {
		t.Fatal("valid sparse ranges rejected", have)
	}
}

func TestDownloadStateSparseInterruption(t *testing.T) {
	dir := t.TempDir()
	tail := []byte("short last block")
	size := int64(station.ChunkSize + len(tail))
	mod := time.Unix(48, 0).UTC()
	open := func() *LocalDownloadState {
		t.Helper()
		s := diskDownloadState(t, dir)
		if err := s.prepareLocked(downloadRemote, size, mod); err != nil {
			t.Fatal(err)
		}
		return s
	}
	// The last lane can finish before the first one. The sparse prefix
	// is a hole, even though the part has the expected total file size.
	s := open()
	s.stopAfterOne = true
	if err := s.storeBlock(1, tail); !IsLocalDisconnect(err) {
		t.Fatal("no interruption after checkpoint", err)
	}
	if err := s.storeBlock(0, make([]byte, station.ChunkSize)); !IsLocalDisconnect(err) {
		t.Fatal("accepted a late completion after interruption", err)
	}
	s = open()
	if count, total := s.Progress(); count != 1 || total != int64(len(tail)) ||
		len(s.blocks[0]) != 0 || !bytes.Equal(s.blocks[1], tail) {
		t.Fatal("sparse prefix incorrectly marked as complete", count, total)
	}
}

func TestDownloadStateTargetIsolation(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"", ".", "..", "../escape", `..\escape`, "sub/file", "/abs", "C:bad", "NUL.txt", "raw.传输中", "raw.传输中.json", "raw.传输中.JSON", strings.Repeat("x", 250)} {
		if _, err := OpenLocalDownload(dir, name); !errors.Is(err, errDownloadStore) {
			t.Fatal("invalid download target", name, err)
		}
	}
	if _, err := OpenLocalDownload("", downloadFilename); !errors.Is(err, errDownloadStore) {
		t.Fatal("empty root accepted")
	}
	suffixes := []string{"", ".传输中", ".传输中.json"}
	for _, suffix := range suffixes {
		child := filepath.Join(dir, downloadFilename+suffix)
		if err := os.Mkdir(child, 0700); err != nil {
			t.Fatal(err)
		}
		if _, err := OpenLocalDownload(dir, downloadFilename); !errors.Is(err, errDownloadStore) {
			t.Fatal("directory used as file", suffix, err)
		}
		if err := os.Remove(child); err != nil {
			t.Fatal(err)
		}
	}
	// Replacing the bound directory with an ordinary directory must not
	// redirect checkpoint writes, final publication, or cleanup.
	base := filepath.Join(dir, "base")
	if err := os.Mkdir(base, 0700); err != nil {
		t.Fatal(err)
	}
	s := diskDownloadState(t, base)
	const n = station.InlineBytes + 1
	if err := s.prepareLocked(downloadRemote, n, time.Unix(9, 0)); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(base, filepath.Join(dir, "moved")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(base, 0700); err != nil {
		t.Fatal(err)
	}
	replacement := filepath.Join(base, downloadFilename)
	data := make([]byte, n)
	guard := []byte("untouched")
	for _, suffix := range suffixes {
		writeDownloadFixture(t, replacement+suffix, guard)
	}
	if err := s.storeBlock(0, data); !errors.Is(err, errDownloadStore) {
		t.Fatal("checkpoint", err)
	}
	if err := s.finishLocked(data); !errors.Is(err, errDownloadStore) {
		t.Fatal("finish", err)
	}
	s.discardLocked()
	if err := s.prepareLocked(downloadRemote, n, time.Unix(9, 0)); !errors.Is(err, errDownloadStore) {
		t.Fatal("load", err)
	}
	for _, suffix := range suffixes {
		checkDownloadFile(t, replacement+suffix, guard)
	}
}

func TestDownloadStateReplacesHardlinks(t *testing.T) {
	dir := t.TempDir()
	base := filepath.Join(dir, "private")
	if err := os.Mkdir(base, 0700); err != nil {
		t.Fatal(err)
	}
	side := filepath.Join(dir, "published")
	old := []byte("retained by another file")
	writeDownloadFixture(t, side, old)
	target := filepath.Join(base, downloadFilename)
	for _, suffix := range []string{"", ".传输中", ".传输中.json"} {
		if err := os.Link(side, target+suffix); err != nil {
			t.Fatal(err)
		}
	}
	s := diskDownloadState(t, base)
	const n = station.InlineBytes + 1
	data := bytes.Repeat([]byte("d"), n)
	if err := s.prepareLocked(downloadRemote, n, time.Unix(9, 0)); err != nil {
		t.Fatal(err)
	}
	if err := s.storeBlock(0, data); err != nil {
		t.Fatal(err)
	}
	if err := s.storeBlock(0, data); err != nil {
		t.Fatal("repeat acknowledgement", err)
	}
	for _, tc := range []struct {
		i    int
		data []byte
	}{
		{-1, data}, {1, data}, {0, data[1:]}, {0, make([]byte, n)},
	} {
		if err := s.storeBlock(tc.i, tc.data); !errors.Is(err, errDownloadStore) {
			t.Fatal("conflicting block accepted", tc.i, err)
		}
	}
	if err := s.finishLocked(data[1:]); !errors.Is(err, errDownloadStore) {
		t.Fatal("short publication", err)
	}
	checkDownloadFile(t, side, old)
	checkDownloadFile(t, target, old)
	checkDownloadFile(t, target+".传输中", data)
	if err := s.finishLocked(data); err != nil {
		t.Fatal(err)
	}
	checkDownloadFile(t, side, old)
	checkDownloadFile(t, target, data)
	if files, err := os.ReadDir(base); err != nil || len(files) != 1 {
		t.Fatal("checkpoint or staging file leaked", err, len(files))
	}
}

func TestDownloadStateDigestConflict(t *testing.T) {
	dir := t.TempDir()
	final := filepath.Join(dir, downloadFilename)
	prior := []byte("previous publication")
	writeDownloadFixture(t, final, prior)
	const n = station.InlineBytes + 17
	src := bytes.Repeat([]byte("y"), n)
	mod := time.Unix(77, 0).UTC()
	state := diskDownloadState(t, dir)
	if err := state.prepareLocked(downloadPath, n, mod); err != nil {
		t.Fatal(err)
	}
	if err := state.storeBlock(0, src); err != nil {
		t.Fatal(err)
	}
	// Lose the process after saving the block map. The modified file still
	// has exactly the expected length, so only a fresh sum can reject it.
	bad := bytes.Clone(src)
	bad[n-1] ^= 1
	writeDownloadFixture(t, final+".传输中", bad)
	for attempt := range 2 {
		state = diskDownloadState(t, dir)
		c, peer := testControlPeer(t)
		token, done := startResumeDownload(t, t.Context(), c, peer, state, n, mod, 1)
		if attempt == 1 {
			sendResumeBlock(t, peer, token, 0, src)
		}
		sendResumeSum(t, peer, token, src)
		got := finishResumeDownload(t, c, peer, token, done)
		if attempt == 0 {
			if got.data != nil || got.err == nil || IsLocalDisconnect(got.err) ||
				!slices.Equal(got.trace, []string{"get", "xfer.pc", "sum"}) {
				t.Fatal("corrupt staged data", got.err, got.trace)
			}
			checkDownloadFile(t, final, prior)
		} else {
			if got.err != nil || !bytes.Equal(got.data, src) {
				t.Fatal("clean retry failed", got.err, got.trace)
			}
			checkDownloadFile(t, final, src)
		}
		if count, total := state.Progress(); count != 0 || total != 0 {
			t.Fatal("retained a stale in-memory range", count, total)
		}
		if files, err := os.ReadDir(dir); err != nil || len(files) != 1 {
			t.Fatal("stale checkpoint or partial", len(files), err)
		}
	}
}
