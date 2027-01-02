package wxbridge

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// scripts/wechat_watch_reload.py feeds each observation to the archived
// control guards. A transient malformed roster is never used as a launch.
func TestControlWatchPartialRoster(t *testing.T) {
	const a = `{"contacts":[{"name":"甲"}]}`
	const b = `{"contacts":[{"name":"乙"}]}`
	const partial = `{"contacts":[{"name":"半`
	const bad = `{"contacts":[{"name":"甲"},{"name":"甲"}]}`
	const empty = `{"private":false,"groups":[]}`
	const group = `{"private":false,"groups":[{"name":"项目组","self":"小号","members":["小林"]}]}`
	checkControlTimeline(t, []controlWatchSample{
		{0, a + "\n", false, "auto", 1, "running", 0, 1, false},
		{1, partial, false, "manual", 2, "running", 0, 2, true},
		{18, bad, false, "auto", 3, "running", 0, 3, false},
		{29, a + "\r\n", false, "auto", 3, "running", 0, 3, false},
		{30, a + "\r\n", false, "auto", 3, "running", 0, 3, false},
		{31, "", false, "manual", 4, "running", 0, 4, true},
		{59, partial, false, "manual", 2, "running", 0, 4, true},
		{60, partial, false, "auto", 5, "restart", 4, 5, false},
		{65, empty, false, "manual", 6, "no-peers", 0, 5, false},
		{70, bad, false, "manual", 7, "restart", 4, 5, false},
		{75, b, false, "auto", 8, "running", 0, 8, false},
		{76, partial, true, "manual", 9, "off", 3, 8, false},
		{81, b, false, "manual", 9, "running", 0, 9, true},
		{110, empty, false, "auto", 10, "running", 0, 10, false},
		{111, bad, false, "manual", 11, "restart", 4, 11, true},
		{116, group, false, "auto", 12, "running", 0, 12, false},
		{146, "", false, "manual", 13, "restart", 4, 13, true},
		{151, empty, false, "manual", 14, "no-peers", 0, 13, true},
	})
}

