package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"wscompute/proto"
)

// The CLI accepts decimal tokens without signs or leading zeroes.
func pcPortRequest(args []string) (proto.VMPortRequest, error) {
	if len(args) == 0 || len(args) == 1 && args[0] == "--列出" {
		return proto.VMPortRequest{Op: "list"}, nil
	}
	if len(args) > 2 || len(args) == 2 && args[1] != "--关" || len(args[0]) > 5 {
		return proto.VMPortRequest{}, errNoTurn
	}
	n, err := strconv.Atoi(args[0])
	q := proto.VMPortRequest{Op: "open", Port: n}
	if len(args) == 2 {
		q.Op = "close"
	}
	if err != nil || strconv.Itoa(n) != args[0] || !q.Valid() {
		return proto.VMPortRequest{}, errNoTurn
	}
	return q, nil
}

type pcPortFailure struct {
	code   int
	text   string
	remote string
}

func (e *pcPortFailure) Error() string { return e.text }
func portFailed(text string) error     { return &pcPortFailure{code: 1, text: text} }

type pcPortClient struct {
	slot    int
	mode    string
	others  []int
	ask     func(slot int, kind string, body any, reply any) error
	connect func(context.Context) error
	wait    func(context.Context) error
}

func (c pcPortClient) pause(ctx context.Context, d time.Duration) error {
	if c.wait != nil {
		return c.wait(ctx)
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

func (c pcPortClient) status(ctx context.Context, stream bool) (proto.PcStatus, error) {
	var st proto.PcStatus
	if ctx.Err() != nil {
		return st, ctx.Err()
	}
	if err := c.ask(c.slot, "status", struct{}{}, &st); err != nil {
		return st, err
	}
	switch {
	case !st.Online:
		return st, &pcPortFailure{code: 3, text: "本地算力站不在线（电脑没开机、没联网，或还没配对）"}
	case st.Paused:
		return st, portFailed("本地算力站已暂停")
	case !slices.Contains(st.Effective, "native"):
		return st, portFailed("③ 原生运行：" + pcTier(st, "native"))
	case stream && !st.StreamSupported:
		return st, portFailed("当前网关或算力站版本不支持虚拟机流连接")
	case stream && st.VMState != "running":
		return st, portFailed("请先在算力站设置里启动 Linux 虚拟机")
	case !stream && st.VMWebSharing != nil && !*st.VMWebSharing:
		return st, portFailed("电脑主人没有打开「允许经 VPS 访问虚拟机里的网页服务」")
	case !stream && !st.VMPortSupported:
		return st, portFailed("网关或电脑上的算力站版本过旧，请升级")
	}
	return st, nil
}

func (c pcPortClient) ensure(ctx context.Context) error {
	for i := 0; ; i++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err := c.ask(c.slot, "vm.ensure", struct{}{}, &struct{}{})
		var fail *pcPortFailure
		if i == 2 || !errors.As(err, &fail) || fail.remote != "busy" || fail.code != 1 || fail.text != "每秒请求过多，请稍后再试" {
			return err
		}
		if err = c.pause(ctx, time.Second); err != nil {
			return err
		}
	}
}

func portBooting(state string) bool {
	return state == "off" || state == "starting" || state == "configuring"
}

// vm.ensure may finish before the status notification arrives.
func (c pcPortClient) ready(ctx context.Context, st proto.PcStatus) error {
	if portBooting(st.VMState) {
		if err := c.ensure(ctx); err != nil {
			return err
		}
		if !st.StreamSupported {
			return c.ensureStream(ctx, st)
		}
		deadline := time.Now().Add(12 * time.Second)
		for i := 0; ; i++ {
			next, err := c.status(ctx, false)
			if err != nil {
				return err
			}
			st = next
			if !portBooting(st.VMState) || i >= 24 || !time.Now().Before(deadline) {
				break
			}
			if err = c.pause(ctx, time.Second/2); err != nil {
				return err
			}
		}
	}
	if st.VMState == "stopping" {
		return portFailed("Linux 虚拟机正在关机，等关机完成后再运行")
	}
	if st.VMState != "running" {
		return portFailed("Linux 虚拟机尚未就绪，请查看算力站设置里的虚拟机状态")
	}
	return c.ensureStream(ctx, st)
}

func (c pcPortClient) ensureStream(ctx context.Context, st proto.PcStatus) error {
	if st.StreamConnected {
		return nil
	}
	current, err := c.status(ctx, true)
	if err != nil || current.StreamConnected {
		return err
	}
	if c.connect == nil {
		return errNoTurn
	}
	if err = c.connect(ctx); err != nil {
		return err
	}
	deadline := time.Now().Add(70 * time.Second)
	for i := 0; i < 140 && time.Now().Before(deadline); i++ {
		current, err = c.status(ctx, true)
		if err != nil || current.StreamConnected {
			return err
		}
		if err = c.pause(ctx, time.Second/2); err != nil {
			return err
		}
	}
	return portFailed("等待虚拟机流连接超时")
}

func portResultText(q proto.VMPortRequest, ports []int) (string, error) {
	if ports == nil || len(ports) > proto.MaxVMPorts {
		return "", portFailed("算力站回复的端口清单无效")
	}
	for i, p := range ports {
		if p < 1 || p > 65535 || i > 0 && p <= ports[i-1] {
			return "", portFailed("算力站回复的端口清单无效")
		}
	}
	switch q.Op {
	case "open":
		if !slices.Contains(ports, q.Port) {
			return "", portFailed("算力站未确认开启端口，请用 pc port 查看")
		}
		return fmt.Sprintf("已开启 TCP 转发 127.0.0.1:%d。HTTP 服务可在隔离区访问 http://127.0.0.1:%d/", q.Port, q.Port), nil
	case "close":
		if slices.Contains(ports, q.Port) {
			return "", portFailed("算力站未确认关闭端口，请用 pc port 查看")
		}
		return fmt.Sprintf("端口 %d 的转发已关闭", q.Port), nil
	}
	if len(ports) == 0 {
		return "当前没有已登记的虚拟机端口", nil
	}
	lines := make([]string, len(ports))
	for i, p := range ports {
		lines[i] = "127.0.0.1:" + strconv.Itoa(p)
	}
	return strings.Join(lines, "\n"), nil
}

// Probe other stations before booting this one. Never repeat a port
// operation after an ambiguous loss of the reply.
func (c pcPortClient) run(ctx context.Context, q proto.VMPortRequest) (row, error) {
	if !q.Valid() || c.ask == nil || ctx.Err() != nil {
		return nil, errNoTurn
	}
	result := row{"exit_code": 0, "stdout": ""}
	failed := func(err error) (row, error) {
		var f *pcPortFailure
		if !errors.As(err, &f) {
			return nil, err
		}
		result["exit_code"], result["stderr"] = f.code, f.text
		return result, nil
	}
	if q.Op == "open" {
		for _, n := range c.others {
			if n == c.slot {
				continue
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			var reply proto.VMPortReply
			if err := c.ask(n, "port", proto.VMPortRequest{Op: "list"}, &reply); err != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				continue
			}
			if slices.Contains(reply.Ports, q.Port) {
				hint := fmt.Sprintf("pc 用 %d 后 pc port %d --关", n, q.Port)
				if c.mode == "multi" {
					hint = fmt.Sprintf("pc --站 %d port %d --关", n, q.Port)
				}
				result["owner"] = n
				return failed(portFailed(fmt.Sprintf("端口 %d 已被 %d 号算力站占用：换一个端口，或先关掉那边的（%s）", q.Port, n, hint)))
			}
		}
	}

	st, err := c.status(ctx, false)
	if err != nil {
		return failed(err)
	}
	if q.Op == "open" {
		if err = c.ready(ctx, st); err != nil {
			return failed(err)
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	var reply proto.VMPortReply
	if err = c.ask(c.slot, "port", q, &reply); err != nil {
		return failed(err)
	}
	text, err := portResultText(q, reply.Ports)
	if err != nil {
		return failed(err)
	}
	result["stdout"], result["ports"] = text, reply.Ports
	return result, nil
}
