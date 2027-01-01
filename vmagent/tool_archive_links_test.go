package vmagent

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"testing"

	"wscompute/vmproto"
)

func linkTestRoot(t *testing.T) *os.Root {
	t.Helper()
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	if err := root.MkdirAll("tools/stage", 0700); err != nil {
		t.Fatal(err)
	}
	return root
}

func linkTestTar(t *testing.T, root *os.Root, headers ...tar.Header) error {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, header := range headers {
		header.Mode = 0755
		if header.Typeflag == tar.TypeReg {
			header.Size = 4
		}
		if err := tw.WriteHeader(&header); err != nil {
			t.Fatal(err)
		}
		if header.Typeflag == tar.TypeReg {
			if _, err := tw.Write([]byte("demo")); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return extractTarReader(root, tar.NewReader(&buf), vmproto.ToolchainPin{Root: "kit"}, "tools/stage")
}

func TestToolArchiveLinksForwardExtraction(t *testing.T) {
	root := linkTestRoot(t)
	err := linkTestTar(t, root,
		tar.Header{Typeflag: tar.TypeDir, Name: "kit/"},
		tar.Header{Typeflag: tar.TypeSymlink, Name: "kit/bin/next", Linkname: "./tool"},
		tar.Header{Typeflag: tar.TypeSymlink, Name: "kit/bin/tool", Linkname: "../lib/source"},
		tar.Header{Typeflag: tar.TypeSymlink, Name: "kit/current", Linkname: "bin/copy"},
		tar.Header{Typeflag: tar.TypeLink, Name: "kit/bin/copy", Linkname: "kit/lib/source"},
		tar.Header{Typeflag: tar.TypeLink, Name: "kit/copy2", Linkname: "kit/lib/source"},
		tar.Header{Typeflag: tar.TypeDir, Name: "kit/bin/"},
		tar.Header{Typeflag: tar.TypeReg, Name: "kit/lib/source"},
	)
	if runtime.GOOS != "linux" {
		if err == nil || !strings.Contains(err.Error(), "unsupported tar member type") {
			t.Fatalf("non-Linux link result: %v", err)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	source, err := root.Lstat("tools/stage/lib/source")
	if err != nil || !source.Mode().IsRegular() {
		t.Fatalf("ordinary member: %v", err)
	}
	for _, name := range []string{"bin/copy", "copy2"} {
		info, err := root.Lstat("tools/stage/" + name)
		if err != nil || !info.Mode().IsRegular() || !os.SameFile(source, info) {
			t.Fatalf("hardlink %s is not the original inode: %v", name, err)
		}
	}
	for name, text := range map[string]string{"bin/next": "./tool", "bin/tool": "../lib/source", "current": "bin/copy"} {
		got, err := root.Readlink("tools/stage/" + name)
		if err != nil || got != text {
			t.Fatalf("symlink %s: %q %v", name, got, err)
		}
		data, err := root.ReadFile("tools/stage/" + name)
		if err != nil || string(data) != "demo" {
			t.Fatalf("symlink %s data: %q %v", name, data, err)
		}
	}
}

func TestToolArchiveLinksPathRules(t *testing.T) {
	for _, text := range []string{
		"", "/abs", "C:/abs", `..\other`, "../../outside", "../..", "../", "bad\x00name",
		"bad\nname", "thing/../real", "thing//real", "real/", "./self", "../bin/self",
		strings.Repeat("a", 4096),
	} {
		if got, ok := toolSymlinkTarget("bin/self", text); ok {
			t.Errorf("accepted %q as %q", text, got)
		}
	}
	for text, want := range map[string]string{"../lib/source": "lib/source", "./source": "bin/source"} {
		if got, ok := toolSymlinkTarget("bin/self", text); !ok || got != want {
			t.Errorf("%q resolved to %q, want %q", text, got, want)
		}
	}
	full := toolArchiveLinks{implied: toolEntryLimit}
	if err := full.add(&tar.Header{Name: "kit/dir/file", Typeflag: tar.TypeReg}, "dir/file", "kit"); err == nil {
		t.Fatal("implicit directory count not bounded")
	}
	for _, h := range []tar.Header{
		{Name: "kit", Typeflag: tar.TypeReg},
		{Name: "kit/file/", Typeflag: tar.TypeReg},
		{Name: "kit/file", Typeflag: tar.TypeReg, Linkname: "kit/source"},
		{Name: "kit/file", Typeflag: tar.TypeSymlink, Linkname: "source", Size: 1},
		{Name: "kit/file", Typeflag: tar.TypeLink, Linkname: "kit/source", Size: 1},
		{Name: "kit/file", Typeflag: tar.TypeFifo},
		{Name: "kit/file", Typeflag: tar.TypeChar},
		{Name: "kit/dir/", Typeflag: tar.TypeDir, Size: 1},
		{Name: "kit/.wscompute-tool.json", Typeflag: tar.TypeReg},
		{Name: "kit/bad\x00name", Typeflag: tar.TypeReg},
		{Name: "kit/other:name", Typeflag: tar.TypeReg},
		{Name: "kit/invalid\\path", Typeflag: tar.TypeReg},
	} {
		var links toolArchiveLinks
		rel, _ := archiveMember(h.Name, "kit")
		if err := links.add(&h, rel, "kit"); err == nil {
			t.Errorf("accepted invalid header: %+v", h)
		}
	}
}

func TestToolArchiveLinksRejectConflict(t *testing.T) {
	regular := tar.Header{Typeflag: tar.TypeReg, Name: "kit/item"}
	dir := tar.Header{Typeflag: tar.TypeDir, Name: "kit/item/"}
	child := tar.Header{Typeflag: tar.TypeReg, Name: "kit/item/child"}
	symlink := tar.Header{Typeflag: tar.TypeSymlink, Name: "kit/item", Linkname: "source"}
	hardlink := tar.Header{Typeflag: tar.TypeLink, Name: "kit/item", Linkname: "kit/source"}
	for name, pair := range map[string][2]tar.Header{
		"file twice": {regular, regular}, "directory twice": {dir, dir}, "directory and file": {dir, regular},
		"file and directory": {regular, dir}, "file parent": {regular, child}, "file after child": {child, regular},
		"link and file": {symlink, regular}, "file and link": {regular, symlink}, "two links": {hardlink, symlink},
		"link parent": {symlink, child}, "link after child": {child, symlink}, "hardlink parent": {hardlink, child},
	} {
		t.Run(name, func(t *testing.T) {
			root := linkTestRoot(t)
			if err := linkTestTar(t, root, tar.Header{Typeflag: tar.TypeReg, Name: "kit/source"}, pair[0], pair[1]); err == nil {
				t.Fatal("accepted conflicting members")
			}
			if info, err := root.Lstat("tools/stage/item"); err == nil && info.Mode()&os.ModeSymlink != 0 {
				t.Fatal("created a symlink before end of archive")
			}
		})
	}
}

func TestToolArchiveLinksRejectInvalidTarget(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("link handling is disabled on this platform")
	}
	link := func(name, target string) tar.Header {
		return tar.Header{Typeflag: tar.TypeSymlink, Name: "kit/" + name, Linkname: target}
	}
	hard := func(target string) tar.Header {
		return tar.Header{Typeflag: tar.TypeLink, Name: "kit/bad", Linkname: target}
	}
	var deep []tar.Header
	for i := 0; i < 40; i++ {
		deep = append(deep, link(fmt.Sprintf("link%d", i), fmt.Sprintf("link%d", i+1)))
	}
	deep = append(deep, link("link40", "source"))
	for name, headers := range map[string][]tar.Header{
		"excessive depth": deep,
		"missing":         {link("bad", "absent")}, "self": {link("bad", "./bad")},
		"cycle":          {link("bad", "second"), link("second", "bad")},
		"directory":      {{Typeflag: tar.TypeDir, Name: "kit/dir/"}, link("bad", "dir")},
		"hard directory": {{Typeflag: tar.TypeDir, Name: "kit/dir/"}, hard("kit/dir")},
		"hard symlink":   {link("sym", "source"), hard("kit/sym")},
		"hard unpinned":  {hard("source")}, "hard self": {hard("kit/bad")},
		"hard absolute": {hard("/kit/source")}, "hard wrong root": {hard("other/source")},
		"hard traversal": {hard("kit/../kit/source")}, "hard missing": {hard("kit/absent")},
		"escape": {link("bad", "../outside")}, "absolute": {link("bad", "/tmp/outside")},
		"ambiguous": {link("bad", "missing/../source")},
		"reserved":  {link("bad", ".wscompute-tool.json")},
		"fifo":      {{Typeflag: tar.TypeFifo, Name: "kit/fifo"}, link("bad", "fifo")},
	} {
		t.Run(name, func(t *testing.T) {
			root := linkTestRoot(t)
			input := []tar.Header{{Typeflag: tar.TypeReg, Name: "kit/source"}, link("good", "source")}
			if err := linkTestTar(t, root, append(input, headers...)...); err == nil {
				t.Fatal("invalid target accepted")
			}
			if _, err := root.Lstat("tools/stage/good"); !os.IsNotExist(err) {
				t.Fatal("a link was installed from a rejected archive")
			}
		})
	}
}

func TestToolArchiveLinksRollbackPartialWrite(t *testing.T) {
	if runtime.GOOS != "linux" || os.Geteuid() == 0 {
		t.Skip("requires Linux unprivileged directory permissions")
	}
	root := linkTestRoot(t)
	if err := root.Mkdir("tools/stage/readonly", 0500); err != nil {
		t.Fatal(err)
	}
	// Both names are initially free. Link succeeds in stage, but Symlink
	// cannot write its destination, exercising cleanup after a real syscall.
	err := linkTestTar(t, root,
		tar.Header{Typeflag: tar.TypeReg, Name: "kit/source"},
		tar.Header{Typeflag: tar.TypeLink, Name: "kit/copy", Linkname: "kit/source"},
		tar.Header{Typeflag: tar.TypeSymlink, Name: "kit/readonly/alias", Linkname: "../source"})
	if !errors.Is(err, os.ErrPermission) {
		t.Fatalf("expected a permission failure creating the second link, got %v", err)
	}
	for _, name := range []string{"copy", "readonly/alias"} {
		if _, err := root.Lstat("tools/stage/" + name); !os.IsNotExist(err) {
			t.Fatalf("left a partial link %q: %v", name, err)
		}
	}
	if st, err := root.Lstat("tools/stage/source"); err != nil || !toolFileOwner(st) {
		t.Fatal("original file did not retain a single link")
	}
}

func TestToolArchiveLinksStagingBoundary(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("link handling is disabled on this platform")
	}
	for _, name := range []string{"linked stage", "linked source parent", "linked destination parent",
		"unlisted source", "prelinked source", "symlink source", "directory source", "occupied", "public stage"} {
		t.Run(name, func(t *testing.T) {
			root := linkTestRoot(t)
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			must(root.Mkdir("tools/other", 0700))
			must(root.WriteFile("tools/other/file", []byte("untouched"), 0600))
			base := "tools/stage"
			if name == "linked stage" {
				must(root.Symlink("stage", "tools/alias"))
				base = "tools/alias"
			}
			if name == "linked source parent" {
				must(root.Symlink("../other", "tools/stage/lib"))
			} else {
				must(root.Mkdir("tools/stage/lib", 0700))
				switch name {
				case "directory source":
					must(root.Mkdir("tools/stage/lib/file", 0700))
				case "prelinked source":
					must(root.Link("tools/other/file", "tools/stage/lib/file"))
				case "symlink source":
					must(root.Symlink("../../other/file", "tools/stage/lib/file"))
				default:
					must(root.WriteFile("tools/stage/lib/file", []byte("demo"), 0600))
				}
			}
			switch name {
			case "linked destination parent":
				must(root.Symlink("../other", "tools/stage/bin"))
			case "occupied":
				must(root.Mkdir("tools/stage/bin", 0700))
				must(root.WriteFile("tools/stage/bin/tool", []byte("old"), 0600))
			case "public stage":
				must(root.Chmod("tools/stage", 0755))
			}
			var links toolArchiveLinks
			if name != "unlisted source" {
				must(links.add(&tar.Header{Name: "kit/lib/file", Typeflag: tar.TypeReg}, "lib/file", "kit"))
			}
			must(links.add(&tar.Header{Name: "kit/bin/tool", Typeflag: tar.TypeLink, Linkname: "kit/lib/file"}, "bin/tool", "kit"))
			if err := links.finish(root, base); err == nil {
				t.Fatal("unsafe staging tree accepted")
			}
			if data, err := root.ReadFile("tools/other/file"); err != nil || string(data) != "untouched" {
				t.Fatal("changed sibling file")
			}
			if _, err := root.Lstat("tools/other/tool"); !os.IsNotExist(err) {
				t.Fatal("created a link outside staging")
			}
			if name == "occupied" {
				if data, err := root.ReadFile("tools/stage/bin/tool"); err != nil || string(data) != "old" {
					t.Fatal("replaced an occupied destination")
				}
			}
		})
	}
}

func TestToolArchiveLinksRejectZip(t *testing.T) {
	root := linkTestRoot(t)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	header := &zip.FileHeader{Name: "kit/bin/tool", Method: zip.Store}
	header.SetMode(os.ModeSymlink | 0777)
	entry, err := zw.CreateHeader(header)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entry.Write([]byte("../lib/source")); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile("input.zip", buf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	if err := extractZip(root, "input.zip", vmproto.ToolchainPin{Root: "kit"}, "tools/stage"); err == nil {
		t.Fatal("accepted ZIP symlink")
	}
}
