package main

import (
	"archive/zip"
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"

	"wscompute/station"
	"wscompute/wxbridge"
)

func multiGetSource(f *collectionFlow, agent string, names []string, bodies []string) (row, []string) {
	f.t.Helper()
	var buf bytes.Buffer
	zipw := zip.NewWriter(&buf)
	for i, name := range names {
		w, err := zipw.Create(name)
		if err != nil {
			f.t.Fatal(err)
		}
		if _, err = w.Write([]byte(bodies[i])); err != nil {
			f.t.Fatal(err)
		}
	}
	if err := zipw.Close(); err != nil {
		f.t.Fatal(err)
	}
	input := agent + ".zip"
	sent := assistantFolderTurn(f, agent, input, buf.String())
	job := f.send(pcObservation(sent, "run", "ZIP解包", nativeInput+input, "--bg"), "submitted")["job"].(string)
	f.send(pcObservation(sent, "wait", job), "completed")
	var paths []string
	for _, name := range names {
		paths = append(paths, "成果/unpacked-"+job+"/"+name)
	}
	return sent, paths
}

func multiGetInput(sent row, paths ...string) zoneInput {
	return pcObservation(sent, append(append([]string{"get"}, paths...), pcOutDir)...)
}

func finishGet(f *collectionFlow, id string) {
	f.t.Helper()
	f.send(zoneInput{Op: "assistant", ID: id, Assistant: &assistantInput{UseResult: true}}, "assistant")
	f.send(zoneInput{Op: "advance", Seconds: 3}, "flushed")
}

func TestZoneMultiGetOrderedPages(t *testing.T) {
	for _, auto := range []bool{true, false} {
		t.Run(fmt.Sprint(auto), func(t *testing.T) {
			f := collectionStart(t, false)
			nativeConnection(f, fmt.Sprintf(`{"outAuto":%t}`, auto), "")
			names := []string{"z.txt", "b.txt", "c.txt", "d.txt", "a.txt", "f.txt", "g.txt"}
			src := slices.Clone(names)
			src[2] = "nested/" + src[2]
			bodies := []string{"首件", "第二件", "第三件", "第四件", "第五件", "第六件", "最后一件"}
			sent, paths := multiGetSource(f, "claude", src, bodies)
			q := multiGetInput(sent, paths...)
			r := f.send(q, "pc-get")
			rows := r["files"].([]row)
			if len(rows) != len(names) || r["exit_code"] != 0 {
				t.Fatal(r)
			}
			for i, item := range rows {
				if item["name"] != names[i] || item["path"] != paths[i] || item["sha256"] != digestFile([]byte(bodies[i])) || item["exit_code"] != 0 {
					t.Fatal(item)
				}
			}
			f.restart()
			if len(f.z.slots) != 0 {
				t.Fatal("replayed download opened a station")
			}
			f.reject(q)
			finishGet(f, q.ID)
			peek := zoneInput{Op: "dispatch-peek"}
			initial := f.send(peek, "outbox")
			if f.send(peek, "outbox")["id"] != initial["id"] || len(f.z.dispatch.notes) != len(paths)-1 {
				t.Fatal("duplicate notices")
			}
			f.restart()
			for i, name := range names {
				action := "notice"
				if i == 0 {
					action = "outbox"
				}
				r := f.send(peek, action)
				if d := r["file"].(wxbridge.FileDecision); d.Name != name || r["to"] != "主控" {
					t.Fatal(r)
				}
				if auto {
					if g := r["attachment"].(*labFile); g.Name != name || string(g.Data) != bodies[i] {
						t.Fatal(g)
					}
				} else if !slices.Contains(r["parts"].([]string), expectedOffer(name, len(bodies[i]))) {
					t.Fatal(r)
				}
				f.send(zoneInput{Op: "ack", ID: r["id"].(string)}, "ack")
			}
			f.restart()
			f.reject(peek)
			if !auto {
				for i := len(names) - 1; i >= 0; i-- {
					r := f.send(dispatchMsg("claim-"+names[i], "/取 "+names[i]), "reply")
					if string(r["attachment"].(*labFile).Data) != bodies[i] {
						t.Fatal("crossed files")
					}
				}
			}
			if len(f.z.offers) != 0 {
				t.Fatal("unclaimed result")
			}
		})
	}
}

