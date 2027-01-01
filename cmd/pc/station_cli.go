package main

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"wscompute/proto"
)

type stationDial func(string) (*client, error)

type stationRoute struct {
	*stationCatalog
	base             string
	explicit, pinned bool
	target           int
	dial, probe      stationDial
}

func stationRouting(explicit int, dial, probe stationDial, load func(string) *stationCatalog) stationRoute {
	base, pinned := socketBase()
	p := load(base)
	if p == nil {
		p = &stationCatalog{Mode: "single", Max: 1, Stations: []stationView{{Slot: 1, Paired: true}}, paired: 1}
	}
	cur := selectedStation()
	if !p.row(cur).Paired {
		cur = 1
		for _, r := range p.Stations {
			if r.Paired {
				cur = r.Slot
				break
			}
		}
	}
	p.Current = cur
	for i := range p.Stations {
		p.Stations[i].Current = p.Stations[i].Slot == cur
	}
	target := cur
	if explicit != 0 {
		target = explicit
	}
	return stationRoute{p, base, explicit != 0, pinned, target, dial, probe}
}

func (r stationRoute) path(slot int) string {
	if r.pinned {
		return r.base
	}
	return stationSocketPath(r.base, slot)
}

func (r stationRoute) name(slot int) string {
	name := fmt.Sprintf("%d 号算力站", slot)
	if label := r.row(slot).Label; label != "" {
		name += "（" + label + "）"
	}
	return name
}

func unpaired(slot int) error {
	return fmt.Errorf("%d 号还没有配对的电脑（pc 站 看有哪几台）", slot)
}

func (r stationRoute) admit() error {
	if r.published && r.explicit {
		if r.Mode == "single" && r.Current != r.target {
			fmt.Fprintf(os.Stderr, "这一套是单算力站模式，同一时间只用一台（现在是 %d 号）。要用 %d 号，先 pc 用 %d\n", r.Current, r.target, r.target)
			return reportedExit(2)
		}
		if !r.row(r.target).Paired {
			return unpaired(r.target)
		}
	}
	return nil
}

func (r stationRoute) quickStatus(slot int) (bool, bool) {
	if r.pinned && slot != r.Current {
		return false, false
	}
	deadline := time.Now().Add(2 * time.Second)
	c, err := r.probe(r.path(slot))
	if err != nil {
		return false, false
	}
	defer c.close()
	var status struct{ Online, Paused bool }
	if c.conn.SetDeadline(deadline) != nil || c.call("status", nil, &status) != nil {
		return false, false
	}
	return status.Online, status.Paused
}

func (r stationRoute) list(jsonOut bool) error {
	for i := range r.Stations {
		s := &r.Stations[i]
		if s.Paired {
			s.Online, s.Paused = r.quickStatus(s.Slot)
		}
	}
	if jsonOut {
		return printJSON(r.stationCatalog)
	}
	mode := "单算力站模式：同一时间只用一台"
	if r.Mode == "multi" {
		mode = "多算力站模式：可以用 pc --站 N 指定，几台同时干活"
	}
	fmt.Printf("本地算力站（%s；这一套最多 %d 台）\n", mode, r.Max)
	for _, s := range r.Stations {
		if !s.Paired {
			fmt.Printf("  %d 号  （没有配对的电脑）\n", s.Slot)
			continue
		}
		var line strings.Builder
		fmt.Fprintf(&line, "  %d 号  ", s.Slot)
		if s.Label != "" {
			line.WriteString(s.Label + "  ")
		}
		switch {
		case s.Expired:
			line.WriteString("已到期，请联系管理员续期")
		case s.Online:
			line.WriteString("在线")
			if s.Paused {
				line.WriteString("（已暂停）")
			}
		default:
			line.WriteString("不在线")
		}
		if s.Expires != nil && !s.Expired {
			line.WriteString("  到期 " + (*s.Expires)[:10])
		}
		if s.Current {
			line.WriteString("  ← 当前")
		}
		fmt.Println(line.String())
	}
	if r.paired > 1 {
		fmt.Println("切换：pc 用 编号。切换后别的照常在线，切回来不用重新配置。")
	}
	return nil
}

func (r stationRoute) unfinished() []string {
	c, err := r.dial(r.path(r.Current))
	if err != nil {
		return nil
	}
	defer c.close()
	var result struct {
		Jobs []proto.ActiveJob `json:"jobs"`
	}
	// This is an ordinary jobs request on the current station. A short
	// probe deadline would turn a slow job list into permission to switch.
	if c.timedCall("jobs", struct{}{}, &result) != nil {
		return nil
	}
	var ids []string
	for _, job := range result.Jobs {
		switch job.State {
		case "queued", "running", "cancelling":
			id := pcDisplay(job.ID, 64)
			if id == "" {
				id = "?"
			}
			ids = append(ids, id)
		}
	}
	return ids
}

func (r stationRoute) use(slot int) error {
	if !r.row(slot).Paired {
		return unpaired(slot)
	}
	if slot != r.Current && r.Mode == "single" {
		if jobs := r.unfinished(); len(jobs) != 0 {
			return fmt.Errorf("这一套是单算力站模式：%s还有 %d 件活没做完（%s）。等做完（pc wait 编号）或取消（pc cancel 编号）后再切换。", r.name(r.Current), len(jobs), strings.Join(jobs[:min(5, len(jobs))], "、"))
		}
	}
	if err := selectStation(slot); err != nil {
		return fmt.Errorf("没能记下当前用哪台（%s 写不进去）", safeScriptText(statePath()))
	}
	if slot == r.Current {
		fmt.Printf("现在用的就是%s\n", r.name(slot))
		return nil
	}
	fmt.Printf("已切换到%s，之后的命令都发给它；%d 号照常在线，切回来用 pc 用 %d。\n", r.name(slot), r.Current, r.Current)
	if online, _ := r.quickStatus(slot); !online {
		fmt.Printf("提醒：%d 号现在不在线（电脑没开机、没联网，或主人断开了）\n", slot)
	}
	return nil
}

// Only an explicit, standalone action on a fixed job may change stations.
// Once the gate has acknowledged that job, all further polls stay there.
func (r stationRoute) action(c *client, action string, args []string, jsonOut bool) error {
	run := waitFixedJobCommand
	if action == "cancel" {
		run = cancelFixedJob
	} else if action != "wait" {
		return errors.New("任务操作无效")
	}
	notFound := func(c *client, err error) bool {
		var remote *remoteError
		return c.next == 1 && errors.As(err, &remote) && remote.Code == "notfound"
	}
	first := run(c, args, jsonOut)
	if !notFound(c, first) || r.explicit || r.pinned || r.base != defaultGate ||
		!r.canSearch || !r.row(r.target).searchable(time.Now()) ||
		len(args) != 1 || !pcJobID.MatchString(args[0]) || strings.HasPrefix(args[0], "vm-") {
		return first
	}
	for _, s := range r.Stations {
		if s.Slot == r.target || !s.searchable(time.Now()) {
			continue
		}
		alternate, err := r.dial(r.path(s.Slot))
		if err != nil {
			return err
		}
		err = run(alternate, args, jsonOut)
		alternate.close()
		if !notFound(alternate, err) {
			return err
		}
	}
	return first
}
