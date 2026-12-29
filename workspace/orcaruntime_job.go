package workspace

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

const orcaStep = "Orca 更新"

func orcaErr(code int, msg string) error { return &SetupError{code, orcaStep, msg} }

func (r *OrcaRuntime) update(q OrcaRuntimeInput, ids []string) (any, error) {
	if r.scriptMissing {
		return nil, orcaErr(3, "服务器上还没有 Orca 更新脚本，先用安装面板把这台服务器重新安装一次")
	}
	if orcaActive(r.phase) {
		return nil, orcaErr(5, "正在更新 Orca，等它做完")
	}
	latest := r.latest(q, true)
	if !latest.valid() {
		return nil, orcaErr(6, "这台服务器查不到 GitHub 上 Orca 的最新版（连不上 api.github.com）。可以在安装面板里重新安装：面板会在你的电脑上查好、下载好再传上来")
	}
	if r.installed != "" && !OrcaNewer(latest.version, r.installed) {
		return nil, orcaErr(3, "已经是最新版 "+r.installed)
	}
	if q.JobWriteFailed {
		return nil, orcaErr(6, "记不下这次要装的版本")
	}
	r.job = &orcaJob{latest.orcaRelease, r.installed, q.Now, append([]string{}, ids...)}
	r.revision++
	r.lines = nil
	switch {
	case q.TemplateMissing:
		return nil, orcaErr(6, "缺少更新单元的模板，先用安装面板重新安装一次")
	case q.UnitConflict:
		return nil, &SetupError{6, "单元文件冲突", "已有同名文件不是本系统生成的，不覆盖"}
	case q.UnitWriteFailed:
		return nil, orcaErr(6, "写不了更新单元")
	case q.ReloadFailed:
		return nil, &SetupError{6, "重载 systemd", "这一步失败"}
	case q.StartFailed:
		r.phase, r.result = "failed", "exit-code"
		return nil, &SetupError{6, "启动更新", "这一步失败"}
	}
	r.phase, r.result = "activating", ""
	return OrcaRuntimeUpdate{true, orcaText(r.installed), latest.version, slices.Clone(r.job.restart)}, nil
}

func (p orcaProcess) desired() string {
	if p.template == nil {
		return ""
	}
	m := orcaUnitPath.FindStringSubmatch(*p.template)
	if len(m) < 2 {
		return ""
	}
	return m[1]
}
func (p orcaProcess) stale(state string, comparePath bool) string {
	if state != "running" || p.pid <= 1 {
		return ""
	}
	if p.replaced {
		return "Orca 换了版本"
	}
	if want := p.desired(); comparePath && want != "" && p.path != nil && *p.path != want {
		return "服务单元改了"
	}
	return ""
}
func (r *OrcaRuntime) mark(id, action string, ok bool) bool {
	r.trace = append(r.trace, OrcaRuntimeStep{id, action, ok})
	return ok
}

type orcaFailures struct{ ids, notes []string }

func (f *orcaFailures) add(id, msg string) {
	f.ids = append(f.ids, id)
	f.notes = append(f.notes, id+"："+msg)
}
func (r *OrcaRuntime) pause(id string, u OrcaUnitObservation) string {
	if u.Busy {
		r.mark(id, "busy", false)
		return "该编号正在操作"
	}
	if r.mark(id, "stop-proxy", !u.ProxyStopFailed) && r.mark(id, "stop-service", !u.PauseFailed) {
		p := r.units[id]
		p.down, p.proxyOnly = true, false
		r.units[id] = p
		return ""
	}
	what, restored := "转发停不下来", ""
	ok := true
	if !u.ProxyStopFailed {
		what, restored = "Orca 停不下来", "转发已恢复、"
		ok = r.mark(id, "recover-proxy", !u.ProxyStartFailed)
	}
	if !ok || !r.mark(id, "verify-entry", !u.EntryFailed) {
		// An unverified entry point is unavailable to the bridge even
		// when the underlying service still appears in the running list.
		p := r.units[id]
		p.down, p.proxyOnly = true, true
		r.units[id] = p
		return what + "，现在连不上：在管理页面里把它停止再启动"
	}
	p := r.units[id]
	p.down, p.proxyOnly = false, false
	r.units[id] = p
	return what + "，没有换版本；" + restored + "端口核对过，照常能用。想用上新版：在管理页面里把它停止再启动"
}

// A contemporaneous operator stop cancels the restart. The original
// admission record still lists that unit among the paused services.
func (r *OrcaRuntime) resume(id string, u OrcaUnitObservation) string {
	p := r.units[id]
	if u.StoppedBeforeResume {
		r.mark(id, "skip-resume", true)
		return ""
	}
	if !r.mark(id, "resume", !u.ResumeFailed) {
		return "Orca 没起来（这一步失败）：在管理页面里把它停止再启动"
	}
	p.down, p.proxyOnly, p.replaced = false, false, false
	effective := p.current
	if effective == nil {
		effective = p.template
	}
	if v := (orcaProcess{template: effective}).desired(); v != "" {
		p.path = &v
	}
	r.units[id] = p
	return ""
}
func (r *OrcaRuntime) say(msg string) { r.lines = append(r.lines, "[orca-update] "+msg) }
func orcaList(ids []string, empty string) string {
	if len(ids) == 0 {
		return empty
	}
	return strings.Join(ids, "、")
}
func (r *OrcaRuntime) displayVersion() string {
	if r.installed == "" {
		return "None"
	}
	return r.installed
}

