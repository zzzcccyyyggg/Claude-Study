package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"wscompute/proto"
	"wscompute/station"
)

func TestPCImageBatchFirstResult(t *testing.T) {
	stationTestHome(t)
	last := pcReply("reply", `{"task":"图片转格式","id":"b","state":"done","output":{"path":"成果/image-b.png","bytes":9}}`)
	for _, tc := range []struct{ key, details string }{
		{"duplicate-number", `"output":{"path":"成果/image-a.jpg","bytes":0,"bytes":9}`},
		{"wrong-case", `"output":{"path":"成果/image-a.jpg","Bytes":9}`},
		{"other-result", `"output":{"path":"成果/image-a.jpg","bytes":9},"checksum":{}`},
		{"duplicate-output", `"output":null,"output":{"path":"成果/image-a.jpg","bytes":9}`},
	} {
		t.Run(tc.key, func(t *testing.T) {
			invalid := pcReply("reply", `{"task":"图片转格式","id":"a","state":"done",`+tc.details+`}`)
			f := pcFixture{t: t, replies: []proto.Msg{invalid, last}}
			out, err := capturePCStdout(t, func() error {
				return f.command(syntheticMulti, "run", "图片批量", "转格式", "jpg", "素材/a.png", "素材/b.png", "--bg", "--json")
			})
			var rows []imageReceipt
			if pcExitCode(err) != 1 || json.Unmarshal([]byte(out), &rows) != nil || len(rows) != 2 ||
				rows[0].Job != nil || rows[0].Error == "" || strings.Contains(out, "image-a.jpg") ||
				rows[1].Job == nil || rows[1].Job.ID != "b" || rows[1].Error != "" {
				t.Fatal(out, err)
			}
		})
	}
}

func TestPCOutputResultModes(t *testing.T) {
	for task, format := range station.FixedOutputFormats() {
		for _, ext := range []string{format.Extension, format.Alternative} {
			if ext == "" {
				continue
			}
			t.Run(task+"/"+ext, func(t *testing.T) {
				target := "成果/" + format.Prefix + "-job-1." + ext
				detail := fmt.Sprintf(`"output":{"path":%q,"bytes":1536}`, target)
				suffix := ""
				if task == "表格查询" {
					detail += `,"query":{"rows":0,"columns":["列"],"preview":[]}`
					suffix = "\n结果行数：0\n列名：[\"列\"]"
				}
				if task == "响度统一" {
					detail += `,"loudness":{"input_lufs":-14,"output_lufs":-16,"input_dbtp":-1,"output_dbtp":0}`
					suffix = "\n整段响度：-14.00 → -16.00 LUFS\n真峰值：-1.00 → 0.00 dBTP"
				}
				body := archiveReceipt(task, "done", detail)
				out, e := runArchiveReplies(t, []string{"wait", "job-1"}, body)
				want := "job-1  " + task + "  已完成\n" + format.Label + "：" + target + "\n大小：1.5 KB" + suffix + "\n"
				if e != nil || out != want {
					t.Fatalf("%q %v expected %q", out, e, want)
				}
				out, e = runArchiveReplies(t, []string{"--json", "wait", "job-1"}, body)
				var j station.JobInfo
				if e != nil || strings.Count(out, "\n") != 1 || json.Unmarshal([]byte(out), &j) != nil || j.Task != task || j.Output == nil || j.Output.Bytes != 1536 || j.Output.Path != target {
					t.Fatal("not one structured reply", out, e)
				}
			})
		}
	}
}

