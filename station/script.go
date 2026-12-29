package station

import (
	"encoding/json"
	"errors"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"
)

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
