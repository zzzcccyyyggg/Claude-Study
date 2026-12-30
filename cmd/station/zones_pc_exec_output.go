package main

import (
	"encoding/json"
	"strings"
	"unicode/utf8"
)

// A rotation resets the client's incremental decoder. Emit one replacement
// per malformed prefix, including a truncated final sequence only at EOF.
func pcAppendDecoded(out *strings.Builder, raw []byte, final bool) {
	for len(raw) > 0 {
		if raw[0] < utf8.RuneSelf {
			out.WriteByte(raw[0])
			raw = raw[1:]
			continue
		}
		r, n := utf8.DecodeRune(raw)
		if r == utf8.RuneError && n == 1 {
			// FullRune treats a disallowed continuation as the start of a new
			// error. Consume the longest prefix preceding that byte.
			if !utf8.FullRune(raw) {
				if final {
					out.WriteRune(utf8.RuneError)
				}
				return
			}
			for n < len(raw) && !utf8.FullRune(raw[:n+1]) {
				n++
			}
		}
		out.WriteRune(r)
		raw = raw[n:]
	}
}

// This is display validation of already reported changes. It grants
// no access to a path, and uses the client's Unicode casefold rules.
func pcTrackedPath(name string) bool {
	if len(name) > 4096 || !utf8.ValidString(name) || strings.ContainsRune(name, 0) {
		return false
	}
	for part := range strings.SplitSeq(name, "/") {
		if len(part) > 255 {
			return false
		}
		switch pcScriptFolderKey(part) {
		case "", "..", ".", ".claude", ".codex", ".ssh", ".config", ".aws", ".gnupg", ".azure", ".kube", ".credentials.json":
			return false
		}
	}
	return true
}

// Go's JSON encoder escapes the two Unicode separators even without HTML
// escaping. Preserve escaped backslashes in a literal filename.
var pcPathJSON = strings.NewReplacer(`\\`, `\\`, `\u2028`, "\u2028", `\u2029`, "\u2029")

// A malformed change report affects only this annotation. It cannot
// authorize a file read or alter the terminal status of the job.
func pcTrackedChanges(raw json.RawMessage) []string {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	bad := []string{"未能核对项目变更清单"}
	var report map[string]json.RawMessage
	if json.Unmarshal(raw, &report) != nil || report == nil {
		return bad
	}
	var incomplete pcOutputFlag
	if flag, ok := report["incomplete"]; ok && json.Unmarshal(flag, &incomplete) != nil {
		return bad
	}
	var paths []string
	if value, ok := report["paths"]; ok {
		if json.Unmarshal(value, &paths) != nil || paths == nil || len(paths) > 128 {
			return bad
		}
	}
	var lines []string
	if len(paths) > 0 {
		lines = append(lines, "命令运行期间有变化的同步文件：")
	}
	total := 0
	for i, name := range paths {
		total += len(name)
		if total > 24<<10 || i > 0 && paths[i-1] >= name || !pcTrackedPath(name) {
			return bad
		}
		lines = append(lines, "  "+pcPathJSON.Replace(pcOutputJSON(name)))
	}
	if incomplete {
		lines = append(lines, "部分同步文件未能核对，变更清单可能不完整")
	}
	return lines
}
