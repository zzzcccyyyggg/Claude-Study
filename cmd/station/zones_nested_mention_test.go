package main

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"wscompute/wxbridge"
)

const nestedLabel = "文稿/小结.txt"

func nestedAnswer(f *collectionFlow, input zoneInput, recipient, text string) string {
	f.t.Helper()
	id := f.send(input, "forward")["id"].(string)
	f.send(assistCommand(id, ""), "assistant")
	f.send(assistCommand(id, text), "assistant")
	body := returnedNext(f, "outbox", recipient)
	if body["request"] != id || body["attachment"] != nil || !strings.Contains(strings.Join(body["parts"].([]string), ""), text) {
		f.t.Fatal(body)
	}
	return id
}

func nestedNotice(f *collectionFlow, request, peer, label string) string {
	f.t.Helper()
	out := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
	text := "答复里提到了「" + label + "」，但工作区 data/transfer/out/ 里没有这个文件（只发直接放在 out/ 里的文件），没有发。让智能体把它放进 data/transfer/out/，或者发 /取 看那里有什么"
	if out["kind"] != "output" || out["to"] != peer || out["attachment"] != nil || !slices.Equal(out["parts"].([]string), []string{text}) {
		f.t.Fatal(out)
	}
	if request != "" {
		d, ok := out["file"].(wxbridge.FileDecision)
		if out["request"] != request || !ok || d.Status != "drop" || d.Reason != "not-found" || d.Name != label || d.Peer != peer || d.ID != "" {
			f.t.Fatal(out)
		}
	}
	return out["id"].(string)
}

func TestNestedMentionEmptyAndRestart(t *testing.T) {
	f := collectionStart(t, false)
	const text = "看 data/transfer/out/文稿/小结.txt 和 transfer/out/缺少.pdf，另见 transfer/out/文稿/小结.txt"
	id := nestedAnswer(f, collectionMsg("current"), "主控", text)
	if f.z.outputs != nil {
		t.Fatal("an empty mention created a transfer directory")
	}
	first := nestedNotice(f, id, "主控", nestedLabel)
	f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
	f.reject(zoneInput{Op: "dispatch-peek"})
	f.reject(zoneInput{Op: "ack", ID: first})
	f.send(assistMessage("files-denied", "/文件"), "drop")
	f.restart()
	f.send(zoneInput{Op: "file-link"}, "file-link")
	if nestedNotice(f, id, "主控", nestedLabel) != first {
		t.Fatal("notice changed during revocation")
	}
	f.send(zoneInput{Op: "ack", ID: first}, "ack")
	last := nestedNotice(f, id, "主控", "缺少.pdf")
	f.send(zoneInput{Op: "ack", ID: last}, "ack")
	f.restart()
	f.reject(zoneInput{Op: "dispatch-peek"})
	f.reject(zoneInput{Op: "ack", ID: last})
	r := f.send(assistMessage("files", "/文件"), "reply")
	if text := r["text"].(string); strings.Count(text, "out/ 里没有") != 2 || !strings.Contains(text, nestedLabel) {
		t.Fatal(r)
	}
	confirmTextReply(f, r)
	failedOutputNoFile(f)
}

func TestNestedMentionNativeAndWithdrawal(t *testing.T) {
	for _, mode := range []string{"bridge", "host"} {
		t.Run(mode, func(t *testing.T) {
			f := collectionStart(t, false)
			f.send(turnsRoster("主控", "乙方"), "roster")
			f.send(directoryOp("poll"), "workspace-output")
			nestedAnswer(f, commandPeer("asked", "乙方", "汇总"), "乙方", "看 data/transfer/out/文稿%2F小结.txt")
			before, err := f.z.fileJournals["乙方"].NativeFiles()
			if err != nil || !bytes.Contains(before, []byte(nestedLabel)) {
				t.Fatal(err, string(before))
			}
			if mode == "host" {
				f = hostCycle(t, f, false)
			} else {
				f = nativeStoreFlow(t, nativeFresh(t, turnsSnapshot(f)))
			}
			f.restart()
			notice := nestedNotice(f, "", "乙方", nestedLabel)
			after, err := f.z.fileJournals["乙方"].NativeFiles()
			if err != nil || !bytes.Equal(before, after) || strings.Contains(f.z.fileJournals["主控"].Text(f.z.now), nestedLabel) {
				t.Fatal("journal changed recipient")
			}
			f.send(controlRoster("主控"), "roster")
			f.send(turnsRoster("主控", "乙方"), "roster")
			f.restart()
			f.reject(zoneInput{Op: "dispatch-peek"})
			f.reject(zoneInput{Op: "ack", ID: notice})
			got := f.send(commandPeer("files", "乙方", "/文件"), "reply")
			if strings.Contains(got["text"].(string), nestedLabel) {
				t.Fatal("removed contact recovered previous entry")
			}
			confirmTextReply(f, got)
			failedOutputNoFile(f)
		})
	}
}

