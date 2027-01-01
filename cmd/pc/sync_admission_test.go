package main

import (
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"wscompute/proto"
	"wscompute/vmproto"
)

func syncTestRoute(slot int) stationRoute {
	return stationRoute{stationCatalog: parseStationCatalog([]byte(syntheticMulti)), base: defaultGate, target: slot}
}

func syncReadyReply(state string) proto.Msg {
	m, _ := proto.NewMsg("reply", 0, proto.PcStatus{
		Online: true, Effective: []string{"native"}, VMSyncSupported: true, VMState: state,
	})
	return m
}

// Retain existing transaction fixtures after checking the new first request.
func answerSyncStatus(conn net.Conn) bool {
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	m, err := proto.ReadMsg(conn)
	if err != nil || m.ID != 1 || m.T != "status" || string(m.Body) != "{}" {
		return false
	}
	reply := syncReadyReply("running")
	reply.ID = m.ID
	return proto.WriteMsg(conn, reply) == nil
}

func syncAdmissionSource(t *testing.T) (string, syncStorage) {
	t.Helper()
	stationTestHome(t)
	root := filepath.Join(t.TempDir(), "demo")
	syncTestFile(t, root, "message.txt", []byte("synthetic"))
	store := syncStorage{root: t.TempDir(), slot: 2}
	t.Setenv("XDG_CACHE_HOME", store.root)
	return root, store
}

func seedSyncTransaction(t *testing.T, store syncStorage) string {
	t.Helper()
	tx, err := store.acquire("demo")
	if err != nil {
		t.Fatal(err)
	}
	defer tx.close()
	previous := strings.Repeat("a", 32)
	if err = tx.save(previous); err != nil {
		t.Fatal(err)
	}
	return previous
}

func TestPCSyncAdmissionFailure(t *testing.T) {
	root, store := syncAdmissionSource(t)
	clock := testPortClock(t)
	off := syncReadyReply("off")
	busy := pcReply("error", `{"code":"busy","msg":"每秒请求过多，请稍后再试"}`)
	reply := func(v string) proto.Msg { return pcReply("reply", v) }
	for _, tc := range []struct {
		name   string
		frames []proto.Msg
		want   string
	}{
		{"offline", []proto.Msg{reply(`{"online":false}`)}, "2 号算力站不在线"},
		{"paused", []proto.Msg{reply(`{"online":true,"paused":true}`)}, "已暂停"},
		{"not-native", []proto.Msg{reply(`{"online":true,"station":["native"],"effective":["file"],"vm_sync_supported":true}`)}, "原生运行"},
		{"old", []proto.Msg{reply(`{"online":true,"effective":["native"],"vm_toolchain_supported":true,"vm_state":"running"}`)}, "版本过旧"},
		{"disabled", []proto.Msg{reply(`{"online":true,"effective":["native"],"vm_sync_supported":false,"vm_state":"starting"}`)}, "版本过旧"},
		{"malformed", []proto.Msg{reply(`{"online":true,"effective":["native"],"vm_sync_supported":1,"vm_state":"running"}`)}, "状态回复无效"},
		{"null", []proto.Msg{reply(`{"online":true,"effective":["native"],"vm_sync_supported":null}`)}, "状态回复无效"},
		{"duplicate", []proto.Msg{reply(`{"online":true,"effective":["native"],"vm_sync_supported":false,"vm_sync_supported":true}`)}, "状态回复无效"},
		{"alias", []proto.Msg{reply(`{"online":true,"effective":["native"],"VM_SYNC_SUPPORTED":false,"vm_sync_supported":true}`)}, "状态回复无效"},
		{"stopping", []proto.Msg{syncReadyReply("stopping")}, "正在关机"},
		{"unknown", []proto.Msg{syncReadyReply("failed")}, "尚未就绪"},
		{"missing-state", []proto.Msg{syncReadyReply("")}, "尚未就绪"},
		{"missing-status", []proto.Msg{reply("null")}, "回复不对"},
		{"single-status-query", []proto.Msg{busy}, "每秒请求过多"},
		{"boot-denied", []proto.Msg{off, pcReply("error", `{"code":"owner","msg":"不允许开机"}`)}, "不允许开机"},
		{"bad-boot", []proto.Msg{off, reply("null")}, "回复不对"},
		{"bad-boot-array", []proto.Msg{off, reply("[]")}, "回复不对"},
		{"no-boot-reply", []proto.Msg{off, {T: "disconnect"}}, "断开了"},
		{"boot-busy", []proto.Msg{off, pcReply("error", `{"code":"busy","msg":"正在运行"}`)}, "正在运行"},
		{"rate-limit", []proto.Msg{off, busy, busy, busy}, "每秒请求过多"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start := clock()
			s := store
			s.root = t.TempDir()
			t.Setenv("XDG_CACHE_HOME", s.root)
			for _, previous := range []bool{false, true} {
				old := ""
				if previous {
					old = seedSyncTransaction(t, s)
				}
				f := &pcFixture{t: t, replies: tc.frames}
				err := f.command(syntheticMulti, "--站", "2", "sync", "--试运行", root)
				if err == nil || !strings.Contains(err.Error(), tc.want) || !slices.Equal(f.paths, []string{stationSocketPath(defaultGate, 2)}) {
					t.Fatalf("unexpected refusal: %v %v", f.paths, err)
				}
				for i, c := range f.calls {
					op := "status"
					if i > 0 {
						op = "vm.ensure"
					}
					if c["t"] != op || string(c["body"].(json.RawMessage)) != "{}" {
						t.Fatal("unexpected request", c)
					}
				}
				got, e := os.ReadFile(s.txPath("demo"))
				if previous && (e != nil || string(got) != old) || !previous && !errors.Is(e, os.ErrNotExist) {
					t.Fatalf("failed admission changed transaction: %q %v", got, e)
				}
			}
			var delay time.Duration
			if tc.name == "rate-limit" {
				delay = 4 * time.Second
			}
			if clock()-start != delay {
				t.Fatal("retried ambiguous refusal or wrong rate-limit delay", clock()-start)
			}
		})
	}
}

