package main

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"wscompute/wxbridge"
)

func deliveryObservation(item row, index int, e wxbridge.ChatEvidence) zoneInput {
	return zoneInput{Op: "drain", ID: item["id"].(string), Index: index, Delivery: []wxbridge.ChatEvidence{e}}
}
func deliveryTextSeen(peer, text string) wxbridge.ChatEvidence {
	return wxbridge.ChatEvidence{Title: peer, Before: []wxbridge.ChatRow{{Side: "L", Text: "合成前文"}}, Checks: []wxbridge.ChatCheck{
		{After: []wxbridge.ChatRow{{Side: "L", Text: "合成前文"}, {Side: "R", Text: text}}},
	}}
}
func expectDrain(f *collectionFlow, q zoneInput, status string, done bool, delay int64) row {
	f.t.Helper()
	r := f.send(q, "drained")
	if r["id"] != q.ID || r["index"] != q.Index || r["status"] != status || r["done"] != done || r["delay_ms"] != delay {
		f.t.Fatalf("expected %s done=%t delay=%d, got %#v", status, done, delay, r)
	}
	return r
}
func deliveryIssue(f *collectionFlow, contains string) row {
	f.t.Helper()
	r := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
	parts := r["parts"].([]string)
	if r["kind"] != "delivery-issue" || r["to"] != "主控" || r["attachment"] != nil || len(parts) != 1 || !strings.Contains(parts[0], contains) {
		f.t.Fatalf("invalid delivery issue: %#v", r)
	}
	return r
}

func TestZonesDeliveryWrongTitleUnsentAndRevocation(t *testing.T) {
	f := collectionStart(t, false)
	_, reply := f.pending(f.z.work, f.z.comm, "只保留给原联系人的完整分段")
	wrong := deliveryObservation(reply, 0, wxbridge.ChatEvidence{Title: "主机"})
	f.reject(zoneInput{Op: "drain", ID: wrong.ID, Mode: "missing"})
	if r := expectDrain(f, wrong, "retry", false, 0); r["reason"] != "switch" {
		t.Fatal(r)
	}
	f.reject(zoneInput{Op: "ack", ID: wrong.ID})
	saved := zoneInput{Op: "unsent", ID: wrong.ID}
	f.reject(saved)
	f.restart()
	expectDrain(f, wrong, "failed", true, 0)
	f.reject(wrong)
	raw := f.send(saved, "unsent")
	if raw["text"] != reply["parts"].([]string)[0] || raw["to"] != "主控" {
		t.Fatal(raw)
	}
	f.reject(zoneInput{Op: "unsent", ID: wrong.ID, Index: 1})
	note := deliveryIssue(f, "切不到这个对话")
	if strings.Contains(note["parts"].([]string)[0], raw["text"].(string)) {
		t.Fatal("notice leaked original")
	}
	f.restart()
	if !reflect.DeepEqual(raw, f.send(saved, "unsent")) {
		t.Fatal("failure text changed across restart")
	}
	f.send(controlRoster("新主控"), "roster")
	f.reject(saved)
	f.send(controlRoster("主控"), "roster")
	f.restart()
	f.reject(saved)
	f.reject(zoneInput{Op: "ack", ID: note["id"].(string)})
	f.reject(zoneInput{Op: "dispatch-peek"})
	if s := f.send(zoneInput{Op: "delivery-status"}, "delivery-status"); s["unsent"] != 0 {
		t.Fatal(s)
	}
}

func TestZonesDeliverySplitUnsureDoesNotReplay(t *testing.T) {
	f := collectionStart(t, false)
	id := f.send(collectionMsg("long"), "forward")["id"].(string)
	f.send(zoneInput{Op: "act", ID: id, Answer: strings.Repeat("合成段落", 420) + "结束。"}, "completed")
	peek := zoneInput{Op: "dispatch-peek"}
	body := f.send(peek, "outbox")
	parts := body["parts"].([]string)
	if len(parts) != 2 || body["truncated"] != false {
		t.Fatal("wrong split")
	}
	first := deliveryObservation(body, 0, wxbridge.ChatEvidence{Title: "主控"})
	expectDrain(f, first, "pending", false, 0)
	first.Delivery[0].Checks = []wxbridge.ChatCheck{{Changed: true}, {}}
	expectDrain(f, first, "unsure", false, 1500)
	second := deliveryObservation(body, 1, deliveryTextSeen("主控", parts[1]))
	expectDrain(f, second, "wait", false, 1500)
	f.restart()
	left := f.send(peek, "outbox")
	if left["id"] != body["id"] || left["index"] != 1 || !slices.Equal(left["parts"].([]string), parts[1:]) {
		t.Fatal("completed or uncertain part resurfaced")
	}
	f.reject(first)
	f.reject(zoneInput{Op: "ack", ID: first.ID})
	f.reject(zoneInput{Op: "verify-delivery", ID: first.ID, Delivery: []wxbridge.ChatEvidence{deliveryTextSeen("主控", parts[0]), second.Delivery[0]}})
	f.reject(zoneInput{Op: "unsent", ID: first.ID})
	expectDrain(f, second, "wait", false, 1500)
	f.send(zoneInput{Op: "advance", Seconds: 2}, "flushed")
	expectDrain(f, second, "sent", true, 1500)
	f.restart()
	f.reject(second)
	f.reject(peek)
	s := f.send(zoneInput{Op: "delivery-status"}, "delivery-status")
	if s["unsent"] != 0 || !slices.Equal(s["problems"].([]string), []string{"send-unsure"}) {
		t.Fatal(s)
	}
}

