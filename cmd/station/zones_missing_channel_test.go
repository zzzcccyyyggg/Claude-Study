package main

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"testing"

	"wscompute/wxbridge"
)

const channelAnswer = "整理完成，见 data/transfer/out/报告.txt"
const channelHint = "答复里提到了 out/ 里的文件，但文件通道没打开（管理页面里这个通讯区的「文件通道」开关），发不回来"

func freshTextPair(t *testing.T) *collectionFlow {
	t.Helper()
	f := collectionStart(t, true)
	f.create(`{"name":"甲工作区"}`, "ws01")
	f.create(`{"name":"甲通讯区","role":"comm","target":"ws01"}`, "ws02")
	f.status("ws01", "ws02", 0, true)
	return f
}

func pendingChannelHint(f *collectionFlow, peer string) string {
	f.t.Helper()
	n := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
	if n["kind"] != "reply" || n["to"] != peer || n["request"] != "" ||
		!slices.Equal(n["parts"].([]string), []string{channelHint}) || n["file"] != nil ||
		n["attachment"] != nil || n["receipt"] != nil || n["name"] != nil {
		f.t.Fatal(n)
	}
	if f.z.outputs != nil || len(f.z.offers)+len(f.z.claims)+len(f.z.fileJournals) != 0 ||
		f.z.manager.AuthorizeFiles(f.z.comm, f.z.work) == nil {
		f.t.Fatal("text hint obtained or disclosed a file")
	}
	return n["id"].(string)
}

func channelAnswerTo(f *collectionFlow, mid, to, text string) {
	f.t.Helper()
	q := collectionMsg(mid)
	q.Message.Title = to
	id := f.send(q, "forward")["id"].(string)
	f.send(zoneInput{Op: "act", ID: id, Answer: text}, "completed")
	body := f.send(zoneInput{Op: "dispatch-peek"}, "outbox")
	if body["to"] != to || body["request"] != id || body["file"] != nil || body["attachment"] != nil {
		f.t.Fatal(body)
	}
	f.send(zoneInput{Op: "ack", ID: body["id"].(string)}, "ack")
}

func TestMissingChannelPrivate(t *testing.T) {
	f := freshTextPair(t)
	f.send(turnsRoster("主控", "乙方"), "roster")
	f.restart()
	channelAnswerTo(f, "second", "乙方", channelAnswer+"，再见 transfer/out/说明.pdf 和 transfer/out/说明.pdf")
	id := pendingChannelHint(f, "乙方")
	f.send(zoneInput{Op: "verify-delivery", ID: id, Delivery: []wxbridge.ChatEvidence{{Title: "主控"}}}, "unconfirmed")
	f.send(turnsRoster("另一主控", "乙方"), "roster")
	f.restart()
	if pendingChannelHint(f, "乙方") != id {
		t.Fatal("another primary contact replaced the original receipt")
	}
	ack := zoneInput{Op: "ack", ID: id}
	f.send(ack, "ack")
	f.reject(ack)
	f.restart()
	f.reject(ack)
	f.reject(zoneInput{Op: "dispatch-peek"})
	denied := f.send(commandPeer("manual", "乙方", "/取 报告.txt"), "reply")
	if denied["reason"] != "not-configured" || denied["attachment"] != nil || denied["receipt"] != nil {
		t.Fatal("claim did not stay closed", denied)
	}
	confirmTextReply(f, denied)
	f.reject(directoryOp("list"))
}

