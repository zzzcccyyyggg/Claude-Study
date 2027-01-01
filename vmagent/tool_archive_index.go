package vmagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"

	"wscompute/vmproto"
)

// Only the explicitly injected Linux runner owns archive trees. Never
// short-circuit it on a matching replay index alone. A retry repairs the
// index if publishing the tree succeeded but publishing its index did not.
func (runner *LinuxToolchainRunner) addRecordedArchive(ctx context.Context, root *os.Root, pin vmproto.ToolchainPin) (string, int) {
	existing := false
	err := runner.installWithReceipt(ctx, root, pin, func(present bool) error {
		existing = present
		tree, err := root.OpenRoot("tools/" + toolDirName(pin.ID))
		if err != nil {
			return err
		}
		defer tree.Close()
		binary, err := tree.Stat("bin/" + toolBinary(pin.ID))
		if err != nil || !binary.Mode().IsRegular() || binary.Mode().Perm()&0111 == 0 {
			return errors.New("工具目录中没有可执行程序")
		}
		receipt := archiveToolReceipt{ID: pin.ID, Version: pin.Version, SHA256: pin.SHA256}
		_, err = updateToolFile(root, offlineToolFile, func(raw []byte) ([]byte, bool, error) {
			if err := ctx.Err(); err != nil {
				return nil, false, err
			}
			var current toolReceipts
			if raw != nil && (json.Unmarshal(raw, &current) != nil || current.validate() != nil) {
				return nil, false, errors.New("工具链记录无效")
			}
			idx := slices.IndexFunc(current.Tools, func(r archiveToolReceipt) bool { return r.ID == pin.ID })
			if idx < 0 {
				current.Tools = append(current.Tools, receipt)
			} else if current.Tools[idx] == receipt {
				return raw, false, nil
			} else {
				current.Tools[idx] = receipt
			}
			data, err := json.Marshal(current)
			return data, false, err
		})
		return err
	})
	if err != nil {
		if ctx != nil && ctx.Err() != nil {
			return "工具链操作已取消", 1
		}
		return "工具包安装失败: " + err.Error(), 1
	}
	if existing {
		return fmt.Sprintf("%s %s 已安装", pin.ID, pin.Version), 0
	}
	return fmt.Sprintf("已安装 %s %s 到 /opt/tools/%s", pin.ID, pin.Version, toolDirName(pin.ID)), 0
}