func TestControlWatchRosterReadFailure(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	s, dir, watch := controlWatchFixture(t, home)
	roster := filepath.Join(dir, "contacts.json")
	const active = `{"contacts":[{"name":"原联系人"}]}`
	write := func(path, data string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	poll := func(sec int64, phase string, want error) {
		t.Helper()
		step, err := watch.Poll(s, time.Unix(sec, 0))
		if !errors.Is(err, want) || step.Phase != phase {
			t.Fatalf("%d: phase %q, err %v; want %q, %v", sec, step.Phase, err, phase, want)
		}
	}
	write(roster, active)
	poll(0, "running", nil)
	if err := os.Remove(roster); err != nil {
		t.Fatal(err)
	}
	// A directory cannot be read as a roster, even a single byte. Before
	// the deadline the control tick must not try to open the roster at all.
	if err := os.Mkdir(roster, 0700); err != nil {
		t.Fatal(err)
	}
	poll(29, "running", nil)
	write(filepath.Join(dir, "mode.json"), `{"mode":"manual","seq":1}`)
	poll(30, "", ErrStoreUnsafe)
	if manual, err := s.Paused(); err != nil || !manual {
		t.Fatalf("expected mode before comparison, got %v, %v", manual, err)
	}
	if err := os.Remove(roster); err != nil {
		t.Fatal(err)
	}
	// Retry must not lose a due comparison after a local read failure.
	// Python treats undecodable input as absent. A fresh launch still
	// rejects it here and cannot grant any name from the last generation.
	write(roster, "{\"contacts\":[{\"name\":\"\xe4")
	poll(31, "restart", nil)
	write(filepath.Join(dir, "mode.json"), `{"mode":"auto","seq":2}`)
	poll(36, "", ErrStoreCorrupt)
	if manual, err := s.Paused(); err != nil || !manual {
		t.Fatal("invalid launch consumed pending mode", manual, err)
	}
	if r, err := s.StatusRoster(dir); !errors.Is(err, ErrStoreCorrupt) || r.Local || r.NoPeers || len(r.Contacts) != 0 {
		t.Fatalf("untrusted current roster: %+v, %v", r, err)
	}
	write(roster, `{"private":false,"contacts":[{"name":"原联系人"}]}`)
	poll(37, "no-peers", nil)
	if r, err := s.StatusRoster(dir); err != nil || r.Local || !r.NoPeers || len(r.Contacts) != 0 {
		t.Fatal("revoked contact became visible", r, err)
	}
	if manual, err := s.Paused(); err != nil || !manual {
		t.Fatal("empty launch consumed pending mode", manual, err)
	}
}

// Absent or undecodable input gives None in run.contacts_text. An empty
// file gives the distinct empty string; a valid empty roster is JSON.
func TestControlWatchTextBoundary(t *testing.T) {
	s, dir, watch := controlWatchFixture(t, filepath.Join(t.TempDir(), "home"))
	path := filepath.Join(dir, "contacts.json")
	poll := func(at int64, phase string, exit int) {
		t.Helper()
		step, err := watch.Poll(s, time.Unix(at, 0))
		if err != nil || step.Phase != phase || step.WorkerExit != exit {
			t.Fatalf("at %d: %+v, %v", at, step, err)
		}
	}
	write := func(raw string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
	}
	poll(0, "running", 0)
	write("\xe4")
	poll(30, "running", 0)
	write("")
	poll(60, "restart", 4)
	write(`{"private":false}`)
	poll(65, "no-peers", 0)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	poll(70, "restart", 4)

	// Python normalizes newlines before counting characters, not bytes.
	// A future launch or status query must still reject overlong input.
	const contact = `{"contacts":[{"name":"双字"}]}`
	prefix := contact + strings.Repeat(" ", watchTextLimit-utf8.RuneCountInString(contact)-1)
	write(prefix + "\n")
	poll(75, "running", 0)
	write(prefix + "\r\nextra")
	poll(105, "running", 0)
	if _, err := s.StatusRoster(dir); !errors.Is(err, ErrStoreLimit) {
		t.Fatal("status accepted overlong roster", err)
	}
	write(prefix + "\t")
	poll(135, "restart", 4)
}

func TestControlWatchModeWriteRetry(t *testing.T) {
	s, dir, watch := controlWatchFixture(t, filepath.Join(t.TempDir(), "home"))
	leaf := filepath.Join(dir, "contacts.json")
	if err := os.WriteFile(leaf, []byte(`{"contacts":[{"name":"甲"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if step, err := watch.Poll(s, time.Unix(0, 0)); err != nil || !step.Launch || !step.Run {
		t.Fatal(step, err)
	}
	if err := os.WriteFile(leaf, []byte(`{"private":false}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "mode.json"), []byte(`{"mode":"manual","seq":8}`), 0600); err != nil {
		t.Fatal(err)
	}
	// Reserve a conflicting temporary file name on the test handle only.
	old := s.tmp
	s.tmp = storeMarker
	_, err := watch.Poll(s, time.Unix(30, 0))
	s.tmp = old
	if !errors.Is(err, os.ErrExist) {
		t.Fatal("expected an exclusive-write failure", err)
	}
	if _, err := s.ReadBytes("modeseq.json"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("lost uncommitted receipt", err)
	}
	// A failed mode write must not consume the pending comparison.
	if step, err := watch.Poll(s, time.Unix(31, 0)); err != nil || step.Phase != "restart" || step.WorkerExit != 4 {
		t.Fatal(step, err)
	}
	var receipt struct{ Seq int }
	if err := s.Load("modeseq.json", &receipt); err != nil || receipt.Seq != 8 {
		t.Fatal(receipt, err)
	}
	if manual, err := s.Paused(); err != nil || !manual {
		t.Fatal(manual, err)
	}
}
