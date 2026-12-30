package station

import (
	"encoding/json"
	"errors"
	"math"
	"path"
	"reflect"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// LiteralScriptCap is negotiated only by the disposable VM test adapter.
// No runtime or general-purpose execution capability is implied.
const LiteralScriptCap = "fixture-script-literal"
const LiteralUnsupported = "离线样例仅支持输出单个字符串，未执行程序"

var literalID = regexp.MustCompile("^[a-z2-7]{26}$")

// ValidateLiteralJob checks the shape of this fixture's reply. The caller
// still binds the ID to its own submission, turn, station and source path.
func ValidateLiteralJob(info JobInfo) error {
	bad := errors.New("受控程序回执无效")
	if info.Task != "受控程序" || !literalID.MatchString(info.ID) ||
		!reflect.DeepEqual(info.TaskResult, TaskResult{Script: info.Script}) {
		return bad
	}
	if info.State != "done" && info.Script != nil || info.State != "failed" && info.Message != "" ||
		info.Step != "" && (info.Step != "处理中" || info.State != "running" && info.State != "cancelling") {
		return bad
	}
	switch info.State {
	case "queued", "running", "cancelling", "cancelled":
		return nil
	case "failed":
		if info.Message != "" && utf8.ValidString(info.Message) && len(info.Message) <= 4096 {
			return nil
		}
	case "done":
		s := info.Script
		if s == nil || s.Written != 0 || s.Stderr != "" || math.IsNaN(s.Seconds) || math.IsInf(s.Seconds, 0) || s.Seconds < 0 {
			return bad
		}
		switch s.Exit {
		case 0:
			if s.Error != "" || !utf8.ValidString(s.Stdout) || len(s.Stdout) > 64<<10 {
				return bad
			}
			if s.Truncated {
				// Slicing a multibyte UTF-8 string can remove up to three bytes.
				if len(s.Stdout) >= (64<<10)-3 {
					return nil
				}
			} else if strings.HasSuffix(s.Stdout, "\n") {
				return nil
			}
		case 1:
			if s.Error == LiteralUnsupported && s.Stdout == "" && !s.Truncated {
				return nil
			}
		}
	}
	return bad
}

type ScriptBatch struct {
	Parallel int             `json:"parallel"`
	Programs []ScriptCommand `json:"programs"`
}

func DecodeScripts(raw []byte) (b ScriptBatch, err error) {
	bad := errors.New("受控程序参数无效")
	var fields map[string]json.RawMessage
	if len(raw) > 1<<20 || DecodeStrict(raw, &fields) != nil {
		return b, bad
	}
	if _, ok := fields["program"]; ok {
		var one ScriptCommand
		if DecodeStrict(raw, &one) != nil {
			return b, bad
		}
		b = ScriptBatch{Parallel: 1, Programs: []ScriptCommand{one}}
	} else if DecodeStrict(raw, &b) != nil || b.Parallel < 1 || b.Parallel > 16 || len(b.Programs) < 2 || len(b.Programs) > 20 {
		return b, bad
	}
	dirs := []string{}
	for _, q := range b.Programs {
		p, e := CleanRel(q.Program)
		if e != nil || p != q.Program || strings.Count(p, "/") < 2 || len(q.Args) > 64 {
			return b, bad
		}
		switch strings.ToLower(path.Ext(p)) {
		case ".js", ".py", ".wasm":
		default:
			return b, bad
		}
		for _, a := range q.Args {
			if len(a) > 4096 || !utf8.ValidString(a) || strings.IndexFunc(a, unicode.IsControl) >= 0 {
				return b, bad
			}
		}
		d := strings.ToUpper(path.Dir(p)) + "/"
		for _, s := range dirs {
			if strings.HasPrefix(s, d) || strings.HasPrefix(d, s) {
				return b, errors.New("同一批次中的程序须放在各自独立的项目子目录中")
			}
		}
		dirs = append(dirs, d)
	}
	return b, nil
}
