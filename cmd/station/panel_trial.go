package main

import "strings"

// This projection is a local panel convenience. Derive it at admission
// (including during journal replay) instead of persisting a second task or
// asking the browser to remember who owned a result.
type panelTrialOrigin struct {
	task string
	slot int
}

func (z *zoneSession) identifyPanelTrial(t *zoneTurn, body string) *panelTrialOrigin {
	if z.wechat == nil || z.manager == nil || z.cli != nil {
		return nil
	}
	var task string
	switch len(t.inputs) {
	case 0:
		want := "请检查电脑状态"
		if t.member != "" {
			want = t.member + "：" + want
		}
		if body == want {
			task = "自检"
		}
	case 2:
		if t.member != "" {
			return nil
		}
		a, b := t.inputs[0], t.inputs[1]
		const sales = "门店,件数\n甲,4\n乙,2\n甲,3\n丙,8\n丁,6\n"
		const regions = `[{"门店":"甲","区域":"东区"},{"门店":"乙","区域":"西区"},{"门店":"丙","区域":"东区"}]`
		// Both token forms are used by the installed assistant profiles.
		refs := " data/transfer/in/" + a.Name + " data/transfer/in/" + b.Name
		matches := func(caption string) bool {
			return body == caption+refs || body == caption+strings.ReplaceAll(refs, " data/", " @data/")
		}
		switch {
		case a.Name == "清单.csv" && b.Name == "说明.txt" && string(a.Data) == "item,qty\nbox,5\n" && string(b.Data) == "Claude-Study demo\n" && matches("请把这两份材料打包"):
			task = "ZIP打包"
		case a.Name == "销量.csv" && b.Name == "门店.json" && string(a.Data) == sales && string(b.Data) == regions && matches("请按门店匹配区域，汇总各区销量"):
			task = "表格查询"
		}
	}
	if task == "" || t.member == "" && z.wechat.PrimaryContact() != t.peer {
		return nil
	}
	s, err := z.manager.SelectStation(t.work, 0)
	if err != nil || s.Slot < 1 {
		return nil
	}
	return &panelTrialOrigin{task, s.Slot}
}

// Caller holds the panel mutex. A link, roster or file grant can change
// while another tab has the trial open. Never expose an ordinary prompt,
// terminal handle, file bytes, or an ambiguous queue as a resume option.
func (z *zoneSession) panelPendingTrial() row {
	if z.zoneRoute == nil || z.wechat == nil || z.cli != nil || len(z.turns) != 1 || len(z.dispatch.notes) != 0 || !z.ingressReady() {
		return nil
	}
	pending := z.queue.Pending()
	if len(pending) != 1 || pending[0].Position != 1 {
		return nil
	}
	t := z.turns[pending[0].ID]
	if t == nil || t.trial == nil || !z.canInspect(t) || t.manualBackend || t.upload != nil || t.guest != nil || t.scripts != nil || t.images != nil || t.deferred != nil || t.retryAgent != nil {
		return nil
	}
	if t.member == "" && z.wechat.PrimaryContact() != t.peer || t.trial.task != "自检" && z.manager.AuthorizeFiles(z.comm, t.work) != nil {
		return nil
	}
	slot, task := t.trial.slot, t.trial.task
	if t.stationSlot != 0 && (t.stationSlot != slot || t.stationTask != task) {
		return nil
	}
	if !z.manager.CanCollectStationJob(z.comm, t.work, slot) {
		return nil
	}
	r := row{"id": t.id, "peer": t.peer, "member": t.member, "slot": slot, "task": task}
	switch {
	case t.job != nil:
		if !t.job.viaBackend || t.job.task != task || !slotJobID.MatchString(t.stationJobID) {
			return nil
		}
		r["phase"], r["job"] = "wait", t.stationJobID
	case t.stationAnswer != "":
		r["phase"] = "finish"
	case t.stationJobID != "":
		return nil
	case t.canCompute:
		r["phase"] = "compute"
	case z.queue.Ready(t.id):
		r["phase"] = "start"
	default:
		return nil
	}
	return r
}
