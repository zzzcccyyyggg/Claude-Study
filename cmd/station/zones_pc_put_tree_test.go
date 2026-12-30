package main

import (
	"slices"
	"strings"
	"testing"
	"wscompute/station"
)

const inboxRoot = "data/transfer/in"

func TestPCPutTreeSorted(t *testing.T) {
	f := collectionStart(t, false)
	sent := assistantPutTurn(f, "codex", labFile{Name: "甲.txt", Data: []byte("five!")}, labFile{Name: "a.txt", Data: []byte("one")}, labFile{Name: "乙.txt", Data: []byte("two")})
	turn := f.z.turns[sent["id"].(string)]
	before := slices.Clone(turn.inputs)
	paths := []string{"素材/a.txt", "素材/乙.txt", "素材/甲.txt"}
	sizes := []int64{3, 3, 5}
	r := assistantPut(f, sent, 1, paths, sizes, "--recursive", nativeInput, "./素材")
	if r["stdout"] != "已放好 「素材/a.txt」（3 B）\n已放好 「素材/乙.txt」（3 B）\n已放好 「素材/甲.txt」（5 B）\n共：放好 3 个（11 B）。" {
		t.Fatal(r)
	}
	for i, file := range before {
		if turn.inputs[i].Name != file.Name {
			t.Fatal("changed inbox receipt order")
		}
	}
	f.restart()
	assistantFolderLS(f, sent, 1, "", true, 0)
	r = assistantPut(f, sent, 1, paths, sizes, inboxRoot, "-r", "/素材")
	if !strings.Contains(r["stdout"].(string), "放好 3 个") {
		t.Fatal("cold restart kept station stage", r)
	}
}

func TestPCPutTreeRepeated(t *testing.T) {
	f := collectionStart(t, false)
	sent := assistantFolderTurn(f, "codex", "x.txt", "abc")
	r := assistantPut(f, sent, 1, []string{"in/x.txt", "in/x.txt"}, []int64{3, 3}, "-rr", "--", nativeInput, inboxRoot, ".")
	if r["stdout"] != "已放好 「in/x.txt」（3 B）\n共：放好 1 个（3 B）。\n共：放好 0 个（0 B），同样内容没有再传 1 个。" || !slices.Equal(r["requests"].([]string), []string{"put", "put"}) {
		t.Fatal(r)
	}
	assistantFolderDU(f, sent, "", 1, 1, 3)
}

func TestPCPutTreeEmpty(t *testing.T) {
	f := collectionStart(t, false)
	f.send(collectionMsg("empty"), "forward")
	sent := tickSent(f)
	q := pcObservation(sent, "put", "-r", nativeInput, "素材/项目/")
	r := f.send(q, "pc-put")
	if r["stdout"] != "「data/transfer/in/」里没有文件（空文件夹不会建）\n共：放好 0 个（0 B）。" || len(f.z.slots) != 0 || len(r["requests"].([]string)) != 0 {
		t.Fatal(r)
	}
	f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
	f.reject(q)
}

func TestPCPutTreeOnlyTurn(t *testing.T) {
	f := collectionStart(t, false)
	a := assistantFolderTurn(f, "codex", "a.txt", "first")
	b := assistantFolderTurn(f, "claude", "b.txt", "second")
	bad := pcObservation(a, "put", "-r", inboxRoot, "素材/")
	bad.PC.Handle = b["handle"].(string)
	f.reject(bad)
	f.reject(pcObservation(a, "--站", "2", "put", "-r", inboxRoot, "素材/"))
	assistantPut(f, a, 1, []string{"素材/in/a.txt"}, []int64{5}, "-r", inboxRoot, "素材/")
	assistantPut(f, b, 1, []string{"素材/in/b.txt"}, []int64{6}, "-r", inboxRoot, "素材/")
	f.reject(pcObservation(a, "ls", "素材/in/b.txt"))
	f.reject(pcObservation(b, "ls", "素材/in/a.txt"))
	f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
	f.reject(pcObservation(a, "put", "-rf", inboxRoot, "素材/"))
	f.reject(pcObservation(b, "put", "--recursive", inboxRoot, "素材/"))
}

func TestPCPutTreeConflict(t *testing.T) {
	f := collectionStart(t, false)
	a := labFile{Name: "a.txt", Data: []byte("first")}
	b := labFile{Name: "b.txt", Data: []byte("second")}
	sent := assistantPutTurn(f, "codex", b, a)
	paths := []string{"素材/目录/a.txt", "素材/目录/b.txt"}
	assistantPut(f, sent, 1, paths[1:], []int64{5}, nativeInput+a.Name, paths[1])
	f.reject(pcObservation(sent, "put", "-r", inboxRoot, "素材/目录"))
	f.reject(pcObservation(sent, "ls", paths[0]))
	assistantFolderDU(f, sent, paths[1], 1, 0, 5)
	assistantPut(f, sent, 1, paths, []int64{5, 6}, "-frf", inboxRoot, "素材/目录")
	assistantFolderDU(f, sent, paths[1], 1, 0, 6)
	sum := digestFile(b.Data)
	r := f.send(pcObservation(sent, "run", "文件校验", paths[1], sum), "completed")
	if !strings.Contains(r["result"].(string), sum) {
		t.Fatal(r)
	}
	f.reject(pcObservation(sent, "put", "-rf", inboxRoot, "素材/目录"))
}

