package vmagent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"
	"wscompute/proto"
	"wscompute/vmproto"
)

func guestCall(t *testing.T, g *GuestSession, kind string, v any, want string) any {
	t.Helper()
	m, e := vmproto.NewMsg(kind, 47, v)
	if e != nil {
		t.Fatal(e)
	}
	value, e := g.Handle(t.Context(), m)
	var problem *vmproto.Error
	if want != "" {
		if !errors.As(e, &problem) || problem.Code != want {
			t.Fatalf("%s want %s got %v", kind, want, e)
		}
	} else if e != nil {
		t.Fatalf("%s failed: %v", kind, e)
	}
	return value
}
func configure(t *testing.T, g *GuestSession) {
	t.Helper()
	q := vmproto.Setup{UnixMs: 1710000000000, TZ: "Asia/Shanghai", Lang: "zh_CN.UTF-8", CPUs: 2, MemMB: 1024, Boot: 1}
	if got := guestCall(t, g, "setup", q, ""); got != (vmproto.SetupResult{TZ: q.TZ, Lang: q.Lang}) {
		t.Fatal(got)
	}
}

func TestGuestSetupAndDisk(t *testing.T) {
	j := testJobs(t)
	g := j.AttachGuest()
	defer g.Close()
	for _, kind := range []string{"disk.limit", "exec.start", "toolchain.inventory", "toolchain.pending", "toolchain.failures", "toolchain.start"} {
		guestCall(t, g, kind, vmproto.Empty{}, "setup_required")
	}
	guestCall(t, g, "setup", vmproto.Setup{}, "bad_request")
	configure(t, g)
	for _, n := range []int{10, 65536} {
		if got := guestCall(t, g, "disk.limit", vmproto.DiskLimit{GB: n}, ""); got != (vmproto.DiskLimitResult{GB: n}) {
			t.Fatal(got)
		}
	}
	for _, n := range []int{-1, 9, 65537} {
		guestCall(t, g, "disk.limit", vmproto.DiskLimit{GB: n}, "bad_request")
	}
	if g.diskGB != 65536 {
		t.Fatal(g.diskGB)
	}
	guestCall(t, g, "shutdown", nil, "")
	guestCall(t, g, "shutdown", nil, "")
	guestCall(t, g, "setup", vmproto.Setup{}, "busy")
}

func TestGuestHandleNormalizesNilContext(t *testing.T) {
	j := testJobs(t)
	g := j.AttachGuest()
	defer g.Close()
	q := vmproto.Setup{UnixMs: 1710000000000, TZ: "Asia/Shanghai", Lang: "zh_CN.UTF-8", CPUs: 2, MemMB: 1024, Boot: 1}
	m, err := vmproto.NewMsg("setup", 48, q)
	if err != nil {
		t.Fatal(err)
	}
	value, err := g.Handle(nil, m)
	if err != nil || value != (vmproto.SetupResult{TZ: q.TZ, Lang: q.Lang}) {
		t.Fatalf("nil context handle value=%#v err=%v", value, err)
	}
}

