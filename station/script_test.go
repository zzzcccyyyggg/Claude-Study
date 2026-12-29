package station

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestScriptLimitsAndConflict(t *testing.T) {
	decode := func(v any, want bool) {
		t.Helper()
		raw, e := json.Marshal(v)
		if e != nil {
			t.Fatal(e)
		}
		_, e = DecodeScripts(raw)
		if (e == nil) != want {
			t.Fatal("unexpected admission", e)
		}
	}
	a := ScriptCommand{Program: "项目/A/x.js", Args: []string{"中文", strings.Repeat("x", 4096)}}
	b := ScriptCommand{Program: "项目/b/a.py"}
	decode(a, true)
	decode(ScriptCommand{Program: "项目/a.py"}, false)
	decode(ScriptCommand{Program: "项目/one/a.py", Args: []string{"x\ny"}}, false)
	decode(ScriptCommand{Program: "项目/one/a.py", Args: make([]string, 65)}, false)
	decode(ScriptCommand{Program: "项目/one/a.exe"}, false)
	decode(ScriptCommand{Program: "项目/one/a.wasm"}, true)
	decode(ScriptBatch{16, []ScriptCommand{a, b}}, true)
	decode(ScriptBatch{17, []ScriptCommand{a, b}}, false)
	decode(ScriptBatch{1, []ScriptCommand{a}}, false)
	decode(ScriptBatch{1, []ScriptCommand{a, {Program: "项目/a/other/y.js"}}}, false)
	decode(map[string]any{"program": a.Program, "parallel": 2, "programs": []ScriptCommand{a, b}}, false)
}
