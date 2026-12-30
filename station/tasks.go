package station

import (
	"encoding/hex"
	"errors"
	"path"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
	"wscompute/proto"
)

const FixedHistory = 64

type TaskRequest struct {
	Task string   `json:"task"`
	Args []string `json:"args"`
}
type TaskAction struct {
	ID string `json:"id"`
}

func UsesFixedQueue(m proto.Msg) bool {
	if m.T == "run" || m.T == "script" {
		return true
	}
	if m.T != "wait" && m.T != "cancel" {
		return false
	}
	var a TaskAction
	return m.Decode(&a) == nil && !strings.HasPrefix(a.ID, "vm-")
}
func (q TaskRequest) Validate() error {
	args := q.Args
	n := len(args)
	files := 1
	bad := errors.New("固定任务参数不对")
	switch q.Task {
	case "自检":
		if n != 0 {
			return bad
		}
		return nil
	case "文件校验":
		if n < 1 || n > 2 {
			return bad
		}
		if n == 2 {
			if len(args[1]) != 64 {
				return bad
			}
			if _, e := hex.DecodeString(args[1]); e != nil {
				return bad
			}
		}
	case "ZIP解包":
		if n != 1 || !strings.EqualFold(path.Ext(args[0]), ".zip") {
			return bad
		}
	case "ZIP打包":
		if n < 1 || n > 64 {
			return bad
		}
		files = n
	case "表格查询":
		if n < 2 || n > 9 {
			return bad
		}
		files = n - 1
		sql := args[files]
		if len(sql) == 0 || len(sql) > 8<<10 || !utf8.ValidString(sql) || strings.IndexFunc(sql, func(c rune) bool { return unicode.IsControl(c) && c != '\n' && c != '\r' && c != '\t' }) >= 0 {
			return bad
		}
		for _, v := range args[:files] {
			switch strings.ToLower(path.Ext(v)) {
			case ".csv", ".json", ".jsonl", ".ndjson", ".parquet":
			default:
				return bad
			}
		}
	case "表格概览", "表格统计", "表格转Excel":
		if n != 1 || !strings.EqualFold(path.Ext(args[0]), ".csv") {
			return bad
		}
	case "图片改尺寸", "图片转格式", "图片裁剪":
		if n != 2 && q.Task != "图片裁剪" || q.Task == "图片裁剪" && n != 5 {
			return bad
		}
		switch strings.ToLower(path.Ext(args[0])) {
		case ".jpg", ".jpeg", ".png", ".webp", ".bmp":
		default:
			return errors.New("图片处理支持 JPEG、PNG、WebP 和 BMP")
		}
		if q.Task == "图片转格式" {
			switch strings.ToLower(args[1]) {
			case "jpg", "jpeg", "png":
			default:
				return bad
			}
		} else {
			for i, s := range args[1:] {
				x, err := strconv.Atoi(s)
				if err != nil || strconv.Itoa(x) != s || x < 0 || x > 16777216 || i >= 2 && x == 0 || q.Task == "图片改尺寸" && (x < 16 || x > 8192) {
					return bad
				}
			}
		}
	default:
		if _, e, known := q.ExternalArguments(); known {
			return e
		}
		return errors.New("离线环境没有此固定任务的处理器")
	}
	for _, v := range args[:files] {
		if _, e := CleanRel(v); e != nil || !strings.Contains(v, "/") || strings.HasSuffix(v, "/") {
			return bad
		}
	}
	return nil
}

// Stage records the original result finalizer, which is not serialized.
func (r *TaskResult) Stage(fn func(bool) error) { r.finish = fn }
func (r *TaskResult) Finish(success bool) error {
	fn := r.finish
	r.finish = nil
	if fn == nil {
		return nil
	}
	return fn(success)
}
