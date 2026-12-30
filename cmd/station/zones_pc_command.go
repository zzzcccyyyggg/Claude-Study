package main

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// pcCommand contains a fixed station operation. Paths are logical names
// or inbound references, never host paths or a command line to run.
type pcCommand struct {
	ExplicitOut bool
	Op          string
	Slot        int
	Task        string
	Params      []string
	Background  bool
	Job         string
	JSON        bool
	Force       bool
	Yes         bool
	Recursive   bool
	Many        bool
	DryRun      bool
	WithGit     bool
}

// parsePCCommand reads an already tokenized workspace request. Station
// selection, ownership of the turn and permission to act are checked by the
// caller. A zero slot means the current selection at the time of dispatch.
func parsePCCommand(argv []string, files []labFile) (pcCommand, error) {
	return parsePCInputs(argv, files, false)
}

// Only authenticated assistant dispatch can resolve a live station path.
func parsePCInputs(argv []string, files []labFile, staged bool) (pcCommand, error) {
	if len(argv) < 2 || argv[0] != "pc" {
		return pcCommand{}, errNoTurn
	}
	var c pcCommand
	args := argv[1:]
	if args[0] == "--站" {
		if len(args) < 3 || len(args[1]) != 1 || args[1][0] < '1' || args[1][0] > '3' {
			return pcCommand{}, errNoTurn
		}
		c.Slot = int(args[1][0] - '0')
		args = args[2:]
	}
	switch args[0] {
	case "tasks":
		if len(args) != 1 {
			return pcCommand{}, errNoTurn
		}
		c.Op = "pc-tasks"
		return c, nil
	case "exec":
		if !staged {
			return pcCommand{}, errNoTurn
		}
		c.Op, c.Params = "pc-exec", args[1:]
		return c, nil
	case "script":
		if !staged {
			return pcCommand{}, errNoTurn
		}
		c.Op, c.Params = "pc-script", args[1:]
		return c, nil
	case "port":
		if _, err := pcPortRequest(args[1:]); err != nil {
			return pcCommand{}, err
		}
		c.Op, c.Params = "pc-port", args[1:]
		return c, nil
	case "toolchain":
		if _, err := pcToolRequest(args[1:]); err != nil {
			return pcCommand{}, err
		}
		c.Op, c.Params = "pc-toolchain", args[1:]
		return c, nil
	case "sync":
		return parsePCSync(c, args[1:], files)
	case "vm":
		return parsePCVM(c, args[1:])
	case "mv", "rm":
		return parsePCManage(c, args)
	case "put":
		return parsePCPut(c, args[1:], files)
	case "ls", "du", "get":
		return parsePCFileCommand(c, args)
	case "站":
		if len(args) > 2 || len(args) == 2 && args[1] != "--json" {
			return pcCommand{}, errNoTurn
		}
		// These two subcommands precede ordinary --站 selection.
		return pcCommand{Op: "pc-stations", JSON: len(args) == 2}, nil
	case "用":
		if len(args) != 2 || len(args[1]) != 1 || args[1][0] < '1' || args[1][0] > '3' {
			return pcCommand{}, errNoTurn
		}
		return pcCommand{Op: "select", Slot: int(args[1][0] - '0')}, nil
	case "status":
		for _, opt := range args[1:] {
			if opt != "--json" {
				return pcCommand{}, errNoTurn
			}
		}
		return pcCommand{Op: "pc-status", Slot: c.Slot, JSON: len(args) > 1}, nil
	case "jobs":
		if len(args) != 1 {
			return pcCommand{}, errNoTurn
		}
		c.Op = "jobs"
		return c, nil
	case "wait", "cancel":
		// Toolchain and offline check receipts are private to one turn.
		if staged && len(args) == 2 && pcToolID(args[1]) {
			c.Op, c.Params = "pc-tool-wait", args[1:]
			if args[0] == "cancel" {
				c.Op = "pc-exec-cancel"
			}
			return c, nil
		}
		if len(args) != 2 || !slotJobID.MatchString(args[1]) || args[1] == "--bg" || strings.HasPrefix(args[1], "vm-") {
			return pcCommand{}, errNoTurn
		}
		c.Op, c.Job = args[0], args[1]
		return c, nil
	case "run":
		c.Op = "compute"
	default:
		return pcCommand{}, errNoTurn
	}

	// The original parser accepts --bg anywhere before --. Repetition
	// merely sets the same flag. Preserve all remaining positional bytes.
	flags := true
	var rest []string
	for _, a := range args[1:] {
		switch {
		case flags && a == "--":
			flags = false
		case flags && a == "--bg":
			c.Background = true
		case flags && strings.HasPrefix(a, "-") && a != "-":
			return pcCommand{}, errNoTurn
		case !utf8.ValidString(a) || strings.IndexByte(a, 0) >= 0:
			return pcCommand{}, errNoTurn
		default:
			rest = append(rest, a)
		}
	}
	if len(rest) == 0 {
		return pcCommand{}, errNoTurn
	}
	c.Task, rest = rest[0], rest[1:]
	if c.Task == "表格查询" {
		return parsePCTableQuery(c, rest, files, staged)
	}
	if c.Task == "图片批量" {
		return parsePCImageBatch(c, rest, files, staged)
	}
	if staged && len(files) > 0 && len(rest) > 0 && !strings.HasPrefix(rest[0], nativeInput) {
		c.Op, c.Params = "pc-run", rest
		return c, nil
	}
	n := len(files)
	if c.Task == "按剪辑单渲染" {
		// Only the CSV is positional. zoneTask binds each source inside
		// the CSV to one of the other attachments in this same turn.
		n = 1
	}
	if n > len(files) || n > len(rest) {
		return pcCommand{}, errNoTurn
	}
	// ZIP also checks the uppercase form on the client, in addition to
	// the station's lowercase check. The two folds differ for some names.
	seen := map[string]bool{}
	for i, f := range files[:n] {
		if rest[i] != nativeInput+f.Name {
			return pcCommand{}, errNoTurn
		}
		if c.Task == "ZIP打包" {
			key := pcZIPKey(f.Name)
			if seen[key] {
				return pcCommand{}, errNoTurn
			}
			seen[key] = true
		}
	}
	for _, value := range rest[n:] {
		if strings.HasPrefix(value, nativeInput) {
			return pcCommand{}, errNoTurn
		}
		c.Params = append(c.Params, value)
	}
	// Validate before claiming the request. The station will generate its
	// own batch directory and revalidate the real transfer on submission.
	if _, _, _, err := zoneTask(c.Task, batchDir(1), files, c.Params); err != nil {
		return pcCommand{}, errNoTurn
	}
	return c, nil
}

