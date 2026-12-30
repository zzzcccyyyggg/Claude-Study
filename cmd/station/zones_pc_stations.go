package main

import (
	"fmt"
	"strings"

	"wscompute/gate"
	"wscompute/proto"
	"wscompute/workspace"
)

// Keep the listing separate from the manager's inventory. Empty slots have
// no published label and a saved preference can outlive a pairing.
type pcStation struct {
	Slot    int     `json:"slot"`
	Paired  bool    `json:"paired"`
	Label   string  `json:"label"`
	Expires *string `json:"expires"`
	Expired bool    `json:"expired"`
	Online  bool    `json:"online"`
	Paused  bool    `json:"paused"`
	Current bool    `json:"current"`
}

type pcInventory struct {
	Mode     string      `json:"mode"`
	Max      int         `json:"max"`
	Current  int         `json:"current"`
	Stations []pcStation `json:"stations"`
	paired   int
	host     workspace.ComputeStatus
	observed [4]workspace.ComputeSlot
	live     [4]*proto.PcStatus
	local    [4]*workspace.DesktopStation
}

func (z *zoneSession) pcInventory(q zoneInput) (*pcInventory, error) {
	if z.replaying || z.manager.Authorize(z.comm, z.work) != nil {
		return nil, errNoTurn
	}
	host, err := z.manager.ComputeStatus(z.work)
	if err != nil {
		return nil, err
	}
	p := &pcInventory{Mode: host.Mode, Max: max(1, host.MaxStations), Current: 1, host: host}
	if cur, e := z.manager.SelectStation(z.work, 0); e == nil {
		p.Current = cur.Slot
	}
	target := q.Slot
	if target == 0 {
		target = p.Current
	}
	if q.Op == "pc-status" && q.Slot != 0 {
		if _, err := z.manager.SelectStation(z.work, target); err != nil {
			return nil, errNoTurn
		}
	}
	count := p.Max
	for _, v := range host.Stations {
		if v.Paired {
			count = max(count, v.Slot)
			p.paired++
		}
	}
	p.Stations = make([]pcStation, count)
	for i := range p.Stations {
		p.Stations[i] = pcStation{Slot: i + 1, Current: i+1 == p.Current}
	}
	// Import only the typed observation. It must not grant a new slot or
	// replace the host's tier policy, label, expiry, or default selection.
	report, e := z.stationReport(z.work, nil)
	if e != nil {
		return nil, e
	}
	for _, v := range report.Stations {
		if v.Paired {
			p.observed[v.Slot] = v
		}
	}
	for _, v := range host.Stations {
		if !v.Paired {
			continue
		}
		r := &p.Stations[v.Slot-1]
		r.Paired, r.Label, r.Expires, r.Expired = true, v.Label, v.Expires, v.Expired
		obs := p.observed[v.Slot]
		if d, e := z.manager.DesktopStation(z.work, v.Slot); e == nil && d.Configured {
			p.local[v.Slot] = &d
		}
		r.Online = v.Online && (!z.legacyStationPolicy || !v.Expired) && obs.Online
		r.Paused = r.Online && (v.Paused || obs.Paused)
		// A listing asks every existing gateway, but a status read probes
		// only the selected slot. Reuse that observation for the reply.
		probe := q.Op == "pc-stations" || v.Slot == target && (q.Op == "pc-status" || target != p.Current)
		if s := z.slots[v.Slot]; probe && s != nil && v.Online && !v.Expired {
			live := s.liveStatus()
			p.live[v.Slot] = &live
			r.Online = live.Online
			r.Paused = r.Online && (v.Paused || live.Paused)
		}
	}
	return p, nil
}

func (s pcStation) name() string {
	name := fmt.Sprintf("%d 号算力站", s.Slot)
	if s.Label != "" {
		name += "（" + s.Label + "）"
	}
	return name
}

func (p *pcInventory) useText(n int) string {
	s := p.Stations[n-1]
	if n == p.Current {
		return "现在用的就是" + s.name()
	}
	msg := fmt.Sprintf("已切换到%s，之后的命令都发给它；%d 号照常在线，切回来用 pc 用 %d。", s.name(), p.Current, p.Current)
	if !s.Online {
		msg += fmt.Sprintf("\n提醒：%d 号现在不在线（电脑没开机、没联网，或主人断开了）", n)
	}
	return msg
}

func (p *pcInventory) listText() string {
	mode := "单算力站模式：同一时间只用一台"
	if p.Mode == "multi" {
		mode = "多算力站模式：可以用 pc --站 N 指定，几台同时干活"
	}
	lines := []string{fmt.Sprintf("本地算力站（%s；这一套最多 %d 台）", mode, p.Max)}
	for _, s := range p.Stations {
		line := fmt.Sprintf("  %d 号  ", s.Slot)
		if !s.Paired {
			lines = append(lines, line+"（没有配对的电脑）")
			continue
		}
		if s.Label != "" {
			line += s.Label + "  "
		}
		switch {
		case s.Expired:
			line += "已到期，请联系管理员续期"
		case !s.Online:
			line += "不在线"
		case s.Paused:
			line += "在线（已暂停）"
		default:
			line += "在线"
		}
		if !s.Expired && s.Expires != nil {
			line += "  到期 " + (*s.Expires)[:10]
		}
		if s.Current {
			line += "  ← 当前"
		}
		lines = append(lines, line)
	}
	if p.paired > 1 {
		lines = append(lines, "切换：pc 用 编号。切换后别的照常在线，切回来不用重新配置。")
	}
	return strings.Join(lines, "\n")
}