func TestNestedMentionNoDownload(t *testing.T) {
	f := collectionStart(t, false)
	f.reject(directoryPut(nestedLabel, "不可作为出件路径"))
	f.send(directoryPut("小结.txt", "同名的其他文件"), "workspace-output")
	f.send(directoryPut("目录.txt", "同名前缀"), "workspace-output")
	const label = "目录.txt/out/小结.txt"
	id := nestedAnswer(f, collectionMsg("same"), "主控", "见 data/transfer/out/"+label)
	missing := nestedNotice(f, id, "主控", label)
	f.send(zoneInput{Op: "ack", ID: missing}, "ack")
	f.reject(zoneInput{Op: "dispatch-peek"})
	r := f.send(assistMessage("nested-get", "/取 "+label), "reply")
	if r["attachment"] != nil || r["receipt"] != nil {
		t.Fatal("downloaded a path", r)
	}
	confirmTextReply(f, r)
	failedOutputLedger(f)
	failedOutputNoFile(f)
}

func TestNestedMentionNoGrantOrGroup(t *testing.T) {
	for _, group := range []bool{false, true} {
		f := collectionStart(t, false)
		q, to := collectionMsg("blocked"), "主控"
		if group {
			q.Message.Title, q.Message.Sender, to = "项目组(3)", "张三", "项目组"
			q.Message.Text = "@助手 确认任务"
		} else {
			f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
		}
		nestedAnswer(f, q, to, "见 transfer/out/"+nestedLabel)
		if !group {
			f.send(zoneInput{Op: "file-link"}, "file-link")
		}
		f.restart()
		f.reject(zoneInput{Op: "dispatch-peek"})
		if len(f.z.fileJournals) != 0 {
			t.Fatal("created a journal without a private file grant")
		}
	}
}

func TestNestedMentionReturnedBeforePoll(t *testing.T) {
	f := completedFlow(t, false)
	id, name := returnedMember(f, "交付.txt")
	if f.z.outputs != nil {
		t.Fatal("unexpected workspace output directory")
	}
	f.send(assistCommand(id, "见 "+pcOutDir+name), "assistant")
	f.send(zoneInput{Op: "advance", Seconds: 3}, "flushed")
	body := returnedNext(f, "outbox", "主控")
	if d := body["file"].(wxbridge.FileDecision); d.Name != name || d.Status != "offered" {
		t.Fatal(body)
	}
	f.restart()
	f.reject(zoneInput{Op: "dispatch-peek"})
	claim := f.send(assistMessage("get", "/取 "+name), "reply")
	if file, ok := claim["attachment"].(*labFile); !ok || file.Name != name || string(file.Data) != "明细 37" {
		t.Fatal(claim)
	}
}

func TestNestedMentionRevision26(t *testing.T) {
	f := collectionStart(t, false)
	f.z.legacyV26 = true
	nestedAnswer(f, collectionMsg("old-empty"), "主控", "见 data/transfer/out/缺件.txt")
	f.send(directoryOp("poll"), "workspace-output")
	nestedAnswer(f, collectionMsg("old-nested"), "主控", "见 data/transfer/out/"+nestedLabel)
	f.reject(zoneInput{Op: "dispatch-peek"})
	for i := range f.z.history.Events {
		f.z.history.Events[i].Revision = 26
	}
	before := nativeJSON(f.z.history.Events)
	n := len(f.z.history.Events)
	f.restart()
	if f.z.legacyV26 || len(f.z.fileJournals) != 0 {
		t.Fatal("old event acquired a missing-file notice")
	}
	id := nestedAnswer(f, collectionMsg("current"), "主控", "见 data/transfer/out/"+nestedLabel)
	f.restart()
	if !bytes.Equal(before, nativeJSON(f.z.history.Events[:n])) {
		t.Fatal("old history changed")
	}
	nestedNotice(f, id, "主控", nestedLabel)
}
