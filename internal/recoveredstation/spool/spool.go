package spool

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	DefaultMaxBytes      = 2 << 20
	DefaultMaxJobs       = 200
	DefaultMaxTotalBytes = 64 << 20
)

var (
	ErrNotFound = errors.New("job not found")
	validID     = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)
)

type Line struct {
	Seq       uint64 `json:"seq"`
	Stream    string `json:"stream"`
	Line      string `json:"line"`
	Bytes     int    `json:"bytes"`
	At        string `json:"at"`
	Truncated bool   `json:"truncated,omitempty"`
}

type Status struct {
	JobID      string `json:"job_id"`
	State      string `json:"state"`
	ExitCode   int    `json:"exit_code"`
	BaseSeq    uint64 `json:"base_seq"`
	LastSeq    uint64 `json:"last_seq"`
	Trimmed    uint64 `json:"trimmed"`
	StartedAt  string `json:"started_at"`
	FinishedAt string `json:"finished_at,omitempty"`
}

type Log struct {
	Status
	Lines []Line `json:"lines"`
}

type job struct {
	Status
	size int64
}

type Spool struct {
	mu            sync.Mutex
	dir           string
	maxBytes      int64
	maxJobs       int
	maxTotalBytes int64
	jobs          map[string]*job
}

// Open restores the WAL before accepting RPCs. A job still marked running
// belonged to the previous station process and cannot resume execution.
func Open(stateDir string, maxBytes int64) (*Spool, error) {
	if maxBytes == 0 {
		maxBytes = DefaultMaxBytes
	}
	if maxBytes < 256 {
		return nil, errors.New("spool budget must be at least 256 bytes")
	}
	totalMax := int64(DefaultMaxTotalBytes)
	if maxBytes < DefaultMaxBytes {
		totalMax = max(maxBytes*32, 4096)
	}
	s := &Spool{dir: filepath.Join(stateDir, "spool"), maxBytes: maxBytes, maxJobs: DefaultMaxJobs, maxTotalBytes: totalMax, jobs: make(map[string]*job)}
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		return nil, err
	}
	files, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, err
	}
	for _, file := range files {
		id, ok := strings.CutSuffix(file.Name(), ".json")
		if !ok || !validID.MatchString(id) || !file.Type().IsRegular() {
			continue
		}
		raw, err := os.ReadFile(s.meta(id))
		if err != nil {
			return nil, err
		}
		var j job
		if err := json.Unmarshal(raw, &j.Status); err != nil || j.JobID != id {
			return nil, errors.New("invalid job metadata")
		}
		wal, err := os.ReadFile(s.wal(id))
		if err != nil {
			return nil, err
		}
		// An interrupted append can leave an unterminated final record.
		if end := bytes.LastIndexByte(wal, '\n') + 1; end < len(wal) {
			if err := os.Truncate(s.wal(id), int64(end)); err != nil {
				return nil, err
			}
			wal = wal[:end]
		}
		records := bytes.Split(bytes.TrimSuffix(wal, []byte{'\n'}), []byte{'\n'})
		j.BaseSeq, j.LastSeq, j.Trimmed = 1, 0, 0
		for n, raw := range records {
			if len(wal) == 0 {
				break
			}
			var line Line
			if err := json.Unmarshal(raw, &line); err != nil || line.Seq == 0 || (n != 0 && line.Seq != j.LastSeq+1) {
				return nil, errors.New("invalid job log sequence")
			}
			if n == 0 {
				j.BaseSeq, j.Trimmed = line.Seq, line.Seq-1
			}
			j.LastSeq = line.Seq
		}
		j.size = int64(len(wal))
		if j.size > s.maxBytes {
			if err := s.compact(&j, wal); err != nil {
				return nil, err
			}
		}
		s.jobs[id] = &j
		if j.State == "running" {
			if err := s.Finish(id, "canceled", -1); err != nil {
				return nil, err
			}
		}
	}
	return s, nil
}

func (s *Spool) meta(id string) string { return filepath.Join(s.dir, id+".json") }
func (s *Spool) wal(id string) string  { return filepath.Join(s.dir, id+".jsonl") }

func (s *Spool) Start(id string) (Status, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !validID.MatchString(id) || s.jobs[id] != nil {
		return Status{}, errors.New("invalid or duplicate job ID")
	}
	if err := s.enforceBudgetLocked(); err != nil {
		return Status{}, err
	}
	j := &job{Status: Status{JobID: id, State: "running", ExitCode: -1, BaseSeq: 1,
		StartedAt: time.Now().UTC().Format(time.RFC3339Nano)}}
	f, err := os.OpenFile(s.wal(id), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return Status{}, err
	}
	err = f.Close()
	if err == nil {
		err = s.save(j.Status)
	}
	if err != nil {
		_ = os.Remove(s.wal(id))
		return Status{}, err
	}
	s.jobs[id] = j
	return j.Status, nil
}

func (s *Spool) Append(id, stream, line string) error {
	return s.AppendLine(id, stream, line, len(line))
}

