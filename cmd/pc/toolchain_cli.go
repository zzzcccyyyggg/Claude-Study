package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"

	"wscompute/proto"
	"wscompute/vmproto"
)

const toolchainTask = "虚拟机工具链"

func toolchainUsage() error {
	pins, err := vmproto.ClientCatalog()
	if err != nil {
		return err
	}
	ids := make([]string, len(pins))
	for i, pin := range pins {
		ids[i] = pin.ID
	}
	return errors.New("用法：pc toolchain list | pc toolchain add 工具@版本 | pc toolchain rm 工具@版本 | " +
		"pc toolchain apt 包名…（1 至 32 个） | pc toolchain apt --组 基础|浏览器\n可选工具：" + strings.Join(ids, "、"))
}

func toolRequest(args []string) (vmproto.ToolchainRequest, error) {
	if len(args) == 0 {
		return vmproto.ToolchainRequest{}, toolchainUsage()
	}
	q := vmproto.ToolchainRequest{Op: args[0]}
	switch {
	case q.Op == "list" && len(args) == 1:
	case q.Op == "rm" && len(args) == 2:
		q.Tool = args[1]
	case q.Op == "add" && len(args) == 2:
		pins, err := vmproto.ClientCatalog()
		if err != nil {
			return q, err
		}
		for _, p := range pins {
			if p.ID == args[1] {
				q.Tool, q.SHA256 = p.ID, p.SHA256
				break
			}
		}
	case q.Op == "apt" && len(args) >= 2 && len(args) <= 33:
		if len(args) == 3 && args[1] == "--组" {
			switch args[2] {
			case "基础":
				q.Packages = strings.Fields("jq rsync bc wget zstd sqlite3 openssh-client cmake netcat-openbsd strace lsof htop")
			case "浏览器":
				q.Packages = []string{"chromium"}
			default:
				return vmproto.ToolchainRequest{}, toolchainUsage()
			}
		} else {
			q.Packages = append([]string(nil), args[1:]...)
		}
	default:
		return vmproto.ToolchainRequest{}, toolchainUsage()
	}
	if err := q.ValidateClient(); err != nil {
		return vmproto.ToolchainRequest{}, toolchainUsage()
	}
	return q, nil
}

func toolchainReceipt(raw json.RawMessage) (proto.ActiveJob, string, error) {
	var job struct {
		proto.ActiveJob
		Step    string `json:"step"`
		Message string `json:"message"`
	}
	if !nativeObject(raw) {
		return proto.ActiveJob{}, "", errNativeReply
	}
	if _, ok := exactPCFields(raw, "id", "state", "task", "step", "message"); !ok || json.Unmarshal(raw, &job) != nil {
		return proto.ActiveJob{}, "", errors.New("算力站返回的任务编号或状态不对")
	}
	line, err := jobLine(job.ActiveJob, job.Step, job.Message)
	if err != nil {
		return proto.ActiveJob{}, "", err
	}
	if job.Task != toolchainTask || !strings.HasPrefix(job.ID, "vm-") || len(job.ID) == 3 || (vmproto.ExecRead{ID: job.ID}).Validate() != nil {
		return proto.ActiveJob{}, "", errors.New("算力站回复的虚拟机任务不对")
	}
	return job.ActiveJob, line, nil
}

func runPCToolchain(r stationRoute, args []string, jsonOut bool) error {
	q, err := toolRequest(args)
	if err != nil {
		return err
	}
	if r.published {
		if err := r.checkVMSelection(r.target); err != nil {
			return err
		}
	}
	path := r.path(r.target)
	c, err := r.dial(path)
	if err != nil {
		if pcConnectionLost(err) {
			return r.portOffline()
		}
		return err
	}
	defer c.close()
	if c.route != path {
		return errors.New("工具链请求的算力站不一致")
	}
	clock := currentPortClock
	supported := func(st proto.PcStatus) bool { return st.VMToolchainSupported }
	if err := r.readyForNative(c, supported, q.Op == "add" || q.Op == "apt", clock); err != nil {
		return err
	}
	if r.published {
		if err := r.checkVMSelection(r.target); err != nil {
			return err
		}
	}
	// The job submission is a single ask, even on an explicit rate limit.
	var raw json.RawMessage
	if err := c.commandCall("toolchain", q, &raw, "pc ls"); err != nil {
		return err
	}
	job, line, err := toolchainReceipt(raw)
	if err != nil {
		return err
	}
	if !jsonOut {
		if _, err := fmt.Fprintln(os.Stderr, line); err != nil {
			return err
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return waitToolchain(ctx, c, job, jsonOut, clock)
}
