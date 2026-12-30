package vmagent

import (
	"os"
	"runtime"
	"strings"
	"testing"
	"wscompute/vmproto"
)

func TestOfflineReceipts(t *testing.T) {
	j := testJobs(t)
	pins, e := vmproto.Catalog(runtime.GOARCH)
	if e != nil {
		t.Fatal(e)
	}
	p := pins[0]
	if e := j.SeedToolReceipts([]string{p.ID}, []string{"jq"}); e != nil {
		t.Fatal(e)
	}
	check := func(q vmproto.ToolchainRequest, code int, want string) {
		t.Helper()
		task, e := j.toolchain(q)
		if e != nil {
			t.Fatal(e)
		}
		text, x := readAll(t, j, task.ID)
		if x.Code != code || !strings.Contains(text, want) || task.Task != "虚拟机工具链" || !strings.HasPrefix(task.ID, "vm-") {
			t.Fatal(task, text, x)
		}
	}
	check(vmproto.ToolchainRequest{Op: "list"}, 0, p.ID)
	check(vmproto.ToolchainRequest{Op: "add", Tool: p.ID, SHA256: p.SHA256}, 0, p.Version)
	check(vmproto.ToolchainRequest{Op: "rm", Tool: p.ID}, 0, "移除")
	check(vmproto.ToolchainRequest{Op: "add", Tool: p.ID, SHA256: p.SHA256}, 1, "未下载安装")
	check(vmproto.ToolchainRequest{Op: "apt", Packages: []string{"jq"}}, 0, "已存在")
	if _, e = j.toolchain(vmproto.ToolchainRequest{Op: "owner-apt-remove", Packages: []string{"jq"}}); e == nil {
		t.Fatal("owner action")
	}
	if _, e = j.toolchain(vmproto.ToolchainRequest{Op: "add", Tool: p.ID, SHA256: strings.Repeat("a", 64)}); e == nil {
		t.Fatal("wrong hash")
	}
	r, e := j.toolDir()
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	if e = r.WriteFile(offlineToolFile, []byte("broken"), 0600); e != nil {
		t.Fatal(e)
	}
	check(vmproto.ToolchainRequest{Op: "list"}, 1, "无效")
	if _, e = r.Stat("archive"); !os.IsNotExist(e) {
		t.Fatal("unexpected installation")
	}
}

func TestToolchainListArchiveReceipts(t *testing.T) {
	pins := []vmproto.ToolchainPin{
		{ID: "java@21", Version: "21.1", SHA256: "hash"},
		{ID: "go@1.26", Version: "1.26.11", SHA256: "hash"},
		{ID: "gradle@8", Version: "8.10", SHA256: "hash"},
		{ID: "node@22", Version: "22.0", SHA256: "new"},
	}
	receipts := []archiveToolReceipt{
		{ID: "go@1.26", Version: "1.26.10", SHA256: "different"},
		{ID: "node@20", Version: "20.1", SHA256: "retired"},
		{ID: "node@22", Version: "22.0", SHA256: "old"},
		{ID: "java@21", Version: "21.1", SHA256: "hash"},
		{ID: "go@1.19", Version: "1.19.3", SHA256: "past"},
	}
	want := strings.Join([]string{
		"java@21  已安装 21.1",
		"go@1.26  已安装 1.26.10，可更新到 1.26.11",
		"gradle@8  可安装 8.10",
		"node@22  已安装 22.0，可更新到 22.0",
		"go@1.19  已安装 1.19.3（该系列已退出固定清单）",
		"node@20  已安装 20.1（该系列已退出固定清单）",
	}, "\n")
	if got := listArchiveTools(pins, receipts); got != want {
		t.Fatalf("list:\n%s", got)
	}
}
