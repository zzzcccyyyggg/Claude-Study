package main

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"wscompute/proto"
	"wscompute/station"
)

func TestPCImageBatchValidatesEntireListBeforeDial(t *testing.T) {
	stationTestHome(t)
	for _, tail := range []string{"素材/b.txt", "素材/CON.jpg", "素材/../x.png", "素材/a.png/", "素材/a\n.jpg"} {
		f := pcFixture{t: t}
		err := f.command(syntheticMulti, "run", "图片批量", "转格式", "jpg", "素材/a.jpg", "素材/b.png", tail)
		if pcExitCode(err) != 2 || len(f.paths) != 0 {
			t.Errorf("bad last path %q dialed %v, result %v", tail, f.paths, err)
		}
	}
	plan, err := parseFixedPlan([]string{"图片批量", "裁剪", "0", "12", "16", "34", "素材/a.jpg", "素材/a.jpg", "--bg"})
	if err != nil || len(plan.requests) != 2 || !plan.background {
		t.Fatalf("batch plan %+v: %v", plan, err)
	}
	for _, q := range plan.requests {
		if q.Task != "图片裁剪" || !reflect.DeepEqual(q.Args, []string{"素材/a.jpg", "0", "12", "16", "34"}) {
			t.Fatalf("invalid per-image request %+v", q)
		}
	}
}

func TestPCImageBatchFIFOAndJSON(t *testing.T) {
	stationTestHome(t)
	f := pcFixture{t: t, replies: []proto.Msg{
		pcReply("reply", `{"task":"图片转格式","id":"a","state":"queued"}`),
		pcReply("reply", `{"task":"图片转格式","id":"b","state":"queued"}`),
		pcReply("error", `{"code":"busy"}`),
		pcReply("reply", `{"task":"图片转格式","id":"a","state":"failed"}`),
		pcReply("reply", `{"task":"图片转格式","id":"c","state":"queued"}`),
		pcReply("reply", `{"task":"图片转格式","id":"b","state":"done","output":{"path":"成果/image-b.jpg","bytes":42}}`),
		pcReply("reply", `{"task":"图片转格式","id":"c","state":"cancelled"}`),
	}}
	out, err := capturePCStdout(t, func() error {
		return f.command(syntheticMulti, "--json", "run", "图片批量", "转格式", "JPG", "素材/1.png", "素材/2.png", "素材/3.png")
	})
	var rows []imageReceipt
	if pcExitCode(err) != 1 || json.Unmarshal([]byte(out), &rows) != nil || len(rows) != 3 {
		t.Fatalf("unexpected JSON %q, %v", out, err)
	}
	for i, state := range []string{"failed", "done", "cancelled"} {
		if rows[i].Job == nil || rows[i].Job.State != state || rows[i].Error != "" {
			t.Errorf("result %d: %+v", i, rows[i])
		}
	}
	var commands []string
	for _, call := range f.calls {
		body := call["body"].(json.RawMessage)
		if call["t"] == "run" {
			var q station.TaskRequest
			if json.Unmarshal(body, &q) != nil || q.Task != "图片转格式" || len(q.Args) != 2 || q.Args[1] != "JPG" {
				t.Fatalf("unexpected task %s", body)
			}
			commands = append(commands, q.Args[0])
		} else {
			var q station.TaskAction
			if call["t"] != "wait" || json.Unmarshal(body, &q) != nil {
				t.Fatalf("unexpected action %+v", call)
			}
			commands = append(commands, q.ID)
		}
	}
	want := []string{"素材/1.png", "素材/2.png", "素材/3.png", "a", "素材/3.png", "b", "c"}
	if len(f.paths) != 1 || !reflect.DeepEqual(commands, want) {
		t.Fatalf("incorrect request order %v, stations %v", commands, f.paths)
	}
}

func TestPCImageBatchDoesNotRetryAmbiguousSubmission(t *testing.T) {
	stationTestHome(t)
	first := pcReply("reply", `{"task":"图片转格式","id":"a","state":"queued"}`)
	busy := pcReply("error", `{"code":"busy"}`)
	for _, lost := range []proto.Msg{
		pcReply("error", `{"code":"unauthorized"}`),
		pcReply("error", `{"code":"notfound"}`),
		pcReply("reply", `{"task":"图片转格式","id":"wrong","state":"failed"}`),
		{T: "disconnect"},
	} {
		f := pcFixture{t: t, replies: []proto.Msg{first, busy, lost}}
		err := f.command(syntheticMulti, "run", "图片批量", "转格式", "jpg", "素材/a.png", "素材/b.png")
		if err == nil || len(f.paths) != 1 || len(f.calls) != 3 || f.calls[2]["t"] != "wait" {
			t.Fatalf("retried despite an unconfirmed wait receipt: %v, %v", f.calls, err)
		}
	}
	for _, refusal := range []proto.Msg{
		pcReply("error", `{"code":"busy","unknown":true}`),
		pcReply("error", `{"code":"disabled","code":"busy"}`),
		pcReply("error", `{"code":"unauthorized"}`),
		pcReply("error", `{"code":"offline"}`),
		{T: "disconnect"},
	} {
		f := pcFixture{t: t, replies: []proto.Msg{first, refusal}}
		out, err := capturePCStdout(t, func() error {
			return f.command(syntheticMulti, "run", "图片批量", "转格式", "jpg", "素材/a.png", "素材/b.png", "素材/c.png", "--json")
		})
		var rows []imageReceipt
		if err == nil || len(f.paths) != 1 || json.Unmarshal([]byte(out), &rows) != nil || len(rows) != 3 ||
			rows[0].Job == nil || rows[0].Job.ID != "a" || rows[1].Error == "" || rows[2].Error != "未提交" {
			t.Fatalf("ambiguous request result: %s %+v, %v", out, f.paths, err)
		}
	}
}

func TestPCImageBatchRejectsDuplicateAndUnsafeReceipts(t *testing.T) {
	stationTestHome(t)
	first := pcReply("reply", `{"task":"图片转格式","id":"a","state":"queued"}`)
	for _, invalid := range []proto.Msg{
		first,
		pcReply("reply", `{"task":"图片转格式","id":"vm-abcdefghijklmnopqrstuvwxyz","state":"queued"}`),
		pcReply("reply", `{"task":"自检","id":"b","state":"done"}`),
		pcReply("reply", `{"task":"图片转格式","id":"b","state":"done","output":{"path":"成果/image-a.png","bytes":1}}`),
		pcReply("reply", `{"task":"图片转格式","id":"b","state":"done","output":{"path":"成果/image-b.png","bytes":4294967296}}`),
	} {
		f := pcFixture{t: t, replies: []proto.Msg{first, invalid}}
		out, err := capturePCStdout(t, func() error {
			return f.command(syntheticMulti, "run", "图片批量", "转格式", "jpg", "素材/a.png", "素材/b.png", "--bg", "--json")
		})
		var rows []imageReceipt
		if pcExitCode(err) != 1 || json.Unmarshal([]byte(out), &rows) != nil || len(rows) != 2 ||
			rows[1].Job != nil || rows[1].Error == "" || strings.Contains(out, "image-a.png") {
			t.Fatalf("unsafe job leaked into JSON: %q %v", out, err)
		}
	}
}
