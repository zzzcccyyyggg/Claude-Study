package main

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"

	"wscompute/wxbridge"
)

const modelStatusTwoMinutes = "[codex] 空闲；队列 0 条；上次答复：2 分钟前"

func modelStatusStart(t *testing.T) *collectionFlow {
	t.Helper()
	f := collectionStart(t, false)
	id := f.send(assistMessage("task", "@codex 核对数据"), "forward")["id"].(string)
	// A failed close requires a simulated terminal that already exists.
	// The act shortcut would leave no terminal to close.
	if got := f.send(assistCommand(id, "已完成"), "assistant"); got["next"] != "completed" {
		t.Fatal("synthetic assistant did not complete")
	}
	body := f.send(zoneInput{Op: "dispatch-peek"}, "outbox")
	f.send(zoneInput{Op: "ack", ID: body["id"].(string)}, "ack")
	f.send(zoneInput{Op: "advance", Seconds: 120}, "flushed")
	return f
}

func TestModelStatusSwitch(t *testing.T) {
	for _, mode := range []string{"ok", "close-failed", "default", "busy"} {
		t.Run(mode, func(t *testing.T) {
			f := modelStatusStart(t)
			before := f.send(assistMessage("before", "/状态"), "reply")
			if before["text"] != modelStatusTwoMinutes {
				t.Fatal(before)
			}
			change := assistMessage("switch", "/模型 picked")
			if mode == "close-failed" {
				change.Mode = "close-failed"
			}
			if mode == "default" {
				f.send(assistMessage("first", "/模型 picked"), "reply")
				change = assistMessage("default", "/模型 默认")
			}
			if mode == "busy" {
				f.send(assistMessage("queued", "继续核对"), "forward")
			}
			got := f.send(change, "reply")["text"].(string)
			marker := map[string]string{"ok": "已换成", "close-failed": "没关掉", "default": "已回到管理页面里的设置", "busy": "正在处理"}[mode]
			if !strings.Contains(got, marker) {
				t.Fatalf("wrong model result %s", got)
			}
			after := f.send(assistMessage("after", "/状态"), "reply")
			expected := modelStatusTwoMinutes
			if mode == "busy" {
				expected = strings.Replace(expected, "队列 0 条", "队列 1 条", 1)
			}
			if after["text"] != expected {
				t.Fatal(after["text"])
			}
			choice, ok := f.z.wechat.ModelFor("主控", "codex")
			if !ok || (choice.Model == "picked") != (mode == "ok" || mode == "close-failed") {
				t.Fatal("wrong model choice", choice)
			}
			t.Logf("model-status-pair %s", nativeJSON(row{"before": before["text"], "after": after["text"], "model": choice.Model, "reply": got}))
			f.restart()
			f.send(zoneInput{Op: "advance", Seconds: 60}, "flushed")
			if got := f.send(assistMessage("later", "/状态"), "reply"); got["text"] != strings.Replace(expected, "2 分钟前", "3 分钟前", 1) {
				t.Fatal("clock changed across replay", got)
			}
			if mode != "busy" {
				id := f.send(assistMessage("next", "第二条"), "forward")["id"].(string)
				f.send(zoneInput{Op: "act", ID: id, Answer: "完成"}, "completed")
				if got := f.send(assistMessage("new", "/状态"), "reply"); got["text"] != strings.Replace(expected, "2 分钟前", "0 分钟前", 1) {
					t.Fatal("new reply did not replace clock", got)
				}
			}
		})
	}
}

func TestModelStatusSeparateThreads(t *testing.T) {
	f := collectionStart(t, false)
	f.send(turnsRoster("主控", "乙方"), "roster")
	id := f.send(assistMessage("first", "@codex 任务"), "forward")["id"].(string)
	f.send(zoneInput{Op: "act", ID: id, Answer: "已完成"}, "completed")
	f.send(zoneInput{Op: "advance", Seconds: 120}, "flushed")
	f.send(assistMessage("switch", "/模型 picked"), "reply")
	other := assistMessage("second", "/状态")
	other.Message.Title = "乙方"
	if r := f.send(other, "reply"); !strings.Contains(r["text"].(string), "上次答复：还没有") {
		t.Fatal("second contact inherited history", r)
	}
	if r := f.send(assistMessage("check", "/状态"), "reply"); r["text"] != modelStatusTwoMinutes {
		t.Fatal("wrong reply time", r)
	}
}

