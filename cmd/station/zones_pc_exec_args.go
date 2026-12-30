package main

import (
	"bytes"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"wscompute/station"
)

// parsePCExec only parses tokens following "exec". Successful parsing grants
// no execution rights; the offline caller must still restrict argv and env.
func parsePCExec(args []string) (station.NativeCommand, bool) {
	var cmd station.NativeCommand
	for len(args) > 0 && strings.HasPrefix(args[0], "-") {
		flag := args[0]
		args = args[1:]
		if flag == "--" {
			break
		}
		if flag == "--bg" && !cmd.Bg {
			cmd.Bg = true
			continue
		}
		if len(args) == 0 {
			return station.NativeCommand{}, false
		}
		v := args[0]
		args = args[1:]
		switch {
		case flag == "--在" && cmd.Project == "":
			if !pcExecProject(v) {
				return station.NativeCommand{}, false
			}
			cmd.Project = v
		case flag == "--超时" && cmd.TimeoutSec == 0:
			// One to three ASCII decimal digits; leading zeroes are valid.
			if len(v) < 1 || len(v) > 3 || v[0] < '0' || v[0] > '9' {
				return station.NativeCommand{}, false
			}
			minutes, err := strconv.Atoi(v)
			if err != nil || minutes < 1 || minutes > 480 {
				return station.NativeCommand{}, false
			}
			cmd.TimeoutSec = minutes * 60
		case flag == "-e" && len(cmd.Env) < 32:
			cmd.Env = append(cmd.Env, v)
		default:
			return station.NativeCommand{}, false
		}
	}
	cmd.Argv = args
	// Start builds and validates a wire value without launching anything.
	// It checks the argv byte budget, env names/values, duplicate and reserved
	// keys, private project names, UTF-8, and embedded NULs.
	if _, err := cmd.Start("pc-parse"); err != nil || !pcExecFrameFits(cmd) {
		return station.NativeCommand{}, false
	}
	cmd.Argv = slices.Clone(args)
	return cmd, true
}

// The client admits CJK unified and compatibility ideographs and ideographic
// zero. Start's broader Han script check also accepts e.g. radicals and 々.
func pcExecProject(s string) bool {
	if s == "" || len(s) > 255 {
		return false
	}
	for _, r := range s {
		if r < 128 || r == '〇' || unicode.Is(unicode.Unified_Ideograph, r) ||
			r >= 0xf900 && r <= 0xfa6d || r >= 0xfa70 && r <= 0xfad9 || r >= 0x2f800 && r <= 0x2fa1d {
			continue
		}
		return false
	}
	return true
}

func pcExecFrameFits(cmd station.NativeCommand) bool {
	// Match compact UTF-8 JSON with id=1. The four-byte length prefix is
	// outside the limit. The encoder's newline accounts for the closing }.
	const prefix = `{"t":"exec","id":1,"body":`
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if enc.Encode(cmd) != nil {
		return false
	}
	if len(prefix)+b.Len() <= 1<<20 {
		return true
	}
	// Python leaves U+2028/U+2029 intact. Literal backslash pairs stay escaped.
	raw := b.String()
	if !strings.Contains(raw, "\\u202") {
		return false
	}
	raw = strings.NewReplacer("\\\\", "\\\\", "\\u2028", "\u2028", "\\u2029", "\u2029").Replace(raw)
	return len(prefix)+len(raw) <= 1<<20
}
