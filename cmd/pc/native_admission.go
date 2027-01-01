package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"time"

	"wscompute/proto"
)

var errNativeReply = errors.New("本地算力站回复不对，稍后再试")

func nativeObject(raw json.RawMessage) bool {
	b := bytes.TrimSpace(raw)
	return len(b) != 0 && b[0] == '{'
}

func (r stationRoute) nativeSelection(c *client) error {
	if r.target < 1 || r.target > 3 || c.route == "" || c.route != r.path(r.target) {
		return errors.New("原生请求的算力站不一致")
	}
	if r.published {
		return r.checkVMSelection(r.target)
	}
	return nil
}

func (r stationRoute) nativeStatus(c *client, supports func(proto.PcStatus) bool) (proto.PcStatus, error) {
	var raw json.RawMessage
	if err := c.commandCall("status", struct{}{}, &raw, "pc ls"); err != nil {
		return proto.PcStatus{}, err
	}
	if !nativeObject(raw) {
		return proto.PcStatus{}, errNativeReply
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
	case !supports(st):
		return st, errors.New("网关或电脑上的算力站版本过旧，请升级")
	}
	return st, nil
}

// Sync and toolchain list/rm need only an acknowledged boot. Requests
// needing a stream must additionally see it ready on the same station.
func (r stationRoute) readyForNative(c *client, supports func(proto.PcStatus) bool, needsStream bool, clock portClock) error {
	st, err := r.nativeStatus(c, supports)
	if err != nil {
		return err
	}
	if needsStream && !st.StreamSupported {
		return errors.New("当前网关或算力站版本不支持虚拟机流连接")
	}
	if portBooting(st.VMState) {
		if err := r.nativeSelection(c); err != nil {
			return err
		}
		var ack json.RawMessage
		if err := nativeRequest(context.Background(), c, "vm.ensure", struct{}{}, &ack, 255*time.Second, clock.sleep); err != nil {
			return commandError(err, "pc ls")
		}
		if !nativeObject(ack) {
			return errNativeReply
		}
		if !needsStream {
			return nil
		}
		deadline := clock.now().Add(12 * time.Second)
		for {
			st, err = r.nativeStatus(c, supports)
			if err != nil {
				return err
			}
			if !st.StreamSupported || !portBooting(st.VMState) || !clock.now().Before(deadline) {
				break
			}
			clock.sleep(500 * time.Millisecond)
		}
	}
	if needsStream && st.StreamSupported && st.VMState == "running" && !st.StreamConnected {
		st, err = r.nativeStatus(c, supports)
		if err != nil {
			return err
		}
	}
	switch {
	case st.VMState == "stopping":
		return errors.New("Linux 虚拟机正在关机，等关机完成后再运行")
	case st.VMState != "running":
		return errors.New("Linux 虚拟机尚未就绪，请查看算力站设置里的虚拟机状态")
	case needsStream && !st.StreamSupported:
		return errors.New("当前网关或算力站版本不支持虚拟机流连接")
	case needsStream && !st.StreamConnected:
		return errPortNotReady
	}
	return nil
}
