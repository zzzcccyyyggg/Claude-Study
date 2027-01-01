package vmagent

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
	"wscompute/proto"
	"wscompute/vmproto"
)

type recordingToolRunner struct {
	archives []string
	apt      [][]string
}

type failingToolRunner struct{}

func (failingToolRunner) InstallArchive(context.Context, *os.Root, vmproto.ToolchainPin) error {
	return errors.New("download failed")
}
func (failingToolRunner) InstallApt(context.Context, []string) error {
	return errors.New("apt failed")
}

type serialToolRunner struct {
	mu     sync.Mutex
	active int
	max    int
}

func (r *serialToolRunner) enter() {
	r.mu.Lock()
	r.active++
	if r.active > r.max {
		r.max = r.active
	}
	r.mu.Unlock()
	time.Sleep(10 * time.Millisecond)
	r.mu.Lock()
	r.active--
	r.mu.Unlock()
}
func (r *serialToolRunner) InstallArchive(context.Context, *os.Root, vmproto.ToolchainPin) error {
	r.enter()
	return nil
}
func (r *serialToolRunner) InstallApt(context.Context, []string) error {
	r.enter()
	return nil
}

func (r *recordingToolRunner) InstallArchive(_ context.Context, _ *os.Root, pin vmproto.ToolchainPin) error {
	r.archives = append(r.archives, pin.ID+"/"+pin.SHA256)
	return nil
}
func (r *recordingToolRunner) InstallApt(_ context.Context, packages []string) error {
	r.apt = append(r.apt, append([]string(nil), packages...))
	return nil
}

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

func TestToolchainRunnerOptInUpdatesReceipts(t *testing.T) {
	j := testJobs(t)
	pins, err := vmproto.Catalog(runtime.GOARCH)
	if err != nil || len(pins) == 0 {
		t.Fatal(err)
	}
	runner := new(recordingToolRunner)
	j.SetToolchainRunner(runner)
	check := func(q vmproto.ToolchainRequest, code int, want string) {
		t.Helper()
		job, e := j.toolchain(q)
		if e != nil {
			t.Fatal(e)
		}
		text, exit := readAll(t, j, job.ID)
		if exit.Code != code || !strings.Contains(text, want) {
			t.Fatalf("job=%+v text=%q exit=%+v", job, text, exit)
		}
	}
	check(vmproto.ToolchainRequest{Op: "add", Tool: pins[0].ID, SHA256: pins[0].SHA256}, 0, "已安装")
	check(vmproto.ToolchainRequest{Op: "list"}, 0, "已安装 "+pins[0].Version)
	check(vmproto.ToolchainRequest{Op: "apt", Packages: []string{"jq", "git"}}, 0, "系统包已安装 jq git")
	check(vmproto.ToolchainRequest{Op: "apt", Packages: []string{"jq", "git"}}, 0, "系统包记录已存在")
	check(vmproto.ToolchainRequest{Op: "rm", Tool: pins[0].ID}, 0, "已移除")
	if len(runner.archives) != 1 || runner.archives[0] != pins[0].ID+"/"+pins[0].SHA256 {
		t.Fatalf("archives=%v", runner.archives)
	}
	if len(runner.apt) != 1 || strings.Join(runner.apt[0], ",") != "jq,git" {
		t.Fatalf("apt=%v", runner.apt)
	}
}

