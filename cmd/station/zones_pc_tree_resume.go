package main

import (
	"context"
	"errors"
	"fmt"
	"path"
	"reflect"
	"strings"

	"wscompute/gate"
)

const treeOfflineMessage = "本地算力站不在线（电脑没开机、没联网，或还没配对）\n没做完的再运行一次同样的命令会接着做（做好的不会重复传）。"

// Ordinals count all listed files, including entries the client keeps or skips.
func treeEventAt(events []pcTreeEvent, index int) string {
	for _, ev := range events {
		if ev.Index == index {
			return ev.Code
		}
	}
	return ""
}

// Keep only known failure classes, never partial bytes or worker text.
func treeFailure(job, reason string) labTask {
	m := treeMarker(job, "failed")
	m.Text = reason
	switch reason {
	case "offline", "disconnected":
		m.State = "offline"
		m.Trace = []string{"get"}
	case "failed", "missing", "checksum":
		m.Trace = []string{"get"}
	}
	return m
}

func validTreeFailure(m labTask, job, event string) bool {
	switch m.Text {
	case "write", "failed", "offline":
		if event != m.Text {
			return false
		}
	case "directory", "parent-file", "missing", "disconnected", "checksum":
		if event != "" {
			return false
		}
	default:
		return false
	}
	return reflect.DeepEqual(m, treeFailure(job, m.Text))
}

func treeFailureLine(src, local, reason string) string {
	msg := "这里写不了"
	switch reason {
	case "failed", "checksum":
		msg = "收到的内容和校验对不上，再试一次"
	case "directory":
		msg = "这里的「" + pcVisible(local) + "」是链接或文件夹，不覆盖"
	case "missing":
		msg = "文件或文件夹不存在"
	}
	return "没取到 「" + pcVisible(src) + "」：" + msg
}

// Check exact paths only. Platform alias collisions remain hard errors.
func (s *treeSelection) existingKind(local string) string {
	if s.directory(local) {
		return "directory"
	}
	for dir := path.Dir(local); dir != "."; dir = path.Dir(dir) {
		if _, exists := s.files[dir]; exists {
			return "parent-file"
		}
	}
	return ""
}

// Convert only positively identified per-file errors. Cancellation, unknown
// protocol errors and history capacity failures still reject the operation.
func treeAttempt(ctx context.Context, s *localSlot, t *zoneTurn, src string, size int64) (labTask, error) {
	m, err := treeDownload(ctx, s, t, src, size)
	if err == nil || ctx.Err() != nil || errors.Is(err, errHistoryCapacity) {
		return m, err
	}
	code := ""
	switch {
	case gate.IsLocalDisconnect(err):
		code = "disconnected"
	case errors.Is(err, errDownloadChecksum):
		code = "checksum"
	case s.missingPCSource(ctx, t, src):
		code = "missing"
	default:
		return labTask{}, err
	}
	return treeFailure(t.stationJobID, code), nil
}

func treeBudgetError(root string, entries []pcTreeEntry, reserved int64) string {
	var size int64
	files := 0
	for _, e := range entries {
		if e.Size > 0 {
			size += e.Size
			files++
		}
	}
	return fmt.Sprintf("「%s」（%d 个文件） 有 %s，本次还可取 %s。确定要取到这台服务器上就加 --yes",
		pcVisible(root), files, pcSize(float64(size)), pcSize(float64(pcGetConfirmation-reserved)))
}

