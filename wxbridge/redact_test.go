package wxbridge

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"wscompute/orca"
)

func TestBridgeRedactCategories(t *testing.T) {
	// Deliberately incomplete markers and repeated padding, never real data.
	pad := func(n int) string { return strings.Repeat("A", n) }
	synthetic := []struct{ kind, marker string }{
		{"private-key", "-----BEGIN PGP PRIVATE KEY BLOCK-----"},
		{"token-sk", "sk-" + pad(16)},
		{"token-github", "github_pat_" + pad(20)},
		{"token-slack", "xoxb-" + pad(10)},
		{"token-aws", "ASIA" + pad(16)},
		{"token-gitlab", "glpat-" + pad(20)},
		{"token-google", "AIza" + pad(35)},
		{"token-jwt", "eyJ" + pad(8) + ".eyJ" + pad(8) + "." + pad(8)},
		{"orca-pairing", "ORCA://fixture.invalid"},
		{"assignment", "pwd=普通样本"},
		{"assignment-zh", "A令牌是合成样本"},
		{"url-credential", "fixture://demo:xyz@invalid"},
	}
	var labels []string
	var text string
	for _, v := range synthetic {
		labels = append(labels, v.kind)
		long := strings.Repeat("7", 8192) + "\n" + v.marker
		if !slices.Equal(RedactFindings(long), []string{v.kind}) || !RedactSensitive(long) {
			t.Fatal("long category", v.kind)
		}
		for _, old := range []bool{true, false} {
			if sensitiveAttachmentText([]byte(long), old) != sensitiveAttachmentTextFull([]byte(long), old) {
				t.Fatal("long file scan differs", v.kind)
			}
		}
		text = v.marker + "\n" + text
		if !slices.Equal(RedactFindings(v.marker), []string{v.kind}) || !RedactSensitive(v.marker) {
			t.Fatal(v.kind)
		}
	}
	text += "token: 合成示例文本测试\n" + text
	first := RedactFindings(text)
	if !slices.Equal(first, labels) {
		t.Fatal(first)
	}
	first[0] = "caller-edit"
	if !slices.Equal(RedactFindings(text), labels) {
		t.Fatal("category list was aliased")
	}
}

func TestBridgeRedactAssignmentBoundaries(t *testing.T) {
	for i, tc := range []struct{ text, want string }{
		{"", ""}, {"pwd=123", ""}, {"pwd=1234", "assignment"}, {"pwd=「三字」", "assignment"},
		{"PWD\u0085=\u3000'四个汉字'", "assignment"}, {"pwd=...普通文本", ""}, {"pwd=XXxx", ""},
		{"xpasswd=普通文本", ""}, {"_passwd=普通文本", "assignment"}, {"İpwd=普通文本", ""},
		{"APİ_KEY=合成示例文本测试", "assignment"}, {"clıentsecret=合成示例文本测试", "assignment"},
		{"token: １２３４５６７８,数字", ""}, {"token=１２３４５６７界", "assignment"},
		{"secret=\"取值示例\"", ""}, {"password=$DEMO\npwd=普通文本", "assignment"},
		{"密码=「示例」", ""}, {"密码=「示例文」", "assignment-zh"}, {"密码=XXXX", "assignment-zh"},
		{"令牌：$普通文本", "assignment-zh"}, {"密码=普通\u001c文本", ""}, {"密码=普通文本", "assignment-zh"},
		{"检查口令为***", ""}, {"密钥是[普通文本]", ""}, {"口令是‘示例’", "assignment-zh"},
		{"orca://\u3000", ""}, {"orca://\x1c", ""}, {"orca://示例", "orca-pairing"},
		{"İ://u:abc@invalid", "url-credential"}, {"demo://u:a\u00a0z@invalid", ""},
	} {
		got := RedactFindings(tc.text)
		if got == nil || strings.Join(got, ",") != tc.want {
			t.Fatal(i, got)
		}
		if (tc.want != "" || orca.ScreenSensitive(tc.text) || SensitiveAttachmentText([]byte(tc.text))) && !RedactSensitive(tc.text) {
			t.Fatal("guard weakened", i)
		}
	}
}

func TestBridgeRedactReports(t *testing.T) {
	const marker = "合成示例标记"
	raw := []byte{0x41, 0xc3, 0xdc, 0xc2, 0xeb, 0xce, 0xaa, 0xba, 0xcf, 0xb3, 0xc9, 0xca, 0xbe, 0xc0, 0xfd}
	q := RedactRequest{Texts: []string{"正常", "密码：" + marker + " 密码：" + marker + " pwd=" + marker, "{\"password\":\"" + marker + "\"}"},
		Files: []Attachment{
			{Name: marker + ".txt", Data: raw}, {Name: "id_" + marker + ".txt", Data: raw},
			{Name: marker + ".png", Data: raw}, {Name: marker + ".log", Data: []byte("正常")},
			{Name: marker + ".json", Data: []byte("{\"password\":\"" + marker + "\"}")},
			{Name: marker + ".pdf", Data: []byte("%PDF-\npwd=" + marker)},
		}}
	r, err := DiagnoseRedact(q)
	if err != nil || r.Held != 6 || !reflect.DeepEqual(r.Counts, map[string]int{"assignment": 1, "assignment-zh": 2}) {
		t.Fatal(r, err)
	}
	if len(r.Texts) != 3 || len(r.Files) != 6 || r.Texts[0].Held || !r.Texts[2].Held || len(r.Texts[2].Findings) > 0 {
		t.Fatal(r)
	}
	for i, reason := range []string{"secret", "name", "name-ext-mismatch", "", "secret", ""} {
		d := r.Files[i]
		if d.Reason != reason || d.Held != (reason != "") || d.Findings == nil || (i != 0 && len(d.Findings) > 0) {
			t.Fatal(i, d)
		}
		if !EligibleOutput(q.Files[i]) && !d.Held {
			t.Fatal("attachment restriction missing", i)
		}
	}
	out, err := json.Marshal(r)
	if err != nil || bytes.Contains(out, []byte(marker)) || bytes.Contains(out, []byte("password")) || bytes.Contains(out, []byte("id_")) {
		t.Fatal("diagnostic echoed an input")
	}
}

func TestBridgeRedactInputLimits(t *testing.T) {
	for i, q := range []RedactRequest{
		{}, {Texts: make([]string, 129)}, {Texts: []string{string([]byte{0xff})}},
		{Texts: []string{strings.Repeat("a", (256<<10)+1)}},
		{Files: []Attachment{{Name: "a.txt", Data: make([]byte, 24<<20)}}},
	} {
		if r, err := DiagnoseRedact(q); err == nil || !reflect.DeepEqual(r, RedactReport{}) {
			t.Fatal("invalid input", i)
		}
	}
	if d := RedactAttachment(Attachment{Name: "a.txt", Data: make([]byte, (20<<20)+1)}); !d.Held || d.Reason != "too-big" {
		t.Fatal(d)
	}
	if r, e := DiagnoseRedact(RedactRequest{Texts: make([]string, 128)}); e != nil || len(r.Texts) != 128 || r.Files == nil || r.Counts == nil || r.Held != 0 {
		t.Fatal(e)
	}
}
