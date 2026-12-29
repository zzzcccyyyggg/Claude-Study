package wxbridge

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestModelChoiceDisplayAndParse(t *testing.T) {
	for _, tc := range []struct {
		choice         ModelChoice
		display, model string
	}{
		{ModelChoice{"claude", "OPUS", "HIGH"}, "claude --model opus --effort high", "opus"},
		{ModelChoice{"codex", "Example-V1", "ultra"}, "codex -m example-v1 -c model_reasoning_effort=ultra", "example-v1"},
		{ModelChoice{"codex", "", "minimal"}, "codex -c model_reasoning_effort=minimal", ""},
		{ModelChoice{"claude", "x", "ultra"}, "claude --model x", "x"},
		{ModelChoice{"codex", "bad/model", "high"}, "codex -c model_reasoning_effort=high", ""},
		{ModelChoice{"codex", "a b", "hİgh"}, "codex", ""},
		{ModelChoice{"custom", "", "bad"}, "claude", ""},
	} {
		if got := tc.choice.Command(); got != tc.display || CommandModel(got) != tc.model {
			t.Fatal(tc, got)
		}
	}
	if CommandModel("alias -m A --model B") != "B" || CommandModel("alias --model") != "" || CommandModel("alias --model=X") != "" {
		t.Fatal("unsupported flag syntax")
	}
}

func TestModelChoiceFailureHintBounds(t *testing.T) {
	choice := ModelChoice{"codex", "Sample", "high"}
	for _, text := range []string{
		"unknown model", "The model is not supported", "MODEL_NOT_FOUND", "issue with the selected model",
		"model" + strings.Repeat(" ", 120) + "not found", "invalid model" + strings.Repeat("。", 587),
	} {
		result := choice.Hint("codex", text)
		if !ModelTrouble(text) || !strings.Contains(result, "[codex] 智能体说模型「sample」") || !strings.Contains(result, choice.Command()) || !strings.Contains(result, "/模型 默认") {
			t.Fatal(text, result)
		}
	}
	for _, text := range []string{
		"unknown models", "中unknown model", "model\nnot found", "model" + strings.Repeat("-", 121) + "not found",
		"invalid model" + strings.Repeat("。", 588), "model_name not found", "valid model",
	} {
		if ModelTrouble(text) || choice.Hint("codex", text) != "" {
			t.Fatal(text)
		}
	}
	choice.Model = ""
	if choice.Hint("codex", "invalid model") != "" {
		t.Fatal("no explicit model")
	}
}

func TestModelChangesBusyDefaultAndClose(t *testing.T) {
	b := testBridge(t)
	ask := func(text string) Result { return b.HandleSelected(epoch, Event{Title: "Me", Side: "L", Text: text}) }
	initial := ask("/模型")
	if initial.ModelChanged || !strings.Contains(initial.Reply, "codex -m base -c model_reasoning_effort=medium") || !strings.Contains(initial.Reply, "minimal、low、medium、high、xhigh、max、ultra") {
		t.Fatal(initial)
	}
	if !b.SetBusy(initial.Thread, true) {
		t.Fatal(initial)
	}
	if r := ask("/模型 XX ultra"); r.ModelChanged || !strings.Contains(r.Reply, "正在处理") {
		t.Fatal(r)
	}
	if r := ask("/模型 x bad"); r.ModelChanged || !strings.Contains(r.Reply, "没有「bad」这个强度") {
		t.Fatal(r)
	}
	b.SetBusy(initial.Thread, false)
	changed := ask("/model Trial-2 ULTRA")
	if !changed.ModelChanged || changed.Model != "trial-2" || !strings.Contains(changed.Reply, "模型名按小写") {
		t.Fatal(changed)
	}
	if data, err := json.Marshal(changed); err != nil || strings.Contains(strings.ToLower(string(data)), "modelchanged") {
		t.Fatal(string(data), err)
	}
	failed := changed.ModelCloseFailed()
	if failed.ModelChanged || !strings.Contains(failed.Reply, "旧会话没关掉") || ask("/模型").Model != "trial-2" {
		t.Fatal(failed)
	}
	if r := ask("/模型 DEFAULT"); !r.ModelChanged || r.Model != "base" || r.Effort != "medium" || !strings.Contains(r.Reply, "已回到管理页面里的设置") {
		t.Fatal(r)
	}
}

func TestModelResetAndReplayIsolation(t *testing.T) {
	b := testBridge(t)
	other := func(s string) Result { return b.HandleSelected(epoch, Event{Title: "Me", Side: "L", Text: s}) }
	directChat := func(s string) Result { return b.HandleSelected(epoch, direct(s)) }
	if m, ok := b.ModelFor("Me", ""); !ok || m.Model != "base" || m.Agent != "codex" {
		t.Fatal(m)
	}
	if _, ok := b.ModelFor("me", "codex"); ok {
		t.Fatal("inexact contact")
	}
	if _, ok := b.ModelFor("Me", "CODEX"); ok {
		t.Fatal("inexact target")
	}
	if _, ok := b.ModelFor("项目组", "claude"); ok {
		t.Fatal("unlisted group target")
	}
	b.SetLegacyModel(true)
	old := other("/模型 changed high")
	if old.ModelChanged || old.Reply != "已更新此会话的模型选项。" || other("/模型").Reply != "codex changed high" {
		t.Fatal(old)
	}
	b.SetLegacyModel(false)
	if now := other("/模型"); now.ModelChanged || !strings.Contains(now.Reply, "codex -m changed") {
		t.Fatal(now)
	}
	directChat("@codex")
	if r := directChat("/模型 separate low"); !r.ModelChanged {
		t.Fatal(r)
	}
	if m, ok := b.ModelFor("Me", "codex"); !ok || m.Model != "changed" {
		t.Fatal(m)
	}
	b.SetBusy(old.Thread, true)
	b.ResetModels()
	if m, ok := b.ModelFor("主控", ""); !ok || m.Agent != "codex" || m.Model != "" || m.Effort != "" {
		t.Fatal(m)
	}
	if m, ok := b.ModelFor("Me", "codex"); !ok || m.Model != "base" || m.Effort != "medium" {
		t.Fatal(m)
	}
	if r := other("/模型 trial"); r.ModelChanged || !strings.Contains(r.Reply, "正在处理") {
		t.Fatal(r)
	}
	if r := directChat("/模型 trial"); !r.ModelChanged {
		t.Fatal(r)
	}
	b.ResetModels()
	if m, _ := b.ModelFor("主控", "codex"); m.Model != "" {
		t.Fatal("changed saved profile")
	}
}
