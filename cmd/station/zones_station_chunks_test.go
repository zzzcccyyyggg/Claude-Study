package main

import (
	"bytes"
	"context"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"
	"wscompute/gate"
	"wscompute/station"
)

func TestLocalSlotChunkBoundaries(t *testing.T) {
	s, e := openLocalSlot()
	if e != nil {
		t.Fatal(e)
	}
	defer s.close()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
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
		job, e := s.run(ctx, "文件校验", []labFile{{Name: "核验.txt", Data: data}})
		if e != nil || job.State != "done" || !strings.Contains(job.Text, digestFile(data)) || !strings.Contains(job.Text, fmt.Sprintf("%d 字节", tc.size)) {
			t.Fatalf("%d: %+v %v", tc.size, job, e)
		}
		want := []string{"put"}
		if tc.parts > 0 {
			want = append(want, "xfer.pc")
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
	if _, e := s.run(ctx, "文件校验", []labFile{{Name: "超限.txt", Data: make([]byte, gate.LocalAttachmentLimit+1)}}); e == nil || s.seq != before {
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
	for i := range 2 {
		job, err := s.run(ctx, "文件校验", files)
		if err != nil || !strings.Contains(job.Text, digestFile(files[0].Data)) || slices.Contains(job.Trace, "chunk") != (i == 0) {
			t.Fatal(i, job, err)
		}
	}
}

func TestLocalSlotChunkOutputLimit(t *testing.T) {
	s, e := openLocalSlot()
	if e != nil {
		t.Fatal(e)
	}
	defer s.close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	raw := make([]byte, station.InlineBytes+4096)
	prng := rand.New(rand.NewPCG(7, 8))
	for i := range raw {
		raw[i] = byte(prng.Uint32())
	}
	job, err := s.run(ctx, "ZIP打包", []labFile{{Name: "样本.txt", Data: raw}})
	if err == nil || err.Error() != "成果超出演示下载范围" || job.File != nil || !slices.Contains(job.Trace, "commit") || slices.Contains(job.Trace, "get") {
		t.Fatal(job, err)
	}
	if next, e := s.run(ctx, "自检", nil); e != nil || next.State != "done" {
		t.Fatal(next, e)
	}
}
