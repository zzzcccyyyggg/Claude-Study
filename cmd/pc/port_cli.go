package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"wscompute/proto"
)

var (
	errPortUsage    = errors.New("用法：pc port [--列出] | pc port 端口 [--关]（端口为 1 至 65535）")
	errPortList     = errors.New("算力站回复的端口清单无效")
	errPortRoute    = errors.New("端口请求的算力站不一致")
	errPortNotReady = errors.New("流连接尚未就绪，请先运行 pc vm connect")
)

type portClock struct {
	now   func() time.Time
	sleep func(time.Duration)
}

// Only boot polling and pre-dispatch rate limits use this clock. Station
// expiry and deadlines on the local control connection use real time.
var currentPortClock = portClock{now: time.Now, sleep: time.Sleep}

func parsePCPort(args []string) (proto.VMPortRequest, error) {
	if len(args) == 0 || len(args) == 1 && (args[0] == "--列出" || args[0] == "list") {
		return proto.VMPortRequest{Op: "list"}, nil
	}
	q := proto.VMPortRequest{Op: "open"}
	value := args[0]
	switch {
	case len(args) == 1:
	case len(args) == 2 && args[1] == "--关":
		q.Op = "close"
	case len(args) == 2 && (args[0] == "open" || args[0] == "close"):
		q.Op, value = args[0], args[1]
	default:
		return proto.VMPortRequest{}, errPortUsage
	}
	n, err := strconv.Atoi(value)
	q.Port = n
	if err != nil || strconv.Itoa(n) != value || !q.Valid() {
		return proto.VMPortRequest{}, errPortUsage
	}
	return q, nil
}

func decodePortList(raw json.RawMessage) (proto.VMPortReply, error) {
	var reply proto.VMPortReply
	if b := bytes.TrimSpace(raw); len(b) == 0 || b[0] != '{' {
		return reply, errors.New("本地算力站回复不对，稍后再试")
	}
	fields, ok := exactPCFields(raw, "ports")
	if !ok || json.Unmarshal(fields["ports"], &reply.Ports) != nil || reply.Ports == nil || len(reply.Ports) > proto.MaxVMPorts {
		return proto.VMPortReply{}, errPortList
	}
	last := 0
	for _, n := range reply.Ports {
		if n <= last || n > 65535 {
			return proto.VMPortReply{}, errPortList
		}
		last = n
	}
	return reply, nil
}

func reportPCPort(q proto.VMPortRequest, reply proto.VMPortReply, jsonOut bool) error {
	var text string
	switch q.Op {
	case "open":
		if !slices.Contains(reply.Ports, q.Port) {
			return errors.New("算力站未确认开启端口，请用 pc port 查看")
		}
		text = fmt.Sprintf("已开启 TCP 转发 127.0.0.1:%d。HTTP 服务可在隔离区访问 http://127.0.0.1:%d/", q.Port, q.Port)
	case "close":
		if slices.Contains(reply.Ports, q.Port) {
			return errors.New("算力站未确认关闭端口，请用 pc port 查看")
		}
		text = fmt.Sprintf("端口 %d 的转发已关闭", q.Port)
	case "list":
		text = "当前没有已登记的虚拟机端口"
		if len(reply.Ports) != 0 {
			lines := make([]string, len(reply.Ports))
			for i, p := range reply.Ports {
				lines[i] = "127.0.0.1:" + strconv.Itoa(p)
			}
			text = strings.Join(lines, "\n")
		}
	default:
		return errPortUsage
	}
	if jsonOut {
		return printJSON(reply)
	}
	_, err := fmt.Fprintln(os.Stdout, text)
	return err
}

func (r stationRoute) portOffline() error {
	row := r.row(r.target)
	message := "本地算力站不在线（电脑没开机、没联网，或还没配对）"
	if row.Paired && !row.searchable(time.Now()) {
		date := ""
		if row.Expires != nil {
			date = (*row.Expires)[:10]
		}
		message = fmt.Sprintf("%s已到期（%s），请联系管理员续期", r.name(r.target), date)
	} else if r.paired > 1 {
		message = r.name(r.target) + "不在线（电脑没开机、没联网，或主人断开了；pc 站 看别的台）"
	}
	return &remoteError{Code: "offline", Msg: message}
}

