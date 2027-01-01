package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"

	"wscompute/station"
)

var fixedVideoCodec = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._+()/:-]{0,63}$`)

// Fixed task results travel in the same envelope. In particular a query
// needs both its CSV path and its preview. Do not print a partial success
// when the additional result is absent or invalid. A nil raw value is an
// already decoded job being rendered in the progress callback.
func fixedResultSummary(raw json.RawMessage, job station.JobInfo, expected string) (string, error) {
	if job.State != "done" || strings.HasPrefix(job.ID, "vm-") {
		return "", nil
	}
	if job.Task == "文件校验" || job.Task == "ZIP解包" {
		if raw != nil {
			if err := validateArchiveFields(raw, job); err != nil {
				return "", err
			}
		}
		return archiveSummary(job, expected)
	}
	format := station.FixedOutputFormat(job.Task)
	keys := []string{"id", "task", "state", "step", "message"}
	if format.Label != "" {
		keys = append(keys, "output")
	}
	switch job.Task {
	case "表格概览":
		keys = append(keys, "csv")
	case "表格统计":
		keys = append(keys, "stats")
	case "表格查询":
		keys = append(keys, "query")
	case "响度统一":
		keys = append(keys, "loudness")
	case "视频信息":
		keys = append(keys, "video")
	case "视频抽帧":
		keys = append(keys, "frame")
	default:
		if format.Label == "" {
			return "", nil
		}
	}
	var fields map[string]json.RawMessage
	if raw != nil {
		var clean bool
		fields, clean = exactPCFields(raw, keys...)
		if !clean {
			return "", errors.New("算力站回复格式无效")
		}
	}
	var lines []string
	if format.Label != "" {
		file := job.Output
		if file == nil || raw != nil && !nativeObject(fields["output"]) {
			return "", errors.New("算力站没有返回结果文件")
		}
		if !format.Matches(job.ID, file.Path) || file.Bytes <= 0 || file.Bytes >= 4<<30 ||
			raw != nil && !fixedResultFields(fields["output"], "path", "bytes") {
			return "", errors.New("算力站返回的文件路径或大小不正确")
		}
		lines = append(lines, format.Label+"："+file.Path, "大小："+transferSize(file.Bytes))
	}
	switch job.Task {
	case "表格概览", "表格统计", "表格查询":
		s, err := tableSummary(raw, job)
		if err != nil {
			return "", err
		}
		lines = append(lines, s)
	case "视频信息":
		v := job.Video
		if v == nil || raw != nil && !nativeObject(fields["video"]) {
			return "", errors.New("算力站没有返回视频信息")
		}
		if v.DurationMS < 0 || v.Width < 1 || v.Width > 65535 || v.Height < 1 || v.Height > 65535 ||
			!fixedVideoCodec.MatchString(v.Codec) ||
			raw != nil && (!fixedResultFields(fields["video"], "duration_ms", "width", "height", "codec") ||
				json.Unmarshal(fields["video"], new(station.VideoInfo)) != nil) {
			return "", errors.New("算力站返回的视频信息不正确")
		}
		ms := v.DurationMS
		return fmt.Sprintf("时长：%02d:%02d:%02d.%03d\n分辨率：%d × %d\n视频编码：%s", ms/3600000, ms/60000%60, ms/1000%60, ms%1000, v.Width, v.Height, v.Codec), nil
	case "视频抽帧":
		f := job.Frame
		if f == nil || raw != nil && !nativeObject(fields["frame"]) {
			return "", errors.New("算力站没有返回抽帧结果")
		}
		if f.Path != "成果/frame-"+job.ID+".png" || f.Width < 1 || f.Width > 8192 || f.Height < 1 || f.Height > 8192 ||
			f.Width*f.Height > 16777216 || raw != nil && !fixedResultFields(fields["frame"], "path", "width", "height") {
			return "", errors.New("算力站返回的图片路径或尺寸不正确")
		}
		return fmt.Sprintf("图片：%s\n分辨率：%d × %d", f.Path, f.Width, f.Height), nil
	case "响度统一":
		const invalid = "算力站返回的响度测量结果不完整或超出范围"
		l := job.Loudness
		if l == nil || raw != nil && (!fixedResultFields(fields["loudness"], "input_lufs", "output_lufs", "input_dbtp", "output_dbtp") ||
			json.Unmarshal(fields["loudness"], new(station.LoudnessResult)) != nil) {
			return "", errors.New(invalid)
		}
		for _, v := range []float64{l.InputLUFS, l.OutputLUFS, l.InputDBTP, l.OutputDBTP} {
			if v < -200 || v > 100 || math.IsNaN(v) {
				return "", errors.New(invalid)
			}
		}
		lines = append(lines, fmt.Sprintf("整段响度：%.2f → %.2f LUFS\n真峰值：%.2f → %.2f dBTP", l.InputLUFS, l.OutputLUFS, l.InputDBTP, l.OutputDBTP))
	}
	return strings.Join(lines, "\n"), nil
}

func fixedResultFields(raw json.RawMessage, keys ...string) bool {
	fields, ok := exactPCFields(raw, keys...)
	if !ok || len(fields) != len(keys) {
		return false
	}
	for _, k := range keys {
		if string(fields[k]) == "null" {
			return false
		}
	}
	return true
}