func TestGuestToolPagingAndPending(t *testing.T) {
	j := testJobs(t)
	g := j.AttachGuest()
	defer g.Close()
	configure(t, g)
	pins, e := vmproto.Catalog(runtime.GOARCH)
	if e != nil {
		t.Fatal(e)
	}
	if e = j.SeedToolReceipts([]string{pins[0].ID}, []string{"apt000"}); e != nil {
		t.Fatal(e)
	}
	r, e := j.toolDir()
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	v, e := readReceipts(r)
	if e != nil {
		t.Fatal(e)
	}
	if guestCall(t, g, "toolchain.pending", nil, "").(bool) {
		t.Fatal("unexpected pending flag")
	}
	v.Base = []string{"apt000"}
	for i := 1; i <= 65; i++ {
		v.Apt.Pending = append(v.Apt.Pending, fmt.Sprintf("apt%03d", i))
	}
	v.Apt.Failed = v.Apt.Pending[:33]
	if e = saveReceipts(r, v); e != nil {
		t.Fatal(e)
	}
	if !guestCall(t, g, "toolchain.pending", nil, "").(bool) {
		t.Fatal("missing pending flag")
	}
	errPage := guestCall(t, g, "toolchain.failures", nil, "").(vmproto.ToolchainFailures)
	if !errPage.More || len(errPage.Packages) != 32 || errPage.Packages[31] != "apt032" {
		t.Fatal(errPage)
	}
	page := func(after string) vmproto.ToolInventoryPage {
		return guestCall(t, g, "toolchain.inventory", vmproto.ToolInventoryQuery{After: after}, "").(vmproto.ToolInventoryPage)
	}
	p := page("")
	if !p.More || len(p.Items) != 64 || !p.Items[0].Base || !p.Items[0].Installed || p.Items[1].Installed || p.Items[63].Name != "apt063" {
		t.Fatal(p)
	}
	p = page("apt/apt063")
	if p.More || len(p.Items) != 3 || p.Items[0].Name != "apt064" || p.Items[2].Kind != "fixed" || p.Items[2].Name != pins[0].ID {
		t.Fatal(p)
	}
	if p = page("fixed/" + pins[0].ID); p.More || len(p.Items) != 0 {
		t.Fatal(p)
	}
	guestCall(t, g, "toolchain.inventory", vmproto.ToolInventoryQuery{After: strings.Repeat("a", 141)}, "bad_request")
	v.Apt.Pending = []string{"bad/name"}
	if e = saveReceipts(r, v); e == nil {
		t.Fatal("bad pending package accepted")
	}
}
func TestGuestToolchainStartReturnsAck(t *testing.T) {
	j := testJobs(t)
	g := j.AttachGuest()
	defer g.Close()
	configure(t, g)
	q := vmproto.ToolchainStart{ID: "vm-job", ToolchainRequest: vmproto.ToolchainRequest{Op: "list"}}
	if x := guestCall(t, g, "toolchain.start", q, ""); x != nil {
		t.Fatal(x)
	}
	pins, err := vmproto.Catalog(runtime.GOARCH)
	if err != nil || len(pins) != 10 {
		t.Fatal(err)
	}
	var want strings.Builder
	for _, p := range pins {
		fmt.Fprintf(&want, "%s  可安装 %s\n", p.ID, p.Version)
	}
	if text, status := readAll(t, j, q.ID); status.Code != 0 || text != want.String() {
		t.Fatal(text, status)
	}
	guestCall(t, g, "toolchain.start", q, "exists")
	q.ID = "../other"
	guestCall(t, g, "toolchain.start", q, "bad_request")
}

type blockingToolRunner struct {
	started chan struct{}
}

func (r blockingToolRunner) InstallArchive(ctx context.Context, _ *os.Root, _ vmproto.ToolchainPin) error {
	close(r.started)
	<-ctx.Done()
	return ctx.Err()
}

func (r blockingToolRunner) InstallApt(ctx context.Context, _ []string) error {
	close(r.started)
	<-ctx.Done()
	return ctx.Err()
}

func TestGuestToolchainCancellationReleasesGuestLock(t *testing.T) {
	j := testJobs(t)
	g := j.AttachGuest()
	defer g.Close()
	configure(t, g)
	pins, err := vmproto.Catalog(runtime.GOARCH)
	if err != nil || len(pins) == 0 {
		t.Fatal(err)
	}
	runner := blockingToolRunner{started: make(chan struct{})}
	j.SetToolchainRunner(runner)
	q := vmproto.ToolchainStart{ID: "vm-cancel", ToolchainRequest: vmproto.ToolchainRequest{Op: "add", Tool: pins[0].ID, SHA256: pins[0].SHA256}}
	m, err := vmproto.NewMsg("toolchain.start", 48, q)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, e := g.Handle(context.Background(), m)
		done <- e
	}()
	select {
	case <-runner.started:
	case <-time.After(2 * time.Second):
		t.Fatal("toolchain runner did not start")
	}
	closed := make(chan struct{})
	go func() {
		g.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("guest close blocked behind toolchain runner")
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("toolchain request did not finish after guest close")
	}
	text, exit := readAll(t, j, q.ID)
	if exit.Code == 0 || !strings.Contains(text, "工具链操作已取消") {
		t.Fatalf("text=%q exit=%+v", text, exit)
	}
}

