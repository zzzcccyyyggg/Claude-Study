package main

import (
	"slices"
	"testing"

	"wscompute/wxbridge"
)

// Two invoices can have the same basename without being the same file.
// Check the ZIP actually claimed by the original chat after a cold reopen.
func TestPCArchivePathsDeferred(t *testing.T) {
	f := deferredFlow(t)
	a := labFile{Name: "first.txt", Data: []byte("invoice A")}
	b := labFile{Name: "second.txt", Data: []byte("invoice B")}
	sent := assistantPutTurn(f, "claude", a, b)
	const left, right = "素材/账单/甲/报告.txt", "素材/账单/乙/报告.txt"
	assistantPut(f, sent, 2, []string{left}, []int64{int64(len(a.Data))}, nativeInput+a.Name, left)
	assistantPut(f, sent, 2, []string{right}, []int64{int64(len(b.Data))}, nativeInput+b.Name, right)
	run := pcObservation(sent, "--站", "2", "run", "ZIP打包", right, left, "--bg")
	before := len(f.z.history.Events)
	f.reject(pcObservation(sent, "run", "ZIP打包", right, left))
	for _, p := range []string{right, "素材/账单/丙/报告.txt", "素材/账单/甲/../乙/报告.txt", nativeInput + a.Name} {
		f.reject(pcObservation(sent, "--站", "2", "run", "ZIP打包", right, p))
	}
	if len(f.z.history.Events) != before {
		t.Fatal("invalid request changed the transcript")
	}
	f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
	f.reject(run)
	f.send(zoneInput{Op: "file-link"}, "file-link")
	submitted := f.send(run, "submitted")
	if submitted["slot"] != 2 || !slices.Equal(submitted["requests"].([]string), []string{"run"}) {
		t.Fatal("wrong station or duplicate upload", submitted)
	}
	f.reject(run)
	job := submitted["job"].(string)
	wait := pcObservation(sent, "wait", job)
	wait.PC.DeferGet = true
	done := f.send(wait, "completed")
	source := "成果/packed-" + job + ".zip"
	trace := done["requests"].([]string)
	if done["path"] != source || len(trace) == 0 || slices.ContainsFunc(trace, func(op string) bool { return op != "wait" }) {
		t.Fatal("did not wait for the original station result", done)
	}
	id := sent["id"].(string)
	deferred := f.z.turns[id].deferred
	if deferred == nil || deferred.Bytes <= 0 {
		t.Fatal("missing result descriptor")
	}
	d := deferredReceipt{sent: sent, id: id, job: job, source: source, size: deferred.Bytes}
	d.download(f, "")
	f.restart()
	f.reject(d.get(""))
	if len(f.z.slots) != 0 {
		t.Fatal("replay started a station")
	}
	assistantPutClaim(f, sent, job, labFile{Name: "乙/报告.txt", Data: b.Data}, labFile{Name: "甲/报告.txt", Data: a.Data})
	if len(f.z.claims) != 1 || f.z.claims[0].peer != "主控" {
		t.Fatal("missing private receipt")
	}
	verify := zoneInput{Op: "verify-delivery", ID: f.z.claims[0].id, Delivery: []wxbridge.ChatEvidence{{
		Title: "乙方", Checks: []wxbridge.ChatCheck{{Changed: true, Cleared: true}},
	}}}
	f.send(verify, "unconfirmed")
	verify.Delivery[0].Title = "主控"
	f.send(verify, "ack")
	f.restart()
	f.reject(verify)
	if duplicate := f.send(dispatchMsg("duplicate", "/取 packed-"+job+".zip"), "reply"); duplicate["attachment"] != nil || duplicate["receipt"] != nil {
		t.Fatal("archive claimed twice")
	}
}

