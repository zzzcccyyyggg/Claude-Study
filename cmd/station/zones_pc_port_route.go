package main

import (
	"context"
	"errors"
	"slices"
	"time"

	"wscompute/pcagent"
	"wscompute/proto"
)

// A claim only describes a control frame on an anonymous local stream.
// The authoritative list always comes from the gateway. The simulated clock
// may reach the idle deadline before pc-agent's real-time timer does.
func (s *localSlot) resetPortStream() {
	if !s.vmEnabled || s.proxy != nil {
		return
	}
	s.portTurn, s.portTimes = "", nil
	s.gateway.CloseLocalPortStream()
}

func (s *localSlot) expireVMPorts(now time.Time) {
	for n, at := range s.portTimes {
		if now.Sub(at) < pcagent.PortIdleTimeout {
			continue
		}
		var reply proto.VMPortReply
		if s.call(new(labTask), "port", proto.VMPortRequest{Op: "close", Port: n}, &reply) != nil || slices.Contains(reply.Ports, n) {
			s.resetPortStream()
			return
		}
		delete(s.portTimes, n)
	}
	if len(s.portTimes) == 0 {
		s.portTurn = ""
	}
}

func (s *localSlot) rememberVMPorts(now time.Time, id string, q proto.VMPortRequest, ports []int) {
	for n := range s.portTimes {
		if !slices.Contains(ports, n) {
			delete(s.portTimes, n)
		}
	}
	if q.Op == "open" {
		if s.portTimes == nil {
			s.portTimes = make(map[int]time.Time)
		}
		if _, ok := s.portTimes[q.Port]; !ok {
			s.portTimes[q.Port] = now
		}
		s.portTurn = id
	}
	if len(s.portTimes) == 0 {
		s.portTurn = ""
	}
}

func pcPortCall(s *localSlot, t *labTask, kind string, body, reply any) error {
	err := s.callPC(t, kind, body, reply, true)
	if err == nil {
		return nil
	}
	if errors.Is(err, errPCRate) {
		return &pcPortFailure{code: 1, text: "每秒请求过多，请稍后再试", remote: "busy"}
	}
	// Only fixed gate diagnostics may enter the assistant response.
	switch err.Error() {
	case "port_limit 最多登记 8 个端口":
		return portFailed("最多登记 8 个端口")
	case "port_busy 端口已经占用":
		return portFailed("端口已经占用")
	case "timeout 登记超时":
		return portFailed("登记超时")
	case "offline 流连接尚未就绪":
		return &pcPortFailure{code: 3, text: "流连接尚未就绪"}
	}
	if s.disconnected() {
		hint := "pc ls"
		if kind == "port" {
			hint = "pc port"
		}
		return &pcPortFailure{code: 3, text: "本地算力站断开了（这一步不知道做完没有，连上以后用 " + hint + " 看一下）"}
	}
	return errNoTurn
}

func (z *zoneSession) pcPortTurn(ctx context.Context, id string) *zoneTurn {
	// The assistant has already proved its live handle. Do not demand a
	// file transfer grant for a pure text command with no attachment.
	t := z.turns[id]
	if !z.ingressReady() || !z.vmEnabled || z.replaying || z.history != nil || z.store != nil || ctx.Err() != nil ||
		t == nil || !t.managed() || !z.canInspect(t) || t.manualBackend || !t.canCompute || t.guest != nil ||
		t.job != nil || t.upload != nil || t.stationJobID != "" || t.stationAnswer != "" || t.output != nil || t.decision != nil {
		return nil
	}
	return t
}

func (z *zoneSession) pcPort(ctx context.Context, q zoneInput) (row, error) {
	req, err := pcPortRequest(q.Params)
	if err != nil {
		return nil, err
	}
	t := z.pcPortTurn(ctx, q.ID)
	if t == nil {
		return nil, errNoTurn
	}
	selected, err := z.manager.SelectStation(t.work, q.Slot)
	if err != nil {
		return nil, errNoTurn
	}
	n := selected.Slot
	cfg, err := z.manager.ComputeStatus(t.work)
	if err != nil || !slices.Contains(cfg.Set, "native") {
		return nil, errNoTurn
	}
	if selected.Ready() {
		authorized, e := z.manager.RouteVMFiles(z.comm, t.work, n)
		if e != nil || authorized.Slot != n {
			return nil, errNoTurn
		}
	}
	view, err := z.manager.LocaleStatus(t.work)
	if err != nil {
		return nil, errNoTurn
	}
	region := proto.WorkspaceRegion{Timezone: view.Identity.Timezone, Locale: view.Identity.Locale}
	run, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	c := pcPortClient{slot: n, mode: cfg.Mode}
	for _, item := range cfg.Stations {
		if item.Paired && item.Slot != n {
			c.others = append(c.others, item.Slot)
		}
	}
	task := &labTask{Trace: []string{}}
	probes := []int{}
	var target *localSlot
	c.ask = func(slot int, kind string, body any, reply any) error {
		if run.Err() != nil {
			return run.Err()
		}
		if slot != n {
			probes = append(probes, slot)
			s := z.slots[slot]
			// A cold station has no live reservations. Never create a second
			// station, guest, or connection for an ownership probe.
			if s == nil || !s.vmEnabled || s.proxy != nil || s.disconnected() {
				return errNoTurn
			}
			return pcPortCall(s, new(labTask), kind, body, reply)
		}
		if !selected.Ready() {
			task.Trace = append(task.Trace, kind)
			if selected.Expired || !selected.Online {
				v, e := z.pcInspection(zoneInput{Op: "pc-status", Slot: q.Slot})
				if e != nil || v["exit_code"] != 3 {
					return errNoTurn
				}
				return &pcPortFailure{code: 3, text: v["stdout"].(string)}
			}
			return portFailed("本地算力站已暂停")
		}
		if target == nil {
			s, e := z.prepareStation(run, n, region)
			if e != nil || !s.vmEnabled || s.proxy != nil {
				return errNoTurn
			}
			target = s
		}
		return pcPortCall(target, task, kind, body, reply)
	}
	c.connect = func(ctx context.Context) error {
		task.Trace = append(task.Trace, "stream")
		if err := target.gateway.OpenLocalPortStream(ctx); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return portFailed("pc-agent 未能连接到本工作区的算力站网关")
		}
		target.portTimes, target.portTurn = nil, ""
		return nil
	}
	out, err := c.run(run, req)
	if err != nil {
		return nil, err
	}
	out["action"], out["work"], out["slot"], out["id"] = q.Op, t.work, n, t.id
	out["fixture"], out["request"], out["requests"], out["probes"] = true, req, task.Trace, probes
	if target != nil {
		st := target.gateway.LocalStatus()
		out["state"], out["stream_connected"] = st.VMState, st.StreamConnected
		if ports, ok := out["ports"].([]int); ok {
			target.rememberVMPorts(z.now, t.id, req, ports)
		}
		z.captureStation(t.work, n, &st)
	}
	return out, nil
}

// The PC control process belongs to the workspace, not the chat window.
func (z *zoneSession) closeVMPorts(work string) {
	for _, r := range z.routes {
		if r.work == work {
			for _, s := range r.slots {
				s.resetPortStream()
			}
		}
	}
}
