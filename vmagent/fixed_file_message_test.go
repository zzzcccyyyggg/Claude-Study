package vmagent

import (
	"context"
	"errors"
	"maps"
	"strings"
	"testing"
	"time"

	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmproto"
)

func TestFixedFileCompletion(t *testing.T) {
	f := newTestFolder(t, -1)
	jobs := NewFixedJobs(f, 1)
	defer jobs.Close()

	const src = "素材/样本.csv"
	data := []byte("名称,数量\n茶,3\n")
	digest := folderSHA(data)
	if put, err := f.put(t.Context(), proto.PutReq{Path: src, Size: int64(len(data)), Data: data, Sha256: digest}); err != nil || !put.Done {
		t.Fatal(put, err)
	}

	var request uint64
	ask := func(kind string, body any) station.JobInfo {
		t.Helper()
		request++
		m, err := proto.NewMsg(kind, request, body)
		if err != nil {
			t.Fatal(err)
		}
		r, err := jobs.Handle(t.Context(), m)
		var info station.JobInfo
		if err != nil || r.ID != request || r.T != "reply" || r.Decode(&info) != nil || info.ID == "" {
			t.Fatalf("%s: %v %s", kind, err, r.Body)
		}
		if info.State == "failed" {
			var fields map[string]string
			want := map[string]string{"id": info.ID, "task": info.Task, "state": "failed", "message": info.Message}
			if r.Decode(&fields) != nil || !maps.Equal(fields, want) {
				t.Fatal("failure included extra fields", string(r.Body))
			}
		}
		return info
	}
	check := func(task, state, message string, args ...string) station.JobInfo {
		t.Helper()
		info := ask("run", station.TaskRequest{Task: task, Args: args})
		id := info.ID
		until := time.Now().Add(5 * time.Second)
		for !finished(info.State) {
			if info.ID != id || info.Task != task || info.Message != "" || time.Now().After(until) {
				t.Fatal("nonterminal", info)
			}
			time.Sleep(time.Millisecond)
			info = ask("wait", station.TaskAction{ID: id})
		}
		for _, got := range []station.JobInfo{info, ask("wait", station.TaskAction{ID: id}), ask("cancel", station.TaskAction{ID: id})} {
			if got.ID != id || got.Task != task || got.State != state || got.Step != "" || got.Message != message {
				t.Errorf("%s final state=%s step=%q message=%q, want %s %q", task, got.State, got.Step, got.Message, state, message)
				break
			}
		}

		// The list should have the same text, without a file result.
		m, err := proto.NewMsg("jobs", 100, station.JobsReply{Jobs: jobs.Summaries()})
		var list struct{ Jobs []map[string]string }
		want := map[string]string{"id": id, "task": task, "state": state}
		if message != "" {
			want["message"] = message
		}
		if err != nil || m.Decode(&list) != nil || len(list.Jobs) == 0 || !maps.Equal(list.Jobs[0], want) {
			t.Errorf("jobs: want %v, got %s (%v)", want, m.Body, err)
		}
		return info
	}

	for _, args := range [][]string{{src}, {src, strings.ToUpper(digest)}} {
		got := check("文件校验", "done", "文件校验完成", args...)
		if got.Checksum == nil || got.Checksum.SHA256 != digest || got.Checksum.Bytes != int64(len(data)) {
			t.Fatal(got.Checksum)
		}
	}
	packed := check("ZIP打包", "done", "ZIP打包完成", src)
	if packed.Output == nil || packed.Output.Path != "成果/packed-"+packed.ID+".zip" || packed.Output.Bytes <= 0 {
		t.Fatal(packed.Output)
	}
	unpacked := check("ZIP解包", "done", "ZIP解包完成", packed.Output.Path)
	if unpacked.Unpacked == nil || unpacked.Unpacked.Files != 1 || unpacked.Unpacked.Bytes != int64(len(data)) {
		t.Fatal(unpacked.Unpacked)
	}

	bad := check("文件校验", "failed", "SHA-256 不一致，实际 SHA-256："+digest, src, strings.Repeat("0", 64))
	if bad.Checksum != nil || bad.Output != nil || bad.Unpacked != nil {
		t.Fatal("mismatch published a successful result")
	}
	check("文件校验", "failed", "找不到输入文件", "素材/不存在.txt", digest)
	check("ZIP打包", "failed", "找不到输入文件", "素材/不存在.txt")
	check("ZIP解包", "failed", "找不到输入文件", "素材/不存在.zip")
	check("自检", "done", "离线任务目录读写校验通过")
	check("表格概览", "done", "表格概览完成", src)
}

func TestFixedFileMismatchSource(t *testing.T) {
	f := newTestFolder(t, -1)
	q := station.TaskRequest{Task: "文件校验", Args: []string{"素材/新文件.txt", strings.Repeat("1", 64)}}
	if err := q.Validate(); err != nil {
		t.Fatal(err)
	}
	// The message must be based on the current file, including when a
	// second task reads a different version under the same name.
	for _, data := range [][]byte{[]byte("abc"), {}} {
		put, err := f.put(t.Context(), proto.PutReq{Path: q.Args[0], Size: int64(len(data)), Data: data, Sha256: folderSHA(data), Force: true})
		if err != nil || !put.Done {
			t.Fatal(put, err)
		}
		out, err := f.perform(t.Context(), "check", q)
		var failure *vmproto.Error
		if !errors.As(err, &failure) || failure.Code != "checksum" || failure.Msg != "SHA-256 不一致，实际 SHA-256："+folderSHA(data) ||
			out.Checksum != nil || out.Output != nil || out.Unpacked != nil {
			t.Fatal(out, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if out, err := f.perform(ctx, "stopped", q); !errors.Is(err, context.Canceled) || out.Checksum != nil {
		t.Fatal("cancelled task produced a digest", err)
	}
	if taskError(errFolderChecksum) != "文件内容和校验值不一致" {
		t.Fatal("file transfer error was changed")
	}
}

func TestFixedFileCancellationMessage(t *testing.T) {
	f := newTestFolder(t, -1)
	jobs := NewFixedJobs(f, 1)
	defer jobs.Close()
	f.lane <- struct{}{}
	defer func() { <-f.lane }()
	for i, task := range []string{"ZIP打包", "文件校验", "ZIP解包"} {
		r, err := jobs.submit(station.TaskRequest{Task: task, Args: []string{"素材/样本.zip"}})
		if err != nil {
			t.Fatal(err)
		}
		want := "queued"
		if i == 0 {
			want = "running"
		}
		if got, err := jobs.action(r.info.ID, false); err != nil || got.State != want || got.Message != "" {
			t.Fatal(got, err)
		}
	}
	// Cancel the queued entries first so neither of them can start.
	for _, job := range jobs.List(false) {
		if got, err := jobs.action(job.ID, true); err != nil || got.Message != "" {
			t.Fatal(got, err)
		}
	}
	for _, r := range jobs.rows {
		if got := waitFixed(t, r); got.State != "cancelled" || got.Message != "" || got.Step != "" {
			t.Fatal(got)
		}
	}
}
