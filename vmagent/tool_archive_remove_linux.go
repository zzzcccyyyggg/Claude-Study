package vmagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"wscompute/vmproto"
)

// Use a separate open file description for each operation. Closing that
// description releases its flock without affecting any other user of tools.
func lockArchiveTools(ctx context.Context, tools *os.Root) (release func(), err error) {
	if ctx == nil || tools == nil {
		return nil, os.ErrInvalid
	}
	file, err := tools.Open(".")
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			file.Close()
		}
	}()
	info, err := file.Stat()
	if err != nil || !info.IsDir() || !toolOwner(info) || info.Mode().Perm()&0022 != 0 {
		return nil, errors.New("工具目录的所有者或权限无效")
	}
	for {
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			if err = ctx.Err(); err != nil {
				return nil, err
			}
			return func() { _ = file.Close() }, nil
		}
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, err
		}
		timer := time.NewTimer(150 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

func sameArchiveDir(root *os.Root, name string, expected os.FileInfo) bool {
	now, err := root.Lstat(name)
	return err == nil && now.IsDir() && toolOwner(now) && now.Mode().Perm()&0022 == 0 && os.SameFile(now, expected)
}

func syncArchiveDir(root *os.Root) error {
	f, err := root.Open(".")
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

// removeArchive is reachable only through the explicitly injected Linux
// runner. The two independent receipts must describe the very same install,
// including retired versions which need not appear in today's catalog.
func (runner *LinuxToolchainRunner) removeArchive(ctx context.Context, root *os.Root, id string) (text string, code int) {
	if runner == nil || ctx == nil || (vmproto.ToolchainRequest{Op: "rm", Tool: id}).Validate() != nil ||
		validateToolRoot(root) != nil {
		return "工具链请求无效", 1
	}
	const canceled = "工具链操作已取消"
	if ctx.Err() != nil {
		return canceled, 1
	}
	base := filepath.Clean(root.Name())
	st, err := root.Lstat(".")
	if err != nil || !toolOwner(st) || st.Mode().Perm()&0077 != 0 ||
		filepath.Base(base) != "offline-tools" || filepath.Base(filepath.Dir(base)) != ".pc" {
		return "工具目录的所有者或权限无效", 1
	}

	// Do not create tools or a transaction for an absent install. If the
	// directory exists, validate the opened object before and after locking.
	var tools *os.Root
	dir, err := root.Lstat("tools")
	if err == nil {
		if !dir.IsDir() || !toolOwner(dir) || dir.Mode().Perm()&0022 != 0 {
			return "工具目录的所有者或权限无效", 1
		}
		tools, err = root.OpenRoot("tools")
		if err != nil {
			return "工具目录不可用", 1
		}
		defer tools.Close()
		if !sameArchiveDir(tools, ".", dir) {
			return "工具目录已变化", 1
		}
		release, err := lockArchiveTools(ctx, tools)
		if err != nil {
			if ctx.Err() != nil {
				return canceled, 1
			}
			return "工具目录无法加锁", 1
		}
		defer release()
		if !sameArchiveDir(root, "tools", dir) {
			return "工具目录已变化", 1
		}
	} else if !os.IsNotExist(err) {
		return "工具目录不可用", 1
	}

	// Refresh after acquiring the lock. Another process may have completed
	// the same operation since toolsWithRunner read the initial snapshot.
	raw, snapshot, err := readToolFile(root, offlineToolFile)
	var state toolReceipts
	if err != nil || snapshot != nil && (snapshot.Mode().Perm()&0022 != 0 ||
		json.Unmarshal(raw, &state) != nil || state.validate() != nil) {
		return "工具链记录无效", 1
	}
	idx := slices.IndexFunc(state.Tools, func(item archiveToolReceipt) bool { return item.ID == id })
	name := toolDirName(id)
	var installed os.FileInfo
	if tools != nil {
		installed, err = tools.Lstat(name)
		if err != nil && !os.IsNotExist(err) {
			return "工具目录不可用", 1
		}
	}
	if installed == nil {
		if idx >= 0 {
			return id + " 未安装，已保留原安装记录", 1
		}
		return id + " 未安装", 0
	}
	if idx < 0 {
		return "已有工具目录缺少对应的安装记录", 1
	}
	receipt, err := readArchiveReceipt(tools, name, id)
	if err != nil || receipt != state.Tools[idx] {
		return "工具安装记录与现有目录不匹配", 1
	}
	if ctx.Err() != nil {
		return canceled, 1
	}

	// Reserve an empty transaction exclusively. Never clear an unrecognized
	// directory or previous recovery copy to start another removal.
	if err := tools.Mkdir(archiveRemovalDir, 0700); err != nil {
		return "工具事务目录不可用", 1
	}
	txInfo, err := tools.Lstat(archiveRemovalDir)
	if err != nil || !txInfo.IsDir() || !toolOwner(txInfo) || txInfo.Mode().Perm()&0077 != 0 {
		return "工具事务目录无效", 1
	}
	defer func() {
		// Remove only our empty transaction. A recovery copy blocks removal.
		if sameArchiveDir(tools, archiveRemovalDir, txInfo) {
			if err := tools.Remove(archiveRemovalDir); err != nil && code == 0 {
				text, code = text+"，事务目录未清理", 1
			}
		}
	}()
	tx, err := tools.OpenRoot(archiveRemovalDir)
	if err != nil {
		return "工具事务目录不可用", 1
	}
	defer tx.Close()
	const backup = archiveRemovalDir + "/removed"
	if !sameArchiveDir(tx, ".", txInfo) || !sameArchiveDir(tools, name, installed) ||
		tools.Rename(name, backup) != nil {
		return "工具目录未能移入事务目录", 1
	}
	committed := false
	defer func() {
		if committed {
			return
		}
		// Never replace a new install or clean up a failed recovery copy.
		_, occupied := tools.Lstat(name)
		if !os.IsNotExist(occupied) || !sameArchiveDir(tools, archiveRemovalDir, txInfo) ||
			!sameArchiveDir(tx, "removed", installed) ||
			tools.Rename(backup, name) != nil || syncArchiveDir(tools) != nil {
			text, code = "工具目录回滚未完成，请核对安装目录和事务目录", 1
		}
	}()
	if ctx.Err() != nil {
		return canceled, 1
	}
	moved, err := readArchiveReceipt(tx, "removed", id)
	if err != nil || moved != receipt || !sameArchiveDir(tx, "removed", installed) || syncArchiveDir(tools) != nil {
		return "工具目录移除前复核失败", 1
	}

	// Flush the next snapshot first. Publishing it is the commit point, so
	// cancellation or a failed write still leaves the old record intact.
	state.Tools = slices.Delete(state.Tools, idx, idx+1)
	next, err := json.Marshal(state)
	if err != nil {
		return "记录未能更新", 1
	}
	tmp, err := stageToolFile(root, next)
	if err != nil {
		return "记录未能更新", 1
	}
	defer root.Remove(tmp)
	current, err := root.Lstat(offlineToolFile)
	if err != nil || !sameToolFile(snapshot, current) || !toolFileOwner(current) ||
		!sameArchiveDir(tools, archiveRemovalDir, txInfo) ||
		!sameArchiveDir(root, "tools", dir) || !sameArchiveDir(tx, "removed", installed) {
		return "工具目录或安装记录已变化", 1
	}
	if ctx.Err() != nil {
		return canceled, 1
	}
	if err := root.Rename(tmp, offlineToolFile); err != nil {
		return "记录未能更新", 1
	}
	committed = true
	text = fmt.Sprintf("已移除 %s %s", id, receipt.Version)
	if syncArchiveDir(root) != nil || !sameArchiveDir(tx, "removed", installed) || tx.RemoveAll("removed") != nil {
		return text + "，事务目录未清理", 1
	}
	return text, 0
}
