package main

import (
	"bufio"
	"encoding/json"
	"path"
	"strings"
	"testing"
)

func TestPCTreeReservationAfterFailure(t *testing.T) {
	// A checksum failure follows GetBudget.reserve. Failing to create the
	// destination directory happens earlier and doesn't use the allowance.
	const root = "成果/unpacked-example/"
	q := zoneInput{Op: "pc-get", ID: "item-one", Slot: 2, Mode: "tree",
		Params: []string{root + "A", root + "B", pcOutDir}, TreeEvents: []pcTreeEvent{{1, "failed"}}}
	batch := []pcTreeEntry{{"a", 20_000_000}, {"b", 20_000_000}, {"c", 20_000_000}, {"d", 20_000_000}, {"e", 1}}
	o := &recordedJob{Tree: &pcTreeReceipt{Job: "example", Lists: [][]pcTreeEntry{{{"a", 20_000_000}}, batch}},
		Members: []labTask{treeFailure("example", "failed")}}
	if !validTreeOutcome(q, o, 33) || validTreeOutcome(q, o, 32) {
		t.Fatal("failed transfer did not reduce the next directory allowance")
	}
	if got := treeBudgetError(root+"B", batch, 20_000_000); !strings.Contains(got, "5 个文件） 有 76.3 MB，本次还可取 76.3 MB") {
		t.Fatal(got)
	}
	q.Mode = "tree-yes"
	if validTreeOutcome(q, o, 33) {
		t.Fatal("accepted missing transfers with --yes")
	}
	q.Mode = "tree"
	q.TreeEvents[0].Code = "write"
	o.Members[0] = treeFailure("example", "write")
	if validTreeOutcome(q, o, 33) {
		t.Fatal("local write preparation consumed the download budget")
	}
}

func TestPCTreeLocalConflicts(t *testing.T) {
	f := collectionStart(t, false)
	sent, paths := multiGetSource(f, "codex", []string{
		"old/a.txt", "old/b.txt/detail.txt", "new/a.txt/part.txt", "new/b.txt", "new/c.txt",
	}, []string{"old", "detail", "bad", "conflict", "good"})
	dest := strings.TrimSuffix(pcOutDir, "/")
	f.send(pcObservation(sent, "get", "-r", path.Dir(paths[0]), dest), "pc-get")
	for _, flag := range []string{"-r", "-rf"} {
		r := f.send(pcObservation(sent, "get", flag, path.Dir(paths[3]), dest), "pc-get")
		items := r["files"].([]row)
		if r["exit_code"] != 1 || len(items) != 3 || items[2]["reason"] != "parent-file" || items[1]["state"] != "done" ||
			!strings.Contains(r["stdout"].(string), "这里写不了") {
			t.Fatal(r)
		}
		if flag == "-r" && items[0]["state"] != "kept" || flag == "-rf" && (items[0]["reason"] != "directory" ||
			!strings.Contains(r["stdout"].(string), "是链接或文件夹，不覆盖")) {
			t.Fatal(r)
		}
	}
	f.restart()
	turn := f.z.turns[sent["id"].(string)]
	if len(turn.treeFiles) != 1 || string(turn.treeFiles[pcOutDir+"b.txt/detail.txt"].Data) != "detail" ||
		len(turn.members) != 2 || turn.members[0].digest != digestFile([]byte("old")) || turn.members[1].digest != digestFile([]byte("good")) {
		t.Fatal(turn.treeFiles, turn.members)
	}
}

