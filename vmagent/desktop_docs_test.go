package vmagent

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"wscompute/station"
)

func TestPrintableDocumentBody(t *testing.T) {
	markup := "<h1 id=\"x\">标题</h1><a href=\"file:example\">文本</a><img src=\"unused.png\"/><table><tr><td style=\"background:source\">值</td></tr></table><code>&lt;标签&gt; &amp; 内容</code>"
	b, e := printableBody(t.Context(), strings.NewReader(markup))
	if e != nil {
		t.Fatal(e)
	}
	s := string(b)
	for _, want := range []string{"<h1>标题</h1>", "文本", "<td>值</td>", "&lt;标签&gt; &amp; 内容"} {
		if !strings.Contains(s, want) {
			t.Fatal(want, s)
		}
	}
	for _, bad := range []string{"file:", "unused.png", "src=", "style=", "id=", "<a ", "<img"} {
		if strings.Contains(s, bad) {
			t.Fatal(bad, s)
		}
	}
	if _, e := printableBody(t.Context(), strings.NewReader(strings.Repeat("<div>", 129))); e == nil {
		t.Fatal("unbounded nesting")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := printableBody(ctx, bytes.NewReader(nil)); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}
func TestDocumentInputBeforeTools(t *testing.T) {
	f := newTestFolder(t, 4<<20)
	w, e := f.workspace()
	if e != nil {
		t.Fatal(e)
	}
	defer w.close()
	for _, b := range [][]byte{{0xff}, {'a', 0, 'b'}} {
		if e := f.desktop.WriteFile("素材/坏.md", b, 0600); e != nil {
			t.Fatal(e)
		}
		q := station.TaskRequest{Task: "文档转PDF", Args: []string{"素材/坏.md"}}
		if _, e = w.documentTask(t.Context(), "bad", q); e != errMarkdown {
			t.Fatal(e)
		}
	}
	for _, q := range []station.TaskRequest{{Task: "工具自检", Args: []string{"x"}}, {Task: "文档转Word"}, {Task: "文档转PDF", Args: []string{"../bad.md"}}, {Task: "文件校验"}} {
		if _, e = w.documentTask(t.Context(), "invalid", q); e != errFolderRequest {
			t.Fatal(q, e)
		}
	}
	if _, e = w.root.Stat("input.md"); !os.IsNotExist(e) {
		t.Fatal("invalid input reached backend")
	}
}

func TestToolSelfCheckBothDigests(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"packages", "windows-amd64"} {
		if e := os.Mkdir(filepath.Join(dir, name), 0700); e != nil {
			t.Fatal(e)
		}
	}
	payload, archive := []byte("offline payload"), []byte("offline archive")
	pin := station.ToolPin{ID: "test", File: "duckdb.exe", Size: int64(len(payload)), SHA256: folderSHA(payload), ArchiveSize: int64(len(archive)), ArchiveSHA256: folderSHA(archive)}
	bin := filepath.Join(dir, "windows-amd64", pin.File)
	pkg := filepath.Join(dir, "packages", "test.bin")
	write := func(path string, b []byte) {
		t.Helper()
		if e := os.WriteFile(path, b, 0600); e != nil {
			t.Fatal(e)
		}
	}
	write(bin, payload)
	write(pkg, archive)
	info, e := os.Stat(bin)
	if e != nil {
		t.Fatal(e)
	}
	w := taskDir{tools: &desktopTools{files: map[string]verifiedFile{pin.File: {file: bin, info: info, pin: pin}}}}
	if e = w.verifyDuckDB(t.Context()); e != nil {
		t.Fatal(e)
	}
	write(pkg, bytes.Repeat([]byte{'x'}, len(archive)))
	if e = w.verifyDuckDB(t.Context()); e != errToolChanged {
		t.Fatal("archive mismatch", e)
	}
	write(pkg, archive)
	write(bin, bytes.Repeat([]byte{'x'}, len(payload)))
	info, e = os.Stat(bin)
	if e != nil {
		t.Fatal(e)
	}
	w.tools.files[pin.File] = verifiedFile{file: bin, info: info, pin: pin}
	if e = w.verifyDuckDB(t.Context()); e != errToolChanged {
		t.Fatal("member mismatch", e)
	}
}