func TestGuestToolchainCallerCancellationStopsRunner(t *testing.T) {
	j := testJobs(t)
	g := j.AttachGuest()
	defer g.Close()
	configure(t, g)
	pins, err := vmproto.Catalog(runtime.GOARCH)
	if err != nil || len(pins) == 0 {
		t.Fatal(err)
	}
	runner := blockingToolRunner{started: make(chan struct{})}
	j.SetToolchainRunner(runner)
	q := vmproto.ToolchainStart{ID: "vm-caller-cancel", ToolchainRequest: vmproto.ToolchainRequest{Op: "add", Tool: pins[0].ID, SHA256: pins[0].SHA256}}
	m, err := vmproto.NewMsg("toolchain.start", 49, q)
	if err != nil {
		t.Fatal(err)
	}
	call, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, e := g.Handle(call, m)
		done <- e
	}()
	select {
	case <-runner.started:
	case <-time.After(2 * time.Second):
		t.Fatal("toolchain runner did not start")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("toolchain request did not finish after caller cancellation")
	}
	text, exit := readAll(t, j, q.ID)
	if exit.Code == 0 || !strings.Contains(text, "工具链操作已取消") {
		t.Fatalf("text=%q exit=%+v", text, exit)
	}
}

func TestGuestReplacementReleasesProject(t *testing.T) {
	j := testJobs(t)
	g := j.AttachGuest()
	configure(t, g)
	q := request{Op: "begin", Project: "演示", ID: strings.Repeat("1", 32)}
	guestCall(t, g, "sync.project", q, "")
	next := j.AttachGuest()
	defer next.Close()
	if j.store.SyncActive() {
		t.Fatal("orphaned sync")
	}
	guestCall(t, g, "sync.project", q, "setup_required")
	configure(t, next)
	q.Op = "commit"
	guestCall(t, next, "sync.project", q, "sync_expired")
	q.Op = "begin"
	guestCall(t, next, "sync.project", q, "")
	g.Close()
	if !j.store.SyncActive() {
		t.Fatal("previous session cancelled current transfer")
	}
	q.Op = "abort"
	guestCall(t, next, "sync.project", q, "")
}

func TestGuestProjectSyncRequiresSetup(t *testing.T) {
	j := testJobs(t)
	g := j.AttachGuest()
	defer g.Close()
	q := request{Op: "begin", Project: "演示", ID: strings.Repeat("2", 32)}
	guestCall(t, g, "sync.project", q, "setup_required")
	if j.store.SyncActive() {
		t.Fatal("project sync started before guest setup")
	}
	configure(t, g)
	guestCall(t, g, "sync.project", q, "")
	q.Op = "abort"
	guestCall(t, g, "sync.project", q, "")
}

