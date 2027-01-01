package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"wscompute/proto"
)

const vmStreamReady = "Linux 虚拟机的隔离区流连接已就绪"

var errVMLinkRoute = errors.New("流连接请求的算力站不一致")
var errVMLinkOffline = errors.New("本地算力站不在线（电脑没开机、没联网，或还没配对）")

// Inventory rows are descriptive only. Sockets always come from the
// installed route, and a quick status can never start an agent.
func (r stationRoute) otherVMTargets() []int {
	if r.explicit || r.pinned || !r.published || !r.canProbe || r.base != defaultGate || r.probe == nil {
		return nil
	}
	var targets []int
	for _, s := range r.Stations {
		if s.Slot == r.target || !s.searchable(time.Now()) {
			continue
		}
		if r.vmCandidate(s.Slot) {
			targets = append(targets, s.Slot)
		}
	}
	return targets
}

func (r stationRoute) vmCandidate(slot int) bool {
	name := r.path(slot)
	if !validVMConnectSocket(name) {
		return false
	}
	deadline := time.Now().Add(2 * time.Second)
	c, err := r.probe(name)
	if err != nil {
		return false
	}
	defer c.close()
	var raw json.RawMessage
	if c.route != name || c.conn.SetDeadline(deadline) != nil || c.call("status", nil, &raw) != nil {
		return false
	}
	st, err := vmAdmissionStatus(raw)
	return err == nil && st.Online && st.StreamSupported && contains(st.Effective, "native")
}

func vmStatusFor(dial stationDial, socket string) (bool, error) {
	if !validVMConnectSocket(socket) {
		return false, errVMConnectSocket
	}
	c, err := dial(socket)
	if err != nil {
		return false, errVMLinkOffline
	}
	defer c.close()
	if c.route != socket {
		return false, errVMLinkRoute
	}
	var raw json.RawMessage
	if err = c.commandCall("status", struct{}{}, &raw, "pc ls"); err != nil {
		return false, err
	}
	st, err := vmAdmissionStatus(raw)
	if err != nil {
		return false, err
	}
	return validateVMConnectStatus(st)
}

func (r stationRoute) linkError(slot int, err error) error {
	var agent *vmAgentFailure
	switch {
	case errors.Is(err, errVMLinkOffline):
		if r.paired > 1 {
			return &remoteError{Code: "offline", Msg: r.name(slot) + "不在线（电脑没开机、没联网，或主人断开了；pc 站 看别的台）"}
		}
		return &remoteError{Code: "offline", Msg: errVMLinkOffline.Error()}
	case errors.As(err, &agent):
		return errors.New("pc-agent 未能连接到本工作区的算力站网关")
	case errors.Is(err, errVMLaunch) && !errors.Is(err, errVMConnectRoot) && !errors.Is(err, errVMConnectSocket):
		return errors.New("无法启动 pc-agent，请检查服务器上的算力站安装")
	}
	return err
}

func (r stationRoute) checkVMSelection(slot int) error {
	s := r.row(slot)
	if !s.Paired {
		return unpaired(slot)
	}
	if !s.searchable(time.Now()) {
		date := ""
		if s.Expires != nil && len(*s.Expires) >= 10 {
			date = (*s.Expires)[:10]
		}
		return &remoteError{Code: "offline", Msg: fmt.Sprintf("%s已到期（%s），请联系管理员续期", r.name(slot), date)}
	}
	return nil
}

func (r stationRoute) runVMConnect(deps vmConnectDeps) error {
	if !validVMConnectSocket(r.path(r.target)) {
		return errVMConnectSocket
	}
	if r.published && !r.pinned {
		if err := r.checkVMSelection(r.target); err != nil {
			return err
		}
	}
	targets := append([]int{r.target}, r.otherVMTargets()...)
	success, first := false, 0
	for _, slot := range targets {
		// A preceding station may have spent up to 70 seconds waiting.
		var err error
		if r.published && !r.pinned {
			err = r.checkVMSelection(slot)
		}
		if err == nil {
			err = r.linkError(slot, waitVMConnect(r.path(slot), deps))
		}
		if len(targets) == 1 {
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(os.Stdout, vmStreamReady)
			return err
		}
		if err != nil {
			if first == 0 {
				first = pcExitCode(err)
			}
			if _, writeErr := fmt.Fprintf(os.Stderr, "%s：%s\n", r.name(slot), err); writeErr != nil {
				return writeErr
			}
			continue
		}
		if _, writeErr := fmt.Fprintf(os.Stdout, "%s：%s\n", r.name(slot), vmStreamReady); writeErr != nil {
			return writeErr
		}
		success = true
	}
	if !success {
		return reportedExit(first)
	}
	return nil
}

func validateVMConnectStatus(st proto.PcStatus) (bool, error) {
	switch {
	case !st.Online:
		return false, errVMLinkOffline
	case st.Paused:
		return false, errors.New("本地算力站已暂停")
	case !contains(st.Effective, "native"):
		return false, errors.New("③ 原生运行：" + statusTier(st, "native"))
	case !st.StreamSupported:
		return false, errors.New("当前网关或算力站版本不支持虚拟机流连接")
	}
	switch st.VMState {
	case "running", "off", "error", "starting", "configuring":
		return st.StreamConnected, nil
	default:
		return false, errors.New("请先在算力站设置里启动 Linux 虚拟机")
	}
}
