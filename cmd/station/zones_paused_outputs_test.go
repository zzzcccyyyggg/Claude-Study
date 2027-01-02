package main

import (
	"bytes"
	"slices"
	"testing"

	"wscompute/wxbridge"
)

func pausedOutputMarkers(f *collectionFlow) int {
	count := 0
	for _, e := range f.z.history.Events {
		if e.PausedOutputs {
			count++
		}
	}
	return count
}

func pausedOutputStart(t *testing.T) *collectionFlow {
	t.Helper()
	f := collectionStart(t, false)
	f.send(turnsRoster("主控", "乙方"), "roster")
	answerTurn(f, "乙方", "paused-owner")
	f.send(directoryPut("结果.txt", "乙方合成结果"), "workspace-output")
	f.send(zoneInput{Op: "mode", Mode: "manual", Sequence: 1}, "mode")
	return f
}

func TestPausedOutputClocks(t *testing.T) {
	for _, clock := range []string{"advance", "bridge-tick", "mixed"} {
		t.Run(clock, func(t *testing.T) {
			f := pausedOutputStart(t)
			peek := zoneInput{Op: "dispatch-peek"}
			for i := range 2 {
				if clock == "advance" || clock == "mixed" && i == 0 {
					scanOutputs(f, 1)
				} else if tick := f.tick(bridgeTickInput{ElapsedMS: 10000}); tick["state"] != "paused" {
					t.Fatal(tick)
				}
				f.reject(peek)
				f.restart()
				if got := f.send(zoneInput{Op: "status"}, "status")["notices"]; got != i {
					t.Fatalf("after stable scan %d: got %v queued notices, want %d", i+1, got, i)
				}
			}
			f.send(zoneInput{Op: "mode", Mode: "auto", Sequence: 2}, "mode")
			n := f.send(peek, "notice")
			if n["kind"] != "output" || n["to"] != "乙方" || n["file"].(wxbridge.FileDecision).Status != "queued" ||
				string(n["attachment"].(*labFile).Data) != "乙方合成结果" {
				t.Fatal(n)
			}
			f.send(zoneInput{Op: "ack", ID: n["id"].(string)}, "ack")
			f.restart()
			scanOutputs(f, 2)
			f.reject(peek)
			outputState(f, "结果.txt", "sent")
		})
	}
}

func TestPausedOutputBoundaries(t *testing.T) {
	f := pausedOutputStart(t)
	tick := func(ms, markers, count int) {
		t.Helper()
		out := f.tick(bridgeTickInput{ElapsedMS: ms})
		if out["state"] != "paused" || pausedOutputMarkers(f) != markers || len(f.z.dispatch.notes) != count {
			t.Fatal(ms, markers, count, out, pausedOutputMarkers(f), len(f.z.dispatch.notes))
		}
	}
	tick(9999, 0, 0)
	tick(1, 1, 0)
	f.restart()
	tick(9999, 1, 0)
	tick(1, 2, 1)
	tick(10000, 2, 1)
	n := &f.z.dispatch.notes[0]
	if n.presented || n.cursor.started || n.attachment == nil || n.to != "乙方" {
		t.Fatal("a paused poll presented a delivery")
	}
	f.reject(zoneInput{Op: "dispatch-peek"})
	f.reject(zoneInput{Op: "ack", ID: n.id})
	f.reject(zoneInput{Op: "drain", ID: n.id, Mode: "missing"})
	f.reject(directoryOp("list"))
	f.reject(directoryOp("poll"))
	f.reject(directoryPut("额外.txt", "不应写入"))
	for _, q := range []zoneInput{commandPeer("claim", "乙方", "/取 结果.txt"), commandPeer("files", "乙方", "/文件")} {
		if r := f.send(q, "drop"); r["reason"] != "paused" ||
			r["attachment"] != nil || r["receipt"] != nil || r["file"] != nil {
			t.Fatal(r)
		}
	}
	if len(f.z.claims) != 0 || len(f.z.dispatch.notes) != 1 {
		t.Fatal("manual mode created a claim")
	}
	f.restart()
	f.send(zoneInput{Op: "mode", Mode: "auto", Sequence: 2}, "mode")
	f.send(zoneInput{Op: "dispatch-peek"}, "notice")
	// An already presented receipt is suspended again on a second pause.
	f.send(zoneInput{Op: "mode", Mode: "manual", Sequence: 3}, "mode")
	f.reject(zoneInput{Op: "ack", ID: n.id})
	f.restart()
	f.send(zoneInput{Op: "mode", Mode: "auto", Sequence: 4}, "mode")
	f.send(zoneInput{Op: "ack", ID: n.id}, "ack")
	f.reject(zoneInput{Op: "ack", ID: n.id})
}