func TestMissingChannelRevoke(t *testing.T) {
	for _, mode := range []string{"direct", "explicit-off", "panel", "observed", "withdraw", "reallocate"} {
		t.Run(mode, func(t *testing.T) {
			f := freshTextPair(t)
			channelAnswerTo(f, "first", "主控", channelAnswer)
			id := pendingChannelHint(f, "主控")
			switch mode {
			case "direct":
				f.send(zoneInput{Op: "file-link"}, "file-link")
				f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
			case "explicit-off":
				f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
			case "panel":
				f.panel("POST", "/ws02/filelink", `{"on":true}`, 200)
				f.panel("POST", "/ws02/filelink", `{"on":false}`, 200)
			case "observed":
				for _, op := range []string{"add", "remove"} {
					r := f.send(zoneInput{Op: "admin", Admin: &adminInput{Argv: []string{"filelink", op, "ws02"},
						Payload: []byte(`{"observe":true}`)}}, "admin")
					if r["ok"] != true {
						t.Fatal(r)
					}
				}
			case "withdraw":
				f.send(turnsRoster("乙方"), "roster")
				f.send(turnsRoster("主控"), "roster")
			case "reallocate":
				f.panel("POST", "/ws02/destroy", `{"name":"甲通讯区","deleteHome":true}`, 200)
				f.create(`{"name":"甲通讯区","role":"comm","target":"ws01"}`, "ws02")
			}
			f.restart()
			f.reject(zoneInput{Op: "ack", ID: id})
			f.reject(zoneInput{Op: "dispatch-peek"})
			channelAnswerTo(f, "next", "主控", channelAnswer)
			if mode == "withdraw" || mode == "reallocate" {
				if pendingChannelHint(f, "主控") == id {
					t.Fatal("reused notice identifier")
				}
				return
			}
			f.restart()
			f.reject(zoneInput{Op: "dispatch-peek"})
		})
	}
}

func TestMissingChannelScope(t *testing.T) {
	f := freshTextPair(t)
	f.send(turnsRoster("主控"), "roster")
	for i, text := range []string{
		"请查看 out/报告.txt", "见 data/transfer/out/", "见 transfer/out/目录/说明.txt",
		"见 transfer/out/../说明.txt", "见 transfer/out/说明.txt/子项", "见 transfer/out/说明%2ftest.txt",
		"见 /home/demo/data/transfer/out/说明.txt", "见 file:///data/transfer/out/说明.txt",
		"见 data/transfer/out/.hidden.txt", "见 data/transfer/out/说明", "见 transfer/out/name.abcdefghi",
	} {
		channelAnswerTo(f, fmt.Sprint(i), "主控", text)
		f.reject(zoneInput{Op: "dispatch-peek"})
	}
	for _, text := range []string{"见 transfer/out/password.txt", "见 transfer/out/id_rsa.txt", "见 transfer/out/.env", "见 transfer/out/私钥.txt"} {
		if explicitChannelFile(text) {
			t.Fatal("protected name supplied evidence for a hint", text)
		}
	}
	channelAnswerTo(f, "protected", "主控", "见 data/transfer/out/secret.txt")
	f.reject(zoneInput{Op: "dispatch-peek"})
	q := collectionMsg("group")
	q.Message.Title, q.Message.Sender, q.Message.Text = "项目组(3)", "张三", "@助手 请整理"
	nestedAnswer(f, q, "项目组", channelAnswer)
	f.restart()
	f.reject(zoneInput{Op: "dispatch-peek"})
	// A default pair already had its file grant. Turning it off cannot
	// recreate the panel's original not-yet-configured state.
	old := collectionStart(t, false)
	old.send(zoneInput{Op: "file-unlink"}, "file-unlink")
	channelAnswerTo(old, "disabled", "主控", channelAnswer)
	old.reject(zoneInput{Op: "dispatch-peek"})
}

func TestMissingChannelTwoRoutes(t *testing.T) {
	f := freshTextPair(t)
	channelAnswerTo(f, "first", "主控", channelAnswer)
	a := pendingChannelHint(f, "主控")
	f.panel("POST", "/ws02/stop", "", 200)
	f.create(`{"name":"乙工作区"}`, "ws03")
	f.create(`{"name":"乙通讯区","role":"comm","target":"ws03"}`, "ws04")
	channelAnswerTo(f, "first", "主控", channelAnswer)
	b := pendingChannelHint(f, "主控")
	if a == b {
		t.Fatal("same named contacts shared a notice id")
	}
	f.reject(zoneInput{Op: "ack", ID: a})
	f.send(zoneInput{Op: "file-link"}, "file-link")
	f.reject(zoneInput{Op: "ack", ID: b})
	f.panel("POST", "/ws04/stop", "", 200)
	f.panel("POST", "/ws02/start", "", 200)
	f.restart()
	if pendingChannelHint(f, "主控") != a {
		t.Fatal("opening a different route removed the original hint")
	}
	f.reject(zoneInput{Op: "ack", ID: b})
	f.send(zoneInput{Op: "ack", ID: a}, "ack")
	f.reject(zoneInput{Op: "dispatch-peek"})
}

