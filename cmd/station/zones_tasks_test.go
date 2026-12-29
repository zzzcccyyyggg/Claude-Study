package main

import (
	"bytes"
	"image"
	"image/png"
	"strings"
	"testing"
	"wscompute/station"
)

func TestZoneTaskArguments(t *testing.T) {
	// The pc client expands the 34th user command (batch images) into
	// individual calls. Only 33 distinct task kinds arrive at the station.
	cases := map[string]string{
		"自检": "", "工具自检": "", "文件校验": "a.txt", "ZIP打包": "a.txt b.csv", "ZIP解包": "a.zip",
		"表格概览": "a.csv", "表格统计": "a.csv", "表格转Excel": "a.csv", "表格查询": "a.csv|select 1",
		"图片改尺寸": "a.png|32", "图片转格式": "a.png|jpg", "图片裁剪": "a.png|1|2|7|8",
		"图片放大": "a.png", "OCR文字识别": "a.png", "文档转Word": "a.md", "文档转PDF": "a.md",
		"PDF合并": "a.pdf b.pdf", "PDF拆分": "a.pdf|1,3", "PDF转图片": "a.pdf|1-2",
		"视频信息": "a.mp4", "视频抽帧": "a.mp4|0", "视频截取": "a.mp4|1|2", "视频转码": "a.mp4",
		"视频预览": "a.mp4", "视频缩略图": "a.mp4", "视频拼接": "a.mp4 b.mp4",
		"提取音频": "a.mp4", "按剪辑单渲染": "清单.csv a.mp4", "字幕直显": "a.mp4 a.srt",
		"加字幕": "a.mp4 a.srt|zho", "响度统一": "a.wav", "音频切分": "a.wav|1", "语音转文字": "a.wav|auto",
	}
	if len(cases) != 33 {
		t.Fatal(len(cases))
	}
	for task, spec := range cases {
		args := strings.Split(spec, "|")
		var files []labFile
		for _, name := range strings.Fields(args[0]) {
			f := labFile{Name: name}
			if name == "清单.csv" {
				f.Data = []byte("源视频,起点,时长\na.mp4,1,2\n")
			}
			files = append(files, f)
		}
		q, paths, bound, e := zoneTask(task, "素材/批次-1/", files, args[1:])
		if e != nil || len(paths) != len(files) || q.Task != task || q.Validate() != nil {
			t.Fatal(task, e)
		}
		if task == "按剪辑单渲染" {
			edits, e := station.ParseEditList(bound[0].Data)
			if e != nil || edits[0].Source != paths[1] || bytes.Equal(files[0].Data, bound[0].Data) {
				t.Fatal(edits, e)
			}
		}
	}
	for _, kind := range []string{"图片放大", "文件校验", "视频信息", "表格转Excel", "ZIP打包", "PDF合并", "音频切分"} {
		for _, params := range [][]string{{"素材/a.png"}, {"素材/a.mp4"}, {"素材/a.csv"}, {"素材/a.pdf", "素材/b.pdf"}, {"素材/a.wav", "1"}} {
			if _, _, _, e := zoneTask(kind, "素材/", nil, params); e == nil {
				t.Fatal("accepted unbound path", kind, params)
			}
		}
	}
	if _, e := bindEditList([]byte("源视频,起点,时长\nold.mp4,0,1\n"), "素材/", []string{"素材/new.mp4"}); e == nil {
		t.Fatal("accepted unrelated source")
	}
}

func TestZoneFixedTaskParameters(t *testing.T) {
	s, e := openLocalSlot()
	if e != nil {
		t.Fatal(e)
	}
	defer s.close()
	var src bytes.Buffer
	if e := png.Encode(&src, image.NewGray(image.Rect(0, 0, 32, 32))); e != nil {
		t.Fatal(e)
	}
	file := labFile{Name: "test.png", Data: src.Bytes()}
	job, e := s.run(t.Context(), "图片裁剪", []labFile{file}, "1", "2", "8", "9")
	if e != nil || job.File == nil {
		t.Fatal(job, e)
	}
	cfg, e := png.DecodeConfig(bytes.NewReader(job.File.Data))
	if e != nil || cfg.Width != 8 || cfg.Height != 9 {
		t.Fatal(cfg, e)
	}
	archive, e := s.run(t.Context(), "ZIP打包", []labFile{file})
	if e != nil || archive.File == nil {
		t.Fatal(e)
	}
	unpacked, e := s.run(t.Context(), "ZIP解包", []labFile{*archive.File})
	if e != nil || !strings.Contains(unpacked.Text, "1 个文件") {
		t.Fatal(unpacked, e)
	}
}
