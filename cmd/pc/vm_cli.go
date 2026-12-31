package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"wscompute/station"
	"wscompute/vmproto"
)

// The VM copy operation is deliberately exposed only through the gate's
// native file protocol.  The gate and vm-agent still decide whether the
// current station, VM state, and owner are allowed to perform the copy.
func guestFilePath(raw string, put bool) (string, error) {
	if raw == "" || strings.HasPrefix(raw, "-") {
		return "", errors.New("虚拟机文件路径无效")
	}
	guest := raw
	if !strings.HasPrefix(guest, "/") {
		guest = "/home/dev/" + guest
	}
	if _, ok := station.GuestFilePath(guest, put); !ok {
		return "", errors.New("虚拟机文件路径无效")
	}
	return guest, nil
}

func vmCopyID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

func parseVMFileArgs(args []string, put bool) (bool, []string, error) {
	yes := false
	var rest []string
	for _, arg := range args {
		switch arg {
		case "--yes":
			yes = true
		default:
			if strings.HasPrefix(arg, "-") {
				return false, nil, errors.New("虚拟机文件参数无效")
			}
			rest = append(rest, arg)
		}
	}
	want := 1
	if put {
		want = 2
	}
	if len(rest) != want {
		return false, nil, errors.New("用法：pc vm put [--yes] 算力站路径 虚拟机路径，或 pc vm get [--yes] 虚拟机路径")
	}
	return yes, rest, nil
}

func validateVMFileResult(put bool, guest string, out station.VMFileResult) error {
	if out.Bytes < 0 || out.Bytes > station.MaxVMFileBytes {
		return errors.New("虚拟机文件回执大小无效")
	}
	if put {
		if out.Path != guest || out.Renamed {
			return errors.New("虚拟机文件回执路径无效")
		}
		return nil
	}
	name, ok := strings.CutPrefix(out.Path, "成果/")
	if !ok || name == "" || strings.Contains(name, "/") || !station.ValidSharedName(name) || station.InternalLeaf(name) {
		return errors.New("虚拟机成果回执路径无效")
	}
	return nil
}

func runVMFile(c *client, op string, args []string, jsonOut bool) error {
	put := op == "put" || op == "放"
	yes, rest, err := parseVMFileArgs(args, put)
	if err != nil {
		return err
	}
	var q station.VMFileRequest
	q.ID, err = vmCopyID()
	if err != nil {
		return err
	}
	if put {
		q.Path, err = folderPath(rest[0])
		if err != nil || q.Path == "" || strings.HasSuffix(rest[0], "/") {
			return errors.New("算力站文件路径无效")
		}
	}
	q.Guest, err = guestFilePath(rest[len(rest)-1], put)
	if err != nil {
		return err
	}
	q.Yes = yes
	var out station.VMFileResult
	if err = c.call("vm.files."+map[bool]string{true: "put", false: "get"}[put], q, &out); err != nil {
		return err
	}
	if err = validateVMFileResult(put, q.Guest, out); err != nil {
		return err
	}
	if jsonOut {
		return printJSON(map[string]any{"path": out.Path, "bytes": out.Bytes, "renamed": out.Renamed, "guest": q.Guest})
	}
	if put {
		_, err = fmt.Fprintf(os.Stdout, "已放到 %s\n大小 %d 字节\n", out.Path, out.Bytes)
	} else {
		_, err = fmt.Fprintf(os.Stdout, "已保存到 %s\n大小 %d 字节\n", out.Path, out.Bytes)
		if out.Renamed {
			_, err = fmt.Fprintln(os.Stdout, "已使用新的安全文件名")
		}
	}
	return err
}

func openVMPage(c *client, raw string, jsonOut bool) error {
	q := vmproto.DesktopOpen{URL: raw}
	if err := q.Validate(); err != nil {
		return errors.New("只可打开虚拟机的 http(s) 回环地址")
	}
	var out map[string]any
	if err := c.call("vm.desktop.open", q, &out); err != nil {
		return err
	}
	if jsonOut {
		return printJSON(map[string]any{"url": raw, "opened": true})
	}
	_, err := fmt.Fprintln(os.Stdout, "地址已发送到虚拟机桌面")
	return err
}
