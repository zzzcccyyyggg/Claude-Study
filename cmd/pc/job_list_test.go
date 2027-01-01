package main

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"wscompute/proto"
	"wscompute/station"
)

func TestPCJobsDetailsAndCompactJSON(t *testing.T) {
	stationTestHome(t)
	rows := []station.JobSummary{
		{ActiveJob: proto.ActiveJob{ID: "a", Task: "ZIP打包", State: "running"}, Step: "处理中", Message: "还有两项"},
		{ActiveJob: proto.ActiveJob{ID: "b", Task: "自检", State: "queued"}},
		{ActiveJob: proto.ActiveJob{ID: "c", Task: "文件校验", State: "failed"}, Message: "找不到输入文件"},
		{ActiveJob: proto.ActiveJob{ID: "d", Task: "图片裁剪", State: "cancelling"}, Step: "收尾\n" + strings.Repeat("图", 120), Message: "一\u202e二" + strings.Repeat("字", 300)},
	}
	reply, err := proto.NewMsg("reply", 1, station.JobsReply{Jobs: rows})
	if err != nil {
		t.Fatal(err)
	}
	query := func(args ...string) string {
		t.Helper()
		f := pcFixture{t: t, replies: []proto.Msg{reply}}
		out, e := capturePCStdout(t, func() error { return f.command(syntheticMulti, args...) })
		if e != nil || len(f.calls) != 1 || f.calls[0]["t"] != "jobs" {
			t.Fatal(out, e, f.calls)
		}
		return out
	}
	want := "a  ZIP打包  运行中  处理中  还有两项\n" +
		"b  自检  排队中\n" +
		"c  文件校验  失败  找不到输入文件\n" +
		"d  图片裁剪  正在取消  收尾?" + strings.Repeat("图", 117) + "  一?二" + strings.Repeat("字", 297) + "\n"
	if got := query("jobs"); got != want {
		t.Fatalf("stdout=%q want=%q", got, want)
	}
	var compact []map[string]string
	for _, row := range rows {
		compact = append(compact, map[string]string{"id": row.ID, "task": row.Task, "state": row.State})
	}
	for _, args := range [][]string{{"--json", "jobs"}, {"jobs", "--json"}} {
		out := query(args...)
		var got []map[string]string
		if json.Unmarshal([]byte(out), &got) != nil || !reflect.DeepEqual(got, compact) {
			t.Fatal(out)
		}
	}
}
