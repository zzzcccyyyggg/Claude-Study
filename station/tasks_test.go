package station

import (
	"strings"
	"testing"
	"wscompute/vmproto"
)

func TestTaskArguments(t *testing.T) {
	for _, a := range []TaskRequest{
		{"自检", []string{"x"}}, {"文件校验", []string{"素材/a", "1"}}, {"文件校验", []string{"../a"}},
		{"表格概览", []string{"素材/a.txt"}}, {"图片裁剪", []string{"素材/a.jpg", "0", "0", "0", "1"}},
		{"图片改尺寸", []string{"素材/a.png", "8193"}}, {"图片转格式", []string{"素材/a.png", "exe"}},
		{"ZIP打包", make([]string, 65)}, {"ZIP解包", []string{"素材/a.zip/"}}} {
		if a.Validate() == nil {
			t.Fatal(a)
		}
	}
	for _, a := range []TaskRequest{
		{"自检", nil}, {"图片改尺寸", []string{"素材/a.png", "16"}}, {"文件校验", []string{"素材/a", strings.Repeat("F", 64)}},
		{"ZIP打包", []string{"素材/foo", "项目/1"}}} {
		if a.Validate() != nil {
			t.Fatal(a)
		}
	}
}
func TestPageMailbox(t *testing.T) {
	var b DesktopMailbox
	q := vmproto.DesktopOpen{URL: "http://localhost:8080/hello"}
	if b.Deliver(q) {
		t.Fatal("closed")
	}
	b.Enabled = true
	if !b.Deliver(q) || b.Pending != q.URL {
		t.Fatal("delivery")
	}
	if b.Deliver(vmproto.DesktopOpen{URL: "https://example.invalid/"}) || b.Pending != q.URL {
		t.Fatal("external")
	}
	b.Reset()
	if b.Pending != "" {
		t.Fatal("reset")
	}
}
