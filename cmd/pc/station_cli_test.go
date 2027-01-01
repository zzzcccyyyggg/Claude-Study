package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"wscompute/proto"
)

const syntheticMulti = `{"mode":"multi","max":3,"stations":[{"slot":3},{"slot":1},{"slot":2}]}`

func stationTestHome(t *testing.T) {
	t.Helper()
	t.Setenv("PC_STATION", "")
	t.Setenv("PC_SOCKET", "")
	t.Setenv("COMPUTE_GATE_SOCKET", "")
	t.Setenv("XDG_STATE_HOME", t.TempDir())
}

func pcReply(kind, body string) proto.Msg {
	return proto.Msg{T: kind, Body: json.RawMessage(body)}
}

func (f *pcFixture) command(catalog string, args ...string) error {
	f.t.Helper()
	err := runWithInventory(args, f.dial, f.dial, func(string) *stationCatalog {
		return parseStationCatalog([]byte(catalog))
	})
	f.verify()
	return err
}

func TestPCStationCatalog(t *testing.T) {
	stationTestHome(t)
	root := t.TempDir()
	path := filepath.Join(root, "stations.json")
	base := filepath.Join(root, "gate.sock")
	const data = `{"mode":"multi","max":3,"stations":[{"slot":3,"label":"third\u001b"},{"slot":1,"expires":"2024-01-01T00:00:00Z","expired":true}]}`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	if err := selectStation(2); err != nil {
		t.Fatal(err)
	}
	r := stationRouting(0, nil, nil, func(string) *stationCatalog { return loadStationCatalog(base) })
	if !r.published || r.Current != 1 || r.target != 1 || r.paired != 2 || !r.row(1).Expired ||
		r.row(2).Paired || r.row(3).Label != "third?" || selectedStation() != 2 {
		t.Fatalf("invalid inventory or stale choice handling: %+v", r.stationCatalog)
	}
	if err := os.WriteFile(path, []byte(strings.Repeat(" ", 1<<20)+data), 0600); err != nil {
		t.Fatal(err)
	}
	if loadStationCatalog(base) != nil {
		t.Error("oversized station file accepted")
	}
	for _, raw := range []string{"", `[]`, `{"mode":"other","max":1}`, `{"mode":"multi","max":true}`, `{"mode":"multi","max":null}`} {
		if p := parseStationCatalog([]byte(raw)); p != nil {
			t.Errorf("malformed catalog accepted: %s", raw)
		}
	}
}

func TestPCStationChoiceReplacesPrivateFile(t *testing.T) {
	stationTestHome(t)
	for _, slot := range []int{3, 1, 2} {
		if err := selectStation(slot); err != nil || selectedStation() != slot {
			t.Fatalf("save %d: %v", slot, err)
		}
	}
	files, err := os.ReadDir(filepath.Dir(statePath()))
	if err != nil || len(files) != 1 || files[0].Name() != "station" {
		t.Fatalf("unexpected temp state: %v, %v", files, err)
	}
	t.Setenv("XDG_STATE_HOME", "relative")
	if !filepath.IsAbs(statePath()) {
		t.Fatal("relative XDG_STATE_HOME must not select a local state file")
	}
}

