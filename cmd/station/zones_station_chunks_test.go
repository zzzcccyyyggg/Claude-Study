package main

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"
	"wscompute/gate"
	"wscompute/station"
	"wscompute/wxbridge"
)

func TestLocalSlotChunkBoundaries(t *testing.T) {
	s, e := openLocalSlot()
	if e != nil {
		t.Fatal(e)
	}
	defer s.close()
	// Reuse the station, but give each transfer a fresh deadline. A slow
	// preceding case must not consume the 20 MiB case's time budget.
	runOne := func(file labFile) (labTask, error) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		return s.run(ctx, "文件校验", []labFile{file})
	}
	cases := []struct{ size, parts int }{
		{station.InlineBytes, 0}, {station.InlineBytes + 1, 1},
		{station.ChunkSize, 1}, {station.ChunkSize + 1, 2}, {gate.LocalAttachmentLimit, 3}, {7, 0},
	}
	for _, tc := range cases {
		data := bytes.Repeat([]byte{byte(tc.size)}, tc.size)
		if tc.size == station.InlineBytes+1 {
			// Incompressible input exercises the raw payload branch.
			prng := rand.New(rand.NewPCG(5, 6))
			for i := range data {
				data[i] = byte(prng.Uint32())
			}
		}
		job, e := runOne(labFile{Name: "核验.txt", Data: data})
		if e != nil || job.State != "done" || !strings.Contains(job.Text, digestFile(data)) || !strings.Contains(job.Text, fmt.Sprintf("%d 字节", tc.size)) {
			t.Fatalf("%d: %+v %v", tc.size, job, e)
		}
		want := []string{"put"}
		if tc.parts > 0 {
			want = append(want, slices.Repeat([]string{"xfer.pc"}, station.Connections(tc.parts))...)
			for range tc.parts {
				want = append(want, "chunk")
			}
			want = append(want, "commit")
		}
		want = append(want, "run")
		if !slices.Equal(job.Trace[:min(len(job.Trace), len(want))], want) {
			t.Fatal(job.Trace, want)
		}
		st := s.gateway.LocalStatus().LastXfer
		if st == nil || st.Kind != "put" || st.Bytes != int64(tc.size) || st.Ms < 1 {
			t.Fatal(tc.size, st)
		}
	}
	before := s.seq
	if _, e := runOne(labFile{Name: "超限.txt", Data: make([]byte, gate.LocalAttachmentLimit+1)}); e == nil || s.seq != before {
		t.Fatal("oversize upload was not rejected before put")
	}
}

func TestLocalSlotChunkDedupAndGrant(t *testing.T) {
	s, e := openLocalSlot()
	if e != nil {
		t.Fatal(e)
	}
	defer s.close()
	files := []labFile{{Name: "重复.txt", Data: bytes.Repeat([]byte("x"), station.InlineBytes+1)}}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	s.gateway.State.Policy.Set = nil
	if job, err := s.run(ctx, "文件校验", files); err == nil || !slices.Equal(job.Trace, []string{"put"}) {
		t.Fatal(job, err)
	}
	s.gateway.State.Policy.Set = []string{"task"}
	// Reuse only when the caller explicitly keeps the same input batch.
	// Independent unscoped invocations start fresh batches.
	batch := &uploadAttempt{batch: s.seq + 1}
	for i, attempt := range []*uploadAttempt{batch, batch, nil, nil} {
		files[0].Name = fmt.Sprintf("重复-%d.txt", i)
		job, err := s.executeFixed(ctx, false, attempt, "文件校验", files)
		if err != nil || !strings.Contains(job.Text, digestFile(files[0].Data)) || slices.Contains(job.Trace, "chunk") != (i != 1) {
			t.Fatal(i, job, err)
		}
	}
}

func TestLocalSlotChunkOutput(t *testing.T) {
	s, e := openLocalSlot()
	if e != nil {
		t.Fatal(e)
	}
	defer s.close()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	for _, size := range []int{station.InlineBytes + 4096, station.ChunkSize + 4096} {
		raw := make([]byte, size)
		prng := rand.New(rand.NewPCG(7, 8))
		for i := range raw {
			raw[i] = byte(prng.Uint32())
		}
		job, err := s.run(ctx, "ZIP打包", []labFile{{Name: "样本.txt", Data: raw}})
		if err != nil || job.File == nil || job.State != "done" {
			t.Fatalf("%d: %v, %v", size, job.Trace, err)
		}
		want := []string{"get", "xfer.pc", "want"}
		if size > station.ChunkSize {
			want = []string{"get", "xfer.pc", "xfer.pc", "want", "want"}
		}
		want = append(want, "sum")
		i := slices.Index(job.Trace, "get")
		if i < 0 || !slices.Equal(job.Trace[i:], want) {
			t.Fatal(job.Trace)
		}
		checkPackedResult(t, job.File.Data, raw)
		st := s.gateway.LocalStatus().LastXfer
		if st == nil || st.Kind != "get" || st.Bytes != int64(len(job.File.Data)) || st.Ms < 1 {
			t.Fatal(st)
		}
	}
	if next, e := s.run(ctx, "自检", nil); e != nil || next.State != "done" {
		t.Fatal(next, e)
	}
}