func TestZoneMultiGetPartial(t *testing.T) {
	f := collectionStart(t, false)
	nativeConnection(f, `{"outAuto":false}`, "")
	sent, job, dir := assistantFolderUnpack(f, "claude", "内容")
	missing := []string{dir + "/未找到.txt", dir + "/无此目录/丢失.txt"}
	retry := multiGetInput(sent, missing...)
	lost := f.send(retry, "pc-get")
	if lost["exit_code"] != 1 || lost["stdout"] != "" || len(f.z.offers) != 0 || f.z.turns[retry.ID].output != nil {
		t.Fatal(lost)
	}
	q := pcObservation(sent, "get", "-fy", dir+"/另一份.txt", missing[0], "--", dir+"/子目录/汇总.txt", "data/transfer/out")
	r := f.send(q, "pc-get")
	items := r["files"].([]row)
	if r["exit_code"] != 1 || r["job"] != job || len(items) != 3 || items[0]["exit_code"] != 0 || items[1]["reason"] != "not-found" || items[2]["exit_code"] != 0 || strings.Count(r["stdout"].(string), "\n") != 1 {
		t.Fatal(r)
	}
	f.restart()
	finishGet(f, q.ID)
	p := f.send(zoneInput{Op: "dispatch-peek"}, "outbox")
	if len(f.z.offers) != 2 || p["file"].(wxbridge.FileDecision).Name != "另一份.txt" {
		t.Fatal("partial results")
	}
	f.send(zoneInput{Op: "ack", ID: p["id"].(string)}, "ack")
	n := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
	if n["file"].(wxbridge.FileDecision).Name != "汇总.txt" {
		t.Fatal(n)
	}
}

func TestZoneMultiGetOwnership(t *testing.T) {
	f := collectionStart(t, false)
	a, _, dir := assistantFolderUnpack(f, "codex", "甲")
	b, _, other := assistantFolderUnpack(f, "claude", "乙")
	x, y := dir+"/另一份.txt", dir+"/子目录/汇总.txt"
	good := multiGetInput(a, x, y)
	n := len(f.z.history.Events)
	for _, p := range []zoneInput{
		multiGetInput(a, x, other+"/子目录/汇总.txt"), multiGetInput(b, x, y),
		multiGetInput(a, x, x), multiGetInput(a, x, dir+"/子目录/另一份.txt"),
		multiGetInput(a, x, dir+"/../丢失.txt"), pcObservation(a, "get", x, y, pcOutDir+"单件.txt"),
		pcObservation(a, "get", x, y, "data/transfer/in/"), pcObservation(b, "get", "-r", x, y, pcOutDir),
		pcObservation(a, "get", "-r", x, other+"/子目录/汇总.txt", pcOutDir),
		{Op: "pc-get", ID: good.ID, Mode: "many", Params: []string{x, y}},
	} {
		f.reject(p)
	}
	if len(f.z.history.Events) != n || f.z.turns[good.ID].output != nil {
		t.Fatal("rejected download had side effects")
	}
	// The owning turn receives the original client's per-source diagnostics.
	// These regular files must not be downloaded as directories.
	wrong := f.send(pcObservation(a, "get", "-r", x, y, pcOutDir), "pc-get")
	if wrong["exit_code"] != 1 || strings.Count(wrong["stderr"].(string), "是文件，不是文件夹") != 2 ||
		len(wrong["files"].([]row)) != 0 || f.z.turns[good.ID].output != nil {
		t.Fatal(wrong)
	}
	f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
	f.reject(good)
	f.send(zoneInput{Op: "file-link"}, "file-link")
	f.send(good, "pc-get")
	f.reject(pcObservation(b, "get", other+"/另一份.txt"))
	f.reject(directoryPut("汇总.txt", "new"))
	f.reject(good)
}

func TestZoneMultiGetProtectedOffer(t *testing.T) {
	f := collectionStart(t, false)
	nativeConnection(f, `{"outAuto":false}`, "")
	a, _, dir := assistantFolderUnpack(f, "codex", "甲")
	q := multiGetInput(a, dir+"/另一份.txt", dir+"/子目录/汇总.txt")
	f.send(q, "pc-get")
	finishGet(f, q.ID)
	for _, action := range []string{"outbox", "notice"} {
		n := f.send(zoneInput{Op: "dispatch-peek"}, action)
		f.send(zoneInput{Op: "ack", ID: n["id"].(string)}, "ack")
	}
	b, _, other := assistantFolderUnpack(f, "claude", "乙")
	f.reject(pcObservation(b, "get", other+"/另一份.txt"))
	// A fresh round with no live station can still claim the original bytes.
	for _, g := range []*collectionFlow{hostCycle(t, f, true), f} {
		g.restart()
		g.reject(directoryPut("汇总.txt", "new"))
		r := g.send(dispatchMsg("own", "/取 汇总.txt"), "reply")
		if string(r["attachment"].(*labFile).Data) != "甲" {
			t.Fatal("wrong member")
		}
	}
}

