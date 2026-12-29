package main

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"wscompute/wxbridge"
)

// Run the actual flag dispatch with private synthetic input and output.
// Do not run in parallel with other tests that replace the stdio handles.
func invokeStoreCLI(t *testing.T, args []string, events ...zoneInput) ([]row, error) {
	t.Helper()
	dir := t.TempDir()
	in, e := os.CreateTemp(dir, "input-")
	if e != nil {
		t.Fatal(e)
	}
	defer in.Close()
	out, e := os.CreateTemp(dir, "output-")
	if e != nil {
		t.Fatal(e)
	}
	defer out.Close()
	enc := json.NewEncoder(in)
	for _, q := range events {
		if e = enc.Encode(q); e != nil {
			t.Fatal(e)
		}
	}
	if _, e = in.Seek(0, io.SeekStart); e != nil {
		t.Fatal(e)
	}
	savedArgs, savedIn, savedOut := os.Args, os.Stdin, os.Stdout
	defer func() { os.Args, os.Stdin, os.Stdout = savedArgs, savedIn, savedOut }()
	os.Args, os.Stdin, os.Stdout = append([]string{"station"}, args...), in, out
	runErr := run()
	if _, e = out.Seek(0, io.SeekStart); e != nil {
		t.Fatal(e)
	}
	dec := json.NewDecoder(out)
	var rows []row
	for {
		var r row
		if e = dec.Decode(&r); e == io.EOF {
			break
		}
		if e != nil {
			t.Fatal(e)
		}
		rows = append(rows, r)
	}
	return rows, runErr
}

func TestZoneEmptyStoreAndLogCLI(t *testing.T) {
	for _, method := range []string{"store", "log"} {
		t.Run(method, func(t *testing.T) {
			args := []string{"-offline-zones-empty-" + method}
			if method == "store" {
				args = append(args, filepath.Join(t.TempDir(), "state"))
			}
			var resume []zoneInput
			call := func(events ...zoneInput) []row {
				t.Helper()
				batch := append(resume, events...)
				if method == "log" {
					batch = append(batch, zoneInput{Op: "checkpoint"})
				}
				rows, e := invokeStoreCLI(t, args, batch...)
				if e != nil || len(rows) != len(batch) {
					t.Fatalf("CLI %v: %v", rows, e)
				}
				if len(resume) > 0 {
					if rows[0]["action"] != "resumed" {
						t.Fatal(rows[0])
					}
					rows = rows[1:]
				}
				if method == "log" {
					last := rows[len(rows)-1]
					if last["action"] != "checkpoint" {
						t.Fatal(last)
					}
					var snapshot []byte
					raw, _ := json.Marshal(last["snapshot"])
					if err := json.Unmarshal(raw, &snapshot); err != nil {
						t.Fatal(err)
					}
					resume = []zoneInput{{Op: "resume", Snapshot: snapshot}}
					rows = rows[:len(rows)-1]
				}
				return rows
			}
			post := func(suffix, body string) zoneInput {
				return zoneInput{Op: "panel-api", API: &panelRequest{Method: "POST", Path: "/api/workspaces" + suffix, Body: json.RawMessage(body)}}
			}
			status := zoneInput{Op: "status"}
			first := call(status, post("", `{"name":"空白工作区"}`), post("", `{"name":"空白通讯区","role":"comm","target":"ws01"}`), collectionMsg("entry"))
			if first[0]["comm"] != "" || first[0]["work"] != "" || first[1]["ok"] != true || first[2]["ok"] != true || first[3]["action"] != "forward" || first[3]["comm"] != "ws02" || first[3]["work"] != "ws01" {
				t.Fatal(first)
			}
			id := first[3]["id"].(string)
			second := call(status, zoneInput{Op: "act", ID: id, Answer: "已受理"}, zoneInput{Op: "peek"})
			if second[0]["pending"] != float64(1) || second[1]["action"] != "completed" || second[2]["request"] != id {
				t.Fatal(second)
			}
			last := call(zoneInput{Op: "peek"}, zoneInput{Op: "ack", ID: second[2]["id"].(string)},
				post("/ws02/destroy", `{"name":"空白通讯区","deleteHome":true}`), post("/ws01/destroy", `{"name":"空白工作区","deleteHome":true}`))
			if !reflect.DeepEqual(second[2], last[0]) || last[1]["action"] != "ack" || last[2]["ok"] != true || last[3]["ok"] != true {
				t.Fatal(last)
			}
			got := call(status, zoneInput{Op: "panel-api", API: &panelRequest{Method: "GET", Path: "/api/workspaces"}})
			if got[0]["comm"] != "" || got[0]["work"] != "" || len(got[1]["data"].([]any)) != 0 {
				t.Fatal(got)
			}
			if method == "store" {
				out, e := invokeStoreCLI(t, []string{"-offline-zones-store", args[1]}, status)
				if !errors.Is(e, errRestore) || len(out) != 0 {
					t.Fatalf("demo accepted empty-origin store %v %v", out, e)
				}
			}
		})
	}
}

func TestZoneEmptyStoreRejectsDemoBeforeRepair(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "demo")
	demo := []string{"-offline-zones-store", dir}
	rows, e := invokeStoreCLI(t, demo, collectionMsg("interrupted"))
	if e != nil || len(rows) != 1 || rows[0]["action"] != "forward" {
		t.Fatal(rows, e)
	}
	id := rows[0]["id"].(string)
	// An interrupted job would normally cause a write during load.
	s, e := wxbridge.OpenStore(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	z, e := loadStored(t.Context(), s, false)
	if e != nil {
		t.Fatal(e)
	}
	defer z.close()
	if e = z.save(s, id); e != nil {
		t.Fatal(e)
	}
	if e = s.Close(); e != nil {
		t.Fatal(e)
	}
	snapshot := func() map[string]string {
		t.Helper()
		names, e := os.ReadDir(dir)
		if e != nil {
			t.Fatal(e)
		}
		files := map[string]string{}
		for _, n := range names {
			raw, e := os.ReadFile(filepath.Join(dir, n.Name()))
			if e != nil {
				t.Fatal(e)
			}
			files[n.Name()] = string(raw)
		}
		return files
	}
	before := snapshot()
	out, e := invokeStoreCLI(t, []string{"-offline-zones-empty-store", dir}, zoneInput{Op: "status"})
	if !errors.Is(e, errRestore) || len(out) != 0 || !reflect.DeepEqual(before, snapshot()) {
		t.Fatalf("mismatched open changed demo session %v %v", out, e)
	}
	recovered, e := invokeStoreCLI(t, demo, zoneInput{Op: "peek"})
	if e != nil || len(recovered) != 1 || recovered[0]["request"] != id {
		t.Fatal(recovered, e)
	}
}