// The shared folder and the synthetic guest both contain 汇总.txt. The
// archive must use the logical roots and the correct copy from each.
func TestPCArchivePathsMixedVM(t *testing.T) {
	f := vmRouteFlow(t, true)
	sent := assistantPutTurn(f, "codex", labFile{Name: "a.txt", Data: []byte("one")}, labFile{Name: "b.txt", Data: []byte("two")})
	const input = "素材/汇总.txt"
	f.send(pcObservation(sent, "put", nativeInput+"a.txt", input), "pc-put")
	f.send(pcObservation(sent, "put", nativeInput+"b.txt", "素材/"), "pc-put")
	assistantVMCopy(f, sent, 1, "put", "two", assistantVMGuest, "放", "素材/b.txt", assistantVMGuest)
	result := assistantVMCopy(f, sent, 1, "get", "two", assistantVMGuest, "取", assistantVMGuest)["path"].(string)
	if result != "成果/汇总.txt" {
		t.Fatal(result)
	}
	run := pcObservation(sent, "run", "ZIP打包", input, result)
	f.panel("POST", "/ws01/compute/tiers", `{"tiers":["task"]}`, 200)
	f.reject(run)
	f.panel("POST", "/ws01/compute/tiers", `{"tiers":["task","native"]}`, 200)
	done := f.send(run, "completed")
	trace := done["requests"].([]string)
	if len(trace) < 2 || trace[0] != "run" || trace[len(trace)-1] != "get" || slices.Contains(trace, "put") {
		t.Fatal("unexpected transfer", trace)
	}
	assistantPutClaim(f, sent, done["job"].(string), labFile{Name: input, Data: []byte("one")}, labFile{Name: result, Data: []byte("two")})
}

func TestPCArchivePathsOwnershipAndCollision(t *testing.T) {
	const x, y = "素材/甲/report.txt", "素材/乙/report.txt"
	stage := &pcStage{request: "a", prefix: batchDir(9), entries: map[string]pcStagedFile{
		x: {}, y: {}, "report.txt": {}, "素材/甲/REPORT.txt": {},
		"素材/甲/ß.txt": {}, "素材/甲/SS.txt": {}, "素材/甲/i.txt": {}, "素材/甲/İ.txt": {},
		"素材/丙/report.txt": {}, "素材/丁/report.txt": {}, "素材/戊/report.txt": {}, "素材/己/report.txt": {},
	}}
	s := &localSlot{stages: []*pcStage{stage}}
	if _, err := s.pcPlan("b", "ZIP打包", []string{x, y}); err == nil {
		t.Fatal("foreign station stage accepted")
	}
	for _, args := range [][]string{
		nil, {x, x}, {x, "report.txt"}, {x, "素材/甲/REPORT.txt"}, {x, stage.prefix + y},
		{"素材/甲/ß.txt", "素材/甲/SS.txt"}, {"素材/甲/i.txt", "素材/甲/İ.txt"},
		{x, y, "素材/丙/report.txt", "素材/丁/report.txt", "素材/戊/report.txt", "素材/己/report.txt"},
		{x, y, "--extra"}, {x, "成果/report.txt"},
	} {
		if _, err := s.pcPlan("a", "ZIP打包", args); err == nil {
			t.Fatalf("accepted invalid paths %q", args)
		}
	}
	inputs := []labFile{{Name: "file.txt"}, {Name: "FILE.txt"}}
	if _, _, _, err := zoneTask("ZIP打包", batchDir(1), inputs, nil); err == nil {
		t.Fatal("flat input aliases accepted")
	}
	if _, err := s.pcPlan("a", "ZIP打包", []string{x, y}); err != nil {
		t.Fatal(err)
	}
	delete(stage.entries, y)
	if _, _, err := stage.task("ZIP打包", []string{x, y}, nil); err == nil {
		t.Fatal("submission reused a removed file")
	}
	stage.job = "done"
	if _, _, err := stage.task("ZIP打包", []string{x}, nil); err == nil {
		t.Fatal("reused a completed turn")
	}
}
