package orca

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestScreenExtraction(t *testing.T) {
	long := strings.Repeat("上一句", 14)
	tests := []struct {
		name, agent, sent string
		before, after     []string
		want              string
	}{
		{"greeting", "codex", "你好", nil, []string{"› 你好", "• 你好！", "  └ Tip: mock", "    hide", "  继续。", "› Ask Codex to do anything"}, "你好！\n继续。"},
		{"echo beats repetition", "claude", "进度", nil, []string{"❯ 进度", "● 上回", "❯ 进度", "● 进度正常", "⏵⏵ auto mode on (shift+tab to cycle)"}, "进度正常"},
		{"wide whitespace and frame", "claude", "ＴｅｓＴ　题\n第二行\n\n尾行", nil, []string{"旧记录", "│ ❯ te\u200bst 题 │", "│ 第二 行 │", "│ ❯ 尾行 │", "│ ● 摘要 │", "│   续行 │", "╚══════════╝"}, "摘要\n续行"},
		{"forty runes", "codex", long, nil, []string{"之前", "› " + string([]rune(long)[:40]) + "…", "• 结束"}, "结束"},
		{"shortened echo", "codex", "一二三四五六七八", nil, []string{"之前", "› 一二三四五六", "• 结束"}, "结束"},
		{"loose match", "claude", "没有提示符", nil, []string{"旧", "没有 提示符", "● 新"}, "新"},
		{"scrollback", "claude", "远处的问题", []string{"标题", "旧行", "旧行"}, []string{"旧行", "旧行", "  继续", "    代码", "旧行", "  原有缩进"}, "继续\n  代码\n旧行\n  原有缩进"},
		{"codex tools", "codex", "进度", []string{"› Ask Codex to do anything", "90% context left"}, []string{"› 进度", "• Explored", "  └ List demo", "• 已完成。", "  共两个文件。", "─ Worked for 3s", "› Ask Codex to do anything", "90% context left"}, "已完成。\n共两个文件。"},
		{"codex body", "codex", "", nil, []string{"• 上一段", "• Edited 2 files (+2 -1)", "  └ change", "+ outside", "• Ran mock", "  └ result", "    + details", "• Ran the tests successfully.", "  • 列表", "    缩进"}, "上一段\n\n+ outside\n\nRan the tests successfully.\n• 列表\n  缩进"},
		{"claude tools", "claude", "", nil, []string{"● 一", "● Update(note)", "  ⎿  mock", "      1 -old", "● 二", "  Searched for 1 pattern, read 1 file (ctrl+o to expand)", "  Ran 1 shell command", "  结论", "✓ Update installed · Restart to apply"}, "一\n\n二\n结论"},
		{"claude sentence", "claude", "", nil, []string{"● Test(example) is a sentence", "  more", "  └ preserved", "", "", "● 完毕"}, "Test(example) is a sentence\nmore\n└ preserved\n\n完毕"},
		{"other agent", "unknown", "", nil, []string{"● 开始", "• Explored", "  └ status", "● 结束", "■ 报错", "›", "❯"}, "开始\n\n结束\n■ 报错"},
		{"blank", "codex", "", nil, []string{"", "  ", "╚═════╝", "⠧ working", "• Working (2s)", "  context left"}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before, after := slices.Clone(tt.before), slices.Clone(tt.after)
			if v := ExtractScreen(tt.before, tt.after, tt.sent, tt.agent); v != tt.want {
				t.Fatalf("got %q want %q", v, tt.want)
			}
			if !slices.Equal(tt.before, before) || !slices.Equal(tt.after, after) {
				t.Fatal("screens changed")
			}
		})
	}
}

