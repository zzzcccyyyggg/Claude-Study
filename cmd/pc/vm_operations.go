package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"time"

	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmproto"
)

const vmUsage = "用法：pc vm connect | pc vm stop | pc vm 打开 网址 | pc vm 放 [--yes] 素材/文件 虚拟机路径 | pc vm 取 [--yes] 虚拟机文件"
const vmPageUsage = "用法：pc vm 打开 http(s)://127.0.0.1[:端口][/路径]（也可用 localhost 或 [::1]）"

type vmPlan struct {
	op   string
	file station.VMFileRequest
	page vmproto.DesktopOpen
}

func parseVMPlan(args []string) (vmPlan, error) {
	var p vmPlan
	if len(args) == 0 {
		return p, errors.New(vmUsage)
	}
	p.op = args[0]
	switch p.op {
	case "取", "get", "放", "put":
		var err error
		p.file, err = prepareVMFile(p.op, args[1:])
		return p, err
	case "打开", "open", "开":
		if len(args) != 2 {
			return p, errors.New(vmPageUsage)
		}
		p.page.URL = args[1]
		if p.page.Validate() != nil || !strings.HasPrefix(p.page.URL, "http://") && !strings.HasPrefix(p.page.URL, "https://") {
			return p, errors.New(vmPageUsage)
		}
	case "stop", "ensure", "connect":
		if len(args) != 1 {
			return p, errors.New(vmUsage)
		}
	default:
		return p, errors.New(vmUsage)
	}
	return p, nil
}

// Only the fields that authorize an operation are read here. The status
// envelope can carry additional, unrelated station telemetry.
func vmAdmissionStatus(raw []byte) (proto.PcStatus, error) {
	var st proto.PcStatus
	bad := errors.New("算力站状态回复无效")
	var envelope map[string]json.RawMessage
	if json.Unmarshal(raw, &envelope) != nil || envelope == nil || len(envelope) > 128 {
		return st, bad
	}
	names := make([]string, 0, len(envelope))
	for name := range envelope {
		names = append(names, name)
	}
	fields, ok := exactPCFields(raw, names...)
	if !ok {
		return st, bad
	}
	targets := map[string]any{
		"online": &st.Online, "paused": &st.Paused, "effective": &st.Effective,
		"station": &st.Station, "server": &st.Server, "set": &st.Set, "vm_state": &st.VMState,
		"vm_files_supported": &st.VMFilesSupported, "vm_desktop_open_supported": &st.VMDesktopOpenSupported,
		"vm_port_supported": &st.VMPortSupported, "vm_web_sharing": &st.VMWebSharing,
		"vm_toolchain_supported": &st.VMToolchainSupported, "vm_sync_supported": &st.VMSyncSupported,
		"stream_supported": &st.StreamSupported, "stream_connected": &st.StreamConnected,
	}
	for key := range fields {
		if canonical := strings.ToLower(key); canonical != key && targets[canonical] != nil {
			return proto.PcStatus{}, bad
		}
	}
	for key, target := range targets {
		// Older stations may omit the optional sharing preference or send
		// null. Only the literal boolean false records an explicit denial.
		if v, exists := fields[key]; exists && (string(v) == "null" && key != "vm_web_sharing" || json.Unmarshal(v, target) != nil) {
			return proto.PcStatus{}, bad
		}
	}
	return st, nil
}

