package vmagent

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"
	"wscompute/proto"
	"wscompute/vmproto"
)

// By default, replay jobs only update fixture receipts. The explicitly
// injected Linux runner can also manage private archive trees in the guest.
type toolReceipts struct {
	Tools []archiveToolReceipt `json:"tools"`
	Base  []string             `json:"base,omitempty"`
	Apt   aptState             `json:"apt"`
}

const offlineToolFile = "tools-fixture.json"

func (j *LocalJobs) toolDir() (*os.Root, error) {
	root, _, err := copyParent(j.store.root, ".pc/offline-tools/x", true)
	return root, err
}
func (t *toolReceipts) validate() error {
	seen := map[string]bool{}
	for _, r := range t.Tools {
		if (vmproto.ToolchainRequest{Op: "rm", Tool: r.ID}).Validate() != nil || seen[r.ID] || !validHash(r.SHA256) || len(r.Version) < 1 || len(r.Version) > 80 || strings.ContainsAny(r.Version, "\x00\n\r\x1b") {
			return errFolderRequest
		}
		seen[r.ID] = true
	}
	for _, group := range [][]string{t.Apt.Packages, t.Apt.Pending, t.Apt.Failed, t.Base} {
		used := make(map[string]bool, len(group))
		for _, name := range group {
			if !vmproto.ValidAptPackage(name) || used[name] {
				return errFolderRequest
			}
			used[name] = true
		}
	}
	if t.Apt.Removing != "" && !vmproto.ValidAptPackage(t.Apt.Removing) {
		return errFolderRequest
	}
	return nil
}
func saveReceipts(r *os.Root, t toolReceipts) error {
	if e := t.validate(); e != nil {
		return e
	}
	b, e := json.Marshal(t)
	if e != nil {
		return e
	}
	tmp := resultTemp()
	fd, e := r.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if e != nil {
		return e
	}
	defer r.Remove(tmp)
	_, e = fd.Write(b)
	if e == nil {
		e = fd.Sync()
	}
	if ce := fd.Close(); e == nil {
		e = ce
	}
	if e != nil {
		return e
	}
	return r.Rename(tmp, offlineToolFile)
}
func readReceipts(r *os.Root) (toolReceipts, error) {
	var t toolReceipts
	info, e := r.Lstat(offlineToolFile)
	if os.IsNotExist(e) {
		return t, nil
	}
	if e != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return t, errFolderRequest
	}
	b, e := r.ReadFile(offlineToolFile)
	if e != nil || json.Unmarshal(b, &t) != nil {
		return t, errFolderRequest
	}
	return t, t.validate()
}

// SeedToolReceipts is called only at startup with synthetic fixture data.
func (j *LocalJobs) SeedToolReceipts(tools, packages []string) error {
	r, e := j.toolDir()
	if e != nil {
		return e
	}
	defer r.Close()
	if _, e = r.Lstat(offlineToolFile); e == nil {
		return nil
	} else if !os.IsNotExist(e) {
		return e
	}
	pins, e := vmproto.Catalog(runtime.GOARCH)
	if e != nil {
		return e
	}
	t := toolReceipts{Apt: aptState{Packages: packages}}
	for _, name := range tools {
		i := slices.IndexFunc(pins, func(p vmproto.ToolchainPin) bool { return p.ID == name })
		if i < 0 {
			return errFolderRequest
		}
		p := pins[i]
		t.Tools = append(t.Tools, archiveToolReceipt{ID: p.ID, Version: p.Version, SHA256: p.SHA256})
	}
	if e = saveReceipts(r, t); e != nil || len(packages) == 0 {
		return e
	}
	// A seeded package list represents an already-restored guest fixture.
	marker, e := r.OpenFile(restoreMarker, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if os.IsExist(e) {
		return nil
	}
	if e != nil {
		return e
	}
	_, e = marker.WriteString("ok")
	if closeErr := marker.Close(); e == nil {
		e = closeErr
	}
	return e
}
func (j *LocalJobs) tools(q vmproto.ToolchainRequest) (string, int) {
	j.mu.Lock()
	runner := j.toolRunner
	j.mu.Unlock()
	j.toolMu.Lock()
	defer j.toolMu.Unlock()
	return j.toolsWithRunner(context.Background(), runner, q)
}

func (j *LocalJobs) toolsWithRunner(ctx context.Context, runner ToolchainRunner, q vmproto.ToolchainRequest) (string, int) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "工具链操作已取消", 1
	}
	r, e := j.toolDir()
	if e != nil {
		return "工具链记录不可用", 1
	}
	defer r.Close()
	t, e := readReceipts(r)
	if e != nil {
		return "工具链记录无效", 1
	}
	idx := slices.IndexFunc(t.Tools, func(p archiveToolReceipt) bool { return p.ID == q.Tool })
	switch q.Op {
	case "list":
		pins, err := vmproto.Catalog(runtime.GOARCH)
		if err != nil {
			return "工具链清单不可用", 1
		}
		return listArchiveTools(pins, t.Tools), 0
	case "rm":
		if q.Validate() != nil {
			return "工具链请求无效", 1
		}
		if linux, ok := runner.(*LinuxToolchainRunner); ok {
			return linux.removeArchive(ctx, r, q.Tool)
		}
		if idx < 0 {
			return "没有这个工具链的安装记录", 1
		}
		t.Tools = slices.Delete(t.Tools, idx, idx+1)
		if saveReceipts(r, t) != nil {
			return "记录未能更新", 1
		}
		return "已移除离线安装记录 " + q.Tool, 0
	case "add":
		linux, realArchive := runner.(*LinuxToolchainRunner)
		if !realArchive && idx >= 0 && t.Tools[idx].SHA256 == q.SHA256 {
			return "安装记录已存在 " + q.Tool + " " + t.Tools[idx].Version, 0
		}
		if runner == nil {
			return "离线环境没有此工具包，未下载安装", 1
		}
		pins, err := vmproto.Catalog(runtime.GOARCH)
		if err != nil {
			return "工具链清单不可用", 1
		}
		pinIndex := slices.IndexFunc(pins, func(p vmproto.ToolchainPin) bool { return p.ID == q.Tool && p.SHA256 == q.SHA256 })
		if pinIndex < 0 {
			return "工具链校验值不匹配", 1
		}
		if realArchive {
			return linux.addRecordedArchive(ctx, r, pins[pinIndex])
		}
		if err := runner.InstallArchive(ctx, r, pins[pinIndex]); err != nil {
			if ctx.Err() != nil {
				return "工具链操作已取消", 1
			}
			return "工具包安装失败: " + err.Error(), 1
		}
		if err := ctx.Err(); err != nil {
			return "工具链操作已取消", 1
		}
		if idx >= 0 {
			t.Tools[idx] = archiveToolReceipt{ID: q.Tool, Version: pins[pinIndex].Version, SHA256: q.SHA256}
		} else {
			t.Tools = append(t.Tools, archiveToolReceipt{ID: q.Tool, Version: pins[pinIndex].Version, SHA256: q.SHA256})
		}
		if saveReceipts(r, t) != nil {
			return "记录未能更新", 1
		}
		return "已安装 " + q.Tool + " " + pins[pinIndex].Version, 0
	case "apt":
		missing := []string{}
		for _, name := range q.Packages {
			if !slices.Contains(t.Apt.Packages, name) {
				missing = append(missing, name)
			}
		}
		if len(missing) == 0 {
			return "系统包记录已存在", 0
		}
		if runner == nil {
			return "离线环境缺少系统包，未安装 " + strings.Join(missing, " "), 1
		}
		return installRecordedAPT(ctx, r, t, runner, missing)
	}
	return "工具链请求无效", 1
}
func (j *LocalJobs) toolchain(q vmproto.ToolchainRequest) (proto.ActiveJob, error) {
	return j.toolchainStart("vm-"+strings.ToLower(rand.Text()[:26]), q)
}
func (j *LocalJobs) toolchainStart(id string, q vmproto.ToolchainRequest) (proto.ActiveJob, error) {
	return j.toolchainStartContext(context.Background(), id, q)
}

