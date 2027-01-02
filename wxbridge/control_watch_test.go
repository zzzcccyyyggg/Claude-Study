package wxbridge

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func controlWatchFixture(t *testing.T, home string) (*Store, string, *ControlWatch) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	s, err := OpenStore(home)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	w, err := s.StartControlWatch(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { w.Close() })
	return s, dir, w
}

// scripts/wechat_watch_reload.py compares this synthetic timeline with the
// archived idle loop and the control prefix of Bridge.tick, without a UI.
func TestControlWatchTimeline(t *testing.T) {
	const empty = `{"private":false,"groups":[]}`
	const group = `{"private":false,"groups":[{"name":"项目组","self":"小号","members":["小林"]}]}`
	const active = `{"contacts":[{"name":"甲"}]}`
	checkControlTimeline(t, []controlWatchSample{
		{0, empty, true, "manual", 7, "disabled", 0, -1, false},
		{5, empty + "\n", false, "manual", 7, "no-peers", 0, -1, false},
		{10, empty + "\r\n", false, "manual", 7, "no-peers", 0, -1, false},
		{15, group, false, "manual", 7, "restart", 4, -1, false},
		{20, active, false, "manual", 7, "running", 0, 7, true},
		{49, group, false, "auto", 7, "running", 0, 7, true},
		{50, group, false, "auto", 8, "restart", 4, 8, false},
		{55, group + "\n", false, "manual", 6, "running", 0, 8, false},
		{85, group + "\r", false, "manual", 6, "running", 0, 8, false},
		{86, empty, false, "manual", 6, "running", 0, 8, false},
		{114, empty, false, "manual", 6, "running", 0, 8, false},
		{115, empty, false, "manual", 9, "restart", 4, 9, true},
		{120, empty, false, "auto", 10, "no-peers", 0, 9, true},
		{125, group, true, "auto", 10, "off", 3, 9, true},
		{130, group, true, "auto", 10, "off", 0, 9, true},
		{135, group, false, "auto", 10, "running", 0, 10, false},
		{136, active, true, "manual", 11, "off", 3, 10, false},
		{141, active, false, "manual", 11, "running", 0, 11, true},
	})
}

// A valid change which is gone at the next 30 s deadline is invisible to
// the active worker. A worker launched with zero peers has its own cadence.
func TestControlWatchRosterReversion(t *testing.T) {
	const a = `{"contacts":[{"name":"甲"}]}`
	const b = `{"contacts":[{"name":"乙"}]}`
	const empty = `{"private":false,"contacts":[]}`
	checkControlTimeline(t, []controlWatchSample{
		{0, a, false, "auto", 0, "running", 0, 0, false},
		{10, empty, false, "manual", 1, "running", 0, 1, true},
		{29, a, false, "manual", 1, "running", 0, 1, true},
		{30, a, false, "manual", 1, "running", 0, 1, true},
		// The unchanged deadline still advances the next check to 60.
		{31, b, false, "manual", 1, "running", 0, 1, true},
		{59, a, false, "manual", 1, "running", 0, 1, true},
		{60, empty, false, "auto", 2, "restart", 4, 2, false},
		{65, empty, false, "manual", 3, "no-peers", 0, 2, false},
		{70, b, false, "manual", 3, "restart", 4, 2, false},
		// Only the latest outstanding request survives the restart delay.
		{75, b, false, "auto", 4, "running", 0, 4, false},
		{76, b, false, "manual", 3, "running", 0, 4, false},
		{105, b + " ", false, "auto", 4, "restart", 4, 4, false},
	})
}

type controlWatchSample struct {
	sec        int64
	roster     string
	off        bool
	mode       string
	seq        int
	phase      string
	exit, done int
	paused     bool
}