func TestPCSyncAdmissionOrder(t *testing.T) {
	root, s := syncAdmissionSource(t)
	clock := testPortClock(t)
	path := stationSocketPath(defaultGate, s.slot)
	for _, state := range []string{"running", "off", "starting", "configuring"} {
		t.Run(state, func(t *testing.T) {
			start := clock()
			previous := seedSyncTransaction(t, s)
			ack := pcReply("reply", "{}")
			frames := []proto.Msg{syncReadyReply(state)}
			want := []string{"status"}
			if state == "starting" {
				frames = append(frames, pcReply("error", `{"code":"busy","msg":"每秒请求过多，请稍后再试"}`))
				want = append(want, "vm.ensure")
			}
			if state != "running" {
				frames = append(frames, ack)
				want = append(want, "vm.ensure")
			}
			frames = append(frames, ack, ack, ack, pcReply("reply", `{"done":true}`), pcReply("reply", `{"done":true}`))
			want = append(want, "abort", "begin", "manifest", "plan", "commit")
			f := &pcFixture{t: t, replies: frames}
			out, err := capturePCStdout(t, func() error { return f.command(syntheticMulti, "--站", "2", "sync", root, "--json") })
			if err != nil || !strings.Contains(out, `"project":"demo"`) || !slices.Equal(f.paths, []string{path}) {
				t.Fatalf("%s: %v %s %v", state, f.paths, out, err)
			}
			var current string
			for i, c := range f.calls {
				body := c["body"].(json.RawMessage)
				if c["path"] != path {
					t.Fatal("changed route", c)
				}
				if c["t"] != "sync.project" {
					if c["t"] != want[i] || string(body) != "{}" {
						t.Fatal("wrong admission", c)
					}
					continue
				}
				var q vmproto.ProjectSyncRequest
				if json.Unmarshal(body, &q) != nil || q.Validate() != nil || q.Op != want[i] || q.Project != "demo" {
					t.Fatal("invalid transaction order", c)
				}
				switch q.Op {
				case "abort":
					if q.ID != previous {
						t.Fatal("cleaned wrong transaction")
					}
				case "begin":
					current = q.ID
					if current == previous || current == "" {
						t.Fatal("reused previous transaction")
					}
				default:
					if q.ID != current {
						t.Fatal("changed transaction")
					}
				}
			}
			if b, err := os.ReadFile(s.txPath("demo")); err != nil || len(b) != 0 {
				t.Fatal("committed ID remained", err)
			}
			var delay time.Duration
			if state == "starting" {
				delay = time.Second
			}
			if clock()-start != delay {
				t.Fatal("unexpected stream polling", clock()-start)
			}
		})
	}
}

// Keep the same writer locked throughout admission. The source scan must
// fail before any status request; a valid source must reach the checked
// boot acknowledgment before lock contention can affect the command.
func TestPCSyncAdmissionLockOrder(t *testing.T) {
	root, store := syncAdmissionSource(t)
	tx, err := store.acquire("demo")
	if err != nil {
		t.Fatal(err)
	}
	defer tx.close()
	old := strings.Repeat("a", 32)
	if err := tx.save(old); err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(t.TempDir(), "demo")
	if err := os.Mkdir(empty, 0700); err != nil {
		t.Fatal(err)
	}
	f := &pcFixture{t: t}
	if err := f.command(syntheticMulti, "--站", "2", "sync", empty); err == nil || !strings.Contains(err.Error(), "没有可同步") {
		t.Fatal("lock or admission before scan", err)
	}
	f = &pcFixture{t: t, replies: []proto.Msg{syncReadyReply("starting"), pcReply("reply", "{}")}}
	err = f.command(syntheticMulti, "--站", "2", "sync", root)
	if err == nil || !strings.Contains(err.Error(), "正在同步") || len(f.calls) != 2 ||
		f.calls[0]["t"] != "status" || f.calls[1]["t"] != "vm.ensure" {
		t.Fatal("missing admission before contention", err, f.calls)
	}
	if got, err := tx.previous(); err != nil || got != old {
		t.Fatal("changed a locked transaction", got, err)
	}
}