func TestMissingChannelHostMigration(t *testing.T) {
	f := freshTextPair(t)
	nestedAnswer(f, collectionMsg("assistant"), "主控", channelAnswer)
	for _, full := range []bool{false, true} {
		g := hostCycle(t, f, full)
		g.restart()
		id := pendingChannelHint(g, "主控")
		g.send(zoneInput{Op: "ack", ID: id}, "ack")
		g.restart()
		g.reject(zoneInput{Op: "ack", ID: id})
		g.reject(zoneInput{Op: "dispatch-peek"})
		channelAnswerTo(g, "after", "主控", channelAnswer)
		if full {
			pendingChannelHint(g, "主控")
		} else {
			g.reject(zoneInput{Op: "dispatch-peek"})
		}
	}
}

func TestMissingChannelHistory44(t *testing.T) {
	f := freshTextPair(t)
	_, reply := f.pending("ws01", "ws02", channelAnswer)
	f.confirm(reply)
	// Captured on the unmodified v0.1.76 build, before adding the hint.
	hashes := []string{
		"201fcf5d5ea2bfb22b4710ed9e96e18162204d6e2edc42ff465fb0782d3a19aa",
		"f9555068e2b20af9f5b8776be7d611ab0dc0c1c1aa3224b59d43fa4687b3fe1d",
		"77381e286fa961f00ceb105bf5851937d0f6b920c33c20d1fea7843eb5a2fb06",
		"0bb20721b0ed39052bf7dd351b07f45f25905b94955982555e1d57d1b20eb531",
		"c29612f1358e246ad7c79c293cfe7ef104a646528f738d181669ae5c06bd08cc",
		"c29612f1358e246ad7c79c293cfe7ef104a646528f738d181669ae5c06bd08cc",
		"e40218e7b078a9a5bc2ca508eb62da699c82a4557a8c878521f51bb26e6204cf",
	}
	h := f.z.history
	if len(h.Events) != len(hashes) {
		t.Fatal(len(h.Events))
	}
	for i, r := range h.Events {
		if r.Revision != 44 || r.MissingChannel != (i == 3) {
			t.Fatal("unexpected result or opt-in at", i)
		}
		if !r.MissingChannel && fmt.Sprintf("%x", r.Result) != hashes[i] {
			t.Fatal("changed an unrelated result at", i)
		}
	}
	h.Events[3].MissingChannel = false
	rejectChannelHistory(t, h)
	old, err := hex.DecodeString(hashes[3])
	if err != nil {
		t.Fatal(err)
	}
	h.Events[3].Result = [32]byte(old)
	h.Events[3].MissingChannel = true
	rejectChannelHistory(t, h)
	h.Events[3].MissingChannel = false
	before := nativeJSON(h.Events)
	if strings.Contains(string(before), "MissingChannel") {
		t.Fatal("old record gained a field")
	}
	f.restart()
	f.reject(zoneInput{Op: "dispatch-peek"})
	channelAnswerTo(f, "upgraded", "主控", channelAnswer)
	f.restart()
	if !bytes.Equal(nativeJSON(f.z.history.Events[:len(hashes)]), before) {
		t.Fatal("rewrote the old prefix")
	}
	pendingChannelHint(f, "主控")
	f.z.history.Events[2].MissingChannel = true
	rejectChannelHistory(t, f.z.history)
}

func rejectChannelHistory(t *testing.T, h *zoneHistory) {
	t.Helper()
	bad, err := h.checkpoint()
	if err != nil {
		t.Fatal(err)
	}
	if z, err := restoreZones(t.Context(), bad["snapshot"].([]byte)); err == nil {
		z.close()
		t.Fatal("accepted a missing-channel marker inconsistent with the original receipt")
	}
}
