package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"wscompute/proto"
)

func TestPCTableAdmission(t *testing.T) {
	for _, withGuest := range []bool{false, true} {
		for _, task := range []string{"表格概览", "表格统计", "表格查询", "表格转Excel"} {
			t.Run(fmt.Sprintf("%s/guest=%t", task, withGuest), func(t *testing.T) {
				s, err := openSlotMode(stationToolset{}, withGuest)
				if err != nil {
					t.Fatal(err)
				}
				defer s.close()
				prefix := "badcsv "
				var params []string
				if task == "表格查询" {
					prefix = "badtable "
					params = []string{"SELECT * FROM 表"}
				}
				for _, background := range []bool{false, true} {
					got, err := s.executeFixed(t.Context(), background, nil, task, []labFile{{Name: "空.csv"}}, params...)
					if err == nil || !strings.HasPrefix(err.Error(), prefix) || got.ID != "" || got.Receipt != nil ||
						!slices.Equal(got.Trace, []string{"put", "run"}) || len(s.checks) != 0 {
						t.Fatal("empty input should stop at run", background, got, err)
					}
					if list, err := s.list(t.Context()); err != nil || len(list) != 0 {
						t.Fatal("unaccepted run entered jobs", list, err)
					}
				}
				got, err := s.run(t.Context(), task, []labFile{{Name: "有效.csv", Data: []byte("商品,数量\n苹果,2\n")}}, params...)
				if err != nil || got.State != "done" || got.ID == "" {
					t.Fatal("a valid task should still run", got, err)
				}
				list, err := s.list(t.Context())
				if err != nil || len(list) != 1 || list[0].ID != got.ID || list[0].Message != task+"完成" {
					t.Fatal(list, err)
				}
			})
		}
	}
}

func TestPCTableMessageHistory(t *testing.T) {
	for _, task := range []string{"表格概览", "表格统计", "表格查询", "表格转Excel"} {
		for _, bg := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/bg=%t", task, bg), func(t *testing.T) {
				f := collectionStart(t, false)
				sent := assistantFolderTurn(f, "codex", "销售.csv", "商品,数量\n苹果,2\n")
				args := []string{"run", task, nativeInput + "销售.csv"}
				if task == "表格查询" {
					args = append(args, "SELECT * FROM 表")
				}
				var early row
				if bg {
					start := f.send(pcObservation(sent, append(args, "--bg")...), "submitted")
					id := start["job"].(string)
					early = cancelFinished(f, sent, id, "done")
					args = []string{"wait", id}
				}
				out := f.send(pcObservation(sent, args...), "completed")
				id := out["job"].(string)
				message := task + "完成"
				line := id + "  " + task + "  已完成  " + message
				text, _ := out["stdout"].(string)
				if out["exit_code"] != 0 || strings.Count(text, line+"\n") != 1 || bg && out["stdout"] != early["stdout"] {
					t.Fatal("unexpected terminal receipt", out, early)
				}
				event := len(f.z.history.Events) - 1
				jobs := f.send(pcObservation(sent, "jobs"), "jobs")
				public, ok := jobs["jobs"].([]proto.ActiveJob)
				if !ok || len(public) != 1 || public[0] != (proto.ActiveJob{ID: id, Task: task, State: "done"}) ||
					jobs["stdout"] != line || len(f.z.history.Events) != event+1 {
					t.Fatal("unexpected job list or additional event", jobs)
				}
				f.restart()
				if turn := f.z.turns[sent["id"].(string)]; turn.stationAnswer != out["result"] ||
					strings.Contains(turn.stationAnswer, message) || len(f.z.slots) != 0 {
					t.Fatal("completion mixed with the chat summary or caused a repeated task")
				}
				if !bg {
					// Release 0.1.77 has matching progress and results, without
					// a final message. Reopening must preserve its original hash.
					replayFileMessage(f, event, out, message, "")
				}
			})
		}
	}
}