func TestZonesDeliveryGroupFailureRoutesOnlyToPrimary(t *testing.T) {
	f := collectionStart(t, false)
	ask := zoneInput{Op: "message", Message: &wxbridge.Event{Title: "项目组(3)", Side: "L", Sender: "张三", ID: "group", Text: "@助手 分析"}}
	id := f.send(ask, "forward")["id"].(string)
	f.send(zoneInput{Op: "act", ID: id, Answer: "群内合成答复"}, "completed")
	body := f.send(zoneInput{Op: "dispatch-peek"}, "outbox")
	if body["to"] != "项目组" {
		t.Fatal(body)
	}
	q := deliveryObservation(body, 0, wxbridge.ChatEvidence{Title: "主控"})
	expectDrain(f, q, "retry", false, 0)
	expectDrain(f, q, "failed", true, 0)
	notice := deliveryIssue(f, "群「项目组」")
	if strings.Contains(notice["parts"].([]string)[0], "群内合成答复") {
		t.Fatal("group payload copied to primary")
	}
	failedNotice := deliveryObservation(notice, 0, wxbridge.ChatEvidence{Title: "项目组(3)"})
	expectDrain(f, failedNotice, "retry", false, 0)
	f.restart()
	expectDrain(f, failedNotice, "failed", true, 0)
	f.reject(zoneInput{Op: "dispatch-peek"})
	f.reject(zoneInput{Op: "unsent", ID: failedNotice.ID})
	saved := zoneInput{Op: "unsent", ID: q.ID}
	if r := f.send(saved, "unsent"); r["to"] != "项目组" || r["text"] != "张三：群内合成答复" {
		t.Fatal(r)
	}
	f.send(controlRoster("主控", "李四"), "roster")
	f.reject(saved)
}

func TestZonesDeliveryFilesAndDisabledLink(t *testing.T) {
	for _, tc := range []struct{ mode, status, detail string }{
		{"error", "failed", "出了意外"}, {"missing", "failed", "暂存不见了"}, {"unsure", "unsure", "不确定发出去没有"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			f := collectionStart(t, false)
			const name = "出件.txt"
			f.send(zoneInput{Op: "workspace-output", Output: &outputInput{Action: "put", Name: name, Data: []byte("sample")}}, "workspace-output")
			for range 2 {
				f.send(zoneInput{Op: "advance", Seconds: 10}, "flushed")
			}
			peek := zoneInput{Op: "dispatch-peek"}
			file := f.send(peek, "notice")
			if file["kind"] != "output" || file["attachment"] == nil || file["to"] != "主控" {
				t.Fatal(file)
			}
			q := zoneInput{Op: "drain", ID: file["id"].(string), Mode: tc.mode}
			if tc.mode == "unsure" {
				q = deliveryObservation(file, 0, wxbridge.ChatEvidence{Title: "主控", Checks: []wxbridge.ChatCheck{{Cleared: true}}})
			}
			if tc.mode == "error" {
				expectDrain(f, q, "retry", false, 1500)
				f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
				f.restart()
				f.reject(peek)
				f.reject(q)
				f.reject(zoneInput{Op: "ack", ID: q.ID})
				// With the file unavailable, acknowledgements for later text
				// must remain visible and must not consume the file attempt.
				msg := f.send(collectionMsg("other-turn"), "forward")["id"].(string)
				f.send(zoneInput{Op: "act", ID: msg, Answer: "通道暂停时仍有文字"}, "completed")
				reply := f.send(peek, "outbox")
				if reply["request"] != msg || reply["attachment"] != nil {
					t.Fatal(reply)
				}
				f.send(zoneInput{Op: "ack", ID: reply["id"].(string)}, "ack")
				f.reject(peek)
				f.send(zoneInput{Op: "file-link"}, "file-link")
				if !reflect.DeepEqual(file, f.send(peek, "notice")) {
					t.Fatal("disabled channel lost pending file")
				}
				expectDrain(f, q, "wait", false, 1500)
				f.send(zoneInput{Op: "advance", Seconds: 2}, "flushed")
			}
			expectDrain(f, q, tc.status, true, 1500)
			f.restart()
			f.reject(q)
			f.reject(zoneInput{Op: "unsent", ID: q.ID})
			items := f.send(zoneInput{Op: "workspace-output", Output: &outputInput{Action: "list"}}, "workspace-output")["items"].([]row)
			if len(items) != 1 || items[0]["name"] != name || items[0]["state"] != tc.status {
				t.Fatal(items)
			}
			issue := deliveryIssue(f, tc.detail)
			text := issue["parts"].([]string)[0]
			if !strings.Contains(text, "/取 "+name) {
				t.Fatal(text)
			}
			f.send(zoneInput{Op: "advance", Seconds: 2}, "flushed")
			expectDrain(f, deliveryObservation(issue, 0, deliveryTextSeen("主控", text)), "sent", true, 1500)
			f.send(zoneInput{Op: "advance", Seconds: 10}, "flushed")
			f.reject(peek)
		})
	}
}

