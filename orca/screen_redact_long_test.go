package orca

import (
	"slices"
	"strings"
	"testing"
)

func TestScreenRedactLongDocuments(t *testing.T) {
	prefix := strings.Repeat("7", 8192) + "\n"
	for i, label := range []string{"", " = ", "password", "PaSsWd", "pwd", "passphrase", "token", "ſecret", "APİ_key", "accesskey", "prıvate-key", "clientsecret", "密钥", "口令", "密码", "令牌", "秘钥"} {
		s := prefix + label + strings.Repeat(" ", 4097) + "=合成示例文本测试"
		if !slices.Equal(RedactFindings(s), redactFindingsFull(s)) || ScreenSensitive(s) != screenSensitiveFull(s) {
			t.Fatal("assignment scan differs", i)
		}
	}
	for i, clean := range []string{strings.Repeat("#", 4800), strings.Repeat("=", 5400), strings.Repeat("5,2\n", 2048)} {
		if MayContainSensitiveSyntax(clean) || screenSensitiveFull(clean) || len(redactFindingsFull(clean)) != 0 {
			t.Fatal(i)
		}
	}
}
