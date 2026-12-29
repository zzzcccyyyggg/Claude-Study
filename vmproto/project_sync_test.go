package vmproto

import (
	"bytes"
	"strings"
	"testing"
)

func TestPaths(t *testing.T) {
	for _, p := range []string{"演示项目-2", "A_1", "docs.v2", "〇"} {
		if !ValidSyncProject(p) {
			t.Error(p)
		}
	}
	for _, p := range []string{"", ".", "..", ".PC", ".Ssh", ".config", "x/y", "a b", strings.Repeat("测", 86)} {
		if ValidSyncProject(p) {
			t.Error(p)
		}
	}
	for _, p := range []string{"", ".", "..", "/abs", "a//b", "a/./b", "a/../b", "a/.AWS/config", "../x", "x\x00", strings.Repeat("a", 256)} {
		if syncPath(p) {
			t.Errorf("accepted %q", p)
		}
	}
	link := ProjectSyncEntry{Path: "d/link", Kind: "link", Target: "../local"}
	if err := link.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"/outside", "../../outside", "../.ssh/file", ".aws/../doc"} {
		link.Target = v
		if link.Validate() == nil {
			t.Error(v)
		}
	}
}
func TestRequestBoundaries(t *testing.T) {
	q := ProjectSyncRequest{Op: "manifest", Project: "项目", ID: strings.Repeat("b", 32)}
	for i := 0; i < 24; i++ {
		q.Entries = append(q.Entries, ProjectSyncEntry{Path: string(rune('a' + i)), Kind: "dir"})
	}
	q.Offset = MaxSyncEntries - 24
	if err := q.Validate(); err != nil {
		t.Fatal(err)
	}
	q.Offset++
	if q.Validate() == nil {
		t.Fatal("manifest limit")
	}
	q.Offset = 0
	q.Entries = append(q.Entries, ProjectSyncEntry{Path: "z", Kind: "dir"})
	if q.Validate() == nil {
		t.Fatal("page size")
	}
	q.Entries = nil
	q.Op = "blob"
	q.Hash = strings.Repeat("a", 64)
	q.Data = make([]byte, MaxSyncInline)
	q.Offset = MaxSyncFile - MaxSyncInline
	if err := q.Validate(); err != nil {
		t.Fatal(err)
	}
	q.Offset++
	if q.Validate() == nil {
		t.Fatal("file bound")
	}
	q.Offset = 0
	q.Data = append(q.Data, 0)
	if q.Validate() == nil {
		t.Fatal("chunk bound")
	}
	q.Op = "plan"
	q.Data = nil
	if q.Validate() == nil {
		t.Fatal("unrelated hash")
	}
	q.Hash = ""
	q.Offset = 600000
	if err := q.Validate(); err != nil {
		t.Fatal(err)
	}
	q.Offset++
	if q.Validate() == nil {
		t.Fatal("plan limit")
	}
}
func TestVMWire(t *testing.T) {
	m, e := NewMsg("sync.project", 19, ProjectSyncRequest{Op: "plan", Project: "例子", ID: strings.Repeat("f", 32)})
	if e != nil {
		t.Fatal(e)
	}
	var stream bytes.Buffer
	if err := WriteMsg(&stream, m); err != nil {
		t.Fatal(err)
	}
	reply, err := ReadMsg(&stream)
	var q ProjectSyncRequest
	if err != nil || reply.ID != 19 || reply.Decode(&q) != nil || q.Validate() != nil || q.Project != "例子" {
		t.Fatal(reply, err)
	}
}
func TestCatalogAndSetup(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		items, e := Catalog(arch)
		if e != nil || len(items) != 10 {
			t.Fatal(arch, items, e)
		}
		for _, v := range items {
			if v.Version == "" || !lowerHex(v.SHA256, 64) || !strings.HasPrefix(v.URL, "https://") {
				t.Fatal(v.ID)
			}
		}
	}
	if !ValidAptPackage("g++") || ValidAptPackage("x") || ValidAptPackage("A A") {
		t.Fatal("package format")
	}
	good := Setup{UnixMs: 1, TZ: "Asia/Shanghai", Lang: "zh_CN.UTF-8", CPUs: 8, MemMB: 8192}
	if err := good.Validate(); err != nil {
		t.Fatal(err)
	}
	good.CPUs = -1
	if good.Validate() == nil {
		t.Fatal("negative CPU")
	}
}