// Both sets of result digests were captured before upgrading revision 42.
// Keep complete histories unchanged, then replay the same final inputs live.
func TestModelStatusLegacyReceipts(t *testing.T) {
	for _, rev := range []uint8{39, 40, 41, 42} {
		for _, mode := range []string{"group", "status"} {
			t.Run(fmt.Sprintf("v%d/%s", rev, mode), func(t *testing.T) {
				h := &zoneHistory{Version: 1, Epoch: time.Unix(1700000000, 0).UTC()}
				peek := zoneInput{Op: "dispatch-peek"}
				ack := zoneInput{Op: "ack", ID: "out-000000000003"}
				bad := zoneInput{Op: "drain", ID: "notice-req-000000000002-3", Delivery: []wxbridge.ChatEvidence{{Title: "其他会话"}}}
				events := []zoneInput{
					groupHintRoster("picked", "high", "主控", "张三", "李四"), groupHintMessage("张三"),
					{Op: "act", ID: "req-000000000002", Answer: "Unknown model"}, peek, ack, peek, bad, bad,
				}
				hashes := []string{"b29877b97cf337805c5907ef02c3ca09090cec589dc80ccee035414d2e89aaad",
					"b0bfb061e2c3387dc235eb9b5b24bb4468e1a8355273415fbe33ea7840dc76ab",
					"0bb20721b0ed39052bf7dd351b07f45f25905b94955982555e1d57d1b20eb531",
					"d8613eec91bc666b3c8f4c3b8bb6c96e41193e17f75680ee05740d1a09128124",
					"e40218e7b078a9a5bc2ca508eb62da699c82a4557a8c878521f51bb26e6204cf",
					"d39649b62fd7ad70626521da33c8f49290c988265e92d17b496ec76cff98cebc",
					"bb6fdffe795e75b3a8ef14ef0a779cb082c128a6587d970bf0e4073c58cd6cf7",
					"4a226549adb0921420e793575eac50eaace00eac036e9a41b38f133ee6b5ebd3"}
				liveAt := 7
				if mode == "status" {
					events = []zoneInput{
						assistMessage("task", "@codex 核对数据"), {Op: "act", ID: "req-000000000002", Answer: "已完成"}, peek, ack,
						{Op: "advance", Seconds: 120}, assistMessage("before", "/状态"), assistMessage("switch", "/模型 picked"), assistMessage("after", "/状态"),
					}
					hashes = []string{"e7253ea09f4719d93a50fc44d70511636c7df45f2a3cc54d283675c91e3b1039",
						"0bb20721b0ed39052bf7dd351b07f45f25905b94955982555e1d57d1b20eb531",
						"3c32d931c2bfabdd7a8b7d9a2cde54087ec48da35a0c8407069ccc9f5712eaf9",
						"e40218e7b078a9a5bc2ca508eb62da699c82a4557a8c878521f51bb26e6204cf",
						"4f59bdcab95c06e72acee9152821006e912d143725bc0adb1922427dedb70512",
						"152e01bbfd1b36e2675b7485264cfc4ea9816dd17fcae4fff8e4b2009ecd8c62",
						"aab86b3bd7f01ec504ca60fb20d6af639d68b0308b86b33bcd7108c7865171bf",
						"1d1e1e57a250575baba4f8cacf49cf81572ad893171918062a3803f518e77517"}
					liveAt = 6
				}
				for i, q := range events {
					rec := recordedConnectionV9(t, q, hashes[i])
					rec.Revision = rev
					h.Events = append(h.Events, rec)
				}
				old, err := replayConnectionHistory(t, h)
				if err != nil {
					t.Fatal("complete old history", err)
				}
				old.restart()
				if mode == "group" {
					if old.z.unsentCount() != 0 || len(old.z.dispatch.notes) != 0 {
						t.Fatal("retroactive group archive")
					}
				} else if r := old.send(assistMessage("now", "/状态"), "reply"); !strings.Contains(r["text"].(string), "上次答复：还没有") {
					t.Fatal("recreated an old clock", r)
				}
				h.Events = h.Events[:liveAt]
				prefix := nativeJSON(h.Events)
				f, err := replayConnectionHistory(t, h)
				if err != nil || f.z.legacyV42 {
					t.Fatal("prefix", err)
				}
				if mode == "group" {
					expectDrain(f, bad, "failed", true, 0)
				} else {
					f.send(events[liveAt], "reply")
					if r := f.send(events[liveAt+1], "reply"); r["text"] != modelStatusTwoMinutes {
						t.Fatal("old reset leaked", r)
					}
				}
				f.restart()
				history := f.z.history
				if !bytes.Equal(prefix, nativeJSON(history.Events[:liveAt])) || history.Events[liveAt].Revision != zoneRevision {
					t.Fatal("rewrote old receipts or failed to advance")
				}
				if mode == "group" && (f.z.unsentCount() != 1 || len(f.z.dispatch.notes) != 1) {
					t.Fatal("new second failure missed archive")
				}
				f.tick(bridgeTickInput{})
				history.Events[len(history.Events)-1].Revision = rev
				if _, err := replayConnectionHistory(t, history); err == nil {
					t.Fatal("accepted a downgrade")
				}
			})
		}
	}
}