func TestLinuxToolchainRunnerAcceptsXZCatalogPin(t *testing.T) {
	pins, err := vmproto.Catalog(runtime.GOARCH)
	if err != nil {
		t.Fatal(err)
	}
	var pin vmproto.ToolchainPin
	for _, candidate := range pins {
		if candidate.Format == "tar.xz" {
			pin = candidate
			break
		}
	}
	if pin.ID == "" {
		t.Fatal("catalog has no xz pin")
	}
	if !supportedToolArchiveFormat(pin.Format) {
		t.Fatalf("catalog format %q is not supported", pin.Format)
	}
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	runner := NewLinuxToolchainRunner()
	// Never access the real catalog URL. Exercise the Linux preflight and
	// stop at a synthetic HTTP failure before starting an extractor.
	calls := 0
	runner.HTTP.Transport = toolTestTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.URL.String() != pin.URL {
			t.Fatalf("URL changed")
		}
		return &http.Response{StatusCode: 503, Header: make(http.Header), Body: http.NoBody, Request: req}, nil
	})
	err = runner.InstallArchive(context.Background(), root, pin)
	if runtime.GOOS == "linux" {
		if err == nil || !strings.Contains(err.Error(), "HTTP 503") || calls != 1 {
			t.Fatal(err, calls)
		}
	} else if err == nil || !strings.Contains(err.Error(), "requires a Linux guest") || calls != 0 {
		t.Fatal(err, calls)
	}
	pin.URL = "https://example.invalid/a"
	if err = runner.InstallArchive(context.Background(), root, pin); err == nil || !strings.Contains(err.Error(), "embedded catalog") {
		t.Fatal("accepted unpinned URL", err)
	}

}

func TestToolchainRunnerRequiresPrivateAbsoluteRoot(t *testing.T) {
	rel, err := os.OpenRoot(".")
	if err != nil {
		t.Fatal(err)
	}
	if err := validateToolRoot(rel); err == nil {
		t.Fatal("accepted relative tool root")
	}
	_ = rel.Close()

	private, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer private.Close()
	if err := validateToolRoot(private); err != nil {
		t.Fatalf("private root rejected: %v", err)
	}
}