// A blocked station final must neither expose its filename nor prevent
// a later unrelated text reply from being received and confirmed.
func TestDeliverySuspendedStationReply(t *testing.T) {
	f := collectionStart(t, false)
	file := collectionMsg("photo")
	file.Message.Text = ""
	file.Message.Attachment = &wxbridge.Attachment{Name: "材料.txt", Data: []byte("report")}
	f.send(file, "buffer")
	f.send(dispatchMsg("caption", "请打包"), "buffer")
	input := f.send(zoneInput{Op: "advance", Seconds: 5}, "flushed")["items"].([]row)[0]
	f.send(zoneInput{Op: "act", ID: input["id"].(string), Task: "ZIP打包"}, "completed")
	f.send(zoneInput{Op: "advance", Seconds: 3}, "flushed")
	peek := zoneInput{Op: "dispatch-peek"}
	original := f.send(peek, "outbox")
	parts := original["parts"].([]string)
	if len(parts) != 2 {
		t.Fatal(original)
	}
	f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
	f.reject(peek)
	id := f.send(collectionMsg("text"), "forward")["id"].(string)
	ack := f.send(peek, "notice")
	if ack["kind"] != "ack" {
		t.Fatal(ack)
	}
	f.send(zoneInput{Op: "ack", ID: ack["id"].(string)}, "ack")
	f.send(zoneInput{Op: "act", ID: id, Answer: "任务完成"}, "completed")
	text := f.send(peek, "outbox")
	if text["request"] != id || text["file"] != nil {
		t.Fatal(text)
	}
	f.reject(zoneInput{Op: "ack", ID: original["id"].(string)})
	f.send(zoneInput{Op: "ack", ID: text["id"].(string)}, "ack")
	f.restart()
	f.reject(peek)
	f.send(zoneInput{Op: "file-link"}, "file-link")
	if got := f.send(peek, "outbox"); !reflect.DeepEqual(got, original) {
		t.Fatal(got)
	}
	expectDrain(f, deliveryObservation(original, 0, deliveryTextSeen("主控", parts[0])), "sent", false, 1500)
	f.send(zoneInput{Op: "advance", Seconds: 2}, "flushed")
	wrong := deliveryObservation(original, 1, wxbridge.ChatEvidence{Title: "另一位"})
	expectDrain(f, wrong, "retry", false, 0)
	expectDrain(f, wrong, "failed", true, 0)
	saved := zoneInput{Op: "unsent", ID: wrong.ID, Index: 1}
	if got := f.send(saved, "unsent"); got["text"] != parts[1] {
		t.Fatal(got)
	}
	f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
	f.restart()
	f.reject(saved)
	f.reject(peek)
	f.send(zoneInput{Op: "file-link"}, "file-link")
	deliveryIssue(f, "切不到")
	f.send(saved, "unsent")
}

func TestDeliveryHandlerFailureIsTerminal(t *testing.T) {
	f := collectionStart(t, false)
	fault := dispatchMsg("interrupted", "/pause")
	fault.Mode = "handle-error"
	r := f.send(fault, "handle-error")
	if !r["notified"].(bool) || !r["refresh"].(bool) || f.z.wechat.Mode() != "auto" {
		t.Fatal(r)
	}
	f.restart()
	fault.Mode = ""
	if got := f.send(fault, "drop"); got["reason"] != "duplicate" {
		t.Fatal(got)
	}
	note := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
	if note["kind"] != "handle-error" || note["to"] != "主控" {
		t.Fatal(note)
	}
	fail := zoneInput{Op: "drain", ID: note["id"].(string), Mode: "error"}
	expectDrain(f, fail, "retry", false, 0)
	expectDrain(f, fail, "failed", true, 0)
	f.reject(zoneInput{Op: "dispatch-peek"})
	if s := f.send(zoneInput{Op: "delivery-status"}, "delivery-status"); s["unsent"] != 0 {
		t.Fatal(s)
	}
}