func TestPausedOutputFetchRetry(t *testing.T) {
	f := collectionStart(t, false)
	f.send(directoryPut("等待.txt", "只读合成样本"), "workspace-output")
	simulateFault(f, "fetch")
	f.send(zoneInput{Op: "mode", Mode: "manual", Sequence: 1}, "mode")
	scanOutputs(f, 2)
	if f.z.outputs.entries["等待.txt"].state != "retry" || pausedOutputMarkers(f) != 2 {
		t.Fatal("missing first retrieval observation")
	}
	f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
	scanOutputs(f, 4)
	f.restart()
	f.send(zoneInput{Op: "file-link"}, "file-link")
	scanOutputs(f, 1)
	if f.z.outputs.entries["等待.txt"].state != "retry" || pausedOutputMarkers(f) != 3 {
		t.Fatal("a suspended file grant consumed a retry")
	}
	f.tick(bridgeTickInput{ElapsedMS: 10000})
	scanOutputs(f, 2)
	f.restart()
	f.reject(zoneInput{Op: "dispatch-peek"})
	f.send(zoneInput{Op: "mode", Mode: "auto", Sequence: 2}, "mode")
	n := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
	if n["attachment"] != nil || n["file"].(wxbridge.FileDecision).Status != "failed" || pausedOutputMarkers(f) != 4 {
		t.Fatal(n)
	}
	f.send(zoneInput{Op: "ack", ID: n["id"].(string)}, "ack")
	f.reject(zoneInput{Op: "dispatch-peek"})
}

func TestPausedOutputGrantAfterStaging(t *testing.T) {
	f := pausedOutputStart(t)
	scanOutputs(f, 2)
	f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
	f.restart()
	f.send(zoneInput{Op: "mode", Mode: "auto", Sequence: 2}, "mode")
	peek := zoneInput{Op: "dispatch-peek"}
	f.reject(peek)
	f.send(zoneInput{Op: "file-link"}, "file-link")
	n := f.send(peek, "notice")
	if n["to"] != "乙方" || string(n["attachment"].(*labFile).Data) != "乙方合成结果" {
		t.Fatal(n)
	}
	f.send(zoneInput{Op: "ack", ID: n["id"].(string)}, "ack")
	f.restart()
	f.reject(peek)
}

func TestPausedOutputPermissions(t *testing.T) {
	for _, scenario := range []string{"file-link", "group-only", "withdraw-before", "withdraw-after", "unlinked"} {
		t.Run(scenario, func(t *testing.T) {
			f := pausedOutputStart(t)
			switch scenario {
			case "file-link":
				f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
			case "group-only":
				runProfilePoll(f, row{"hostLimits": narrowProfile}, 1, 1)
			case "withdraw-before", "withdraw-after":
				if scenario == "withdraw-after" {
					scanOutputs(f, 2)
					if len(f.z.dispatch.notes) != 1 {
						t.Fatal("no staged file to withdraw")
					}
				}
				f.send(turnsRoster("主控", "替代"), "roster")
				f.send(turnsRoster("主控", "乙方"), "roster")
			case "unlinked":
				f.send(zoneInput{Op: "unlink"}, "unlinked")
			}
			markers := pausedOutputMarkers(f)
			f.restart()
			scanOutputs(f, 4)
			f.tick(bridgeTickInput{ElapsedMS: 10000})
			f.restart()
			if pausedOutputMarkers(f) != markers || len(f.z.dispatch.notes) != 0 || len(f.z.claims) != 0 {
				t.Fatal("scanned or queued after a grant was lost")
			}
			if scenario == "file-link" {
				f.send(zoneInput{Op: "file-link"}, "file-link")
				scanOutputs(f, 2)
				if pausedOutputMarkers(f) != markers+2 || len(f.z.dispatch.notes) != 1 || f.z.dispatch.notes[0].to != "乙方" {
					t.Fatal("relink failed to restore the original pending file")
				}
			}
			f.reject(zoneInput{Op: "dispatch-peek"})
			f.send(zoneInput{Op: "mode", Mode: "auto", Sequence: 2}, "mode")
			if scenario == "withdraw-before" || scenario == "withdraw-after" {
				scanOutputs(f, 2)
				f.restart()
				f.reject(zoneInput{Op: "dispatch-peek"})
				outputState(f, "结果.txt", "revoked")
			}
		})
	}
}