func TestReplaceToolDirectoryKeepsOldInstallUntilSwap(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err = root.Mkdir("tools", 0700); err != nil {
		t.Fatal(err)
	}
	if err = root.Mkdir("tools/go@1.26", 0700); err != nil {
		t.Fatal(err)
	}
	if err = root.WriteFile("tools/go@1.26/bin", []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = root.Mkdir("tools/.stage", 0700); err != nil {
		t.Fatal(err)
	}
	if err = root.WriteFile("tools/.stage/bin", []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = replaceToolDirectory(root, "tools/.stage", "tools/go@1.26", "tools/.backup"); err != nil {
		t.Fatal(err)
	}
	got, err := root.ReadFile("tools/go@1.26/bin")
	if err != nil || string(got) != "new" {
		t.Fatalf("new install=%q err=%v", got, err)
	}
	if _, err = root.Stat("tools/.backup"); !os.IsNotExist(err) {
		t.Fatalf("backup remains: %v", err)
	}
}

func TestReplaceToolDirectoryRejectsFileWithoutRemovingIt(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err = root.Mkdir("tools", 0700); err != nil {
		t.Fatal(err)
	}
	if err = root.WriteFile("tools/go@1.26", []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = root.Mkdir("tools/.stage", 0700); err != nil {
		t.Fatal(err)
	}
	if err = root.WriteFile("tools/.stage/bin", []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = replaceToolDirectory(root, "tools/.stage", "tools/go@1.26", "tools/.backup"); err == nil {
		t.Fatal("accepted a file as installed directory")
	}
	got, readErr := root.ReadFile("tools/go@1.26")
	if readErr != nil || string(got) != "old" {
		t.Fatalf("old install=%q err=%v", got, readErr)
	}
}

func TestArchiveMemberRejectsTraversal(t *testing.T) {
	for _, name := range []string{"../escape", "/root/file", "go/../../escape", "other/file", "go/\\..\\escape", "go/bad\x00name"} {
		if rel, ok := archiveMember(name, "go"); ok {
			t.Fatalf("accepted %q as %q", name, rel)
		}
	}
	if rel, ok := archiveMember("go/bin/tool", "go"); !ok || rel != "bin/tool" {
		t.Fatalf("valid member: %q %v", rel, ok)
	}
}

func TestExtractTarReaderChecksLinksAndOversizedMembers(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err = root.Mkdir("stage", 0700); err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	tw := tar.NewWriter(&archive)
	if err = tw.WriteHeader(&tar.Header{Name: "go/bin/node", Mode: 0755, Size: 4, Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	if _, err = tw.Write([]byte("node")); err != nil {
		t.Fatal(err)
	}
	if err = tw.WriteHeader(&tar.Header{Name: "go/link", Mode: 0777, Typeflag: tar.TypeSymlink, Linkname: "bin/node"}); err != nil {
		t.Fatal(err)
	}
	if err = tw.Close(); err != nil {
		t.Fatal(err)
	}
	pin := vmproto.ToolchainPin{Root: "go"}
	err = extractTarReader(root, tar.NewReader(bytes.NewReader(archive.Bytes())), pin, "stage")
	if runtime.GOOS == "linux" {
		if err != nil {
			t.Fatal(err)
		}
		if dest, e := root.Readlink("stage/link"); e != nil || dest != "bin/node" {
			t.Fatalf("link %q %v", dest, e)
		}
	} else if err == nil || !strings.Contains(err.Error(), "unsupported tar member type") {
		t.Fatalf("link error=%v", err)
	}
	if got, readErr := root.ReadFile("stage/bin/node"); readErr != nil || string(got) != "node" {
		t.Fatalf("regular member=%q err=%v", got, readErr)
	}

	for _, item := range []struct {
		total int64
		size  int64
		want  bool
	}{
		{total: 0, size: toolExtractLimit + 1, want: false},
		{total: toolExtractLimit, size: 1, want: false},
		{total: toolExtractLimit - 1, size: 1, want: true},
		{total: 0, size: -1, want: false},
	} {
		if got := toolMemberFits(item.total, item.size); got != item.want {
			t.Fatalf("member size total=%d size=%d got=%v want=%v", item.total, item.size, got, item.want)
		}
	}
}

func TestToolchainRunnerFailureDoesNotWriteReceipt(t *testing.T) {
	j := testJobs(t)
	pins, err := vmproto.Catalog(runtime.GOARCH)
	if err != nil || len(pins) == 0 {
		t.Fatal(err)
	}
	j.SetToolchainRunner(failingToolRunner{})
	job, err := j.toolchain(vmproto.ToolchainRequest{Op: "add", Tool: pins[0].ID, SHA256: pins[0].SHA256})
	if err != nil {
		t.Fatal(err)
	}
	text, exit := readAll(t, j, job.ID)
	if exit.Code != 1 || !strings.Contains(text, "工具包安装失败") {
		t.Fatalf("text=%q exit=%+v", text, exit)
	}
	j.SetToolchainRunner(nil)
	list, exit := readAll(t, j, mustToolchainJob(t, j, vmproto.ToolchainRequest{Op: "list"}).ID)
	if exit.Code != 0 || !strings.Contains(list, "可安装 "+pins[0].Version) {
		t.Fatalf("list=%q exit=%+v", list, exit)
	}
}

func TestToolchainRunnerSerializesConcurrentRequests(t *testing.T) {
	j := testJobs(t)
	pins, err := vmproto.Catalog(runtime.GOARCH)
	if err != nil || len(pins) == 0 {
		t.Fatal(err)
	}
	runner := new(serialToolRunner)
	j.SetToolchainRunner(runner)
	queries := []vmproto.ToolchainRequest{
		{Op: "add", Tool: pins[0].ID, SHA256: pins[0].SHA256},
		{Op: "apt", Packages: []string{"jq"}},
	}
	var wg sync.WaitGroup
	for _, q := range queries {
		q := q
		wg.Add(1)
		go func() {
			defer wg.Done()
			job, e := j.toolchain(q)
			if e != nil {
				t.Errorf("toolchain: %v", e)
				return
			}
			_, exit := readAll(t, j, job.ID)
			if exit.Code != 0 {
				t.Errorf("exit=%+v", exit)
			}
		}()
	}
	wg.Wait()
	runner.mu.Lock()
	max := runner.max
	runner.mu.Unlock()
	if max != 1 {
		t.Fatalf("runner concurrency=%d", max)
	}
}

func mustToolchainJob(t *testing.T, j *LocalJobs, q vmproto.ToolchainRequest) proto.ActiveJob {
	t.Helper()
	job, err := j.toolchain(q)
	if err != nil {
		t.Fatal(err)
	}
	return job
}