// Derive kept, skipped and local conflicts again on replay. A recorded
// failure may stand in for a GET only if a GET would actually be attempted.
func (s *treeSelection) treeMember(ctx context.Context, z *zoneSession, t *zoneTurn,
	slot int, src, local string, size int64, force bool, event string, saved *labTask) (labTask, error) {
	var m labTask
	job := t.stationJobID
	_, exists := s.files[local]
	blocked := ""
	if !z.legacyV32 && size > 0 && !exists {
		blocked = s.existingKind(local)
	}
	switch {
	case size < 0:
		m = treeMarker(job, "skipped")
	case (exists || blocked == "directory") && !force:
		m = treeMarker(job, "kept")
	case blocked != "":
		m = treeFailure(job, blocked)
	case event != "":
		return treeFailure(job, event), nil
	case saved != nil:
		if saved.State != "done" && saved.Text != "checksum" && saved.Text != "disconnected" && saved.Text != "missing" {
			return labTask{}, errNoTurn
		}
		return *saved, nil
	case z.legacyV32:
		return treeDownload(ctx, z.slots[slot], t, src, size)
	default:
		return treeAttempt(ctx, z.slots[slot], t, src, size)
	}
	if event != "" || saved != nil && !reflect.DeepEqual(m, *saved) {
		return labTask{}, errNoTurn
	}
	return m, nil
}

// Source-level diagnostics are separate from member attempts.
func (s *treeSelection) rootConflict(q zoneInput, parent string) string {
	if len(q.Params) > 2 && !s.directory(strings.TrimSuffix(q.Params[len(q.Params)-1], "/")) {
		return "destination"
	}
	if _, occupied := s.files[parent]; occupied {
		return "occupied"
	}
	if parent != strings.TrimSuffix(pcOutDir, "/") && !s.directory(path.Dir(parent)) {
		return "parent"
	}
	return ""
}

func treeRootMessage(code, root, local string, q zoneInput) string {
	switch code {
	case "destination":
		if !strings.HasSuffix(q.Params[len(q.Params)-1], "/") {
			return "用法：取几个文件时，最后写本地文件夹（以 / 结尾或已经存在），例如 pc get 成果/a.csv 成果/b.csv ./结果/"
		}
		return "这里没有文件夹「" + pcVisible(q.Params[len(q.Params)-1]) + "」"
	case "parent":
		return "这里没有文件夹「" + pcVisible(path.Dir(local)) + "」"
	case "occupied":
		return "这里已经有「" + pcVisible(local) + "」，而且不是文件夹"
	case "file":
		return "「" + pcVisible(root) + "」 是文件，不是文件夹（取一个文件不用加 -r）"
	case "missing":
		return "文件或文件夹不存在"
	case "offline":
		return strings.SplitN(treeOfflineMessage, "\n", 2)[0]
	}
	return ""
}

func (r *pcTreeReceipt) source(i int) string {
	if len(r.Sources) > i {
		return r.Sources[i]
	}
	return ""
}

func (s *treeSelection) listTreeSource(ctx context.Context, z *zoneSession, t *zoneTurn, slot int,
	q zoneInput, receipt *pcTreeReceipt, i int) ([]pcTreeEntry, string, error) {
	root, parent := q.Params[i], treeTarget(q, i)
	if !pcTreeTarget(parent, true) {
		return nil, "", errNoTurn
	}
	failure := s.rootConflict(q, parent)
	if z.legacyV32 && failure != "" {
		return nil, "", errNoTurn
	}
	if z.replaying {
		if i >= len(receipt.Lists) {
			return nil, "", errNoTurn
		}
		saved := receipt.source(i)
		if failure != saved && (failure != "" || saved != "file" && saved != "missing" && saved != "offline") {
			return nil, "", errNoTurn
		}
		return receipt.Lists[i], saved, nil
	}
	var entries []pcTreeEntry
	if failure == "" {
		station := z.slots[slot]
		var err error
		entries, err = station.walkPCTree(ctx, t, root)
		if err != nil {
			switch {
			case z.legacyV32 || ctx.Err() != nil:
				return nil, "", errNoTurn
			case errors.Is(err, errTreeFile):
				failure = "file"
			case gate.IsLocalDisconnect(err):
				failure = "offline"
			case station.missingPCSource(ctx, t, root):
				failure = "missing"
			default:
				return nil, "", errNoTurn
			}
		}
	}
	receipt.Lists = append(receipt.Lists, entries)
	if failure != "" && receipt.Sources == nil {
		receipt.Sources = make([]string, i)
	}
	if receipt.Sources != nil {
		receipt.Sources = append(receipt.Sources, failure)
	}
	return entries, failure, nil
}