func TestPCPutTreeBlocks(t *testing.T) {
	f := collectionStart(t, false)
	body := strings.Repeat("D", station.InlineBytes+77)
	sent := assistantFolderTurn(f, "codex", "big.txt", body)
	stage := func(dir string) row {
		return assistantPut(f, sent, 1, []string{dir + "/big.txt"}, []int64{int64(len(body))}, "-r", nativeInput, dir)
	}
	if r := stage("素材/A"); !slices.Equal(r["requests"].([]string), []string{"put", "xfer.pc", "chunk", "commit"}) {
		t.Fatal(r)
	}
	for _, dir := range []string{"素材/A", "素材/B"} {
		r := stage(dir)
		if r["stdout"] != "共：放好 0 个（0 B），同样内容没有再传 1 个。" || !slices.Equal(r["requests"].([]string), []string{"put"}) {
			t.Fatal(r)
		}
	}
	assistantFolderDU(f, sent, "", 2, 3, int64(2*len(body)))
}
func TestPCPutTreeMixed(t *testing.T) {
	f := collectionStart(t, false)
	sent := assistantPutTurn(f, "codex", labFile{Name: "z.txt", Data: []byte("last")}, labFile{Name: "a.txt", Data: []byte("first")})
	assistantPut(f, sent, 1, []string{"素材/z.txt"}, []int64{4}, nativeInput+"z.txt", "素材/")
	r := assistantPut(f, sent, 1, []string{"素材/a.txt", "素材/z.txt"}, []int64{5, 4}, "--force", "--recursive", inboxRoot, "素材")
	if r["stdout"] != "已放好 「素材/a.txt」（5 B）\n共：放好 1 个（5 B），同样内容没有再传 1 个。" {
		t.Fatal(r)
	}
}
func TestPCPutTreeRejected(t *testing.T) {
	f := collectionStart(t, false)
	sent := assistantFolderTurn(f, "codex", "a.txt", "x")
	n := len(f.z.history.Events)
	for _, args := range [][]string{
		{inboxRoot, "素材"}, {"-r", inboxRoot}, {"-R", inboxRoot, "素材"}, {"-ry", inboxRoot, "素材"},
		{"--recursive", "--yes", nativeInput, "素材"}, {"-r", nativeInput + "a.txt", "素材"},
		{"-r", "./" + nativeInput, "素材"}, {"-r", "/tmp/in", "素材"}, {"-r", "data/transfer/out", "素材"},
		{"-r", nativeInput + "..", "素材"}, {"-r", nativeInput, nativeInput, "素材"},
		{"-r", nativeInput, nativeInput, nativeInput, nativeInput, nativeInput, nativeInput, "素材/"},
		{"-r", nativeInput, "素材/../项目"}, {"-r", nativeInput, "素材/批次-2/"}, {"-r", nativeInput, "data/transfer/in"},
		{"-r", nativeInput, "成果"}, {"-r", nativeInput, "工具箱/"}, {"-r", nativeInput, "素材/CON/"}, {"-r", nativeInput, "素材//"},
		{"-r", nativeInput, "--", "-f", "素材/"}, {"-r", nativeInput, "C:\\out"},
	} {
		f.reject(pcObservation(sent, append([]string{"put"}, args...)...))
	}
	f.reject(zoneInput{Op: "pc-put", ID: sent["id"].(string), Mode: "r", Params: []string{inboxRoot, "素材"}})
	if len(f.z.slots) != 0 || n != len(f.z.history.Events) {
		t.Fatal("invalid request changed history or started a worker")
	}
}
func TestPCPutTreeLimits(t *testing.T) {
	q := zoneInput{Mode: "r", Params: []string{inboxRoot, "素材"}}
	for _, names := range [][]string{{"a.txt", "A.txt"}, {"../x.txt"}, {"x/a.txt"}, {"x.txt", "x.txt"}, {"a.txt", "b.txt", "c.txt", "d.txt", "e.txt", "f.txt"}} {
		var files []labFile
		for _, name := range names {
			files = append(files, labFile{Name: name})
		}
		if _, err := planPCPut(q, files); err == nil {
			t.Fatal(names)
		}
	}
}