func checkPackedResult(t *testing.T, data, raw []byte) {
	t.Helper()
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(z.File) != 1 || z.File[0].Name != "样本.txt" {
		t.Fatal("unexpected archive contents", err)
	}
	reader, err := z.File[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	out, err := io.ReadAll(io.LimitReader(reader, int64(len(raw))+1))
	if err != nil || !bytes.Equal(out, raw) {
		t.Fatal("ZIP content mismatch", err)
	}
}

func TestLocalSlotChunkOutputBeforeGet(t *testing.T) {
	ctx := context.WithValue(t.Context(), stationResultBudget{}, int64(station.InlineBytes+123))
	s := newSlot()
	for _, size := range []int64{-1, station.InlineBytes + 124, gate.LocalAttachmentLimit + 1} {
		v := labTask{ID: "test", Task: "ZIP打包", State: "done"}
		result := station.JobInfo{ID: v.ID, Task: v.Task, State: v.State}
		result.Output = &station.OutputFile{Path: "成果/packed-test.zip", Bytes: size}
		job, err := s.collectFixed(ctx, v, result, slotJobCheck{task: v.Task})
		if err == nil || job.File != nil || s.seq != 0 || len(job.Trace) != 0 {
			t.Fatal(size, job.Trace, err)
		}
		if size == station.InlineBytes+124 && !errors.Is(err, errHistoryCapacity) {
			t.Fatal(err)
		}
	}
}

func TestZoneChunkResultHistory(t *testing.T) {
	raw := make([]byte, 520<<10)
	rng := rand.New(rand.NewPCG(7, 8))
	for i := range raw {
		raw[i] = 'a' + byte(rng.Uint32N(26))
	}
	for _, tc := range []struct {
		name                string
		background, limited bool
	}{
		{"background", true, false}, {"wait-limit", true, true}, {"run-limit", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := collectionStart(t, false)
			file := dispatchMsg("doc", "")
			file.Message.Attachment = &wxbridge.Attachment{Name: "样本.txt", Data: raw}
			f.send(file, "buffer")
			f.send(dispatchMsg("caption", "@codex 打包"), "buffer")
			items := f.send(zoneInput{Op: "advance", Seconds: 4}, "flushed")["items"].([]row)
			if len(items) != 1 || items[0]["uploaded"] != 1 {
				t.Fatal(items)
			}
			q := zoneInput{Op: "act", ID: items[0]["id"].(string), Task: "ZIP打包"}
			if tc.background {
				q.Mode = "background"
				job := f.send(q, "submitted")["job"].(string)
				q = zoneInput{Op: "wait", ID: job}
			}
			h := f.z.history
			if tc.limited {
				// Only one small result slot remains after unrelated observations.
				budget, ok := f.z.eventBudget(q)
				if !ok || budget < station.InlineBytes {
					t.Fatal(budget)
				}
				occupied := int((budget - station.InlineBytes - 2) / 3 * 4)
				h.used += occupied
				limit, ok := f.z.eventBudget(q)
				if !ok || limit > station.InlineBytes+4 {
					t.Fatal(limit)
				}
				res := f.send(q, "failed")
				if res["reason"] != "result-capacity" || slices.Contains(res["requests"].([]string), "get") || len(f.z.offers) > 0 || h.full {
					t.Fatal(res)
				}
				h.used -= occupied
			} else {
				res := f.send(q, "completed")
				trace := res["requests"].([]string)
				i := slices.Index(trace, "get")
				if i < 0 || !slices.Equal(trace[i:], []string{"get", "xfer.pc", "want", "sum"}) {
					t.Fatal(trace)
				}
				job := h.Events[len(h.Events)-1].Outcome.Job
				if job.File == nil || len(job.File.Data) <= station.InlineBytes {
					t.Fatal("no large output")
				}
				checkPackedResult(t, job.File.Data, raw)
			}
			f.restart()
			if len(f.z.slots) != 0 || f.z.hasPendingJob() || f.z.history.full {
				t.Fatal("replay changed station or history")
			}
			f.send(zoneInput{Op: "advance", Seconds: 3}, "flushed")
			out := f.send(zoneInput{Op: "peek"}, "outbox")
			if tc.limited {
				if out["file"] != nil || !strings.Contains(strings.Join(out["parts"].([]string), ""), "容量不足") {
					t.Fatal(out)
				}
			} else if out["file"] == nil {
				t.Fatal("missing restored offer")
			}
			f.confirm(out)
			f.restart()
			f.reject(zoneInput{Op: "peek"})
		})
	}
}
