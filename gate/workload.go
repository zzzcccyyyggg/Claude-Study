package gate

import (
	"regexp"
	"slices"
	"strings"
	"wscompute/proto"
)

var validJob = regexp.MustCompile("^[a-z2-7]{26}$")

func taskLabel(task string) string {
	switch task {
	case "自检", "OCR文字识别", "视频缩略图", "语音转文字", "图片改尺寸", "图片转格式", "虚拟机命令", "文档转Word", "表格转Excel", "ZIP打包", "ZIP解包", "PDF合并", "PDF拆分", "加字幕", "PDF转图片", "音频切分", "表格查询", "表格概览", "表格统计", "字幕直显", "工具自检", "受控程序", "图片放大", "图片裁剪", "视频转码", "视频预览", "响度统一", "提取音频", "文档转PDF", "文件校验", "视频信息", "视频拼接", "视频截取", "视频抽帧", "按剪辑单渲染":
		return task
	}
	return "任务"
}

func cleanWorkload(w *proto.Workload) *proto.Workload {
	if w == nil || w.MaxJobs < 1 || w.MaxJobs > 16 || w.CPUPercent < 10 || w.CPUPercent > 100 || w.MemoryMB < 512 || w.MemoryMB > 1<<20 || len(w.Running) > 24 {
		return nil
	}
	out := *w
	out.Running = make([]proto.ActiveJob, 0, len(w.Running))
	seen := map[string]bool{}
	ordinary, vm := 0, 0
	for _, job := range w.Running {
		id, guest := strings.CutPrefix(job.ID, "vm-")
		if guest {
			vm++
		} else {
			ordinary++
		}
		if vm > 8 || ordinary > 16 {
			return nil
		}
		if seen[job.ID] || !validJob.MatchString(id) || (job.State != "running" && job.State != "cancelling") {
			continue
		}
		seen[job.ID] = true
		job.Task = taskLabel(job.Task)
		out.Running = append(out.Running, job)
	}
	slices.SortFunc(out.Running, func(a, b proto.ActiveJob) int { return strings.Compare(a.ID, b.ID) })
	return &out
}
