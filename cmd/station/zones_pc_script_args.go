package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"wscompute/station"
)

const pcScriptUsage = "pc script [--bg] 项目/子文件夹/程序.py|.js|.wasm [参数…]，或 pc script [--bg] --并行 N 程序1 [参数…] ::: 程序2 [参数…]（N 为 1 至 16）"

// pcScriptRequest reads only the arguments after "pc script". Validation
// of a logical name does not establish that the caller owns its contents.
func pcScriptRequest(args []string) (station.ScriptBatch, bool, error) {
	bad := func(reason string) (station.ScriptBatch, bool, error) {
		return station.ScriptBatch{}, false, errors.New("用法：" + reason)
	}
	bg, parallel := false, 0
	for len(args) > 0 && (args[0] == "--bg" || args[0] == "--并行") {
		if args[0] == "--bg" {
			bg = true
			args = args[1:]
			continue
		}
		if parallel != 0 || len(args) < 2 {
			return bad(pcScriptUsage)
		}
		parallel = pcScriptParallel(args[1])
		args = args[2:]
	}
	// A trailing option belongs to the program unless it unambiguously
	// follows a list of paths or a batch with explicit separators.
	if n := len(args); parallel == 0 && n >= 4 && args[n-2] == "--并行" && pcScriptTail(args[:n-2]) {
		parallel = pcScriptParallel(args[n-1])
		args = args[:n-2]
	}
	if parallel < 0 {
		return bad(pcScriptUsage)
	}
	groups := [][]string{args}
	if parallel != 0 {
		groups = pcScriptGroups(args)
		if len(groups) < 2 || len(groups) > 20 {
			return bad(pcScriptUsage)
		}
	}
	b := station.ScriptBatch{Parallel: max(parallel, 1)}
	var dirs []string
	for _, group := range groups {
		if len(group) == 0 || !pcScriptProgram(group[0]) {
			return bad(pcScriptUsage)
		}
		program, rest := group[0], group[1:]
		const invalid = "pc：给程序的参数最多 64 个，每个最长 4096 字节，不能有控制字符（含换行）"
		if len(rest) > 64 {
			return bad(invalid)
		}
		for _, arg := range rest {
			if len(arg) > 4096 || !utf8.ValidString(arg) || strings.IndexFunc(arg, unicode.IsControl) >= 0 {
				return bad(invalid)
			}
		}
		folder := pcScriptFolderKey(program[:strings.LastIndexByte(program, '/')+1])
		for _, other := range dirs {
			if strings.HasPrefix(folder, other) || strings.HasPrefix(other, folder) {
				return bad("同一批次中的程序须放在各自独立的项目子目录中")
			}
		}
		dirs = append(dirs, folder)
		b.Programs = append(b.Programs, station.ScriptCommand{Program: program, Args: append([]string{}, rest...)})
	}
	var body any = b
	if parallel == 0 {
		body = b.Programs[0]
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(body); err != nil {
		return bad(pcScriptUsage)
	}
	// The client counts the compact UTF-8 envelope with id=1. Preserve
	// literal backslash pairs while undoing Go's JavaScript-only escapes.
	raw := strings.TrimSuffix(buf.String(), "\n")
	if strings.Contains(raw, "\\u202") {
		raw = strings.NewReplacer("\\\\", "\\\\", "\\u2028", "\u2028", "\\u2029", "\u2029").Replace(raw)
	}
	const frameOverhead = len(`{"t":"script","id":1,"body":`) + 1
	if len(raw)+frameOverhead > 1<<20 {
		return bad("本批程序参数合计超过 1 MiB，请分批提交")
	}
	// Keep the station's own checks, including its internal file names
	// and its independently enforced directory comparison.
	parsed, err := station.DecodeScripts([]byte(raw))
	if err != nil {
		return station.ScriptBatch{}, false, err
	}
	return parsed, bg, nil
}

func pcScriptParallel(s string) int {
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || n > 16 || strconv.Itoa(n) != s {
		return -1
	}
	return n
}

func pcScriptProgram(s string) bool {
	if len(s) > 1024 || strings.Count(s, "/") < 2 {
		return false
	}
	parts := strings.Split(s, "/")
	if len(parts) > 32 {
		return false
	}
	ext := strings.ToLower(parts[len(parts)-1])
	if !strings.HasSuffix(ext, ".py") && !strings.HasSuffix(ext, ".js") && !strings.HasSuffix(ext, ".wasm") {
		return false
	}
	for _, part := range parts {
		if !station.ValidSharedName(part) {
			return false
		}
	}
	return true
}

func pcScriptTail(args []string) bool {
	allPaths := true
	for _, arg := range args {
		if arg == ":::" {
			return true
		}
		allPaths = allPaths && pcScriptProgram(arg)
	}
	return allPaths
}

func pcScriptGroups(args []string) [][]string {
	var groups [][]string
	start := 0
	for i, arg := range args {
		if arg == ":::" {
			groups = append(groups, args[start:i])
			start = i + 1
		}
	}
	if start != 0 {
		return append(groups, args[start:])
	}
	for i := range args {
		groups = append(groups, args[i:i+1])
	}
	return groups
}

// Directory comparisons need full Unicode folding, including expansions
// such as ß to ss. These are the Unicode 15.0 casefold differences after
// lowercasing. Cherokee's uppercase and lowercase keys compare identically.
var pcScriptFolds = map[rune]string{
	'µ': "μ", 'ß': "ss", 'ŉ': "ʼn", 'ſ': "s", 'ǰ': "j\u030c", '\u0345': "ι",
	'ΐ': "ι\u0308\u0301", 'ΰ': "υ\u0308\u0301", 'ς': "σ", 'ϐ': "β", 'ϑ': "θ", 'ϕ': "φ",
	'ϖ': "π", 'ϰ': "κ", 'ϱ': "ρ", 'ϵ': "ε", 'և': "եւ", 'ᲀ': "в",
	'ᲁ': "д", 'ᲂ': "о", 'ᲃ': "с", 'ᲄ': "т", 'ᲅ': "т", 'ᲆ': "ъ",
	'ᲇ': "ѣ", 'ᲈ': "ꙋ", 'ẖ': "h\u0331", 'ẗ': "t\u0308", 'ẘ': "w\u030a", 'ẙ': "y\u030a",
	'ẚ': "aʾ", 'ẛ': "ṡ", 'ὐ': "υ\u0313", 'ὒ': "υ\u0313\u0300", 'ὔ': "υ\u0313\u0301", 'ὖ': "υ\u0313\u0342",
	'ᾀ': "ἀι", 'ᾁ': "ἁι", 'ᾂ': "ἂι", 'ᾃ': "ἃι", 'ᾄ': "ἄι", 'ᾅ': "ἅι",
	'ᾆ': "ἆι", 'ᾇ': "ἇι", 'ᾐ': "ἠι", 'ᾑ': "ἡι", 'ᾒ': "ἢι", 'ᾓ': "ἣι",
	'ᾔ': "ἤι", 'ᾕ': "ἥι", 'ᾖ': "ἦι", 'ᾗ': "ἧι", 'ᾠ': "ὠι", 'ᾡ': "ὡι",
	'ᾢ': "ὢι", 'ᾣ': "ὣι", 'ᾤ': "ὤι", 'ᾥ': "ὥι", 'ᾦ': "ὦι", 'ᾧ': "ὧι",
	'ᾲ': "ὰι", 'ᾳ': "αι", 'ᾴ': "άι", 'ᾶ': "α\u0342", 'ᾷ': "α\u0342ι", 'ι': "ι",
	'ῂ': "ὴι", 'ῃ': "ηι", 'ῄ': "ήι", 'ῆ': "η\u0342", 'ῇ': "η\u0342ι", 'ῒ': "ι\u0308\u0300",
	'ΐ': "ι\u0308\u0301", 'ῖ': "ι\u0342", 'ῗ': "ι\u0308\u0342", 'ῢ': "υ\u0308\u0300", 'ΰ': "υ\u0308\u0301", 'ῤ': "ρ\u0313",
	'ῦ': "υ\u0342", 'ῧ': "υ\u0308\u0342", 'ῲ': "ὼι", 'ῳ': "ωι", 'ῴ': "ώι", 'ῶ': "ω\u0342",
	'ῷ': "ω\u0342ι", 'ﬀ': "ff", 'ﬁ': "fi", 'ﬂ': "fl", 'ﬃ': "ffi", 'ﬄ': "ffl",
	'ﬅ': "st", 'ﬆ': "st", 'ﬓ': "մն", 'ﬔ': "մե", 'ﬕ': "մի", 'ﬖ': "վն",
	'ﬗ': "մխ",
}

func pcScriptFolderKey(s string) string {
	var key strings.Builder
	for _, r := range s {
		if r == 'İ' {
			key.WriteString("i\u0307")
			continue
		}
		r = unicode.ToLower(r)
		if folded, ok := pcScriptFolds[r]; ok {
			key.WriteString(folded)
		} else {
			key.WriteRune(r)
		}
	}
	return key.String()
}

func pcScriptSummary(v station.ScriptResult) string {
	var out strings.Builder
	section := func(title, text string) {
		if text == "" {
			return
		}
		out.WriteString(title)
		out.WriteByte('\n')
		for _, r := range strings.TrimRight(text, "\n") {
			switch {
			case r == '\t':
				out.WriteString("    ")
			case r != '\n' && pcUnsafe(r):
				out.WriteByte('?')
			default:
				out.WriteRune(r)
			}
		}
		out.WriteByte('\n')
	}
	section("—— 程序的标准输出 ——", v.Stdout)
	section("—— 程序的标准错误 ——", v.Stderr)
	fmt.Fprintf(&out, "退出码 %d", v.Exit)
	if v.Error != "" {
		fmt.Fprintf(&out, "（%.200s）", pcVisible(v.Error))
	}
	if v.Written > 0 {
		out.WriteString("，往文件夹里写了 " + pcSize(float64(v.Written)))
	}
	fmt.Fprintf(&out, "，用时 %.1f 秒", v.Seconds)
	if v.Truncated {
		out.WriteString("（输出太长，只显示前面的部分）")
	}
	return out.String()
}
