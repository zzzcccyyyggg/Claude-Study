package wxbridge

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"testing"
)

func TestStoreModePrivateRosterBoundary(t *testing.T) {
	control := t.TempDir()
	if err := os.Chmod(control, 0700); err != nil {
		t.Fatal(err)
	}
	s, err := OpenStore(filepath.Join(t.TempDir(), "bridge"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := os.WriteFile(filepath.Join(control, "mode.json"), []byte(`{"mode":"manual","seq":8}`), 0600); err != nil {
		t.Fatal(err)
	}
	write := func(raw string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(control, "contacts.json"), []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
	}
	// A disabled private list must never revive hidden names. A bad private
	// list must never count the legacy "主控" fallback as a verified contact.
	for _, raw := range []string{
		`{"private":false,"contacts":[{"name":"甲"}],"groups":[{}]}`,
		`{"contacts":[{"name":"甲"},{"name":"甲"}],"groups":[{}]}`,
		`{"contacts":[{"name":"甲","agent":"unknown"}],"groups":[]}`,
		`{"contacts":[],"groups":[{"name":"组","self":"助手","members":["乙"]}]}`,
		`{"contacts":[{"name":"甲"}],"private":"false","groups":null}`,
		`{"contacts":[{"name":"甲"}],"private":false,"private":true,"groups":null}`,
		`{"contacts":[{"name":"甲"}],"groups":`,
	} {
		write(raw)
		got, err := s.PollModeRequest(control)
		if !errors.Is(err, ErrStoreCorrupt) || len(got.Contacts) != 0 || got.NoPeers || got.Local {
			t.Fatalf("unverified roster %s: %+v, %v", raw, got, err)
		}
	}
	raw := `{"contacts":[{"name":"甲"}],"groups":[{"name":"乙组","self":"助手","members":["乙"]},{"name":"丙组","self":"助手","members":["丙","@丙"]}]}`
	write(raw)
	cfg, listed := basicConnection(ConnectionInput{Contacts: []byte(raw)}, nil)
	if !listed || !cfg.ContactsBad || len(cfg.Peers) != 1 || cfg.Peers[0].Kind == "group" || cfg.Peers[0].Name != "甲" {
		t.Fatalf("ambiguous group list must be discarded as a whole: %+v", cfg.Peers)
	}
	got, err := s.StatusRoster(control)
	if err != nil || len(got.Contacts) != 1 || got.Contacts[0] != "甲" || got.NoPeers || got.Local {
		t.Fatal("valid private contacts lost", got, err)
	}
	if manual, err := s.Paused(); err != nil || manual {
		t.Fatal("rejected roster or status changed pause", manual, err)
	}
	if _, err := s.ReadBytes("modeseq.json"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("pending request already consumed", err)
	}
	if _, err := s.PollModeRequest(control); err != nil {
		t.Fatal(err)
	}
	if manual, err := s.Paused(); err != nil || !manual {
		t.Fatal("pending mode did not apply", manual, err)
	}
}

func TestStoreModeWriteRetry(t *testing.T) {
	mt, _, path, _ := newModeTree(t)
	control := filepath.Dir(path)
	home := filepath.Join(t.TempDir(), "bridge")
	open := func() *Store {
		t.Helper()
		s, err := OpenStore(home)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		return s
	}
	check := func(s *Store, manual bool, sequence string) {
		t.Helper()
		if got, err := s.Paused(); err != nil || got != manual {
			t.Fatalf("pause=%v, want %v: %v", got, manual, err)
		}
		raw, err := s.ReadBytes("modeseq.json")
		if sequence == "" {
			if !errors.Is(err, os.ErrNotExist) {
				t.Fatal("failed pause consumed a sequence", err)
			}
		} else if err != nil || string(raw) != "{\n \"seq\": "+sequence+"\n}" {
			t.Fatalf("sequence %q, want %s: %v", raw, sequence, err)
		}
	}
	// Reserve an already occupied temporary name only in this test handle.
	// The original exclusive create must fail, leaving the occupied file intact.
	refuse := func(s *Store, name string) {
		t.Helper()
		old := s.tmp
		s.tmp = name
		defer func() { s.tmp = old }()
		if _, err := s.PollModeRequest(control); !errors.Is(err, os.ErrExist) {
			t.Fatal("missing exclusive-write failure", err)
		}
	}
	if err := mt.Request("ws02", "manual", 1); err != nil {
		t.Fatal(err)
	}
	s := open()
	refuse(s, storeMarker)
	check(s, false, "")
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = open()
	if _, err := s.PollModeRequest(control); err != nil {
		t.Fatal(err)
	}
	check(s, true, "1")

	// Removing the flag commits before replacing the old receipt. The
	// control file is not consumed on failure and may be retried after reopen.
	if err := mt.Request("ws02", "auto", 2); err != nil {
		t.Fatal(err)
	}
	refuse(s, "modeseq.json")
	check(s, false, "1")
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = open()
	check(s, false, "1")
	if _, err := s.PollModeRequest(control); err != nil {
		t.Fatal(err)
	}
	check(s, false, "2")
	if err := s.SetPaused(true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PollModeRequest(control); err != nil {
		t.Fatal(err)
	}
	check(s, true, "2")
}

func TestStoreModeExplicitControl(t *testing.T) {
	mt, _, path, _ := newModeTree(t)
	dir := filepath.Dir(path)
	home := filepath.Join(t.TempDir(), "bridge")
	s, err := OpenStore(home)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.PollModeRequest(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("poll created a control directory")
	}
	for _, unsafe := range []string{"", "relative", home} {
		if _, err := s.PollModeRequest(unsafe); !errors.Is(err, ErrStoreUnsafe) {
			t.Fatal("expected a separate absolute directory")
		}
	}
	if err := mt.Request("ws02", "manual", math.MaxInt64); err != nil {
		t.Fatal(err)
	}
	if err := s.Save("modeseq.json", map[string]string{"seq": "9223372036854775807"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPaused(true); err != nil {
		t.Fatal(err)
	}
	flag := filepath.Join(home, "pause")
	if err := os.WriteFile(flag, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PollModeRequest(dir); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(flag); err != nil || string(raw) != "keep" {
		t.Fatal("existing flag changed", err)
	}
	if raw, err := s.ReadBytes("modeseq.json"); err != nil || string(raw) != "{\n \"seq\": 9223372036854775807\n}" {
		t.Fatal("request should supersede a malformed receipt", err)
	}
}
