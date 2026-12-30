package main

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"wscompute/station"
)

func TestPCScriptReceiptOwnership(t *testing.T) {
	id := func(letter string) string { return strings.Repeat(letter, 26) }
	job := func(letter string) station.JobInfo {
		return station.JobInfo{ID: id(letter), Task: scriptTask, State: "queued"}
	}
	turn := &zoneTurn{stationJobID: id("a")}
	other := &zoneTurn{stationJobID: id("b")}
	z := &zoneSession{zoneRoute: &zoneRoute{turns: map[string]*zoneTurn{"other": other, "current": turn}}}
	batch := station.ScriptBatch{Parallel: 2, Programs: []station.ScriptCommand{{Program: "alpha/a.py"}, {Program: "beta/b.js"}}}
	for _, bad := range [][]station.JobInfo{nil, {job("c")}, {job("c"), job("a")}, {job("b"), job("c")}, {job("c"), job("c")}, {job("c"), job("?")}} {
		if _, err := z.bindScripts(turn, batch, bad); err == nil || turn.job != nil || turn.scripts != nil {
			t.Fatal("invalid or duplicate receipts", bad)
		}
	}
	b, err := z.bindScripts(turn, batch, []station.JobInfo{job("c"), job("d")})
	if err != nil {
		t.Fatal(err)
	}
	turn.scripts = b
	b.next(turn)
	if !slices.Equal(b.outstanding(), []string{id("c"), id("d")}) || !turn.ownsStationJob(id("a")) || !turn.ownsStationJob(id("d")) || turn.ownsStationJob(id("b")) {
		t.Fatal("wrong ownership")
	}
	for _, key := range []string{"d", "c"} {
		item := b.find(id(key))
		item.info.State = "done"
		item.info.Script = &station.ScriptResult{Stdout: "test-" + key + "\n"}
		delete(b.pending, item.info.ID)
		b.next(turn)
		if key == "d" && (turn.stationJobID != id("c") || turn.job == nil) {
			t.Fatal("remaining job changed")
		}
	}
	out := b.answer()
	if turn.job != nil || len(b.outstanding()) != 0 || !strings.Contains(out, "test-c") || strings.Index(out, "test-c") >= strings.Index(out, "test-d") {
		t.Fatal(out)
	}
	if _, err := z.bindScripts(other, batch, []station.JobInfo{job("d"), job("f")}); err == nil {
		t.Fatal("receipt was reused by another turn")
	}
}

func TestPCScriptResultLimits(t *testing.T) {
	item := pcScriptItem{source: "data/a.py", info: station.JobInfo{ID: strings.Repeat("a", 26), Task: scriptTask, State: "done"}}
	item.info.Script = &station.ScriptResult{Stdout: "password=sample-for-mask-test\n"}
	if !item.failed() || item.row()["withheld"] != true || item.row()["stdout"] != nil || strings.Contains(item.line(true), "sample-for-mask-test") {
		t.Fatal("sensitive payload was not withheld")
	}
	item.info.Script.Stdout = strings.Repeat("界", 21000) + "\n"
	b := pcScriptBatch{}
	for i := range 20 {
		v := item
		v.info.ID = strings.Repeat(string(rune('a'+i)), 26)
		b.jobs = append(b.jobs, v)
	}
	text := b.answer()
	if !utf8.ValidString(text) || len(text) > 256<<10 || strings.Count(text, "本次答复仅显示部分内容") != 20 || !strings.Contains(text, b.jobs[19].info.ID) {
		t.Fatal("unexpected reply length or missing last item", len(text))
	}
}

func TestPCScriptExpiredReceipt(t *testing.T) {
	ctx, s := localFileGuest(t)
	if err := s.gateway.SetLocalVMFileTiers([]string{"task", "script", "native"}); err != nil {
		t.Fatal(err)
	}
	item := pcScriptItem{info: station.JobInfo{ID: strings.Repeat("a", 26), Task: scriptTask, State: "queued"}}
	for _, op := range []string{"cancel", "wait"} {
		trace := new(labTask)
		lines, err := s.followScript(ctx, trace, &item, op, false)
		if err != nil || item.info.State != "failed" || !slices.Equal(trace.Trace, []string{op}) || len(lines) != 1 || !strings.Contains(lines[0], "过期") {
			t.Fatal(op, err, lines, trace.Trace)
		}
	}
}

func TestPCScriptWirePreflight(t *testing.T) {
	cmd := station.ScriptCommand{Program: "data/a.py"}
	for range 44 {
		cmd.Args = append(cmd.Args, strings.Repeat("&", 4096))
	}
	// The compact UTF-8 transport leaves ampersands intact. This fits
	// and reaches the offline slot, where script permission is disabled.
	trace := new(labTask)
	s := new(localSlot)
	if _, err := s.submitScripts(t.Context(), station.ScriptBatch{Parallel: 1, Programs: []station.ScriptCommand{cmd}}, trace); err == nil || err == errSlotJob || !slices.Equal(trace.Trace, []string{"script"}) {
		t.Fatal(err, trace.Trace)
	}
	// Even with a compact encoder, escaping quotes in these otherwise
	// valid argument lists takes the combined frame over the limit.
	b := station.ScriptBatch{Parallel: 2}
	for _, name := range []string{"data/a.py", "data/b.py", "data/c.py"} {
		one := station.ScriptCommand{Program: name}
		for range 43 {
			one.Args = append(one.Args, strings.Repeat("\"", 4064))
		}
		b.Programs = append(b.Programs, one)
	}
	trace = new(labTask)
	if _, err := s.submitScripts(t.Context(), b, trace); err != errSlotJob || len(trace.Trace) != 0 {
		t.Fatal(err, trace.Trace)
	}
}

func TestPCScriptRetiredStationBeforeReply(t *testing.T) {
	f := vmRouteFlow(t, true)
	f.send(zoneInput{Op: "station-mode", Mode: "multi"}, "station-mode")
	if policy := policyAdmin(f, "set", "ws01", `{"tiers":["task","script"]}`); policy["ok"] != true {
		t.Fatal(policy)
	}
	mode, all, err := f.z.manager.StationInventory("ws01")
	if err != nil || len(all) != 2 {
		t.Fatal(err)
	}
	sent, _, root := scriptTurnArchive(f, "codex", "旧回执内容", false)
	f.send(pcObservation(sent, "--站", "2", "script", root+"alpha/main.py"), "completed")
	f.panel("POST", "/ws01/compute/disconnect", `{"slot":2}`, 200)
	f.send(zoneInput{Op: "stations", ID: "ws01", Mode: mode, Stations: &all}, "stations")
	f.reject(zoneInput{Op: "assistant", ID: sent["id"].(string), Assistant: &assistantInput{UseResult: true}})
	f.inFlush(3)
	lost := f.send(zoneInput{Op: "dispatch-peek"}, "outbox")
	text := strings.Join(lost["parts"].([]string), "")
	if lost["request"] != sent["id"] || strings.Contains(text, "旧回执内容") || !strings.Contains(text, "原算力站已移除") {
		t.Fatal(lost)
	}
	f.confirm(lost)
}
