package wxbridge

import (
	"strings"
	"testing"
)

func TestFileGuardDeepAssignment(t *testing.T) {
	for _, tc := range []struct {
		label, input string
		hold         bool
	}{
		{"capital dotted", "APİ_KEY=合成示例文本测试", true},
		{"small dotless", "clıentsecret=合成示例文本测试", true},
		{"private", "prİvate_key:合成示例文本测试", true},
		{"opening brackets", "pwd=「示例文」", true},
		{"closing only", "password=文字样”", true},
		{"optional quote", "口令：「示例文」", true},
		{"short", "pwd=示例文", false},
		{"masked", "pwd=xxxx", false},
		{"variable", "pwd=$DEMO", false},
		{"short brackets", "pwd=「例」", false},
		{"word boundary", "xAPİ_KEY=合成示例文本测试", false},
		{"dotless boundary", "ıAPİ_KEY=合成示例文本测试", false},
		{"dotted boundary", "İclıentsecret=合成示例文本测试", false},
		{"digit only", "api_key=１２３４５６７８", false},
	} {
		t.Run(tc.label, func(t *testing.T) {
			f := Attachment{Name: "报告.txt", Data: []byte(tc.input)}
			if SensitiveAttachmentText(f.Data) != tc.hold {
				t.Fatal("assignment verdict")
			}
			for _, how := range []string{"get", "mention", "auto"} {
				o := NewOutbound(true)
				d := o.CheckDirectory(epoch, "主控", how, f, false)
				if tc.hold {
					if d.Status != "held" || d.Reason != "secret" || d.ID != "" || len(o.NativeGot("主控")) != 0 {
						t.Fatal(how, d)
					}
				} else if d.Status != "queued" || len(o.NativeGot("主控")) != 1 {
					t.Fatal(how, d)
				}
			}
			older := NewOutbound(true)
			older.SetLegacyFiles(true)
			if d := older.CheckDirectory(epoch, "主控", "get", f, false); d.Status != "queued" {
				t.Fatal("legacy decision changed", d)
			}
		})
	}
}

func TestFileGuardDeepIntakeWithConflicts(t *testing.T) {
	b := testBridge(t)
	sink := &syntheticIntake{now: epoch.UTC(), code: "exists-different"}
	b.SetIntake(sink)
	e := direct("")
	e.Fetch = &FetchInput{Kind: "file", Name: "Wechat-cafe\u0301.txt", Data: []byte("demo"), ReadyMS: 1001}
	r := b.Handle(epoch, e)
	if r.Reason != "name-taken" || r.Inbound.Attempts != 9 || len(sink.put) != 9 || r.Inbound.ElapsedMS != 2000 || len(b.Flush(sink.now, true)) != 0 {
		t.Fatal(r, sink.put)
	}
	if sink.put[0] != "主控/café.txt" || sink.put[8] != "主控/café-9.txt" || strings.Contains(r.Reply, "café") {
		t.Fatal(sink.put, r.Reply)
	}
	sink.code = ""
	e.Fetch.Name = "Wechat-cafe\u0301.png"
	if r := b.Handle(sink.now, e); r.Reason != "name-ext-mismatch" || len(sink.put) != 9 {
		t.Fatal(r, sink.put)
	}
	e.Fetch.Name = "Wechat-cafe\u0301.txt"
	if r := b.Handle(sink.now, e); r.Action != "buffer" || len(sink.put) != 10 || sink.put[9] != sink.put[0] {
		t.Fatal(r, sink.put)
	}
	e.Fetch.Data[0] = 'X'
	got := b.Flush(sink.now, true)
	if len(got) != 1 || len(got[0].Attachments) != 1 || !got[0].Staged[0] || string(got[0].Attachments[0].Data) != "demo" {
		t.Fatal(got)
	}
}