func (p vmPlan) check(c *client) error {
	var raw json.RawMessage
	if err := c.commandCall("status", struct{}{}, &raw, "pc ls"); err != nil {
		return err
	}
	st, err := vmAdmissionStatus(raw)
	if err != nil {
		return err
	}
	switch {
	case !st.Online:
		return &remoteError{Code: "offline", Msg: "本地算力站不在线（电脑没开机、没联网，或还没配对）"}
	case st.Paused:
		return errors.New("本地算力站已暂停")
	case !contains(st.Effective, "native"):
		return errors.New("③ 原生运行：" + statusTier(st, "native"))
	}
	desktop := p.page.URL != ""
	if desktop && !st.VMDesktopOpenSupported || !desktop && !st.VMFilesSupported {
		return errors.New("网关或电脑上的算力站版本过旧，请升级")
	}
	if st.VMState == "running" {
		return nil
	}
	if desktop {
		return errors.New("虚拟机没有开机：请电脑主人在设置页面的「Linux 虚拟机」卡片点「开机」，开好后点「打开桌面」")
	}
	switch st.VMState {
	case "off", "starting", "configuring":
		return vmNativeCommand(context.Background(), c, "vm.ensure", struct{}{}, 255*time.Second)
	case "stopping":
		return errors.New("Linux 虚拟机正在关机，等关机完成后再运行")
	default:
		return errors.New("Linux 虚拟机尚未就绪，请查看算力站设置里的虚拟机状态")
	}
}

func vmNativeCommand(ctx context.Context, c *client, kind string, q any, timeout time.Duration) error {
	var ack map[string]any
	if err := nativeRequest(ctx, c, kind, q, &ack, timeout, nil); err != nil {
		return commandError(err, "pc ls")
	}
	if ack == nil {
		return errors.New("本地算力站回复不对，稍后再试")
	}
	return nil
}

// The data request occupies its control connection until completion.
// An explicit interrupt therefore uses a second connection, pinned to
// the exact station and request ID that were selected before the copy.
func cancelVMCopy(route stationRoute, id string) string {
	const uncertain = "连接已断开，取消未确认，请核对目标文件"
	c, err := route.dial(route.path(route.target))
	if err != nil {
		return uncertain
	}
	defer c.close()
	var raw json.RawMessage
	q := map[string]string{"id": id}
	if err := nativeRequest(context.Background(), c, "vm.files.cancel", q, &raw, 45*time.Second, nil); err != nil {
		return uncertain
	}
	fields, ok := exactPCFields(raw, "found")
	if !ok {
		return uncertain
	}
	switch string(fields["found"]) {
	case "true":
		return "已请求取消复制"
	case "false":
		return "任务已结束或尚未启动，请核对目标文件"
	default:
		return uncertain
	}
}

func (p vmPlan) copy(ctx context.Context, c *client, route stationRoute, jsonOut bool) error {
	if ctx.Err() != nil {
		return reportedExit(130)
	}
	put := p.file.Path != ""
	kind := "vm.files.get"
	if put {
		kind = "vm.files.put"
	}
	type result struct {
		body json.RawMessage
		err  error
	}
	done := make(chan result, 1)
	go func() {
		var r result
		r.err = nativeRequest(ctx, c, kind, p.file, &r.body, 31*time.Minute, nil)
		done <- r
	}()
	var r result
	select {
	case r = <-done:
		if ctx.Err() != nil && errors.Is(r.err, context.Canceled) {
			return reportedExit(130)
		}
	case <-ctx.Done():
		message := cancelVMCopy(route, p.file.ID)
		c.close()
		<-done
		fmt.Fprintln(os.Stderr, message)
		return reportedExit(130)
	}
	if r.err != nil {
		return commandError(r.err, "pc ls")
	}
	out, err := decodeVMFileResult(r.body)
	if err != nil {
		return err
	}
	return reportVMFile(put, p.file, out, jsonOut)
}

func (p vmPlan) run(c *client, route stationRoute, jsonOut bool) error {
	switch p.op {
	case "ensure", "stop":
		out, err := requestVMPower(c, p.op)
		if err != nil {
			return commandError(err, "pc ls")
		}
		if jsonOut {
			return printJSON(out)
		}
		if p.op == "stop" {
			_, err = fmt.Fprintln(os.Stdout, "Linux 虚拟机已关机")
		} else {
			_, err = fmt.Fprintln(os.Stdout, "Linux 虚拟机启动请求已发送")
		}
		return err
	}
	if err := p.check(c); err != nil {
		return err
	}
	if p.page.URL != "" {
		return openVMPage(c, p.page.URL, jsonOut)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return p.copy(ctx, c, route, jsonOut)
}
