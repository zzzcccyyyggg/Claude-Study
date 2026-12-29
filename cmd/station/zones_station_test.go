package main

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
	"time"
)

func TestLocalSlotTransfer(t *testing.T) {
	s, e := openLocalSlot()
	if e != nil {
		t.Fatal(e)
	}
	defer s.close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	files := []labFile{{Name: "明细.csv", Data: []byte("name,count\nbox,5\n")}}
	for _, kind := range []string{"文件校验", "表格概览", "表格统计", "表格转Excel", "ZIP打包"} {
		r, e := s.run(ctx, kind, files)
		if e != nil || r.State != "done" || r.ID == "" || r.Text == "" {
			t.Fatalf("%s %#v %v", kind, r, e)
		}
		if kind == "ZIP打包" {
			if r.File == nil {
				t.Fatal("missing delivery")
			}
			z, e := zip.NewReader(bytes.NewReader(r.File.Data), int64(len(r.File.Data)))
			if e != nil || len(z.File) != 1 || z.File[0].Name != "明细.csv" {
				t.Fatal("bad zip", e)
			}
			f, e := z.File[0].Open()
			if e != nil {
				t.Fatal(e)
			}
			got, e := io.ReadAll(f)
			f.Close()
			if e != nil || !bytes.Equal(got, files[0].Data) {
				t.Fatal("contents", e)
			}
		}
		if kind == "文件校验" && !strings.Contains(r.Text, digestFile(files[0].Data)) {
			t.Fatal("incorrect digest")
		}
	}
	before := s.seq
	if _, e := s.run(ctx, "exec", files); e == nil || s.seq != before {
		t.Fatal("unexpected command")
	}
	if _, e := s.run(ctx, "文件校验", []labFile{{Name: "../bad"}}); e == nil || s.seq != before {
		t.Fatal("unexpected path")
	}
	s.gateway.State.Policy.Set = nil
	if _, e := s.run(ctx, "自检", nil); e == nil {
		t.Fatal("policy")
	}
}
