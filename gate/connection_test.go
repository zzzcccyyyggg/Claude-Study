package gate

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"syscall"
	"testing"
	"time"
	"wscompute/proto"
)

func TestTimeoutClasses(t *testing.T) {
	for name, sec := range map[string]int{"status": 30, "vm.ensure": 245, "vm.files.get": 1805, "vm.files.put": 1805, "vm.stop": 75, "exec.read": 45} {
		if requestTimeout(proto.Msg{T: name}) != time.Duration(sec)*time.Second {
			t.Fatal(name)
		}
	}
	for _, op := range []string{"plan", "commit"} {
		q, _ := proto.NewMsg("sync.project", 3, map[string]string{"op": op})
		if requestTimeout(q) != 1805*time.Second {
			t.Fatal(op)
		}
	}
}
func TestConcurrentRepliesAndDisconnect(t *testing.T) {
	a, b := net.Pipe()
	s := proto.NewSession(a, proto.Negotiated{}, time.Hour, 3*time.Second)
	defer s.Close()
	defer b.Close()
	g := &Gate{sess: s}
	go g.stationLoop()
	b.SetDeadline(time.Now().Add(3 * time.Second))
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	answers := make(chan proto.Msg, 3)
	ask := func(id uint64) {
		req, _ := proto.NewMsg("jobs", id, id)
		result, _ := g.forwardContext(ctx, req)
		answers <- result
	}
	go ask(31)
	go ask(42)
	one, e := proto.ReadMsg(b)
	if e != nil {
		t.Fatal(e)
	}
	two, e := proto.ReadMsg(b)
	if e != nil || one.ID == two.ID {
		t.Fatal(one, two, e)
	}
	for _, req := range []proto.Msg{two, one} {
		req.T = "reply"
		if err := proto.WriteMsg(b, req); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		r := <-answers
		var want uint64
		if r.Decode(&want) != nil || r.ID != want {
			t.Fatal(r)
		}
	}
	go ask(55)
	if _, e = proto.ReadMsg(b); e != nil {
		t.Fatal(e)
	}
	b.Close()
	if r := <-answers; r.T != "error" || r.ID != 55 {
		t.Fatal(r)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.pending) != 0 {
		t.Fatal("pending request leak")
	}
}

// On Windows the poller's short-lived read handle can prevent replacing
// the test input. Only retry that OS error, never a failed protocol check.
func replacePolicyFixture(t *testing.T, src, dst string) {
	t.Helper()
	deadline := time.Now().Add(500 * time.Millisecond)
	for {
		err := os.Rename(src, dst)
		if err == nil {
			return
		}
		if runtime.GOOS != "windows" || (!errors.Is(err, os.ErrPermission) && !errors.Is(err, syscall.Errno(32))) || time.Now().After(deadline) {
			t.Fatal(err)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestPolicyRefreshAndRegion(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "policy.json")
	write := func(filename, data string) {
		if e := os.WriteFile(filename, []byte(data), 0600); e != nil {
			t.Fatal(e)
		}
	}
	write(p, "{\"server\":[\"task\",\"native\"],\"set\":[\"native\"]}")
	write(filepath.Join(dir, "region.json"), "{\"timezone\":\"Asia/Shanghai\",\"locale\":\"zh_CN.UTF-8\"}")
	a, b := net.Pipe()
	defer b.Close()
	s := proto.NewSession(a, proto.Negotiated{Caps: []string{"workspace-region"}}, time.Hour, 2*time.Second)
	defer s.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	g := &Gate{sess: s, cfg: Config{PolicyPath: p, PolicyEvery: 10 * time.Millisecond}}
	done := make(chan error, 1)
	go func() { done <- g.policyLoop(ctx) }()
	b.SetDeadline(time.Now().Add(2 * time.Second))
	// Exercise the fail-closed gap explicitly. In particular on Windows,
	// os.Rename may expose a transient miss instead of a direct transition.
	for i, want := range [][]string{{"native"}, nil, {"task"}} {
		m, e := proto.ReadMsg(b)
		var pol proto.Policy
		if e != nil || m.T != "policy" || m.Decode(&pol) != nil || pol.Region == nil || pol.Region.Timezone != "Asia/Shanghai" || pol.Region.Locale != "zh_CN.UTF-8" || !slices.Equal(pol.Allowed, want) {
			t.Fatal(pol, m, e)
		}
		if i < 2 {
			tmp := filepath.Join(dir, "new")
			write(tmp, []string{"{}", `{"server":["task"],"set":["task"]}`}[i])
			replacePolicyFixture(t, tmp, p)
		}
	}
	cancel()
	<-done
}
