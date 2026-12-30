package wxbridge

import (
	"strings"
	"testing"
)

func TestParsePrivateMessageCommands(t *testing.T) {
	for name, aliases := range map[string]string{
		"help": "help 帮助", "list": "list 列表", "status": "status 状态",
		"stop": "stop 停", "new": "new 新", "model": "model 模型",
		"confirm": "confirm 确认 ok", "cancel": "cancel 取消", "pause": "pause 暂停",
		"resume": "resume 继续", "bridge": "bridge 桥", "get": "get 取", "files": "files 文件",
	} {
		for _, word := range strings.Fields(aliases) {
			in := "\u3000／\t" + strings.ToUpper(word)
			if got := ParsePrivateMessage(in, nil, nil); got != (ParsedMessage{Kind: "command", Name: name}) {
				t.Errorf("%q gave %+v", in, got)
			}
			arg := "Team\tA\n   b /c"
			got := ParsePrivateMessage(in+"\x1c "+arg+"\x1f", nil, nil)
			want := ParsedMessage{Kind: "unknown", Word: strings.ToUpper(word)}
			switch name {
			case "new", "model", "get":
				want = ParsedMessage{Kind: "command", Name: name, Arg: arg}
			}
			if got != want {
				t.Errorf("%q with extra text gave %+v, want %+v", in, got, want)
			}
		}
	}
}

func TestParsePrivateMessageGroups(t *testing.T) {
	groups := []string{"Team A", "TEAM A", "Study", "Ος", "i\u0307"}
	for _, tc := range []struct {
		text, name, arg string
	}{
		{"/sTop \u3000team a", "stop", "Team A"},
		{"/状态\nTEAM A", "status", "Team A"},
		{"/停 ΟΣ", "stop", "Ος"},
		{"/status İ", "status", "i\u0307"},
	} {
		if got := ParsePrivateMessage(tc.text, nil, groups); got != (ParsedMessage{Kind: "command", Name: tc.name, Arg: tc.arg}) {
			t.Errorf("%q gave %+v", tc.text, got)
		}
	}
	for text, word := range map[string]string{
		"/status team  a": "status", "/停 ſtudy": "停", "/Stop Οσ": "Stop",
		"/status unknown": "status", "/FİLES": "FİLES", "/暂停 Team A": "暂停",
		"/": "", "／／停": "／停", "/停一下": "停一下", "/" + strings.Repeat("🙂", 21): strings.Repeat("🙂", 20),
	} {
		if got := ParsePrivateMessage(text, nil, groups); got != (ParsedMessage{Kind: "unknown", Word: word}) {
			t.Errorf("%q gave %+v", text, got)
		}
	}
}

func TestParsePrivateMessageBody(t *testing.T) {
	targets := []string{"Build", "BUILD", "Study"}
	for text, body := range map[string]string{
		"": "", " \t普通消息\n  保留缩进\r\n": "普通消息\n  保留缩进", "//": "/", "／/停": "/停",
		"///status": "//status", "/a/b /停": "/a/b /停", "/a.b": "/a.b",
		"/x\\y": "/x\\y", "/a~": "/a~", "/  ~home": "/  ~home", "＠Other help": "@Other help",
		"@@Study x": "@@Study x", "@Study\u2005x": "@Study\u2005x", "@Study\r\nx": "@Study\r\nx",
		"@ſtudy x": "@ſtudy x", "确认": "确认", "@Study@ x": "@Study@ x", "@": "@",
	} {
		if got := ParsePrivateMessage(text, targets, nil); got != (ParsedMessage{Kind: "message", Text: body}) {
			t.Errorf("%q gave %+v", text, got)
		}
	}
	for text, body := range map[string]string{
		"＠build /停": "/停", "@build \t  body \n": "body", "@Build\n   x": "   x",
		"@BUILD \n   y": "\n   y", "@Build\t\u3000z": "\u3000z", "@Build\n\t/ok": "\t/ok",
	} {
		if got := ParsePrivateMessage(text, targets, nil); got != (ParsedMessage{Kind: "message", Target: "BUILD", Text: body}) {
			t.Errorf("%q gave %+v", text, got)
		}
	}
	if got := ParsePrivateMessage("\x1e＠study\t \n", targets, nil); got != (ParsedMessage{Kind: "empty", Target: "Study"}) {
		t.Fatal(got)
	}
	if SwitchPrivateTarget(targets, " \x1cbuild\n") != "Build" || SwitchPrivateTarget(targets, "ſtudy") != "" ||
		SwitchPrivateTarget(nil, "study") != "" || strings.Join(targets, ",") != "Build,BUILD,Study" {
		t.Fatal("invalid target selection")
	}
}