func TestGuestNativePolicyRevocation(t *testing.T) {
	j := testJobs(t)
	g := j.AttachGuest()
	defer g.Close()
	configure(t, g)
	for i, id := range []string{"vm-fg", "vm-bg"} {
		guestCall(t, g, "exec.start", vmproto.ExecStart{ID: id, Argv: []string{"sleep", "20"}, Bg: i == 1}, "")
	}
	j.SetNativeAllowed(false)
	j.SetNativeAllowed(false)
	q := vmproto.ExecStart{ID: "vm-next", Argv: []string{"true"}}
	guestCall(t, g, "exec.start", q, "disabled")
	for _, id := range []string{"vm-fg", "vm-bg"} {
		_, exit := readAll(t, j, id)
		if !exit.Cancelled {
			t.Fatal(exit)
		}
	}
	if len(j.List(true)) != 0 || len(j.List(false)) != 2 {
		t.Fatal(j.List(false))
	}
	j.SetNativeAllowed(true)
	guestCall(t, g, "exec.start", q, "")
	if _, exit := readAll(t, j, q.ID); exit.Code != 0 {
		t.Fatal(exit)
	}
}
func TestGuestCancelDuringRead(t *testing.T) {
	j := testJobs(t)
	g := j.AttachGuest()
	defer g.Close()
	configure(t, g)
	q := vmproto.ExecStart{ID: "vm-pause", Argv: []string{"sleep", "20"}, Bg: true}
	if x := guestCall(t, g, "exec.start", q, ""); x != nil {
		t.Fatal(x)
	}
	m, _ := vmproto.NewMsg("exec.read", 11, vmproto.ExecRead{ID: q.ID, WaitMs: 10000})
	done := make(chan error, 1)
	go func() {
		out, e := g.Handle(context.Background(), m)
		if e == nil {
			v := out.(vmproto.ExecOutput)
			if !v.Done || v.Exit == nil || !v.Exit.Cancelled {
				e = fmt.Errorf("unexpected output %v", v)
			}
		}
		done <- e
	}()
	if x := guestCall(t, g, "exec.signal", vmproto.ExecSignal{ID: q.ID, Signal: "term"}, ""); x != nil {
		t.Fatal(x)
	}
	select {
	case e := <-done:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("exec.read blocked cancellation")
	}
}
func TestStationGuestBoundary(t *testing.T) {
	j := testJobs(t)
	g := j.AttachGuest()
	defer g.Close()
	request, _ := vmproto.NewMsg("exec", 93, map[string]any{"argv": []string{"echo", "ok"}})
	failed, err := j.StationRequest(t.Context(), request, nil)
	var problem vmproto.ErrorBody
	if err != nil || failed.T != "error" || failed.Decode(&problem) != nil || problem.Code != "setup_required" {
		t.Fatal(failed, err)
	}
	configure(t, g)
	reply, err := j.StationRequest(t.Context(), request, nil)
	var job proto.ActiveJob
	if err != nil || reply.ID != 93 || reply.T != "reply" || reply.Decode(&job) != nil || !strings.HasPrefix(job.ID, "vm-") {
		t.Fatal(reply, err)
	}
	if text, status := readAll(t, j, job.ID); text != "ok\n" || status.Code != 0 {
		t.Fatal(text, status)
	}
	// Internal guest configuration must never become a public PC command.
	internal, _ := vmproto.NewMsg("disk.limit", 30, vmproto.DiskLimit{GB: 50})
	reply, err = j.StationRequest(t.Context(), internal, nil)
	if err != nil || reply.T != "error" || reply.Decode(&problem) != nil || problem.Code != "unsupported" {
		t.Fatal(reply, err)
	}
}

func TestStationRequestNormalizesNilContext(t *testing.T) {
	j := testJobs(t)
	g := j.AttachGuest()
	defer g.Close()
	configure(t, g)
	request, err := vmproto.NewMsg("exec", 94, map[string]any{"argv": []string{"echo", "nil-context"}})
	if err != nil {
		t.Fatal(err)
	}
	reply, err := j.StationRequest(nil, request, nil)
	var job proto.ActiveJob
	if err != nil || reply.T != "reply" || reply.ID != request.ID || reply.Decode(&job) != nil || job.ID == "" {
		t.Fatalf("nil context reply=%v err=%v", reply, err)
	}
	if text, status := readAll(t, j, job.ID); text != "nil-context\n" || status.Code != 0 {
		t.Fatalf("text=%q status=%#v", text, status)
	}
}
