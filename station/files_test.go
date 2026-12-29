package station

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestGuestFilePath(t *testing.T) {
	for _, n := range []string{"/home/dev/test", "/home/dev/项目/a", "/home/dev/file?.txt"} {
		if _, ok := GuestFilePath(n, true); !ok {
			t.Error(n)
		}
	}
	for _, n := range []string{"relative", "/home/dev/", "/home/dev/../x", "/home/dev//x", "/etc/test", "/home/dev/.pc/x", "/home/dev/.PC/offline-station/a", "/home/dev/.wscompute-replay", "/home/dev/.pc/sync/盖掉之前/", "/home/dev/" + strings.Repeat("x", 256)} {
		if _, ok := GuestFilePath(n, false); ok {
			t.Error(n)
		}
	}
	b := "/home/dev/.pc/sync/盖掉之前/p/a.txt"
	if _, ok := GuestFilePath(b, false); !ok {
		t.Fatal("backup read")
	}
	if _, ok := GuestFilePath(b, true); ok {
		t.Fatal("backup write")
	}
}
func TestSharedFileNames(t *testing.T) {
	for _, n := range []string{"素材/a.txt", "工具箱/包/工具.zip", "项目/中文/说明.md", "成果/COM10.py"} {
		if !ValidSharedPath(n) {
			t.Error(n)
		}
	}
	for _, n := range []string{"素材", "旧数据/file", "素材/../a", "素材/123.", "项目/CON.txt", "素材/LPT²", "素材/CONIN$", "素材/xx?", "素材/Foo:bar", "素材/abc\\file", "工具箱/a/b ", "素材/" + strings.Repeat("a/", 32) + "x"} {
		if ValidSharedPath(n) {
			t.Error(n)
		}
	}
	for k, v := range map[string]string{"untouched": "untouched", "a?.txt": "a_.txt", "NUL.txt": "_NUL.txt", "a:\x00": "a__", "z.  ": "z", "...": "文件", "a\u202eb": "a_b"} {
		got, changed := VMResultName("/home/dev/" + k)
		if got != v || changed != (got != k) {
			t.Error(k, v, got, changed)
		}
	}
	orig := strings.Repeat("字", 80) + ".txt"
	clean, _ := VMResultName(orig)
	if len(clean) != 219 || !utf8.ValidString(clean) {
		t.Fatal(clean)
	}
	name := ResultCandidate("a.b.txt", 1)
	if !strings.HasPrefix(name, "a.b-") || !strings.HasSuffix(name, ".txt") || len(name) != 20 {
		t.Fatal(name)
	}
}
func TestCopyWireAndSizes(t *testing.T) {
	id := strings.Repeat("1", 32)
	body := fmt.Sprintf(`{"id":"%s","path":"素材/a","guest":"/home/dev/a","yes":true}`, id)
	if q, err := DecodeFileRequest("vm.files.put", []byte(body)); err != nil || !q.Yes {
		t.Fatal(q, err)
	}
	for _, b := range []string{body, `{"id":"x"}`, fmt.Sprintf(`{"id":"%s","guest":"/home/dev/b","extra":0}`, id)} {
		if _, err := DecodeFileRequest("vm.files.get", []byte(b)); err == nil {
			t.Fatal(b)
		}
		if _, err := DecodeFileRequest("vm.files.cancel", []byte(b)); err == nil {
			t.Fatal(b)
		}
	}
	for _, tt := range []struct {
		n    int64
		yes  bool
		code string
	}{{-1, true, "size"}, {0, false, ""}, {100000000, false, ""}, {100000001, false, "confirm"}, {8 << 30, true, ""}, {8<<30 + 1, true, "size"}} {
		k, e := CheckFileSize(tt.n, tt.yes)
		if k != tt.code || (e == nil) != (k == "") {
			t.Error(tt, k, e)
		}
	}
}