type syncRouteChange struct {
	net.Conn
	owner     *client
	remaining int
}

func (c *syncRouteChange) SetDeadline(t time.Time) error {
	if t.IsZero() {
		c.remaining--
		if c.remaining == 0 {
			c.owner.route = defaultGate
		}
	}
	return c.Conn.SetDeadline(t)
}

func TestPCSyncAdmissionWrongRoute(t *testing.T) {
	root, store := syncAdmissionSource(t)
	old := seedSyncTransaction(t, store)
	path := stationSocketPath(defaultGate, 2)
	for _, step := range []int{0, 1, 2} {
		f := &pcFixture{t: t, replies: []proto.Msg{syncReadyReply("off"), pcReply("reply", "{}")}[:step]}
		dial := func(requested string) (*client, error) {
			c, err := f.dial(requested)
			if err == nil {
				if step == 0 {
					c.route = defaultGate
				} else {
					c.conn = &syncRouteChange{c.conn, c, step}
				}
			}
			return c, err
		}
		err := runWithInventory([]string{"--站", "2", "sync", root}, dial, f.dial, func(string) *stationCatalog { return parseStationCatalog([]byte(syntheticMulti)) })
		f.verify()
		if err == nil || !strings.Contains(err.Error(), "算力站不一致") || !slices.Equal(f.paths, []string{path}) {
			t.Fatal("station change accepted", step, f.paths, err)
		}
	}
	r := syncTestRoute(2)
	for _, wrong := range []syncStorage{{root: store.root, slot: 1}, {root: store.root, slot: 2, route: "other-endpoint"}} {
		f := &pcFixture{t: t}
		c, err := f.dial(path)
		if err != nil {
			t.Fatal(err)
		}
		err = r.runSyncAt(c, []string{root}, true, wrong)
		c.close()
		f.verify()
		if err == nil || !strings.Contains(err.Error(), "算力站不一致") {
			t.Fatal("wrong cache route accepted", err)
		}
		if _, err := os.Stat(wrong.txPath("demo")); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("created wrong transaction", err)
		}
	}
	if b, err := os.ReadFile(store.txPath("demo")); err != nil || string(b) != old {
		t.Fatal("changed original transaction", err)
	}
}

func TestPCSyncAdmissionStationSelection(t *testing.T) {
	root, store := syncAdmissionSource(t)
	for _, tc := range []struct{ inventory, want string }{
		{`{"mode":"multi","max":2,"stations":[{"slot":1}]}`, "还没有配对"},
		{`{"mode":"multi","max":2,"stations":[{"slot":1},{"slot":2,"expired":true}]}`, "已到期"},
	} {
		f := &pcFixture{t: t}
		if err := f.command(tc.inventory, "--站", "2", "sync", root); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatal("unavailable station accepted", err)
		}
	}
	if _, err := os.Stat(store.txPath("demo")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("created unavailable station's transaction", err)
	}

	// An explicit custom gate has its own transaction namespace.
	old := seedSyncTransaction(t, store)
	const endpoint = "/fixture/selected.sock"
	t.Setenv("PC_SOCKET", endpoint)
	f := &pcFixture{t: t, replies: []proto.Msg{syncReadyReply("running"), pcReply("reply", "{}"), pcReply("reply", "{}"), pcReply("reply", `{"done":true}`), pcReply("reply", "{}")}}
	_, err := capturePCStdout(t, func() error { return f.command(syntheticMulti, "--站", "2", "sync", "--试运行", root) })
	if err != nil || !slices.Equal(f.paths, []string{endpoint}) || len(f.calls) != 5 || f.calls[0]["t"] != "status" {
		t.Fatal("wrong custom route", err, f.paths)
	}
	for i, op := range []string{"begin", "manifest", "plan", "abort"} {
		var q vmproto.ProjectSyncRequest
		if json.Unmarshal(f.calls[i+1]["body"].(json.RawMessage), &q) != nil || q.Op != op {
			t.Fatal("wrong dry-run order", f.calls)
		}
	}
	if b, err := os.ReadFile(store.txPath("demo")); err != nil || string(b) != old {
		t.Fatal("ordinary station receipt changed", err)
	}
	store.route = syncCacheRoute(endpoint, 2)
	if b, err := os.ReadFile(store.txPath("demo")); err != nil || len(b) != 0 {
		t.Fatal("wrong custom transaction", err)
	}
}