// Python str.upper() can expand a single character. The client compares
// these keys before submitting a ZIP job; the original names stay intact.
func pcZIPKey(name string) string {
	var key strings.Builder
	key.Grow(len(name))
	for _, r := range name {
		if expansion, ok := pcUpperExpansions[r]; ok {
			key.WriteString(expansion)
		} else {
			key.WriteRune(unicode.ToUpper(r))
		}
	}
	return key.String()
}

// Generated from Python 3.12.10, unicodedata.unidata_version == "15.0.0".
// Regenerate the entries in ascending code point order with Python:
//
//	for i in range(sys.maxunicode + 1):
//	    value = chr(i).upper()
//	    if len(value) > 1:
//	        print(f"0x{i:04X}: {json.dumps(value, ensure_ascii=True)},")
var pcUpperExpansions = map[rune]string{
	0x00DF: "SS",
	0x0149: "\u02bcN",
	0x01F0: "J\u030c",
	0x0390: "\u0399\u0308\u0301",
	0x03B0: "\u03a5\u0308\u0301",
	0x0587: "\u0535\u0552",
	0x1E96: "H\u0331",
	0x1E97: "T\u0308",
	0x1E98: "W\u030a",
	0x1E99: "Y\u030a",
	0x1E9A: "A\u02be",
	0x1F50: "\u03a5\u0313",
	0x1F52: "\u03a5\u0313\u0300",
	0x1F54: "\u03a5\u0313\u0301",
	0x1F56: "\u03a5\u0313\u0342",
	0x1F80: "\u1f08\u0399",
	0x1F81: "\u1f09\u0399",
	0x1F82: "\u1f0a\u0399",
	0x1F83: "\u1f0b\u0399",
	0x1F84: "\u1f0c\u0399",
	0x1F85: "\u1f0d\u0399",
	0x1F86: "\u1f0e\u0399",
	0x1F87: "\u1f0f\u0399",
	0x1F88: "\u1f08\u0399",
	0x1F89: "\u1f09\u0399",
	0x1F8A: "\u1f0a\u0399",
	0x1F8B: "\u1f0b\u0399",
	0x1F8C: "\u1f0c\u0399",
	0x1F8D: "\u1f0d\u0399",
	0x1F8E: "\u1f0e\u0399",
	0x1F8F: "\u1f0f\u0399",
	0x1F90: "\u1f28\u0399",
	0x1F91: "\u1f29\u0399",
	0x1F92: "\u1f2a\u0399",
	0x1F93: "\u1f2b\u0399",
	0x1F94: "\u1f2c\u0399",
	0x1F95: "\u1f2d\u0399",
	0x1F96: "\u1f2e\u0399",
	0x1F97: "\u1f2f\u0399",
	0x1F98: "\u1f28\u0399",
	0x1F99: "\u1f29\u0399",
	0x1F9A: "\u1f2a\u0399",
	0x1F9B: "\u1f2b\u0399",
	0x1F9C: "\u1f2c\u0399",
	0x1F9D: "\u1f2d\u0399",
	0x1F9E: "\u1f2e\u0399",
	0x1F9F: "\u1f2f\u0399",
	0x1FA0: "\u1f68\u0399",
	0x1FA1: "\u1f69\u0399",
	0x1FA2: "\u1f6a\u0399",
	0x1FA3: "\u1f6b\u0399",
	0x1FA4: "\u1f6c\u0399",
	0x1FA5: "\u1f6d\u0399",
	0x1FA6: "\u1f6e\u0399",
	0x1FA7: "\u1f6f\u0399",
	0x1FA8: "\u1f68\u0399",
	0x1FA9: "\u1f69\u0399",
	0x1FAA: "\u1f6a\u0399",
	0x1FAB: "\u1f6b\u0399",
	0x1FAC: "\u1f6c\u0399",
	0x1FAD: "\u1f6d\u0399",
	0x1FAE: "\u1f6e\u0399",
	0x1FAF: "\u1f6f\u0399",
	0x1FB2: "\u1fba\u0399",
	0x1FB3: "\u0391\u0399",
	0x1FB4: "\u0386\u0399",
	0x1FB6: "\u0391\u0342",
	0x1FB7: "\u0391\u0342\u0399",
	0x1FBC: "\u0391\u0399",
	0x1FC2: "\u1fca\u0399",
	0x1FC3: "\u0397\u0399",
	0x1FC4: "\u0389\u0399",
	0x1FC6: "\u0397\u0342",
	0x1FC7: "\u0397\u0342\u0399",
	0x1FCC: "\u0397\u0399",
	0x1FD2: "\u0399\u0308\u0300",
	0x1FD3: "\u0399\u0308\u0301",
	0x1FD6: "\u0399\u0342",
	0x1FD7: "\u0399\u0308\u0342",
	0x1FE2: "\u03a5\u0308\u0300",
	0x1FE3: "\u03a5\u0308\u0301",
	0x1FE4: "\u03a1\u0313",
	0x1FE6: "\u03a5\u0342",
	0x1FE7: "\u03a5\u0308\u0342",
	0x1FF2: "\u1ffa\u0399",
	0x1FF3: "\u03a9\u0399",
	0x1FF4: "\u038f\u0399",
	0x1FF6: "\u03a9\u0342",
	0x1FF7: "\u03a9\u0342\u0399",
	0x1FFC: "\u03a9\u0399",
	0xFB00: "FF",
	0xFB01: "FI",
	0xFB02: "FL",
	0xFB03: "FFI",
	0xFB04: "FFL",
	0xFB05: "ST",
	0xFB06: "ST",
	0xFB13: "\u0544\u0546",
	0xFB14: "\u0544\u0535",
	0xFB15: "\u0544\u053b",
	0xFB16: "\u054e\u0546",
	0xFB17: "\u0544\u053d",
}