func TestPCOutputValidation(t *testing.T) {
	const out = `"output":{"path":"成果/loudness-job-1.mp4","bytes":1}`
	const query = `"output":{"path":"成果/query-job-1.csv","bytes":1}`
	for _, tc := range []struct{ key, task, fields string }{
		{"missing-level", "响度统一", out + `,"loudness":{"input_lufs":0,"output_lufs":0,"input_dbtp":0}`},
		{"null-level", "响度统一", out + `,"loudness":{"input_lufs":0,"output_lufs":null,"input_dbtp":0,"output_dbtp":0}`},
		{"high-level", "响度统一", out + `,"loudness":{"input_lufs":100.1,"output_lufs":0,"input_dbtp":0,"output_dbtp":0}`},
		{"missing-preview", "表格查询", query},
		{"duplicate-preview", "表格查询", query + `,"query":{},"query":{"rows":0,"columns":["c"],"preview":[]}`},
		{"result-alias", "表格查询", query + `,"Query":{"rows":0,"columns":["c"],"preview":[]}`},
		{"null-ms", "视频信息", `"video":{"width":1,"height":1,"duration_ms":null,"codec":"h264"}`},
		{"missing-ms", "视频信息", `"video":{"width":1,"height":1,"codec":"h264"}`},
		{"invalid-codec", "视频信息", `"video":{"duration_ms":0,"width":8,"height":8,"codec":"x\u202e"}`},
		{"too-large", "视频抽帧", `"frame":{"width":8192,"height":2049,"path":"成果/frame-job-1.png"}`},
		{"wrong-id", "视频抽帧", `"frame":{"width":2,"height":2,"path":"成果/frame-other-job-1.png"}`},
		{"wrong-extension", "文档转PDF", `"output":{"path":"成果/doc-job-1.docx","bytes":15}`},
		{"duplicate-length", "PDF合并", `"output":{"path":"成果/merged-job-1.pdf","bytes":0,"bytes":15}`},
		{"nested-extra", "表格转Excel", `"output":{"path":"成果/sheet-job-1.xlsx","bytes":15,"extra":1}`},
	} {
		t.Run(tc.key, func(t *testing.T) {
			reply := archiveReceipt(tc.task, "done", tc.fields)
			for _, args := range [][]string{{"wait", "job-1"}, {"--json", "wait", "job-1"}} {
				text, err := runArchiveReplies(t, args, reply)
				if text != "" || pcExitCode(err) != 1 {
					t.Fatal("invalid success", text, err)
				}
			}
		})
	}
}

func TestPCOutputPollAndBackground(t *testing.T) {
	for _, tc := range []struct{ task, input, detail, contains string }{
		{"文档转PDF", "素材/a.md", `"output":{"path":"成果/doc-job-1.pdf","bytes":1024}`, "PDF：成果/doc-job-1.pdf\n大小：1.0 KB"},
		{"表格转Excel", "素材/a.csv", `"output":{"path":"成果/sheet-job-1.xlsx","bytes":7}`, "Excel：成果/sheet-job-1.xlsx\n大小：7 B"},
		{"表格概览", "素材/a.csv", `"csv":{"rows":0,"columns":["编号"]}`, "数据行数：0\n列名：[\"编号\"]"},
		{"视频信息", "素材/a.mp4", `"video":{"width":1,"height":1,"codec":"V","duration_ms":0}`, "时长：00:00:00.000\n分辨率：1 × 1\n视频编码：V"},
	} {
		t.Run(tc.task, func(t *testing.T) {
			first, final := archiveReceipt(tc.task, "running", ""), archiveReceipt(tc.task, "done", tc.detail)
			text, e := runArchiveReplies(t, []string{"run", tc.task, tc.input}, first, final)
			ending := "job-1  " + tc.task + "  已完成\n" + tc.contains + "\n"
			if e != nil || text != "job-1  "+tc.task+"  运行中\n"+ending {
				t.Fatal(text, e)
			}
			text, e = runArchiveReplies(t, []string{"run", tc.task, tc.input, "--bg"}, final)
			if e != nil || text != ending {
				t.Fatal(text, e)
			}
			text, e = runArchiveReplies(t, []string{"cancel", "job-1"}, final)
			if e != nil || text != ending {
				t.Fatal(text, e)
			}
		})
	}
}
