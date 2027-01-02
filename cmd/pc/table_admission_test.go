package main

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmagent"
)

// Feed real offline queue replies through the ordinary CLI parser and
// net.Pipe fixture. A missing input must never trigger another station's run.
func TestPCTableQueueReplies(t *testing.T) {
	stationTestHome(t)
	root := t.TempDir()
	disk, err := vmagent.OpenDiskProjects(root)
	if err != nil {
		t.Fatal(err)
	}
	defer disk.Close()
	area, err := vmagent.OpenFileArea(disk, -1)
	if err != nil {
		t.Fatal(err)
	}
	defer area.Close()
	folder, err := vmagent.OpenFolderService(area)
	if err != nil {
		t.Fatal(err)
	}
	defer folder.Close()
	for name, body := range map[string]string{"素材/空.csv": "", "素材/明细.csv": "商品,件数\n水果,2\n"} {
		if err := os.WriteFile(filepath.Join(root, vmagent.DesktopDir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, task := range []string{"表格概览", "表格统计", "表格转Excel", "表格查询"} {
		t.Run(task, func(t *testing.T) {
			jobs := vmagent.NewFixedJobs(folder, 1)
			defer jobs.Close()
			ask := func(op string, body any) proto.Msg {
				t.Helper()
				req, err := proto.NewMsg(op, 1, body)
				if err != nil {
					t.Fatal(err)
				}
				reply, err := jobs.Handle(t.Context(), req)
				if err != nil || reply.ID != 1 {
					t.Fatal(reply, err)
				}
				return reply
			}
			cli := func(reply proto.Msg, op string, args ...string) (string, error) {
				t.Helper()
				f := pcFixture{t: t, replies: []proto.Msg{reply}}
				out, err := capturePCStdout(t, func() error { return f.command(syntheticMulti, args...) })
				if len(f.paths) != 1 || len(f.calls) != 1 || f.calls[0]["t"] != op {
					t.Fatal("wrong station or unexpected follow-up", f.paths, f.calls)
				}
				return out, err
			}
			for _, path := range []string{"素材/空.csv", "素材/缺失.csv", "素材/明细.csv"} {
				args := []string{path}
				if task == "表格查询" {
					args = append(args, "SELECT * FROM 表")
				}
				first := ask("run", station.TaskRequest{Task: task, Args: args})
				cmd := append([]string{"run", task}, args...)
				if path != "素材/明细.csv" {
					var refusal proto.ErrorBody
					if first.T != "error" || first.Decode(&refusal) != nil || refusal.Msg == "" {
						t.Fatal(first)
					}
					for _, call := range [][]string{cmd, append(cmd, "--bg")} {
						out, err := cli(first, "run", call...)
						var remote *remoteError
						if out != "" || pcExitCode(err) != 1 || !errors.As(err, &remote) || remote.Code != refusal.Code || remote.Msg != refusal.Msg {
							t.Fatal("wrong refusal", out, err)
						}
					}
					continue
				}
				var info station.JobInfo
				if first.T != "reply" || first.Decode(&info) != nil || info.ID == "" {
					t.Fatal(first)
				}
				start, err := cli(first, "run", append(cmd, "--bg")...)
				if err != nil || !strings.HasPrefix(start, info.ID+"  "+task+"  ") {
					t.Fatal(start, err)
				}
				done := first
				deadline := time.After(5 * time.Second)
				for !fixedJobDone(info.State) {
					select {
					case <-deadline:
						t.Fatal("local queue did not finish")
					case <-jobs.Changes():
					}
					done = ask("wait", station.TaskAction{ID: info.ID})
					if done.Decode(&info) != nil {
						t.Fatal(done)
					}
				}
				header := info.ID + "  " + task + "  已完成  " + task + "完成\n"
				if text, err := cli(done, "wait", "wait", info.ID); err != nil || !strings.HasPrefix(text, header) {
					t.Fatal(text, err)
				}
				list, err := proto.NewMsg("reply", 1, station.JobsReply{Jobs: jobs.Summaries()})
				if err != nil {
					t.Fatal(err)
				}
				if text, err := cli(list, "jobs", "jobs"); err != nil || text != header {
					t.Fatal(text, err)
				}
				data, err := cli(list, "jobs", "--json", "jobs")
				var rows []map[string]string
				if err != nil || json.Unmarshal([]byte(data), &rows) != nil || len(rows) != 1 ||
					!maps.Equal(rows[0], map[string]string{"id": info.ID, "task": task, "state": "done"}) {
					t.Fatal(data, err)
				}
			}
		})
	}
}
