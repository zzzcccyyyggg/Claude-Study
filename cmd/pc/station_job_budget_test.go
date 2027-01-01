package main

import (
	"bytes"
	"encoding/json"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"wscompute/proto"
)

// A pre-framed reply arrives at a virtual offset from SetDeadline. No
// sockets or sleeps are needed to exercise the 10/30/45-second boundaries.
type stationBudgetConn struct {
	net.Conn
	sent, reply     bytes.Buffer
	after           time.Duration
	deadline, setAt time.Time
	closed          bool
}

func (c *stationBudgetConn) SetDeadline(d time.Time) error {
	if !d.IsZero() {
		c.deadline, c.setAt = d, time.Now()
	}
	return nil
}
func (c *stationBudgetConn) Write(p []byte) (int, error) { return c.sent.Write(p) }
func (c *stationBudgetConn) Read(p []byte) (int, error) {
	if c.setAt.Add(c.after).After(c.deadline) {
		return 0, os.ErrDeadlineExceeded
	}
	return c.reply.Read(p)
}
func (c *stationBudgetConn) Close() error { c.closed = true; return nil }

func (c *stationBudgetConn) check(t *testing.T, start time.Time, kind string, budget time.Duration) {
	t.Helper()
	req, err := proto.ReadMsg(&c.sent)
	if err != nil || req.T != kind || req.ID != 1 || c.sent.Len() != 0 || !c.closed {
		t.Fatalf("expected one %s request then close, got %+v, err=%v, closed=%t", kind, req, err, c.closed)
	}
	// The real deadline was formed between starting the command and
	// observing SetDeadline, even if the test process was descheduled.
	if c.deadline.Before(start.Add(budget)) || c.deadline.After(c.setAt.Add(budget)) {
		t.Fatalf("%s budget %s, want %s", kind, c.deadline.Sub(c.setAt), budget)
	}
}

func TestPCStationSwitchJobBudget(t *testing.T) {
	const pending = `{"jobs":[{"id":"a","task":"表格查询","state":"queued"},{"id":"b","task":"自检","state":"running"},{"id":"c","task":"ZIP打包","state":"cancelling"},{"id":"d","task":"自检","state":"done"}]}`
	const terminal = `{"jobs":[{"id":"a","state":"cancelled"},{"id":"b","state":"failed"},{"id":"c","state":"done"}]}`
	for _, tc := range []struct {
		name       string
		delay      time.Duration
		kind, body string
		block      bool
	}{
		{"after-old-cutoff", 12 * time.Second, "reply", pending, true},
		{"before-gate-timeout", 29 * time.Second, "reply", pending, true},
		{"ordinary-client-budget", 44 * time.Second, "reply", pending, true},
		{"terminal", 12 * time.Second, "reply", terminal, false},
		{"no-answer", 46 * time.Second, "reply", pending, false},
		{"gate-timeout", 30 * time.Second, "error", `{"code":"timeout","msg":"请求超时"}`, false},
		{"empty", 0, "reply", `{"jobs":[]}`, false},
		{"disconnected", 0, "", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stationTestHome(t)
			if err := selectStation(1); err != nil {
				t.Fatal(err)
			}
			before, err := os.ReadFile(statePath())
			if err != nil {
				t.Fatal(err)
			}
			const catalog = `{"mode":"single","max":2,"stations":[{"slot":1},{"slot":2}]}`
			load := func(string) *stationCatalog { return parseStationCatalog([]byte(catalog)) }
			dialFor := func(path, kind, body string, delay time.Duration, ref **stationBudgetConn) stationDial {
				return func(got string) (*client, error) {
					if got != path || *ref != nil {
						t.Fatalf("unexpected or repeated dial to %q, expected %q", got, path)
					}
					c := &stationBudgetConn{after: delay}
					if kind != "" {
						if err := proto.WriteMsg(&c.reply, proto.Msg{T: kind, ID: 1, Body: json.RawMessage(body)}); err != nil {
							t.Fatal(err)
						}
					}
					*ref = c
					return &client{conn: c, route: got}, nil
				}
			}
			var current, probe *stationBudgetConn
			dial := dialFor(defaultGate, tc.kind, tc.body, tc.delay, &current)
			status := dialFor(stationSocketPath(defaultGate, 2), "reply", `{"online":true}`, 0, &probe)
			start := time.Now()
			err = runWithInventory([]string{"用", "2"}, dial, status, load)
			if current == nil {
				t.Fatal("missing original station check")
			}
			current.check(t, start, "jobs", 45*time.Second)
			if tc.block {
				after, readErr := os.ReadFile(statePath())
				if err == nil || !strings.Contains(err.Error(), "3 件活没做完（a、b、c）") || probe != nil ||
					readErr != nil || !bytes.Equal(before, after) || selectedStation() != 1 {
					t.Fatalf("lost pending jobs: err=%v, station=%d, probe=%v", err, selectedStation(), probe != nil)
				}
				return
			}
			if err != nil || selectedStation() != 2 || probe == nil {
				t.Fatalf("expected original no-block policy, err=%v, station=%d, probe=%v", err, selectedStation(), probe != nil)
			}
			probe.check(t, start, "status", 2*time.Second)
		})
	}
}

func TestPCStationSwitchJobScope(t *testing.T) {
	const single = `{"mode":"single","max":2,"stations":[{"slot":1},{"slot":2}]}`
	for _, tc := range []struct {
		name, catalog, target string
		want                  int
		refuse                bool
	}{
		{"same", single, "1", 1, false},
		{"multi", syntheticMulti, "2", 2, false},
		{"unpaired", single, "3", 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stationTestHome(t)
			if err := selectStation(1); err != nil {
				t.Fatal(err)
			}
			f := pcFixture{t: t}
			if tc.want == 2 {
				f.replies = []proto.Msg{pcReply("reply", `{"online":true}`)}
			}
			err := f.command(tc.catalog, "用", tc.target)
			if (err != nil) != tc.refuse || selectedStation() != tc.want {
				t.Fatal(err, selectedStation())
			}
			for _, call := range f.calls {
				if call["t"] != "status" || call["path"] != stationSocketPath(defaultGate, 2) {
					t.Fatal(call)
				}
			}
		})
	}
}
