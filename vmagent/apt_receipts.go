package vmagent

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
)

func aptUnion(old, add []string) []string {
	names := append(slices.Clone(old), add...)
	slices.Sort(names)
	return slices.Compact(names)
}

// Persist intent before starting an install. A cancelled run remains pending
// for reconciliation, without publishing an unverified success. Preserve
// other packages' failures and never store raw subprocess output in receipts.
func installRecordedAPT(ctx context.Context, root *os.Root, t toolReceipts, runner ToolchainRunner, missing []string) (string, int) {
	const cancelled = "工具链操作已取消"
	if ctx.Err() != nil {
		return cancelled, 1
	}
	if t.Apt.Removing != "" {
		return "正在处理系统包", 1
	}
	if len(missing) == 0 || runner == nil {
		return "工具链请求无效", 1
	}
	t.Apt.Pending = aptUnion(t.Apt.Pending, missing)
	if saveReceipts(root, t) != nil {
		return "记录未能更新", 1
	}
	if ctx.Err() != nil {
		return cancelled, 1
	}
	err := runner.InstallApt(ctx, slices.Clone(missing))
	if ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return cancelled, 1
	}
	var installed, failed []string
	var partial *aptInstallError
	errors.As(err, &partial)
	for _, name := range missing {
		if err == nil || partial != nil && slices.Contains(partial.installed, name) {
			installed = append(installed, name)
		} else {
			failed = append(failed, name)
		}
	}
	resolved := func(name string) bool { return slices.Contains(installed, name) }
	t.Apt.Packages = aptUnion(t.Apt.Packages, installed)
	t.Apt.Pending = slices.DeleteFunc(t.Apt.Pending, resolved)
	t.Apt.Failed = aptUnion(slices.DeleteFunc(t.Apt.Failed, resolved), failed)
	if len(failed) > 0 {
		t.Apt.Reason = "Debian 软件包安装未完成"
	} else if len(t.Apt.Failed) == 0 {
		t.Apt.Reason = ""
	}
	if ctx.Err() != nil {
		return cancelled, 1
	}
	if saveReceipts(root, t) != nil {
		return "记录未能更新", 1
	}
	if err != nil {
		return "系统包安装失败: " + err.Error(), 1
	}
	if len(t.Apt.Pending) == 0 {
		if err := writeToolProxyFile(root, restoreMarker, []byte("ok")); err != nil {
			return "记录未能更新", 1
		}
	}
	return "系统包已安装 " + strings.Join(missing, " "), 0
}