func TestPausedOutputOwnership(t *testing.T) {
	for _, kind := range []string{"ambiguous", "unclaimed", "baseline"} {
		t.Run(kind, func(t *testing.T) {
			f := collectionStart(t, false)
			f.send(turnsRoster("主控", "乙方", "丙方"), "roster")
			if kind == "ambiguous" {
				answerTurn(f, "乙方", "b")
				answerTurn(f, "主控", "a")
			}
			put := directoryPut("说明.txt", "合成内容")
			if kind == "baseline" {
				put.Output.Action = "seed"
			}
			f.send(put, "workspace-output")
			f.send(zoneInput{Op: "mode", Mode: "manual", Sequence: 1}, "mode")
			scanOutputs(f, 3)
			f.restart()
			peek := zoneInput{Op: "dispatch-peek"}
			f.reject(peek)
			f.send(zoneInput{Op: "mode", Mode: "auto", Sequence: 2}, "mode")
			if kind == "ambiguous" {
				for _, to := range []string{"主控", "乙方"} {
					n := f.send(peek, "notice")
					if n["to"] != to || n["attachment"] != nil || n["file"].(wxbridge.FileDecision).Status != "ambiguous" {
						t.Fatal(n)
					}
					f.send(zoneInput{Op: "ack", ID: n["id"].(string)}, "ack")
				}
			} else if pausedOutputMarkers(f) != 0 {
				t.Fatal("scanned unassigned or uninitialized entries")
			}
			scanOutputs(f, 2)
			f.reject(peek)
			outputState(f, "说明.txt", kind)
		})
	}
}

func TestPausedOutputReplay(t *testing.T) {
	f := pausedOutputStart(t)
	f.z.legacyPausedOutputs = true
	scanOutputs(f, 1)
	f.tick(bridgeTickInput{ElapsedMS: 10000})
	old := nativeJSON(f.z.history.Events)
	cut := len(f.z.history.Events)
	if bytes.Contains(old, []byte("PausedOutputs")) || len(f.z.dispatch.notes) != 0 {
		t.Fatal("an old manual clock tick polled")
	}
	f.restart()
	if len(f.z.dispatch.notes) != 0 || f.z.legacyPausedOutputs {
		t.Fatal("wrong old replay boundary")
	}
	scanOutputs(f, 1)
	f.restart()
	if len(f.z.dispatch.notes) != 0 {
		t.Fatal("old ticks counted as new stability evidence")
	}
	f.tick(bridgeTickInput{ElapsedMS: 10000})
	f.restart()
	base := f.z.history
	if !bytes.Equal(old, nativeJSON(base.Events[:cut])) || pausedOutputMarkers(f) != 2 || len(f.z.dispatch.notes) != 1 {
		t.Fatal("lost old transcript or staged twice")
	}
	for _, fault := range []string{"delete", "time", "old-revision", "extra", "wrong-operation"} {
		t.Run(fault, func(t *testing.T) {
			h := *base
			h.Events = slices.Clone(base.Events)
			event := &h.Events[cut]
			switch fault {
			case "delete":
				event.PausedOutputs = false
			case "time":
				event.Request.Seconds++
			case "old-revision":
				for i := 0; i <= cut; i++ {
					h.Events[i].Revision = 43
				}
			case "extra":
				event = &h.Events[cut+1]
				event.Request = zoneInput{Op: "advance", Seconds: 9}
				event.Result = event.resultHash(row{"action": "flushed", "items": []row{}})
			case "wrong-operation":
				h.Events[0].PausedOutputs = true
			}
			if _, err := replayConnectionHistory(t, &h); err == nil {
				t.Fatal("accepted incompatible paused-output history")
			}
		})
	}
}
