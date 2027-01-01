package vmagent

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"

	"wscompute/vmproto"
)

const toolReceiptFile = ".wscompute-tool.json"
const archiveRemovalDir = ".wscompute-transactions"

func toolDirName(id string) string {
	return strings.ReplaceAll(id, "@", "-")
}

func toolBinary(id string) string {
	name, _, _ := strings.Cut(id, "@")
	switch name {
	case "maven":
		return "mvn"
	case "python":
		return "python3"
	default:
		return name
	}
}

// Verify the completed private tree before giving it its installed name.
// Stat follows in-tree links only, so a python3 link can resolve in the
// staging directory without reaching an interpreter on the host.
func sealToolInstallation(root *os.Root, stage string, pin vmproto.ToolchainPin) error {
	if (vmproto.ToolchainRequest{Op: "rm", Tool: pin.ID}).Validate() != nil ||
		!validHash(pin.SHA256) || len(pin.Version) == 0 || len(pin.Version) > 80 {
		return os.ErrInvalid
	}
	tree, err := root.OpenRoot(stage)
	if err != nil {
		return err
	}
	defer tree.Close()
	bin := "bin/" + toolBinary(pin.ID)
	st, err := tree.Stat(bin)
	if err != nil || !st.Mode().IsRegular() || runtime.GOOS != "windows" && st.Mode().Perm()&0111 == 0 {
		return fmt.Errorf("工具包缺少可执行程序 %s", bin)
	}
	receipt, err := json.Marshal(archiveToolReceipt{ID: pin.ID, Version: pin.Version, SHA256: pin.SHA256})
	if err != nil {
		return err
	}
	f, err := tree.OpenFile(toolReceiptFile, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	if _, err = f.Write(receipt); err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return tree.Chmod(".", 0755)
}

// A directory with an unrecognized receipt is not a previous installation.
// It must not be moved out of the way or deleted by an update.
func readArchiveReceipt(root *os.Root, target, id string) (archiveToolReceipt, error) {
	var receipt archiveToolReceipt
	st, err := root.Lstat(target)
	if err != nil {
		return receipt, err
	}
	if !st.IsDir() || runtime.GOOS != "windows" && st.Mode().Perm()&0022 != 0 || !toolOwner(st) {
		return receipt, errors.New("已有工具目录的所有者、类型或权限无效")
	}
	tree, err := root.OpenRoot(target)
	if err != nil {
		return receipt, err
	}
	defer tree.Close()
	if current, e := tree.Stat("."); e != nil || !os.SameFile(st, current) {
		return receipt, os.ErrPermission
	}
	info, err := tree.Lstat(toolReceiptFile)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 4096 || !toolFileOwner(info) ||
		runtime.GOOS != "windows" && info.Mode().Perm()&0022 != 0 {
		return receipt, os.ErrInvalid
	}
	f, err := tree.OpenFile(toolReceiptFile, toolReadFlags, 0)
	if err != nil {
		return receipt, err
	}
	defer f.Close()
	now, err := f.Stat()
	if err != nil || !sameToolFile(info, now) || !toolFileHandleOK(f) || !toolFileOwner(now) {
		return receipt, os.ErrPermission
	}
	b, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil || len(b) > 4096 || int64(len(b)) != info.Size() || json.Unmarshal(b, &receipt) != nil ||
		receipt.ID != id || len(receipt.Version) == 0 || len(receipt.Version) > 80 || !validHash(receipt.SHA256) {
		return archiveToolReceipt{}, os.ErrInvalid
	}
	return receipt, nil
}