// Only local, validated inventory entries may be queried for an owner.
// An explicit slot selects the target, not the owner of a reservation.
// No other station is ever sent status, ensure, open or close here.
func (r stationRoute) checkPortOwner(port int) error {
	if r.pinned || r.base != defaultGate || !r.canProbe || !r.row(r.target).searchable(time.Now()) {
		return nil
	}
	for _, row := range r.Stations {
		if row.Slot == r.target || !row.searchable(time.Now()) {
			continue
		}
		path := r.path(row.Slot)
		c, err := r.dial(path)
		if err != nil {
			continue
		}
		if c.route != path {
			c.close()
			return errPortRoute
		}
		var raw json.RawMessage
		err = c.commandCall("port", proto.VMPortRequest{Op: "list"}, &raw, "pc port")
		c.close()
		if err != nil {
			// A disconnected or explicitly refusing peer has no usable list.
			// Never treat a malformed confirmation as an empty list.
			var remote *remoteError
			if errors.As(err, &remote) {
				continue
			}
			return err
		}
		out, err := decodePortList(raw)
		if err != nil {
			return err
		}
		if !slices.Contains(out.Ports, port) {
			continue
		}
		hint := fmt.Sprintf("pc 用 %d 后 pc port %d --关", row.Slot, port)
		if r.Mode == "multi" {
			hint = fmt.Sprintf("pc --站 %d port %d --关", row.Slot, port)
		}
		return fmt.Errorf("端口 %d 已被 %d 号算力站占用：换一个端口，或先关掉那边的（%s）", port, row.Slot, hint)
	}
	return nil
}

func (r stationRoute) portStatus(c *client) (proto.PcStatus, error) {
	var raw json.RawMessage
	if err := c.commandCall("status", struct{}{}, &raw, "pc ls"); err != nil {
		return proto.PcStatus{}, err
	}
	st, err := vmAdmissionStatus(raw)
	if err != nil {
		return st, err
	}
	switch {
	case !st.Online:
		return st, r.portOffline()
	case st.Paused:
		return st, errors.New("本地算力站已暂停")
	case !contains(st.Effective, "native"):
		return st, errors.New("③ 原生运行：" + statusTier(st, "native"))
	case st.VMWebSharing != nil && !*st.VMWebSharing:
		return st, errors.New("电脑主人没有打开「允许经 VPS 访问虚拟机里的网页服务」")
	case !st.VMPortSupported:
		return st, errors.New("网关或电脑上的算力站版本过旧，请升级")
	}
	return st, nil
}

func portBooting(state string) bool {
	return state == "off" || state == "starting" || state == "configuring"
}

// vm.ensure can finish before the corresponding status event arrives.
// Recheck the original control connection. Stream creation belongs to
// the separate VM connector, never to this command.
func (r stationRoute) readyForPort(c *client, st proto.PcStatus, clock portClock) error {
	if !st.StreamSupported {
		return errors.New("当前网关或算力站版本不支持虚拟机流连接")
	}
	if portBooting(st.VMState) {
		var ack map[string]any
		if err := nativeRequest(context.Background(), c, "vm.ensure", struct{}{}, &ack, 255*time.Second, clock.sleep); err != nil {
			return commandError(err, "pc ls")
		}
		if ack == nil {
			return errors.New("本地算力站回复不对，稍后再试")
		}
		deadline := clock.now().Add(12 * time.Second)
		for {
			next, err := r.portStatus(c)
			if err != nil {
				return err
			}
			st = next
			if !st.StreamSupported || !portBooting(st.VMState) || !clock.now().Before(deadline) {
				break
			}
			clock.sleep(500 * time.Millisecond)
		}
	}
	if st.StreamSupported && st.VMState == "running" && !st.StreamConnected {
		next, err := r.portStatus(c)
		if err != nil {
			return err
		}
		st = next
	}
	switch {
	case !st.StreamSupported:
		return errors.New("当前网关或算力站版本不支持虚拟机流连接")
	case st.VMState == "stopping":
		return errors.New("Linux 虚拟机正在关机，等关机完成后再运行")
	case st.VMState != "running":
		return errors.New("Linux 虚拟机尚未就绪，请查看算力站设置里的虚拟机状态")
	case !st.StreamConnected:
		return errPortNotReady
	}
	return nil
}

func runPCPort(r stationRoute, args []string, jsonOut bool) error {
	q, err := parsePCPort(args)
	if err != nil {
		return err
	}
	if r.published {
		if !r.row(r.target).Paired {
			return unpaired(r.target)
		}
		if !r.row(r.target).searchable(time.Now()) {
			return r.portOffline()
		}
	}
	if q.Op == "open" {
		if err = r.checkPortOwner(q.Port); err != nil {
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
		return errPortRoute
	}
	st, err := r.portStatus(c)
	if err != nil {
		return err
	}
	if q.Op == "open" {
		if err = r.readyForPort(c, st, currentPortClock); err != nil {
			return err
		}
	}
	if r.published && !r.row(r.target).searchable(time.Now()) {
		return r.portOffline()
	}
	// This is a single ask, not a native_request. Losing the response
	// leaves the final state unknown. Never send a second port command.
	var raw json.RawMessage
	if err = c.commandCall("port", q, &raw, "pc port"); err != nil {
		return err
	}
	reply, err := decodePortList(raw)
	if err != nil {
		return err
	}
	return reportPCPort(q, reply, jsonOut)
}