func (p *pcInventory) heading(s pcStation) string {
	if p.paired < 2 {
		return ""
	}
	if !s.Current {
		return fmt.Sprintf("这一条发给：%s（当前用的还是 %d 号；pc 站 看全部）\n", s.name(), p.Current)
	}
	var other []string
	for _, r := range p.Stations {
		if r.Paired && !r.Current {
			other = append(other, fmt.Sprintf("%d 号", r.Slot))
		}
	}
	return fmt.Sprintf("当前：%s（另有 %s 已配对；pc 站 看全部，pc 用 编号 切换）\n", s.name(), strings.Join(other, "、"))
}

func pcReply(action, work string, slot, code int, stdout string) row {
	return row{"action": action, "work": work, "slot": slot, "exit_code": code, "stdout": stdout}
}

// The query never creates a worker. Use an existing gateway's live report
// when available and the validated workspace observation on a cold start.
func (p *pcInventory) status(s pcStation) proto.PcStatus {
	v := p.observed[s.Slot]
	station := proto.StationStatus{Version: v.Version, Tiers: p.host.Server, Paused: s.Paused, Workload: v.Workload,
		VMDesktopConnected: v.VMDesktopConnected, VMWebSharing: v.VMWebSharing}
	if v.Queue != nil {
		station.Queue = int(*v.Queue)
	}
	if v.UsedMB != nil {
		station.UsedMB = *v.UsedMB
	}
	if v.LimitMB != nil {
		station.LimitMB = *v.LimitMB
	}
	live := p.live[s.Slot]
	if live != nil {
		station = proto.StationStatus{Version: live.Version, Tiers: live.Station, Paused: s.Paused || live.Paused,
			VMState: live.VMState, VMWebSharing: live.VMWebSharing, VMDesktopConnected: live.VMDesktopConnected,
			Queue: live.Queue, UsedMB: live.UsedMB, LimitMB: live.LimitMB, Workload: live.Workload, UpdateTarget: live.UpdateTarget}
	}
	if d := p.local[s.Slot]; d != nil && live == nil {
		station.Tiers = d.Status.Mine
		station.LimitMB = int64(d.Settings.FolderGB) * 1024
		if station.Workload == nil {
			station.Workload = &proto.Workload{Running: []proto.ActiveJob{}}
		}
		w := *station.Workload
		w.MaxJobs, w.CPUPercent, w.MemoryMB = d.Settings.MaxJobs, d.Settings.CPUPercent, d.Settings.MemoryMB
		station.Workload = &w
	}
	base := gate.Snapshot{Policy: gate.PolicyFile{Server: p.host.Server, Set: p.host.Set}, Station: &station, Paired: true}
	st := base.Status()
	st.Since, st.LastXfer = v.Since, v.LastXfer
	if v.RTTms != nil {
		st.RTTms = *v.RTTms
	}
	if live != nil {
		st.StreamSupported, st.StreamConnected = live.StreamSupported, live.StreamConnected
		st.VMDesktopOpenSupported, st.VMFilesSupported = live.VMDesktopOpenSupported, live.VMFilesSupported
		st.VMExecSupported, st.VMSyncSupported = live.VMExecSupported, live.VMSyncSupported
		st.VMToolchainSupported, st.VMPortSupported = live.VMToolchainSupported, live.VMPortSupported
		st.Since, st.LastXfer, st.RTTms = live.Since, live.LastXfer, live.RTTms
	}
	// Per-task details are only available through the owner-scoped jobs
	// query. The same status is visible to several unrelated contacts.
	if st.Workload != nil {
		limits := *st.Workload
		limits.Running = []proto.ActiveJob{}
		st.Workload = &limits
	}
	if s.Expired {
		st.Effective = nil
	}
	return st
}

func (z *zoneSession) pcInspection(q zoneInput) (row, error) {
	p, e := z.pcInventory(q)
	if e != nil {
		return nil, e
	}
	if q.Op == "pc-stations" {
		text := p.listText()
		if q.Mode == "json" {
			text = pcOutputJSON(p)
		}
		return pcReply(q.Op, z.work, p.Current, 0, text), nil
	}
	n := q.Slot
	if n == 0 {
		n = p.Current
	}
	s := p.Stations[n-1]
	if !s.Online {
		reason := "本地算力站不在线（电脑没开机、没联网，或还没配对）"
		switch {
		case p.live[n] != nil && p.live[n].Reason != "":
			reason = pcVisible(p.live[n].Reason)
		case !s.Paired || !p.host.Enabled:
			reason = "这一套没有本地算力站（服务器安装时没选，或这一套还没配对）"
		case s.Expired:
			date := ""
			if s.Expires != nil {
				date = (*s.Expires)[:10]
			}
			reason = s.name() + "已到期（" + date + "），请联系管理员续期"
		case p.paired > 1:
			reason = s.name() + "不在线（电脑没开机、没联网，或主人断开了；pc 站 看别的台）"
		}
		if q.Mode == "json" {
			reason = pcOutputJSON(proto.PcStatus{Reason: reason})
		}
		return pcReply(q.Op, z.work, n, 3, reason), nil
	}
	st := p.status(s)
	if q.Mode == "json" {
		body := struct {
			proto.PcStatus
			Slot int    `json:"slot"`
			Mode string `json:"mode"`
		}{st, n, p.Mode}
		return pcReply(q.Op, z.work, n, 0, pcOutputJSON(body)), nil
	}
	return pcReply(q.Op, z.work, n, 0, p.heading(s)+pcDescribe(st, z.now)), nil
}