func TestZoneMultiGetHistory(t *testing.T) {
	f := collectionStart(t, false)
	sent, _, dir := assistantFolderUnpack(f, "codex", "safe")
	q := multiGetInput(sent, dir+"/子目录/汇总.txt", dir+"/另一份.txt")
	h := f.z.history
	used := h.used
	h.used = historyLimit - 4096
	f.reject(q)
	h.used = used
	if h.full || f.z.turns[q.ID].output != nil {
		t.Fatal("capacity check too late")
	}
	f.send(q, "pc-get")
	last := &h.Events[len(h.Events)-1]
	if !last.validOutcome() || len(last.Outcome.Members) != 2 {
		t.Fatal("invalid get record")
	}
	ms := last.Outcome.Members
	for _, bad := range []string{"job", "trace", "name", "length", "extra", "secret", "data", "mode", "version", "source"} {
		t.Run(bad, func(t *testing.T) {
			rec := *last
			rec.Request.Params = slices.Clone(last.Request.Params)
			o := *last.Outcome
			o.Members = slices.Clone(ms)
			file := *ms[1].File
			o.Members[1].File = &file
			rec.Outcome = &o
			switch bad {
			case "job":
				o.Members[1].ID = "bogus"
			case "trace":
				o.Members[1].Trace = []string{"run"}
			case "name":
				file.Name = "第三份.txt"
			case "length":
				o.Members = o.Members[:1]
			case "extra":
				o.Job = ms[0]
			case "secret":
				file.Data = []byte("password=not-a-real-secret")
			case "data":
				file.Data = []byte("changed")
			case "mode":
				rec.Request.Mode = "wrong"
			case "version":
				rec.Revision = 12
			case "source":
				rec.Request.Params[0] = rec.Request.Params[1]
			}
			copy := *h
			copy.Events = slices.Clone(h.Events)
			copy.Events[len(copy.Events)-1] = rec
			if _, err := replayConnectionHistory(t, &copy); err == nil {
				t.Fatal("accepted modified checkpoint")
			}
		})
	}
}

func TestZoneMultiGetBudgetAndCount(t *testing.T) {
	var paths []string
	for i := range 65 {
		paths = append(paths, fmt.Sprintf("成果/unpacked-job/%d.txt", i))
	}
	if !validPCSources(paths[:64]) || validPCSources(paths) || validPCSources([]string{paths[0], "成果/unpacked-job/sub/0.TXT"}) {
		t.Fatal("source limit or basename collision")
	}
	h := &zoneHistory{Version: 1}
	z := &zoneSession{history: h}
	two := zoneInput{Op: "pc-get", Mode: "many", Params: paths[:2]}
	free, ok := z.eventBudget(two)
	if !ok || free <= station.InlineBytes {
		t.Fatal(free)
	}
	two.Params = paths[:64]
	large, ok := z.eventBudget(two)
	if !ok || large >= free {
		t.Fatal("batch did not reserve metadata capacity")
	}
	h.Events = make([]zoneRecord, historyCount-100)
	if _, ok := z.eventBudget(two); ok {
		t.Fatal("missing delivery reservations")
	}
}

func TestZoneMultiGetEarlyAndExpired(t *testing.T) {
	f := collectionStart(t, false)
	nativeConnection(f, `{"outAuto":false}`, "")
	sent, paths := multiGetSource(f, "codex", []string{"一.txt", "二.txt", "三.txt"}, []string{"1", "2", "3"})
	q := multiGetInput(sent, paths...)
	f.send(q, "pc-get")
	finishGet(f, q.ID)
	peek := zoneInput{Op: "dispatch-peek"}
	first := f.send(peek, "outbox")
	if f.send(dispatchMsg("early", "/取 二.txt"), "reply")["attachment"] == nil {
		t.Fatal("early claim")
	}
	f.send(zoneInput{Op: "ack", ID: first["id"].(string)}, "ack")
	f.restart()
	for _, g := range []*collectionFlow{hostCycle(t, f, false), f} {
		if len(g.z.dispatch.notes) != 1 || g.z.dispatch.notes[0].text != expectedOffer("三.txt", 1) {
			t.Fatal("advertised a claimed item")
		}
		g.send(zoneInput{Op: "advance", Mode: "offline", Days: 1}, "advanced")
		g.restart()
		g.reject(peek)
		if len(g.z.offers) != 0 {
			t.Fatal("expired offers retained")
		}
	}
}
func TestZoneMultiGetClaimCapacity(t *testing.T) {
	f := collectionStart(t, false)
	nativeConnection(f, `{"outAuto":false}`, "")
	sent, _, dir := assistantFolderUnpack(f, "codex", "甲")
	q := multiGetInput(sent, dir+"/另一份.txt", dir+"/子目录/汇总.txt")
	f.send(q, "pc-get")
	finishGet(f, q.ID)
	f.send(zoneInput{Op: "dispatch-peek"}, "outbox")
	for i := 0; i < 64; i++ {
		f.z.registerClaim("主控", fmt.Sprintf("existing-%d.txt", i), fmt.Sprintf("file-%d", i+1))
	}
	first := f.z.claims[0].id
	n := f.z.outbound.Sequence()
	refused := f.send(dispatchMsg("blocked", "/取 汇总"), "reply")
	if refused["file"].(wxbridge.FileDecision).Reason != "claim-capacity" || refused["attachment"] != nil || len(f.z.offers) != 2 || f.z.claims[0].id != first || f.z.outbound.Sequence() != n {
		t.Fatal("lost outstanding claim")
	}
	f.z.claims = f.z.claims[1:]
	if f.send(dispatchMsg("retry", "/取 汇总"), "reply")["attachment"] == nil || len(f.z.offers) != 1 {
		t.Fatal("lost retry")
	}
}