// AppendLine also accepts the original byte count when a streaming caller
// retained only a prefix of a line.
func (s *Spool) AppendLine(id, stream, line string, byteCount int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	j := s.jobs[id]
	if j == nil {
		return ErrNotFound
	}
	if j.State != "running" || j.LastSeq == ^uint64(0) || (stream != "stdout" && stream != "stderr") || byteCount < len(line) {
		return errors.New("invalid job log append")
	}
	record := Line{Seq: j.LastSeq + 1, Stream: stream, Line: line, Bytes: byteCount,
		At: time.Now().UTC().Format(time.RFC3339), Truncated: byteCount > len(line)}
	raw, _ := json.Marshal(record)
	for int64(len(raw)+1) > s.maxBytes {
		end := len(record.Line) / 2
		for end > 0 && !utf8.RuneStart(record.Line[end]) {
			end--
		}
		record.Line, record.Truncated = record.Line[:end], true
		raw, _ = json.Marshal(record)
	}
	raw = append(raw, '\n')
	if j.size+int64(len(raw)) > s.maxBytes {
		old, err := os.ReadFile(s.wal(id))
		if err != nil {
			return err
		}
		if err := s.compact(j, append(old, raw...)); err != nil {
			return err
		}
	} else {
		f, err := os.OpenFile(s.wal(id), os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		_, writeErr := f.Write(raw)
		if err := errors.Join(writeErr, f.Close()); err != nil {
			return errors.Join(err, os.Truncate(s.wal(id), j.size))
		}
		j.size += int64(len(raw))
	}
	j.LastSeq = record.Seq
	return nil
}

func (s *Spool) compact(j *job, wal []byte) error {
	target := s.maxBytes
	if target > 32<<10 {
		// Leave room for subsequent records to amortize compaction.
		target -= target / 4
	}
	base := j.BaseSeq
	for int64(len(wal)) > target {
		next := bytes.IndexByte(wal, '\n') + 1
		if next >= len(wal) {
			break
		}
		wal = wal[next:]
		base++
	}
	if int64(len(wal)) > s.maxBytes {
		return errors.New("last WAL record exceeds budget")
	}
	if err := replace(s.wal(j.JobID), wal); err != nil {
		return err
	}
	j.size, j.BaseSeq, j.Trimmed = int64(len(wal)), base, base-1
	return nil
}

func (s *Spool) Finish(id, state string, exitCode int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	j := s.jobs[id]
	if j == nil {
		return ErrNotFound
	}
	switch state {
	case "done", "failed", "timeout", "canceled":
	default:
		return errors.New("invalid terminal job state")
	}
	if j.State != "running" {
		return errors.New("job has already finished")
	}
	f, err := os.OpenFile(s.wal(id), os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if err := errors.Join(f.Sync(), f.Close()); err != nil {
		return err
	}
	status := j.Status
	status.State, status.ExitCode, status.FinishedAt = state, exitCode, time.Now().UTC().Format(time.RFC3339Nano)
	if err := s.save(status); err != nil {
		return err
	}
	j.Status = status
	return nil
}

func (s *Spool) Replay(id string, afterSeq uint64) (Log, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j := s.jobs[id]
	if j == nil {
		return Log{}, ErrNotFound
	}
	out := Log{Status: j.Status, Lines: make([]Line, 0)}
	if afterSeq >= j.LastSeq {
		return out, nil
	}
	f, err := os.Open(s.wal(id))
	if err != nil {
		return Log{}, err
	}
	defer f.Close()
	decoder := json.NewDecoder(f)
	for {
		var line Line
		if err := decoder.Decode(&line); errors.Is(err, io.EOF) {
			return out, nil
		} else if err != nil {
			return Log{}, err
		}
		if line.Seq > afterSeq {
			out.Lines = append(out.Lines, line)
		}
	}
}

func (s *Spool) List() []Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := make([]Status, 0, len(s.jobs))
	for _, j := range s.jobs {
		result = append(result, j.Status)
	}
	slices.SortFunc(result, func(a, b Status) int {
		aStarted, _ := time.Parse(time.RFC3339Nano, a.StartedAt)
		bStarted, _ := time.Parse(time.RFC3339Nano, b.StartedAt)
		return bStarted.Compare(aStarted)
	})
	return result
}

func (s *Spool) enforceBudgetLocked() error {
	total := int64(0)
	finished := make([]*job, 0, len(s.jobs))
	for _, j := range s.jobs {
		total += j.size
		if j.State != "running" {
			finished = append(finished, j)
		}
	}
	if len(s.jobs) < s.maxJobs && total+s.maxBytes <= s.maxTotalBytes {
		return nil
	}
	slices.SortFunc(finished, func(a, b *job) int {
		aT, _ := time.Parse(time.RFC3339Nano, a.StartedAt)
		bT, _ := time.Parse(time.RFC3339Nano, b.StartedAt)
		return aT.Compare(bT)
	})
	for _, j := range finished {
		if len(s.jobs) < s.maxJobs && total+s.maxBytes <= s.maxTotalBytes {
			break
		}
		_ = os.Remove(s.wal(j.JobID))
		_ = os.Remove(s.meta(j.JobID))
		total -= j.size
		delete(s.jobs, j.JobID)
	}
	if len(s.jobs) >= s.maxJobs || total+s.maxBytes > s.maxTotalBytes {
		return errors.New("spool total budget exceeded")
	}
	return nil
}

func (s *Spool) save(status Status) error {
	raw, err := json.Marshal(status)
	if err != nil {
		return err
	}
	return replace(s.meta(status.JobID), append(raw, '\n'))
}

func replace(path string, raw []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".spool-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, writeErr := f.Write(raw)
	err = errors.Join(writeErr, f.Sync(), f.Close())
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