func TestScreenTailAndIdle(t *testing.T) {
	lines := []string{"Do you trust this folder?", "  "}
	for range 14 {
		lines = append(lines, "", "row")
	}
	if !ScreenAsksHuman(lines) || ScreenAsksHuman(append(lines, "row")) {
		t.Fatal("tail length")
	}
	for _, tc := range []struct {
		line          string
		claude, codex bool
	}{
		{"? for shortcuts", true, true}, {"shift+tab to cycle", true, false}, {"› Ask Codex to do anything", false, true},
		{"90% context left", false, true}, {"$ ", false, false},
	} {
		tail := []string{tc.line}
		if ScreenLooksLikeAgent("claude", tail) != tc.claude || ScreenLooksLikeAgent("codex", tail) != tc.codex || ScreenLooksLikeAgent("other", tail) {
			t.Fatal(tc)
		}
	}
	empty := []string{"› 问题", "90% context left"}
	if v, ok := CollectScreen(nil, empty, "问题", "codex", 30*time.Second-time.Nanosecond); ok || v != "" {
		t.Fatal("early empty answer")
	}
	v, ok := CollectScreen(nil, empty, "问题", "codex", 30*time.Second)
	if !ok || v != "" {
		t.Fatal("idle timeout")
	}
	if parts, _ := Split(v, "codex", ""); len(parts) != 1 || parts[0] != "[codex] （没有可读的答复）" {
		t.Fatal(parts)
	}
	if v, ok = CollectScreen(nil, []string{"● 已有正文"}, "", "claude", 0); !ok || v != "已有正文" {
		t.Fatal("nonempty answer delayed")
	}
}

func TestScreenHoldsAndProcessText(t *testing.T) {
	for _, clean := range []string{"token: 12345678", "password=<示例>", "password=****", "pwd=$variable", "api-key=xxxx1234", "TOKEN=abc", "普通说明"} {
		if ScreenSensitive(clean) {
			t.Fatal("placeholder was blocked")
		}
	}
	for _, s := range []string{
		"密码为「测试样例」", "PaSsWoRd=" + strings.Repeat("z", 4), "access-key: " + strings.Repeat("y", 8),
		"sk-" + strings.Repeat("a", 16), "xoxb-" + strings.Repeat("b", 10),
		"AI" + "za" + strings.Repeat("A", 35), "AK" + "IA" + strings.Repeat("B", 16),
		"ghp_" + strings.Repeat("C", 20), "glpat-" + strings.Repeat("D", 20),
		"eyJ" + strings.Repeat("E", 8) + ".eyJ" + strings.Repeat("F", 8) + "." + strings.Repeat("G", 8),
		"orca:" + "/" + "/" + "example", "-----BEGIN " + "PRIVATE KEY-----", "example://test:demo@sample",
	} {
		lines := []string{"● 其他文字", "  " + s, "  结尾"}
		if !ScreenSensitive(s) {
			t.Fatal("missed a synthetic sensitive pattern")
		}
		v, ok := CollectScreen(nil, lines, "", "claude", time.Second)
		if !ok || v != "（答复可能包含敏感信息，已暂缓投递）" {
			t.Fatal("reply not withheld")
		}
	}
	for text, want := range map[string]string{
		"前文\nGenerated Image: └ demo Saved to: file:///demo.png\n后文":  "前文\n\n后文",
		"Generated Image: └ demo Saved to: file:///demo.webp":         "（生成了图片，没有别的文字）",
		"Generated Image: └ demo Saved to: file:///sample.txt":        "Generated Image: └ demo Saved to: file:///sample.txt",
		"Saved to: file:///local.txt\n说明":                             "说明",
		"Generated Image: └ demo\n\nSaved to: file:///local.png":      "Generated Image: └ demo",
		"Generated Image: └ demo\nSaved to: file:///sample-\n a.jpeg": "（生成了图片，没有别的文字）",
		"Generated Image: └ 密码为四个汉字 Saved to: file:///local.png":      "（答复可能包含敏感信息，已暂缓投递）",
	} {
		v, ok := CollectScreen(nil, strings.Split(text, "\n"), "", "claude", time.Second)
		if !ok || v != want {
			t.Fatalf("process text mismatch: %q", v)
		}
	}
}

func TestScreenRepeatedIncompleteProcessBlocks(t *testing.T) {
	prefix := strings.Repeat("Generated Image: └ missing ", 2048)
	if got := stripScreenProcess(prefix + "\n\nGenerated Image: └ mock Saved to: file:///test.png"); got != strings.TrimSpace(prefix) {
		t.Fatal("incomplete metadata crossed paragraph boundary")
	}
}
