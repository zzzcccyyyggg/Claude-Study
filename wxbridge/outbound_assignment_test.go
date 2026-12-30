package wxbridge

import (
	"bytes"
	"testing"
)

func TestOutboundAssignmentPolicy(t *testing.T) {
	for _, test := range []struct {
		name, text     string
		blocked, pre14 bool
	}{
		{"inline", "A密码为合成示例", true, false},
		{"digit", "2秘钥：合成示例", true, false},
		{"spacing", "口令\u3000是 示例文本", true, false},
		{"spacing-both", "令牌\u2002=\u00a0「合成示例」", true, false},
		{"spacing-control", "密码\x1c:合成示例", true, false},
		{"en-spacing", "pwd\u3000=示例文本", true, false},
		{"zh-x", "密钥：XXXX", true, false},
		{"zh-dollar", "令牌：$示例文本", true, false},
		{"en-x", "pwd=xxxx", false, false},
		{"en-dollar", "password=$DEMO", false, false},
		{"en-prefix", "Apwd=示例文本", false, false},
		{"zh-masked", "密码：******", false, false},
		{"zh-short", "口令：「示例」", false, false},
		{"zh-angle", "密码=<合成示例>", false, false},
		{"zh-placeholder", "秘钥是...示例", false, false},
		{"zh-text", "密码为合成示例", true, true},
		{"numeric-token", "token: 123456789", false, false},
		{"json", `{"password":"sample"}`, true, true},
		{"zh-json", `{"密码":"合成示例"}`, true, true},
		{"next", "pwd=$DEMO\nA密码为合成示例", true, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			data := []byte(test.text)
			if SensitiveAttachmentText(data) != test.blocked {
				t.Fatal("current text decision")
			}
			f := Attachment{Name: "报告.txt", Data: data}
			if EligibleOutput(f) == test.blocked || EligibleRecordedOutput(f, true) == test.pre14 {
				t.Fatal("attachment eligibility")
			}
			if !bytes.Equal(data, []byte(test.text)) {
				t.Fatal("modified input")
			}
		})
	}
}

func TestOutboundAssignmentReplay(t *testing.T) {
	// The second input is the same synthetic sentence in GB18030.
	for _, data := range [][]byte{
		[]byte("A密码为合成示例"),
		{0x41, 0xc3, 0xdc, 0xc2, 0xeb, 0xce, 0xaa, 0xba, 0xcf, 0xb3, 0xc9, 0xca, 0xbe, 0xc0, 0xfd},
	} {
		text, ok := DecodeAttachmentText(data)
		if !ok || string(text) != "A密码为合成示例" {
			t.Fatal("fixture encoding")
		}
		file := Attachment{Name: "报告.log", Data: data}
		o := NewOutbound(true)
		o.SetLegacyFiles(true)
		if o.PlanAutomatic(file) != "queued" {
			t.Fatal("historical plan")
		}
		old := o.Check(epoch, "甲", "auto", file)
		if old.Status != "queued" || old.Reason != "" || !o.Cancel("甲", old.ID) {
			t.Fatal("historical event")
		}
		o.SetLegacyFiles(false)
		if o.PlanAutomatic(file) != "held" {
			t.Fatal("current plan")
		}
		for _, how := range []string{"auto", "get", "mention"} {
			d := o.Check(epoch, "甲", how, file)
			if d.Status != "held" || d.Reason != "secret" || d.ID != "" {
				t.Fatal("current delivery", how)
			}
		}
	}
}
