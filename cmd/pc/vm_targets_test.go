package main

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"wscompute/proto"
)

func vmTargetServices(f *pcFixture, launches *[]string) vmConnectDeps {
	_, now, sleep := fakeVMClock()
	return vmConnectDeps{
		status: func(path string) (bool, error) { return vmStatusFor(f.dial, path) },
		launch: func(path string) (vmAgentProcess, error) {
			*launches = append(*launches, path)
			return fakeVMProcess{}, nil
		},
		now: now, sleep: sleep,
	}
}

func TestPCVMConnectSelection(t *testing.T) {
	stationTestHome(t)
	if err := selectStation(2); err != nil {
		t.Fatal(err)
	}
	ready := portStatusFrame("running", true)
	pending := portStatusFrame("off", false)
	one, two, three := defaultGate, stationSocketPath(defaultGate, 2), stationSocketPath(defaultGate, 3)
	for _, tc := range []struct {
		name, catalog, pinned, choice string
		args                          []string
		replies                       []proto.Msg
		paths, launches               []string
		exit                          int
	}{
		{"all", syntheticMulti, "", "", nil, []proto.Msg{ready, ready, pending, ready, ready, pending, ready},
			[]string{one, three, two, two, one, three, three}, []string{two, three}, 0},
		{"single", strings.Replace(syntheticMulti, "multi", "single", 1), "", "", nil,
			[]proto.Msg{ready, ready, ready, ready, ready}, []string{one, three, two, one, three}, nil, 0},
		{"explicit", syntheticMulti, "", "", []string{"--站", "3"}, []proto.Msg{pending, ready}, []string{three, three}, []string{three}, 0},
		{"env", syntheticMulti, "", "1", nil, []proto.Msg{ready}, []string{one}, nil, 0},
		{"pinned", syntheticMulti, three, "", nil, []proto.Msg{pending, ready}, []string{three, three}, []string{three}, 0},
		{"invalid path", syntheticMulti, "/var/tmp/gate.sock", "", nil, nil, nil, nil, 1},
		{"untrusted catalog", strings.Replace(syntheticMulti, `"slot":1`, `"slot":1,"path":"other.sock"`, 1), "", "", nil,
			[]proto.Msg{ready}, []string{two}, nil, 0},
		{"expired peer", strings.Replace(syntheticMulti, `"slot":1`, `"slot":1,"expired":true`, 1), "", "", nil,
			[]proto.Msg{ready, ready, ready}, []string{three, two, three}, nil, 0},
		{"expired current", strings.Replace(syntheticMulti, `"slot":2`, `"slot":2,"expires":"2001-01-01T00:00:00Z"`, 1),
			"", "", nil, nil, nil, nil, 3},
		{"unpaired", `{"mode":"multi","max":3,"stations":[{"slot":1},{"slot":2}]}`, "", "",
			[]string{"--站", "3"}, nil, nil, nil, 1},
		{"conflicting capability", syntheticMulti, "", "", nil,
			[]proto.Msg{pcReply("reply", `{"online":true,"online":true,"stream_supported":true,"effective":["native"]}`),
				pcReply("reply", `{"online":true,"stream_supported":false,"effective":["native"]}`), ready},
			[]string{one, three, two}, nil, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PC_SOCKET", tc.pinned)
			t.Setenv("PC_STATION", tc.choice)
			f := pcFixture{t: t, replies: tc.replies}
			var launches []string
			args := append(tc.args, "vm", "connect")
			err := runWithServices(args, f.dial, f.dial, func(string) *stationCatalog {
				return parseStationCatalog([]byte(tc.catalog))
			}, vmTargetServices(&f, &launches), nil)
			calls := f.verify()
			if pcExitCode(err) != tc.exit || !slices.Equal(f.paths, tc.paths) || !slices.Equal(launches, tc.launches) ||
				selectedStation() != 2 || oneShotStation.Load() != 0 {
				t.Fatalf("err=%v routes=%v starts=%v selected=%d", err, f.paths, launches, selectedStation())
			}
			for _, call := range calls {
				if call["t"] != "status" {
					t.Fatalf("unexpected command %v", call)
				}
			}
		})
	}
}

func TestPCVMConnectFreshStatus(t *testing.T) {
	stationTestHome(t)
	ready := portStatusFrame("running", true)
	down := pcReply("reply", `{"online":false}`)
	paused := pcReply("reply", `{"online":true,"paused":true}`)
	for _, tc := range []struct {
		first, second, third proto.Msg
		exit                 int
	}{
		{down, paused, down, 3}, {paused, down, down, 1}, {down, paused, ready, 0},
	} {
		f := pcFixture{t: t, replies: []proto.Msg{ready, ready, tc.first, tc.second, tc.third}}
		var launched []string
		r := stationRouting(0, f.dial, f.dial, func(string) *stationCatalog { return parseStationCatalog([]byte(syntheticMulti)) })
		err := r.runVMConnect(vmTargetServices(&f, &launched))
		calls := f.verify()
		if pcExitCode(err) != tc.exit || len(launched) != 0 {
			t.Fatalf("exit %v, launched %v", err, launched)
		}
		for i, call := range calls {
			if (i < 2) != (call["body"] == nil) {
				t.Fatalf("wrong phase: %v", call)
			}
		}
		if msg := r.linkError(3, errVMLinkOffline).Error(); !strings.HasPrefix(msg, "3 号算力站不在线") {
			t.Fatal(msg)
		}
	}
}

func TestPCVMConnectRejectsWrongRoute(t *testing.T) {
	f := pcFixture{t: t}
	dial := func(path string) (*client, error) {
		c, err := f.dial(path)
		c.route = stationSocketPath(defaultGate, 3)
		return c, err
	}
	r := stationRoute{base: defaultGate, probe: dial}
	if r.vmCandidate(2) {
		t.Fatal("accepted mismatched station")
	}
	if _, err := vmStatusFor(dial, defaultGate); !errors.Is(err, errVMLinkRoute) {
		t.Fatal(err)
	}
	if len(f.verify()) != 0 {
		t.Fatal("sent a request to a different station")
	}
}

func TestPCVMConnectDeadline(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		code, readyAt, count int
		elapsed              time.Duration
		want                 error
	}{
		{"lock to deadline", 4, 142, 141, 70 * time.Second, errVMConnectWait},
		{"last poll", 4, 141, 141, 69500 * time.Millisecond, nil},
		{"status wins", 1, 2, 2, 0, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			_, now, sleep := fakeVMClock()
			start := now()
			err := waitVMConnect(defaultGate, vmConnectDeps{
				launch: func(string) (vmAgentProcess, error) { return fakeVMProcess{code: &tc.code}, nil },
				status: func(string) (bool, error) { calls++; return calls == tc.readyAt, nil },
				now:    now, sleep: sleep,
			})
			if !errors.Is(err, tc.want) || calls != tc.count || now().Sub(start) != tc.elapsed {
				t.Fatalf("calls=%d elapsed=%v err=%v", calls, now().Sub(start), err)
			}
		})
	}
}
