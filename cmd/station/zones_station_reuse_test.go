package main

import (
	"bytes"
	"slices"
	"strings"
	"testing"
	"wscompute/station"
	"wscompute/workspace"
)

// Use one real station and two independent turns. The original logical
// path may appear in the receipt only when the same turn owns both files.
func TestLocalSlotReuseBatchScope(t *testing.T) {
	s, err := openLocalSlot()
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	file := labFile{Name: "样本.txt", Data: bytes.Repeat([]byte("a"), station.InlineBytes+11)}
	put := func(turn, name, from string) {
		t.Helper()
		out, err := s.putPCFiles(t.Context(), turn, []labFile{file}, []string{name}, false)
		if err != nil || out == nil || !slices.Equal(out.Sizes, []int64{int64(len(file.Data))}) ||
			!slices.Equal(out.Same, []bool{from != ""}) || len(out.Messages) != 1 || strings.Contains(out.Messages[0], "批次-") {
			t.Fatal(turn, name, out, err)
		}
		want := []string{"put", "xfer.pc", "chunk", "commit"}
		if from != "" {
			want = []string{"put"}
			if !strings.Contains(out.Messages[0], from) || !strings.Contains(out.Messages[0], name) || !strings.Contains(out.Messages[0], "没有再传") {
				t.Fatal(out.Messages)
			}
		} else if strings.Contains(out.Messages[0], "没有再传") {
			t.Fatal(out.Messages)
		}
		if !slices.Equal(out.Trace, want) {
			t.Fatal(turn, name, out.Trace, want)
		}
	}
	put("turn-1", "素材/A.txt", "")
	put("turn-1", "素材/B.txt", "素材/A.txt")
	put("turn-2", "素材/C.txt", "")
	put("turn-2", "素材/D.txt", "素材/C.txt")
	put("turn-1", "素材/E.txt", "素材/A.txt")
}

func TestLocalSlotReuseWorkspaceScope(t *testing.T) {
	f := collectionStart(t, false)
	file := labFile{Name: "同一附件.txt", Data: bytes.Repeat([]byte("X"), station.InlineBytes+77)}
	put := func(sent row, dest string, wantCopy bool) {
		t.Helper()
		r := assistantPut(f, sent, 1, []string{dest}, []int64{int64(len(file.Data))}, nativeInput+file.Name, dest)
		trace := r["requests"].([]string)
		if strings.Contains(r["stdout"].(string), "没有再传") != wantCopy ||
			slices.Contains(trace, "chunk") == wantCopy || slices.Contains(trace, "commit") == wantCopy {
			t.Fatal(r)
		}
	}
	const aPath = "素材/甲.txt"
	const bPath = "素材/乙.txt"
	a := assistantPutTurn(f, "codex", file)
	put(a, aPath, false)
	f.panel("POST", "/ws02/stop", "", 200)
	f.create(`{"name":"工作乙"}`, "ws03")
	f.create(`{"name":"通讯乙","role":"comm","target":"ws03"}`, "ws04")
	stations := []workspace.Station{{Slot: 1, Online: true}}
	f.send(zoneInput{Op: "stations", ID: "ws03", Stations: &stations}, "stations")
	f.send(zoneInput{Op: "file-link"}, "file-link")
	// Reuse even the synthetic incoming message IDs, logical file name
	// and station number. A separate allocation needs its own source.
	b := assistantPutTurn(f, "codex", file)
	f.reject(pcObservation(a, "ls", aPath))
	f.reject(pcObservation(b, "ls", aPath))
	put(b, bPath, false)
	put(b, "素材/乙副本.txt", true)
	f.panel("POST", "/ws04/stop", "", 200)
	f.panel("POST", "/ws02/start", "", 200)
	f.send(zoneInput{Op: "use-comm", ID: "ws02"}, "using")
	f.reject(pcObservation(b, "ls", bPath))
	put(a, "素材/甲副本.txt", true)
}
