package main

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"wscompute/wxbridge"
)

func TestWorkspaceOutputBackendMentions(t *testing.T) {
	const name = "日报.txt"
	const path = "data/transfer/out/" + name
	peek := zoneInput{Op: "dispatch-peek"}
	group := func(id, text string) zoneInput {
		return zoneInput{Op: "message", Message: &wxbridge.Event{
			ID: id, Title: "项目组(3)", Side: "L", Sender: "张三", Text: "@助手 " + text,
		}}
	}
	for _, scope := range []string{"private", "multi-private", "multi-group"} {
		t.Run(scope, func(t *testing.T) {
			f := collectionStart(t, false)
			if scope != "private" {
				f.send(zoneInput{Op: "roster", Roster: json.RawMessage(`{
                    "contacts":[{"name":"主控","agent":"claude"},{"name":"另一位","agent":"codex"}],
                    "groups":[{"name":"项目组","self":"助手","members":["张三"],"agent":"codex"}]
                }`)}, "roster")
			}
			ask, to := collectionMsg("report"), "主控"
			if scope == "multi-group" {
				ask, to = group("report", "确认任务"), "项目组"
			}
			id := f.send(ask, "forward")["id"].(string)
			dispatchSend(f, id, false)
			// No advance or poll. The completed reply itself must trigger
			// mention resolution against the newly published snapshot.
			f.send(zoneInput{Op: "workspace-output", Output: &outputInput{
				Action: "put", Name: name, Data: []byte("ok"),
			}}, "workspace-output")
			dispatchFrame(f, id, "wait", "after", `{"ok":true,"result":{"wait":{"satisfied":true,"status":"running"}}}`)
			dispatchFrame(f, id, "after", "completed", `{"ok":true,"result":{"terminal":{"handle":"term_demo","source":"screen","tail":["› 确认任务","• 已生成 data/transfer/out/日报.txt","─ Worked for 3s","› Ask Codex to do anything","90% context left"]}}}`)

			body := f.send(peek, "outbox")
			if body["request"] != id || body["to"] != to || body["attachment"] != nil || !strings.Contains(fmt.Sprint(body["parts"]), path) {
				t.Fatalf("wrong primary reply: %#v", body)
			}
			f.send(zoneInput{Op: "ack", ID: body["id"].(string)}, "ack")
			if scope != "multi-group" {
				note := f.send(peek, "notice")
				file, ok := note["attachment"].(*labFile)
				decision, hasDecision := note["file"].(wxbridge.FileDecision)
				if note["kind"] != "output" || note["request"] != id || note["to"] != to || note["id"] == body["id"] ||
					!ok || file == nil || file.Name != name || string(file.Data) != "ok" ||
					!hasDecision || decision.Peer != to || decision.Name != name || decision.Status != "queued" {
					t.Fatalf("wrong output notification: %#v", note)
				}
				if scope == "multi-private" {
					f.restart()
				}
				if !reflect.DeepEqual(note, f.send(peek, "notice")) {
					t.Fatal("waiting output changed before acknowledgment")
				}
				ack := zoneInput{Op: "ack", ID: note["id"].(string)}
				f.send(ack, "ack")
				f.reject(ack)
			}
			f.reject(peek)
			if scope != "private" {
				other := dispatchMsg("other-claim", "/取 "+name)
				other.Message.Title = "另一位"
				got := f.send(other, "reply")
				if got["attachment"] != nil || got["receipt"] != nil {
					t.Fatalf("another contact received the private result: %#v", got)
				}
				denied := f.send(group("claim", "/取 "+name), "reply")
				if denied["to"] != "项目组" || denied["attachment"] != nil || denied["file"] != nil || denied["receipt"] != nil || denied["text"] != "张三：群里不能用命令" {
					t.Fatalf("group file request: %#v", denied)
				}
				confirmTextReply(f, got)
				confirmTextReply(f, denied)
				f.reject(peek)
			}
		})
	}
}