func (r *OrcaRuntime) run(q OrcaRuntimeInput, byID map[string]Record, live []string) (any, error) {
	if r.job == nil {
		return nil, orcaErr(3, "没有要做的更新")
	}
	r.revision++
	r.trace = nil
	if r.units == nil {
		r.units = map[string]orcaProcess{}
	}
	r.phase, r.result = "failed", "exit-code"
	defer func() { r.lines = orcaLines(r.lines) }()
	target := r.job.version
	r.say("第 1/4 步：下载并核对 Orca " + target + "（这一步不打扰任何人）")
	if !r.mark("", "fetch", !q.FetchFailed) {
		r.say("没有拿到新版，什么都没有动（原因见上面一行）")
		return nil, orcaErr(6, "下载新版没有成功")
	}
	r.say("第 2/4 步：停下运行中各套的 Orca：" + orcaList(live, "没有运行中的"))
	var failed orcaFailures
	paused := []string{}
	for _, id := range live {
		if byID[id].State != "running" {
			continue
		}
		if msg := r.pause(id, q.Units[id]); msg != "" {
			failed.add(id, msg)
			r.say(id + "：" + msg + "。先跳过它")
			continue
		}
		paused = append(paused, id)
	}
	r.say("第 3/4 步：安装 Orca " + target)
	if r.mark("", "install", !q.InstallFailed) {
		r.installed = target
		for _, id := range failed.ids {
			p := r.units[id]
			if p.pid > 1 {
				p.replaced = true
				r.units[id] = p
			}
		}
	} else {
		r.say("安装没有成功（原因见上面），下面照样把停下的 Orca 起来")
	}
	r.say("第 4/4 步：重新启动：" + orcaList(paused, "没有要启动的"))
	for _, id := range paused {
		if msg := r.resume(id, q.Units[id]); msg != "" {
			failed.add(id, msg)
			r.say(id + "：" + msg)
		}
	}
	if !q.InstallFailed && len(failed.ids) == 0 {
		r.phase, r.result = "inactive", "success"
		r.say("完成：Orca 现在是 " + r.displayVersion())
		return OrcaRuntimeRun{true, orcaText(r.installed), paused}, nil
	}
	if q.InstallFailed {
		r.say("安装没有成功，Orca 还是 " + r.displayVersion())
	} else {
		r.say("Orca 已经是 " + r.displayVersion() + "，但没有全部做完")
	}
	if len(failed.ids) == 0 {
		return nil, orcaErr(6, "安装没有成功")
	}
	r.say(fmt.Sprintf("要你处理的 %d 套：", len(failed.ids)))
	for _, note := range failed.notes {
		r.say(note)
	}
	return nil, orcaErr(6, "更新没有全部做完，"+strings.Join(failed.ids, "、")+" 要处理（见最后几行）")
}

// restart-stale first inspects eligible unit templates in stable order,
// then stops and resumes one stale instance at a time.
func (r *OrcaRuntime) restart(q OrcaRuntimeInput, byID map[string]Record, live []string) (any, error) {
	if orcaActive(r.phase) {
		return nil, orcaErr(5, "管理页面上的「更新 Orca」正在做，它做完会自己重启各套")
	}
	r.trace = nil
	r.revision++
	out := OrcaRuntimeRestart{[]string{}, []string{}}
	wanted := map[string]bool{}
	for _, id := range slices.Sorted(maps.Keys(byID)) {
		rec := byID[id]
		u := q.Units[id]
		if u.Busy || rec.State != "running" && rec.State != "failed" && rec.State != "stopped" {
			continue
		}
		p := r.units[id]
		wanted[id] = true
		if p.template == nil || p.current == nil || *p.template == *p.current {
			continue
		}
		if !r.mark(id, "rewrite", !u.WriteFailed) {
			wanted[id] = false
			continue
		}
		p.current = p.template
		r.units[id] = p
		out.Rewritten = append(out.Rewritten, id)
	}
	if len(out.Rewritten) > 0 && !r.mark("", "reload", !q.ReloadFailed) {
		return nil, &SetupError{6, "重载 systemd", "这一步失败"}
	}
	var failed orcaFailures
	for _, id := range live {
		compare, ok := wanted[id]
		if !ok || r.units[id].stale(byID[id].State, compare) == "" {
			continue
		}
		u := q.Units[id]
		if msg := r.pause(id, u); msg != "" {
			failed.add(id, msg)
		} else if msg := r.resume(id, u); msg != "" {
			failed.add(id, msg)
		} else {
			out.Restarted = append(out.Restarted, id)
		}
	}
	if len(failed.ids) > 0 {
		return nil, orcaErr(6, strings.Join(failed.ids, "、")+" 的 Orca 没有重启成功，见最后几行")
	}
	return out, nil
}
