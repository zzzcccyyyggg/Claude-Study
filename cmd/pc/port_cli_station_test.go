package main

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"wscompute/proto"
)

const listPortBody = `{"op":"list"}`

func TestPCPortOwnerBeforeTarget(t *testing.T) {
	stationTestHome(t)
	for _, tc := range []struct {
		name, mode string
		args       []string
		choice     int
		want       string
	}{
		{"explicit slot", "multi", []string{"--站", "2", "port", "42"}, 1, "pc --站 1 port 42 --关"},
		{"environment", "multi", []string{"port", "42"}, 1, "pc --站 1 port 42 --关"},
		{"current station", "single", []string{"port", "open", "42"}, 2, "pc 用 1 后 pc port 42 --关"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stationTestHome(t)
			if err := selectStation(tc.choice); err != nil {
				t.Fatal(err)
			}
			if tc.name == "environment" {
				t.Setenv("PC_STATION", "2")
			}
			catalog := strings.Replace(syntheticMulti, "multi", tc.mode, 1)
			f := portFixture(t, pcReply("reply", `{"ports":[1,42]}`))
			err := f.command(catalog, tc.args...)
			if pcExitCode(err) != 1 || err.Error() != "端口 42 已被 1 号算力站占用：换一个端口，或先关掉那边的（"+tc.want+"）" ||
				!slices.Equal(f.paths, []string{defaultGate}) || selectedStation() != tc.choice {
				t.Fatalf("contacts %v, selected %d, err %v", f.paths, selectedStation(), err)
			}
			requirePortCalls(t, f, listPortBody)
		})
	}
}

func TestPCPortOnlyOwnerQueriesMayChangeStation(t *testing.T) {
	stationTestHome(t)
	for _, peer := range []proto.Msg{
		pcReply("reply", `{"ports":[]}`), pcReply("error", `{"code":"offline"}`),
		pcReply("error", `{"code":"disabled"}`), {T: "disconnect"},
	} {
		f := portFixture(t, peer, pcReply("reply", `{"ports":[43]}`), portStatusFrame("off", false), pcReply("reply", `{}`), portStatusFrame("running", true), pcReply("reply", `{"ports":[42]}`))
		err := f.command(syntheticMulti, "--站", "2", "port", "42")
		target := stationSocketPath(defaultGate, 2)
		if err != nil || !slices.Equal(f.paths, []string{defaultGate, stationSocketPath(defaultGate, 3), target}) || selectedStation() != 1 {
			t.Fatalf("contacts %q, err %v", f.paths, err)
		}
		requirePortCalls(t, f, listPortBody, listPortBody, "status", "vm.ensure", "status", `{"op":"open","port":42}`)
		for _, call := range f.calls[2:] {
			if call["path"] != target {
				t.Fatalf("operation sent to %v", call)
			}
		}
	}
	// A corrupt successful list is not equivalent to an empty list.
	f := portFixture(t, pcReply("reply", `{"ports":[42],"ports":[]}`))
	if err := f.command(syntheticMulti, "port", "42"); !errors.Is(err, errPortList) || len(f.paths) != 1 {
		t.Fatalf("paths %v, err %v", f.paths, err)
	}
	requirePortCalls(t, f, listPortBody)
}

func TestPCPortDoesNotExpandUntrustedRoutes(t *testing.T) {
	stationTestHome(t)
	ready, success := portStatusFrame("running", true), pcReply("reply", `{"ports":[42]}`)
	for _, catalog := range []string{
		"",
		strings.Replace(syntheticMulti, `"slot":2`, `"slot":3`, 1),
		strings.Replace(syntheticMulti, `"max":3`, `"max":2`, 1),
		strings.Replace(syntheticMulti, `"slot":2`, `"slot":2,"path":"other.sock"`, 1),
		strings.Replace(syntheticMulti, `"slot":2`, `"slot":2,"expires":"bad"`, 1),
		strings.Replace(syntheticMulti, `"mode":"multi"`, `"mode":"single","mode":"multi"`, 1),
	} {
		f := portFixture(t, ready, success)
		if err := f.command(catalog, "port", "42"); err != nil || !slices.Equal(f.paths, []string{defaultGate}) {
			t.Fatalf("catalog %s, contacts %v, err %v", catalog, f.paths, err)
		}
	}
	for _, env := range []string{"PC_SOCKET", "COMPUTE_GATE_SOCKET"} {
		t.Run(env, func(t *testing.T) {
			for _, path := range []string{defaultGate, "/fixture/custom.sock"} {
				t.Setenv(env, path)
				f := portFixture(t, ready, success)
				if err := f.command(syntheticMulti, "port", "42"); err != nil || !slices.Equal(f.paths, []string{path}) {
					t.Fatalf("%s, contacts %v, err %v", env, f.paths, err)
				}
				requirePortCalls(t, f, "status", `{"op":"open","port":42}`)
			}
		})
	}
}

func TestPCPortSkipsExpiredAndUnpairedStations(t *testing.T) {
	stationTestHome(t)
	for _, extra := range []string{`"expired":true`, `"expires":"2000-01-01T00:00:00Z"`} {
		catalog := strings.Replace(syntheticMulti, `"slot":2`, `"slot":2,`+extra, 1)
		f := portFixture(t, pcReply("reply", `{"ports":[]}`), portStatusFrame("running", true), pcReply("reply", `{"ports":[42]}`))
		if err := f.command(catalog, "port", "42"); err != nil || !slices.Equal(f.paths, []string{stationSocketPath(defaultGate, 3), defaultGate}) {
			t.Fatalf("contacts %v, err %v", f.paths, err)
		}
		f = portFixture(t)
		if err := f.command(catalog, "--站", "2", "port", "42"); pcExitCode(err) != 3 || !strings.Contains(err.Error(), "2 号算力站已到期") || len(f.paths) > 0 {
			t.Fatalf("expired target: %v %v", f.paths, err)
		}
	}
	const partial = `{"mode":"multi","max":3,"stations":[{"slot":2,"label":"乙"},{"slot":1}]}`
	f := portFixture(t, pcReply("reply", `{"ports":[]}`), pcReply("reply", `{"online":false}`))
	if err := f.command(partial, "--站", "2", "port", "42"); pcExitCode(err) != 3 || !strings.HasPrefix(err.Error(), "2 号算力站（乙）不在线") ||
		!slices.Equal(f.paths, []string{defaultGate, stationSocketPath(defaultGate, 2)}) {
		t.Fatalf("unpaired slot contacted or wrong offline message: %v %v", f.paths, err)
	}
	f = portFixture(t)
	if err := f.command(partial, "--站", "3", "port", "42"); pcExitCode(err) != 1 || len(f.paths) != 0 {
		t.Fatalf("unpaired target: %v %v", f.paths, err)
	}
}

func TestPCPortRejectsWrongControlRoute(t *testing.T) {
	stationTestHome(t)
	for _, catalog := range []string{"", syntheticMulti} {
		f := portFixture(t)
		dial := func(path string) (*client, error) {
			c, err := f.dial(path)
			c.route = "/fixture/other.sock"
			return c, err
		}
		err := runWithInventory([]string{"port", "42"}, dial, dial, func(string) *stationCatalog { return parseStationCatalog([]byte(catalog)) })
		f.verify()
		if !errors.Is(err, errPortRoute) || len(f.paths) != 1 || len(f.calls) != 0 {
			t.Fatalf("wrong route %v: %v", f.paths, err)
		}
	}
}