func (j *LocalJobs) toolchainStartContext(ctx context.Context, id string, q vmproto.ToolchainRequest) (proto.ActiveJob, error) {
	var job proto.ActiveJob
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return job, err
	}
	if (vmproto.ExecRead{ID: id}).Validate() != nil || q.Validate() != nil {
		return job, fileFailure("bad_request", "工具链版本、校验值或系统包参数不匹配")
	}
	j.mu.Lock()
	if j.closing {
		j.mu.Unlock()
		return job, fileFailure("offline", "工具链不可用")
	}
	if j.nativeDisabled {
		j.mu.Unlock()
		return job, &vmproto.Error{Code: "disabled", Msg: "当前策略不允许工具链命令"}
	}
	if _, e := j.history.agent.get(id); e == nil {
		j.mu.Unlock()
		return job, &vmproto.Error{Code: "exists", Msg: "id already used"}
	}
	start := time.Now()
	if e := j.history.Start(id, 32<<20); e != nil {
		j.mu.Unlock()
		return job, e
	}
	runner := j.toolRunner
	j.mu.Unlock()
	j.toolMu.Lock()
	text, code := j.toolsWithRunner(ctx, runner, q)
	j.toolMu.Unlock()
	j.mu.Lock()
	defer j.mu.Unlock()
	if e := j.history.Append(id, []byte(text+"\n")); e != nil {
		j.history.discard(id)
		return job, e
	}
	if e := j.history.Finish(vmproto.ExecExit{ID: id, Code: code, DurationMs: time.Since(start).Milliseconds()}); e != nil {
		j.history.discard(id)
		return job, e
	}
	job = proto.ActiveJob{ID: id, Task: "虚拟机工具链", State: "done"}
	if code != 0 {
		job.State = "failed"
	}
	j.jobs[id] = &localJob{info: job}
	j.order = append(j.order, id)
	j.prune()
	j.notify()
	return job, nil
}

// The archive list follows the installed guest's catalog in order. Debian
// package receipts have a separate inventory. A changed checksum alone is
// sufficient to offer an update, even if the displayed version is unchanged.
func listArchiveTools(pins []vmproto.ToolchainPin, installed []archiveToolReceipt) string {
	receipts := make(map[string]archiveToolReceipt, len(installed))
	for _, r := range installed {
		receipts[r.ID] = r
	}
	rows := make([]string, 0, len(pins)+len(installed))
	for _, p := range pins {
		r, found := receipts[p.ID]
		switch {
		case !found:
			rows = append(rows, fmt.Sprintf("%s  可安装 %s", p.ID, p.Version))
		case r.Version == p.Version && r.SHA256 == p.SHA256:
			rows = append(rows, fmt.Sprintf("%s  已安装 %s", p.ID, r.Version))
		default:
			rows = append(rows, fmt.Sprintf("%s  已安装 %s，可更新到 %s", p.ID, r.Version, p.Version))
		}
		delete(receipts, p.ID)
	}
	var retired []string
	for _, r := range receipts {
		retired = append(retired, fmt.Sprintf("%s  已安装 %s（该系列已退出固定清单）", r.ID, r.Version))
	}
	slices.Sort(retired)
	return strings.Join(append(rows, retired...), "\n")
}
