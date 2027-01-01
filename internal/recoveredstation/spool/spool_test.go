package spool

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestReplayAndTerminalMetadataSurviveReopen(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Start("job-1"); err != nil {
		t.Fatal(err)
	}
	for i, stream := range []string{"stdout", "stderr", "stdout"} {
		if err := s.Append("job-1", stream, []string{"first", "日本語", ""}[i]); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Finish("job-1", "failed", 7); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.Replay("job-1", 1)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != "failed" || got.ExitCode != 7 || got.BaseSeq != 1 || got.LastSeq != 3 || got.FinishedAt == "" ||
		len(got.Lines) != 2 || got.Lines[0].Seq != 2 || got.Lines[0].Stream != "stderr" || got.Lines[0].Bytes != 9 || got.Lines[1].Line != "" {
		t.Fatalf("unexpected replay: %+v", got)
	}
	if _, err := time.Parse(time.RFC3339, got.Lines[0].At); err != nil {
		t.Fatal(err)
	}
}

func TestTrimAndRecoverInterruptedAppend(t *testing.T) {
	dir := t.TempDir()
	const budget = 500
	s, err := Open(dir, budget)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Start("job-2"); err != nil {
		t.Fatal(err)
	}
	var writes sync.WaitGroup
	for _, stream := range []string{"stdout", "stderr"} {
		writes.Add(1)
		go func(stream string) {
			defer writes.Done()
			for i := 0; i < 10; i++ {
				if err := s.Append("job-2", stream, strings.Repeat("x", 75)); err != nil {
					t.Error(err)
				}
			}
		}(stream)
	}
	writes.Wait()
	got, err := s.Replay("job-2", 0)
	if err != nil || got.LastSeq != 20 || got.Trimmed != got.BaseSeq-1 || got.Trimmed == 0 || len(got.Lines) == 0 {
		t.Fatalf("unexpected trim: %+v, %v", got, err)
	}
	for i, line := range got.Lines {
		if line.Seq != got.BaseSeq+uint64(i) {
			t.Fatalf("noncontiguous WAL: %+v", got.Lines)
		}
	}
	file := filepath.Join(dir, "spool", "job-2.jsonl")
	info, err := os.Stat(file)
	if err != nil || info.Size() > budget {
		t.Fatalf("WAL exceeds budget or cannot be read: %v, %v", info, err)
	}
	f, err := os.OpenFile(file, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"seq":21`); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir, budget)
	if err != nil {
		t.Fatal(err)
	}
	again, err := s.Replay("job-2", got.BaseSeq)
	if err != nil || again.LastSeq != 20 || again.Trimmed != got.Trimmed || again.State != "canceled" ||
		len(again.Lines) != len(got.Lines)-1 {
		t.Fatalf("unexpected recovery: %+v, %v", again, err)
	}
}

func TestOversizedLineKeepsSequenceAndByteCount(t *testing.T) {
	s, err := Open(t.TempDir(), 256)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Start("large"); err != nil {
		t.Fatal(err)
	}
	line := strings.Repeat("日\x00", 1000)
	if err := s.Append("large", "stdout", line); err != nil {
		t.Fatal(err)
	}
	got, err := s.Replay("large", 0)
	if err != nil || len(got.Lines) != 1 || got.Lines[0].Seq != 1 || got.Lines[0].Bytes != len(line) || !got.Lines[0].Truncated {
		t.Fatalf("unexpected large line: %+v, %v", got, err)
	}
}

func TestTotalBudgetEvictsOldFinishedJobs(t *testing.T) {
	s, err := Open(t.TempDir(), 512)
	if err != nil {
		t.Fatal(err)
	}
	s.maxJobs = 3
	for _, id := range []string{"job-a", "job-b", "job-c"} {
		if _, err := s.Start(id); err != nil {
			t.Fatal(err)
		}
		if err := s.Finish(id, "done", 0); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Millisecond)
	}
	if _, err := s.Start("job-d"); err != nil {
		t.Fatalf("expected oldest finished job eviction, got %v", err)
	}
	if _, err := s.Replay("job-a", 0); err == nil {
		t.Fatal("expected oldest finished job job-a to be evicted")
	}
}