func checkControlTimeline(t *testing.T, samples []controlWatchSample) {
	t.Helper()
	home := filepath.Join(t.TempDir(), "home")
	s, dir, w := controlWatchFixture(t, home)
	defer func() {
		if s != nil {
			s.Close()
		}
	}()
	write := func(file, value string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, file), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var generation uint64
	var live bool
	for i, tc := range samples {
		if i > 0 {
			if e := s.Close(); e != nil {
				t.Fatal(e)
			}
			var e error
			s, e = w.ReopenStore(home)
			if e != nil {
				t.Fatal(e)
			}
		}
		write("contacts.json", tc.roster)
		req := map[string]any{"mode": tc.mode, "seq": tc.seq}
		raw, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		write("mode.json", string(raw))
		if tc.off {
			write("off", "")
		} else if err := os.Remove(filepath.Join(dir, "off")); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		step, err := w.Poll(s, time.Unix(tc.sec, 0))
		launch := !live && !tc.off
		if launch {
			generation++
		}
		live = tc.phase == "running" || tc.phase == "no-peers"
		wantWait := int64(5000)
		if tc.phase == "running" {
			wantWait = 1000
		}
		if err != nil || step.Phase != tc.phase || step.WorkerExit != tc.exit || step.Code != 0 ||
			step.Generation != generation || step.Launch != launch || step.Run != live || step.WaitMS != wantWait || step.Ignored {
			t.Fatalf("at %d: %+v, %v", tc.sec, step, err)
		}
		paused, err := s.Paused()
		if err != nil || paused != tc.paused {
			t.Fatal(tc.sec, paused, err)
		}
		receipt := struct{ Seq int }{-1}
		if err := s.Load("modeseq.json", &receipt); err != nil && !os.IsNotExist(err) || receipt.Seq != tc.done {
			t.Fatal(tc.sec, receipt, err)
		}
		line, err := json.Marshal(map[string]any{
			"second": tc.sec, "contacts": tc.roster, "off": tc.off, "mode": req,
			"step": step, "paused": paused, "receipt": receipt.Seq,
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("WATCH-COMPARE %s", line)
	}
}

func TestControlWatchOwnership(t *testing.T) {
	s, dir, w := controlWatchFixture(t, filepath.Join(t.TempDir(), "home"))
	if duplicate, err := s.StartControlWatch(dir); !errors.Is(err, ErrDesktopProcessBusy) || duplicate != nil {
		t.Fatal(duplicate, err)
	}
	other, err := OpenStore(filepath.Join(t.TempDir(), "elsewhere"))
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if err := os.WriteFile(filepath.Join(dir, "mode.json"), []byte(`{"mode":"manual","seq":8}`), 0600); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(90, 0)
	if _, err := w.Poll(other, now); !errors.Is(err, ErrStoreUnsafe) {
		t.Fatal(err)
	}
	if paused, err := other.Paused(); paused || err != nil {
		t.Fatal("request applied to another store", paused, err)
	}
	if step, err := w.Poll(s, now); err != nil || !step.Launch || step.WaitMS != 1000 {
		t.Fatal(step, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "off"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if step, err := w.Poll(s, now.Add(999*time.Millisecond)); err != nil || step.Run || step.WaitMS != 1 || step.WorkerExit != 0 {
		t.Fatal("early poll", step, err)
	}
	if step, err := w.Poll(s, now.Add(time.Second)); err != nil || step.WorkerExit != 3 || step.WaitMS != 5000 {
		t.Fatal("off deadline", step, err)
	}
	if w.Close() != nil || w.Close() != nil {
		t.Fatal("close must be idempotent")
	}
	if _, err := w.Poll(s, now.Add(8*time.Second)); !errors.Is(err, os.ErrClosed) {
		t.Fatal("closed watcher", err)
	}
	if _, err := s.StartControlWatch("relative"); !errors.Is(err, ErrStoreUnsafe) {
		t.Fatal("relative control", err)
	}
}

func TestControlWatchReopenStore(t *testing.T) {
	parent, control := t.TempDir(), t.TempDir()
	home := filepath.Join(parent, "home")
	s, err := OpenStore(home)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	w, err := s.StartControlWatch(control)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	reject := func(path string, want error) {
		t.Helper()
		got, e := w.ReopenStore(path)
		if got != nil {
			got.Close()
			t.Fatal("unexpected store opened")
		}
		if !errors.Is(e, want) {
			t.Fatalf("expected %v, got %v", want, e)
		}
	}
	reject(home, ErrStoreBusy)
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	reject("relative", ErrStoreUnsafe)
	missing := filepath.Join(parent, "missing")
	reject(filepath.Join(missing, "home"), os.ErrNotExist)
	if _, e := os.Lstat(missing); !os.IsNotExist(e) {
		t.Fatal("created missing path", e)
	}
	empty := t.TempDir()
	reject(empty, ErrStoreUnsafe)
	if children, e := os.ReadDir(empty); e != nil || len(children) != 0 {
		t.Fatal("claimed an empty directory", children, e)
	}

	other := filepath.Join(parent, "other")
	foreign, e := OpenStore(other)
	if e != nil {
		t.Fatal(e)
	}
	if e = foreign.Close(); e != nil {
		t.Fatal(e)
	}
	pending := filepath.Join(other, foreign.tmp)
	if e = os.WriteFile(pending, []byte("kept"), 0600); e != nil {
		t.Fatal(e)
	}
	reject(other, ErrStoreUnsafe)
	if raw, e := os.ReadFile(pending); e != nil || string(raw) != "kept" {
		t.Fatal("recovered another store", e)
	}

	marker := filepath.Join(home, storeMarker)
	pending = filepath.Join(home, s.tmp)
	if e = os.WriteFile(pending, nil, 0600); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(marker, []byte("unrecognized"), 0600); e != nil {
		t.Fatal(e)
	}
	reject(home, ErrStoreUnsafe)
	if _, e = os.Lstat(pending); e != nil {
		t.Fatal("recovered before validating marker", e)
	}
	if e = os.WriteFile(marker, []byte(s.marker), 0600); e != nil {
		t.Fatal(e)
	}
	reopened, e := w.ReopenStore(home)
	if e != nil {
		t.Fatal(e)
	}
	defer reopened.Close()
	if reopened.Created() || !w.owns(reopened) {
		t.Fatal("lost original ownership")
	}
	if _, e = os.Lstat(pending); !os.IsNotExist(e) {
		t.Fatal("did not recover original store", e)
	}
	if e = w.Close(); e != nil {
		t.Fatal(e)
	}
	reject(home, os.ErrClosed)
}
