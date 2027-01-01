package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"wscompute/station"
	"wscompute/vmproto"
)

var (
	errVMFileUsage  = errors.New("用法：pc vm 放 [--yes] 素材/文件 虚拟机文件或目录/ | pc vm 取 [--yes] 虚拟机文件")
	errVMFileResult = errors.New("算力站回复的虚拟机文件结果不对")
)

// The VM copy operation is deliberately exposed only through the gate's
// native file protocol.  The gate and vm-agent still decide whether the
// current station, VM state, and owner are allowed to perform the copy.
func guestFilePath(raw string, put bool) (string, error) {
	guest := raw
	if !strings.HasPrefix(guest, "/") {
		guest = "/home/dev/" + guest
	}
	if _, ok := station.GuestFilePath(guest, put); !ok {
		return "", errVMFileUsage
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
	yes, flags := false, true
	var rest []string
	for _, arg := range args {
		switch {
		case flags && arg == "--":
			flags = false
		case flags && arg == "--yes":
			yes = true
		case flags && strings.HasPrefix(arg, "-") && arg != "-":
			return false, nil, errVMFileUsage
		default:
			rest = append(rest, arg)
		}
	}
	want := 1
	if put {
		want = 2
	}
	if len(rest) != want {
		return false, nil, errVMFileUsage
	}
	return yes, rest, nil
}

func prepareVMFile(op string, args []string) (station.VMFileRequest, error) {
	var q station.VMFileRequest
	put := op == "put" || op == "放"
	if !put && op != "get" && op != "取" {
		return q, errVMFileUsage
	}
	yes, rest, err := parseVMFileArgs(args, put)
	if err != nil {
		return q, err
	}
	target := rest[len(rest)-1]
	if put {
		shared := rest[0]
		if _, err = folderPath(shared); err != nil || !station.ValidSharedPath(shared) {
			return q, errVMFileUsage
		}
		q.Path = shared
		// Append literally. Cleaning the combined path could otherwise turn
		// empty or traversal components into a valid guest destination.
		if strings.HasSuffix(target, "/") {
			target += shared[strings.LastIndexByte(shared, '/')+1:]
		}
	}
	q.Guest, err = guestFilePath(target, put)
	if err != nil {
		return station.VMFileRequest{}, err
	}
	q.Yes = yes
	q.ID, err = vmCopyID()
	return q, err
}

// Direct callers already have a paired control connection. The CLI entry
// additionally checks station state before starting the copy.
func runVMFile(c *client, op string, args []string, jsonOut bool) error {
	q, err := prepareVMFile(op, args)
	if err != nil {
		return err
	}
	return (vmPlan{op: op, file: q}).copy(context.Background(), c, stationRoute{}, jsonOut)
}

func openVMPage(c *client, raw string, jsonOut bool) error {
	q := vmproto.DesktopOpen{URL: raw}
	if err := q.Validate(); err != nil {
		return errors.New("只可打开虚拟机的 http(s) 回环地址")
	}
	if err := vmNativeCommand(context.Background(), c, "vm.desktop.open", q, 45*time.Second); err != nil {
		return err
	}
	if jsonOut {
		return printJSON(map[string]any{"url": raw, "opened": true})
	}
	_, err := fmt.Fprintln(os.Stdout, "网址已送到虚拟机桌面的 Chromium")
	return err
}