func TestPCActionSearchStaysWithinPairedScope(t *testing.T) {
	missing := pcReply("error", `{"code":"notfound","msg":"missing"}`)
	rejected := pcReply("error", `{"code":"unauthorized","msg":"rejected"}`)
	done := pcReply("reply", `{"id":"j1","task":"自检","state":"done"}`)
	offline := proto.Msg{T: "disconnect"}
	for _, action := range []string{"wait", "cancel"} {
		t.Run(action, func(t *testing.T) {
			stationTestHome(t)
			args := []string{action, "j1"}
			for name, catalog := range map[string]string{
				"no file":         "",
				"single":          strings.Replace(syntheticMulti, "multi", "single", 1),
				"over limit":      strings.Replace(syntheticMulti, `"max":3`, `"max":2`, 1),
				"duplicate slot":  strings.Replace(syntheticMulti, `"slot":2`, `"slot":3`, 1),
				"unknown route":   strings.Replace(syntheticMulti, `"slot":2`, `"slot":2,"path":"other.sock"`, 1),
				"ambiguous mode":  strings.Replace(syntheticMulti, `"mode":"multi"`, `"mode":"single","mode":"multi"`, 1),
				"broken expiry":   strings.Replace(syntheticMulti, `"slot":2`, `"slot":2,"expires":"unknown"`, 1),
				"expired current": strings.Replace(syntheticMulti, `"slot":1`, `"slot":1,"expired":true`, 1),
			} {
				f := pcFixture{t: t, replies: []proto.Msg{missing}}
				if err := f.command(catalog, args...); pcExitCode(err) != 1 || !reflect.DeepEqual(f.paths, []string{defaultGate}) {
					t.Errorf("%s: routes %v, result %v", name, f.paths, err)
				}
			}
			for _, env := range []string{"PC_SOCKET", "COMPUTE_GATE_SOCKET", "PC_STATION", "--站"} {
				t.Run(env, func(t *testing.T) {
					want := defaultGate
					command := args
					switch env {
					case "--站":
						command = append([]string{"--站", "2"}, args...)
						want = stationSocketPath(defaultGate, 2)
					case "PC_STATION":
						t.Setenv(env, "2")
						want = stationSocketPath(defaultGate, 2)
					default:
						t.Setenv(env, defaultGate)
					}
					f := pcFixture{t: t, replies: []proto.Msg{missing}}
					if err := f.command(syntheticMulti, command...); pcExitCode(err) != 1 || !reflect.DeepEqual(f.paths, []string{want}) {
						t.Errorf("routes %v, result %v", f.paths, err)
					}
				})
			}
			for _, fail := range []proto.Msg{
				offline, rejected, pcReply("error", `{"code":"disabled"}`), pcReply("error", `{"code":"offline"}`),
				pcReply("error", `{"code":"notfound","msg":null}`), pcReply("error", `{"CODE":"notfound"}`),
				pcReply("error", `{"code":"unauthorized","code":"notfound"}`),
				pcReply("error", `{"code":"notfound","other":"unauthorized"}`),
				{T: "error", ID: 999, Body: missing.Body},
			} {
				for _, prefix := range [][]proto.Msg{nil, {missing}} {
					f := pcFixture{t: t, replies: append(prefix, fail)}
					if err := f.command(syntheticMulti, args...); err == nil || len(f.paths) != len(prefix)+1 {
						t.Fatalf("retried uncertain failure: %+v, routes %v", fail, f.paths)
					}
				}
			}
			for _, expiry := range []string{`"expired":true`, `"expires":"2000-01-01T00:00:00Z"`} {
				catalog := strings.Replace(syntheticMulti, `"slot":2`, `"slot":2,`+expiry, 1)
				f := pcFixture{t: t, replies: []proto.Msg{missing, done}}
				if err := f.command(catalog, args...); err != nil || !reflect.DeepEqual(f.paths, []string{defaultGate, stationSocketPath(defaultGate, 3)}) || selectedStation() != 1 {
					t.Fatalf("expiry and routing: %v, %v", f.paths, err)
				}
			}
			for _, bad := range []string{"", "x y", "vm-fake", strings.Repeat("x", 65)} {
				f := pcFixture{t: t}
				if err := f.command(syntheticMulti, action, bad); err == nil || len(f.paths) != 0 {
					t.Fatalf("bad ID %q contacted %v", bad, f.paths)
				}
			}
			vm := pcFixture{t: t, replies: []proto.Msg{missing}}
			if err := vm.command(syntheticMulti, action, testSafeVMJobID); err == nil || len(vm.paths) != 1 {
				t.Errorf("VM job crossed stations: %v, %v", vm.paths, err)
			}
		})
	}
}

func TestPCWaitDoesNotMoveAfterAcknowledgement(t *testing.T) {
	stationTestHome(t)
	f := pcFixture{t: t, replies: []proto.Msg{
		pcReply("reply", `{"id":"j1","task":"自检","state":"running"}`),
		pcReply("error", `{"code":"notfound","msg":"lost"}`),
	}}
	if err := f.command(syntheticMulti, "wait", "j1"); pcExitCode(err) != 1 || len(f.paths) != 1 {
		t.Fatalf("accepted job moved to %v, %v", f.paths, err)
	}
}
