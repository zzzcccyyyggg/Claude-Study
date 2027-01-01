package station

import "maps"

// OutputFormat describes a file named by a completed fixed task. A job
// receipt only describes the file. It never opens it or starts a task.
type OutputFormat struct {
	Label, Prefix, Extension, Alternative string
}

// Check the complete expected name, even for IDs that contain hyphens.
// The caller already validates the job ID in its protocol context.
func (f OutputFormat) Matches(id, path string) bool {
	if f.Prefix == "" || f.Extension == "" || id == "" {
		return false
	}
	base := "成果/" + f.Prefix + "-" + id + "."
	return path == base+f.Extension || f.Alternative != "" && path == base+f.Alternative
}

// FixedOutputFormat returns the zero value for tasks without an output
// field. Frame and directory results are encoded separately.
func FixedOutputFormat(task string) OutputFormat { return fixedOutputFormats[task] }

func FixedOutputFormats() map[string]OutputFormat { return maps.Clone(fixedOutputFormats) }

// From the archived pc OUTPUT_TASKS. The direct client, deferred results
// and saved directory imports use the same suffixes and output labels.
var fixedOutputFormats = map[string]OutputFormat{
	"PDF转图片":   {"图片包", "pdf-images", "zip", ""},
	"字幕直显":     {"视频", "burned", "mp4", ""},
	"语音转文字":    {"文字", "transcript", "txt", ""},
	"OCR文字识别":  {"文字", "ocr", "txt", ""},
	"图片放大":     {"图片", "upscale", "png", ""},
	"ZIP打包":    {"ZIP", "packed", "zip", ""},
	"视频截取":     {"视频", "clip", "mp4", ""},
	"视频转码":     {"视频", "convert", "mp4", ""},
	"文档转Word":  {"Word", "doc", "docx", ""},
	"表格查询":     {"结果", "query", "csv", ""},
	"表格转Excel": {"Excel", "sheet", "xlsx", ""},
	"PDF合并":    {"PDF", "merged", "pdf", ""},
	"PDF拆分":    {"PDF", "pages", "pdf", ""},
	"文档转PDF":   {"PDF", "doc", "pdf", ""},
	"视频预览":     {"视频", "preview", "mp4", ""},
	"视频拼接":     {"视频", "joined", "mp4", ""},
	"提取音频":     {"音频", "audio", "m4a", ""},
	"按剪辑单渲染":   {"视频", "edit", "mp4", ""},
	"加字幕":      {"视频", "subtitle", "mp4", ""},
	"响度统一":     {"成果", "loudness", "mp4", "m4a"},
	"音频切分":     {"成果", "split", "zip", ""},
	"视频缩略图":    {"图片", "thumbs", "jpg", ""},
	"图片改尺寸":    {"图片", "image", "jpg", "png"},
	"图片转格式":    {"图片", "image", "jpg", "png"},
	"图片裁剪":     {"图片", "image", "jpg", "png"},
}
