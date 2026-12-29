package wxbridge

import (
	"archive/zip"
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestCheckInboundTypesAndLabels(t *testing.T) {
	now := time.Date(2024, 2, 29, 1, 2, 3, 0, time.FixedZone("test", 8*3600))
	for _, tc := range []struct{ name, body, want, kind, ext, typ string }{
		{"", "\x89PNG\r\n\x1a\n", "img-20240229-010203-42.png", "image", "png", "png"},
		{"a.JPEG", "\xff\xd8\xff", "a.jpg", "image", "jpg", "jpg"},
		{"a.Jpe", "\xff\xd8\xff", "a.jpg", "image", "jpg", "jpg"},
		{"G.GIF", "GIF87a", "G.gif", "image", "gif", "gif"},
		{"", "GIF89a", "img-20240229-010203-42.gif", "image", "gif", "gif"},
		{"微信图.WeBp", "RIFF\x00\x00\x00\x00WEBP", "图.webp", "image", "webp", "webp"},
		{"文档.PDF", "%PDF-", "文档.pdf", "file", "pdf", "pdf"},
		{"...微信__-.txt", "text", "file.txt", "file", "txt", "text"},
		{" A/中文..\\(3) __-.LOG", "中文", "A_中文.._(3).log", "file", "log", "text"},
		{"开发 We\u200bChat 记录.MD", "\xd6\xd0\xce\xc4", "开发_记录.md", "file", "md", "text"},
		{"XWECHAT-weİxın_Cafe\u0301.csv", "\x81\x30\x81\x30", "Café.csv", "file", "csv", "text"},
		{"①Ａ-한-².JSON", "{}", "①Ａ-한-².json", "file", "json", "text"},
		{"x\ue000\u0378y\u200dz.txt", "note", "xyz.txt", "file", "txt", "text"},
		{"e\u200b\u0301x.txt", "note", "e_x.txt", "file", "txt", "text"},
	} {
		in := Attachment{tc.name, []byte(tc.body)}
		got := CheckInbound(now, 42, in)
		if got != (InboundCheck{Name: tc.want, Kind: tc.kind, Ext: tc.ext, Type: tc.typ}) || string(in.Data) != tc.body {
			t.Errorf("%q: %+v", tc.name, got)
		}
	}
	for _, prefix := range []string{"", "a", "ab"} {
		got := CheckInbound(now, 0, Attachment{prefix + strings.Repeat("读", 1000) + ".txt", []byte("ok")})
		if !utf8.ValidString(got.Name) || len(got.Name) > 120 || len(got.Name) < 118 || !strings.HasSuffix(got.Name, ".txt") {
			t.Fatal(got)
		}
	}
}

func TestCheckInboundFailureOrder(t *testing.T) {
	for _, tc := range []struct{ name, body, why string }{
		{"", "", "empty"}, {"x.txt", "\x80", "type"}, {"x.txt", "\x81\x30\x81", "type"},
		{"x.txt", "a\x00b", "type"}, {"x.zip", "PK\x03\x04", "type"}, {"", "text", "type"}, {"", "%PDF-", "type"},
		{".txt", "text", "name-ext-mismatch"}, {"x.text", "text", "name-ext-mismatch"},
		{"x.GİF", "GIF89a", "name-ext-mismatch"}, {"x.gif", "txt", "name-ext-mismatch"},
		{"压缩.zip", "%PDF-", "name-ext-mismatch"}, {"x.pdf.txt", "%PDF-", "name-ext-mismatch"},
		{"x.log", "RIFFabcdWEBP", "name-ext-mismatch"},
	} {
		if got := CheckInbound(time.Time{}, 1, Attachment{tc.name, []byte(tc.body)}); got != (InboundCheck{Reason: tc.why}) {
			t.Errorf("%q: %+v", tc.name, got)
		}
	}
	buf := bytes.Repeat([]byte("x"), (20<<20)+1)
	check := func(name string, n int, expected string) {
		t.Helper()
		if got := CheckInbound(time.Time{}, 0, Attachment{name, buf[:n]}); got.Reason != expected {
			t.Fatal(name, n, got)
		}
	}
	check("a.txt", 20<<20, "")
	check("a.txt", len(buf), "too-big")
	check("", len(buf), "type")
	buf[0] = 0
	check("a.txt", len(buf), "type")
	copy(buf, "%PDF-")
	check("", len(buf), "too-big")
	copy(buf, "GIF89a")
	check("a.gif", 10<<20, "")
	check("a.txt", (10<<20)+1, "too-big")
}

func TestFileCanonicalComposition(t *testing.T) {
	for from, to := range map[string]string{
		"Ａ①Ⅳ": "Ａ①Ⅳ", "Å\u0301": "Ǻ", "e\u0301": "é", "각": "각", "각": "각",
		"\u1e9b": "\u1e9b", "\u2000\u2001": "\u2002\u2003", "\u0344": "\u0308\u0301",
		"c\u0301\u0327": "ḉ", "e\u200b\u0301": "e\u200b\u0301",
	} {
		if got := fileNFC(from); got != to {
			t.Errorf("%q -> %q, want %q", from, got, to)
		}
	}
	n := 0
	for i := 0; i < len(fileCanonicalBounds); i += 2 {
		for cp := fileCanonicalBounds[i]; cp < fileCanonicalBounds[i+1]; cp++ {
			if comparisonData.decomp[cp] == "" {
				t.Fatalf("missing U+%04X", cp)
			}
			n++
		}
	}
	if n != 2061 || len(fileCanonicalOverrides) != 16 {
		t.Fatal(n)
	}
}

func TestInboundOfficePriorityAndLimit(t *testing.T) {
	for _, x := range []struct {
		manifest bool
		dirs     []string
		skip     int
		ext      string
	}{
		{false, []string{"word/"}, 0, "zip"},
		{true, []string{"word/", "xl/", "ppt/"}, 0, "docx"},
		{true, []string{"xl/", "ppt/"}, 0, "xlsx"},
		{true, []string{"ppt/"}, 0, "pptx"},
		{true, []string{"word/"}, 19999, "zip"},
	} {
		var buf bytes.Buffer
		z := zip.NewWriter(&buf)
		add := func(name string) {
			if _, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store}); err != nil {
				t.Fatal(err)
			}
		}
		if x.manifest {
			add("[Content_Types].xml")
		}
		for j := range x.skip {
			add(fmt.Sprintf("i%d", j))
		}
		for _, d := range x.dirs {
			add(d + "entry")
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		// The central directory is all that is needed for classification.
		got := CheckInbound(time.Time{}, 0, Attachment{"文档." + x.ext, buf.Bytes()})
		if got.Kind != "file" || got.Type != x.ext || got.Ext != x.ext || got.Reason != "" {
			t.Fatal(x, got)
		}
	}
}
