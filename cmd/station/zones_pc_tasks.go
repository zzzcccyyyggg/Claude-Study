package main

import "strings"

// This is the client's fixed help catalogue, in its advertised order. It
// does not probe the worker or claim that optional tools are installed.
var pcTaskExamples = [...]string{
	"自检",
	"工具自检",
	"表格概览 素材/清单.csv",
	"表格统计 素材/清单.csv",
	"表格查询 素材/清单.csv \"SELECT 类别, sum(数量) FROM 表 GROUP BY 1\"",
	"表格转Excel 素材/清单.csv",
	"视频信息 素材/片段.mp4",
	"视频抽帧 素材/片段.mp4 1",
	"视频截取 素材/片段.mp4 0 1",
	"视频转码 素材/片段.mov",
	"视频预览 素材/片段.mp4",
	"视频缩略图 素材/片段.mp4",
	"提取音频 素材/片段.mp4",
	"视频拼接 素材/甲.mp4 素材/乙.mov …",
	"按剪辑单渲染 项目/顺序.csv [--bg]",
	"加字幕 素材/片段.mp4 素材/对白.srt [eng|zho|und] [--bg]",
	"响度统一 素材/片段.mp4 [--bg]",
	"音频切分 素材/解说.wav 3.125 8 [--bg]",
	"图片改尺寸 素材/原图.jpg 1280",
	"图片转格式 素材/原图.png jpg",
	"图片裁剪 素材/原图.jpg 10 20 320 240",
	"图片批量 改尺寸 1280 素材/甲.jpg 素材/乙.png",
	"文档转Word 素材/摘要.md",
	"文档转PDF 素材/摘要.md",
	"PDF合并 素材/甲.pdf 素材/乙.pdf …",
	"PDF拆分 素材/甲.pdf 1-3,5",
	"PDF转图片 素材/文稿.pdf [3,1-2] [--bg]",
	"字幕直显 素材/片段.mp4 素材/对白.srt [--bg]",
	"语音转文字 素材/解说.wav [zh|en|auto] [--bg]",
	"OCR文字识别 素材/单据.png [--bg]",
	"图片放大 素材/原图.jpg [--bg]",
	"ZIP打包 素材/甲.txt 素材/乙.csv [--bg]",
	"ZIP解包 素材/合集.zip [--bg]",
	"文件校验 素材/合集.zip [预期SHA-256] [--bg]",
}

func (z *zoneSession) pcTasks(q zoneInput) (row, error) {
	slot, err := z.manager.SelectStation(z.work, q.Slot)
	if err != nil {
		return nil, errNoTurn
	}
	names := make([]string, len(pcTaskExamples))
	for i, example := range pcTaskExamples {
		names[i], _, _ = strings.Cut(example, " ")
	}
	help := "  pc run 任务 [参数…] [--bg]  可选任务包括" + strings.Join(names, "、") +
		"\n  pc run " + strings.Join(pcTaskExamples[:], "\n  pc run ") +
		"\n加 --bg 后可用 pc wait 编号 或 pc cancel 编号。实际可用性取决于站点权限和已安装工具。"
	r := pcReply(q.Op, z.work, slot.Slot, 0, help)
	r["tasks"] = names
	return r, nil
}