func TestPCTreeSourceFailureContinues(t *testing.T) {
	f := collectionStart(t, false)
	sent, paths := multiGetSource(f, "codex", []string{"A/one.txt", "B/two.txt", "plain.txt"}, []string{"one", "two", "plain"})
	a, b, root := path.Dir(paths[0]), path.Dir(paths[1]), path.Dir(paths[2])
	for dest, expected := range map[string]int{"missing": 2, "missing/": 1} {
		reply := f.send(pcObservation(sent, "get", "-r", a, b, dest), "pc-get")
		if reply["exit_code"] != expected || (expected == 2) != strings.HasPrefix(reply["stderr"].(string), "用法：") ||
			reply["stdout"] != "" || len(reply["files"].([]row)) != 0 {
			t.Fatal(reply)
		}
	}
	q := pcObservation(sent, "get", "-r", a, paths[2], root+"/absent", b, pcOutDir)
	for _, want := range []string{"done", "kept"} {
		r := f.send(q, "pc-get")
		files := r["files"].([]row)
		if r["exit_code"] != 1 || len(files) != 2 || files[0]["state"] != want || files[1]["state"] != want ||
			r["stderr"] != "「"+paths[2]+"」 是文件，不是文件夹（取一个文件不用加 -r）\n文件或文件夹不存在" {
			t.Fatal(r)
		}
	}
	f.restart()
	turn := f.z.turns[q.ID]
	if len(turn.treeFiles) != 2 || string(turn.treeFiles[pcOutDir+"B/two.txt"].Data) != "two" {
		t.Fatal(turn.treeFiles)
	}
}

// Interrupt a real relay request after a valid listing. Leave the fault
// observation field empty to exercise actual relay error handling.
type treeBrokenWire struct {
	*deferredWorkerWire
	op, target string
	checksum   bool
}

func (w *treeBrokenWire) Write(raw []byte) (int, error) {
	var up workspaceUp
	if json.Unmarshal(raw, &up) != nil || up.Call == nil {
		return 0, errWorker
	}
	if q := up.Call.Folder; q != nil && q.Op == w.op && q.Path == w.target {
		reply := stationReply{Failed: true, Disconnected: !w.checksum, ChecksumFailed: w.checksum}
		return len(raw), json.NewEncoder(&w.replies).Encode(workspaceDown{Answer: &reply})
	}
	return w.deferredWorkerWire.Write(raw)
}

func TestPCTreeInterruptedRelay(t *testing.T) {
	for _, stop := range []string{"get", "list", "checksum"} {
		t.Run(stop, func(t *testing.T) {
			f := collectionStart(t, false)
			sent, paths := multiGetSource(f, "codex", []string{"A/a.txt", "B/b.txt", "C/c.txt"}, []string{"first", "second", "last"})
			orig := f.z.slots[1]
			key := stationAddress{Comm: "ws01", Work: "ws02", Slot: 1, Allocation: 1}
			w := &treeBrokenWire{deferredWorkerWire: &deferredWorkerWire{ctx: t.Context(), p: &zoneSupervisor{
				stations: map[stationAddress]*ownedStation{key: {slot: orig}}}}, op: "pc-get", target: paths[1], checksum: stop == "checksum"}
			if stop == "list" {
				w.op, w.target = "pc-tree-ls", path.Dir(paths[1])
			}
			pipe := &workspacePipe{in: bufio.NewScanner(&w.replies), out: json.NewEncoder(w)}
			q := pcObservation(sent, "get", "-r", path.Dir(paths[0]), path.Dir(paths[1]), path.Dir(paths[2]), pcOutDir)
			f.z.slots[1] = &localSlot{proxy: &slotProxy{pipe: pipe, address: key}}
			r, err := f.z.event(t.Context(), q)
			f.z.slots[1] = orig
			if err != nil || r["action"] != "pc-get" {
				t.Fatal(err, r)
			}
			retained := 1
			last := "first"
			if w.checksum {
				retained, last = 2, "last"
				if r["exit_code"] != 1 || len(r["files"].([]row)) != 3 {
					t.Fatal(r)
				}
			} else if r["exit_code"] != 3 || strings.Contains(r["stderr"].(string), "再运行") != (stop == "get") {
				t.Fatal(r)
			}
			history := f.z.history.Events
			status := history[len(history)-1].Outcome.Job.Status
			if status == nil || status.LastXfer == nil || status.LastXfer.Bytes != int64(len(last)) || len(f.z.turns[q.ID].treeFiles) != retained {
				t.Fatal("last successful transfer lost", status)
			}
			files := f.send(q, "pc-get")["files"].([]row)
			if len(files) != 3 || files[0]["state"] != "kept" || files[1]["state"] != "done" || (files[2]["state"] == "kept") != w.checksum {
				t.Fatal(files)
			}
			f.restart()
			if len(f.z.turns[q.ID].treeFiles) != 3 {
				t.Fatal("files lost on replay")
			}
		})
	}
}
