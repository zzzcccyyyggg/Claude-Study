package main

import (
	"slices"
	"testing"

	"wscompute/wxbridge"
)

const aliasTable = `{"targets":{"Writer":{"environment":"ws01","worktree":"branch:docs"},"Analyst":{"environment":"ws01","agent":"codex","worktree":"branch:review"}}}`

func aliasRound(f *collectionFlow, id, body string) row {
	f.t.Helper()
	request := f.send(assistMessage(id, body), "forward")
	r := f.send(assistCommand(request["id"].(string), "回复"+id), "assistant")
	if r["next"] != "completed" {
		f.t.Fatal(r)
	}
	f.confirm(f.send(zoneInput{Op: "peek"}, "outbox"))
	return r
}

func TestAssistantAliasSwitchAndPin(t *testing.T) {
	f := collectionStart(t, false)
	nativeConnection(f, aliasTable, "")
	checkNativeTarget(f, "ext-Analyst", "ws01", "target", "branch:review")
	checkNativeTarget(f, "ext-codex-g1", "ws01", "workspace", "path:/home/ws01")
	if m := f.send(assistMessage("switch", "/新 analyst"), "reply"); m["thread"] != "ext-Analyst" {
		t.Fatal(m)
	}
	if m := f.send(assistMessage("model", "/模型 test ultra"), "reply"); m["agent"] != "Analyst" {
		t.Fatal(m)
	}
	a := aliasRound(f, "a", "第一份")
	if choice := a["choice"].(wxbridge.ModelChoice); choice.Agent != "codex" || choice.Model != "test" || choice.Effort != "ultra" {
		t.Fatal(choice)
	}
	b := aliasRound(f, "b", "@writer 第二份")
	if choice := b["choice"].(wxbridge.ModelChoice); choice.Agent != "claude" || choice.Model != "" || b["handle"] == a["handle"] {
		t.Fatal(b)
	}
	f.send(assistMessage("wait", "@Analyst 核对"), "forward")
	sent := tickSent(f)
	const changed = `{"targets":{"Writer":{"environment":"ws01","worktree":"branch:docs"},"Analyst":{"environment":"ws01","agent":"claude","worktree":"branch:review"}}}`
	nativeConnection(f, changed, "bad-targets")
	f.reject(assistCommand(sent["id"].(string), "错误"))
	nativeConnection(f, aliasTable, "")
	checkCollected(t, tickCollected(f, 1, observedTurn(sent, "answer", "恢复")), sent, "completed", "wait", "after")
	f.confirm(f.send(zoneInput{Op: "peek"}, "outbox"))
	nativeConnection(f, changed, "")
	c := aliasRound(f, "c", "@Analyst 重开")
	if c["handle"] == a["handle"] || c["choice"].(wxbridge.ModelChoice).Agent != "claude" {
		t.Fatal(c)
	}
}

func TestAssistantAliasAttachExisting(t *testing.T) {
	f := collectionStart(t, false)
	nativeConnection(f, aliasTable, "")
	first := aliasRound(f, "first", "@Writer 你好")
	nativeConnection(f, `{"targets":{"Writer":{"environment":"ws01","mode":"attach","terminal":"WrIt"}}}`, "")
	q := f.send(assistMessage("attached", "继续"), "forward")
	got := f.send(assistCommand(q["id"].(string), ""), "assistant")
	f.send(pcObservation(got, "tasks"), "pc-tasks")
	f.send(assistCommand(q["id"].(string), "本次已完成"), "assistant")
	f.confirm(f.send(zoneInput{Op: "peek"}, "outbox"))
	steps := got["steps"].([]string)
	if got["handle"] != first["handle"] || slices.Contains(steps, "create") || !slices.Contains(steps, "list") {
		t.Fatal(got, first)
	}
}

func TestAssistantAliasAttachNoCreation(t *testing.T) {
	for _, tc := range []struct {
		key, term string
		seed      int
	}{
		{"cold", "Writer", 0}, {"foreign", "Analyst", 1}, {"ambiguous", "ext-", 2},
	} {
		t.Run(tc.key, func(t *testing.T) {
			f := collectionStart(t, false)
			nativeConnection(f, aliasTable, "")
			if tc.seed > 0 {
				aliasRound(f, "a", "@Analyst 你好")
			}
			if tc.seed > 1 {
				aliasRound(f, "b", "@Writer 你好")
			}
			nativeConnection(f, `{"targets":{"Writer":{"environment":"ws01","mode":"attach","terminal":"`+tc.term+`"},"Analyst":{"environment":"ws01","agent":"codex","worktree":"branch:review"}}}`, "")
			r := f.send(assistMessage("ask", "@Writer 继续"), "forward")
			got := f.send(assistCommand(r["id"].(string), ""), "assistant")
			if got["reason"] != "no-terminal" || !slices.Equal(got["steps"].([]string), []string{"open", "list"}) {
				t.Fatal(got)
			}
		})
	}
}
