package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"wscompute/proto"
)

func TestPCFolderRejectsBeforeDial(t *testing.T) {
	stationTestHome(t)
	dial := func(name string) (*client, error) {
		t.Fatalf("unexpected connection to %q", name)
		return nil, errors.New("dial")
	}
	for _, args := range [][]string{
		{"ls", "p", "q"}, {"du", "-x"}, {"mv", "x", "../z"}, {"mv", ".", "x"}, {"mv", "-f", "x", "y"},
		{"rm", "-r", "ok", "."}, {"rm", "./ok", "x/../a"}, {"rm", "-f", "/"}, {"rm", "--yes", "x"}, {"rm", "--", "."},
	} {
		if err := runWithDial(args, dial); err == nil {
			t.Fatalf("accepted %q", args)
		}
	}
}

func TestPCFolderReceipts(t *testing.T) {
	stationTestHome(t)
	for _, tc := range []struct {
		label, kind, body string
		args              []string
	}{
		{"no move", "reply", `{}`, []string{"mv", "a", "b"}},
		{"conflicting move", "reply", `{"moved":false,"moved":true}`, []string{"mv", "a", "b"}},
		{"no count", "reply", `{}`, []string{"rm", "a", "b"}},
		{"zero count", "reply", `{"removed":0}`, []string{"rm", "a", "b"}},
		{"mixed count", "reply", `{"removed":5,"removed":2}`, []string{"rm", "a", "b"}},
		{"ambiguous force", "error", `{"code":"busy","code":"notfound"}`, []string{"rm", "-f", "a", "b"}},
		{"ambiguous refusal", "error", `{"code":"notfound","code":"denied"}`, []string{"rm", "a", "b"}},
		{"timeout", "error", `{"code":"timeout","msg":"超时"}`, []string{"rm", "a", "b"}},
		{"wrong listing", "reply", `{"path":"别处","dir":true,"entries":[]}`, []string{"ls", "素材"}},
		{"wrong usage", "reply", `{"path":"别处","bytes":1}`, []string{"du", "素材"}},
	} {
		t.Run(tc.label, func(t *testing.T) {
			f := pcFixture{t: t, replies: []proto.Msg{pcReply(tc.kind, tc.body)}}
			if err := f.command("", tc.args...); err == nil || pcExitCode(err) != 1 {
				t.Fatalf("accepted %q: %v", tc.body, err)
			}
		})
	}
}

func TestPCFolderDiskLifecycle(t *testing.T) {
	dir := t.TempDir()
	c := newTransferPipe(t, t.TempDir(), 64<<20, nil)
	run := func(kind string, args ...string) error {
		t.Helper()
		plan, err := parseFolderPlan(kind, args)
		if err != nil {
			t.Fatal(err)
		}
		return plan.run(c, false)
	}
	for _, name := range []string{"甲.txt", "乙.txt", "丙.txt"} {
		local := filepath.Join(dir, name)
		if err := os.WriteFile(local, []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
		if err := runPut(c, []string{local, "素材/同组/" + name}, false); err != nil {
			t.Fatal(err)
		}
	}
	if err := run("mv", "./素材/同组/甲.txt", "成果/"); err != nil {
		t.Fatal(err)
	}
	if err := run("mv", "素材/同组/乙.txt", "成果/甲.txt"); err == nil {
		t.Fatal("destination overwritten")
	}
	out := filepath.Join(dir, "check.txt")
	if err := runGet(c, []string{"成果/甲.txt", out}, false); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(out); err != nil || string(b) != "甲.txt" {
		t.Fatalf("moved result %q: %v", b, err)
	}
	if d, err := folderUsage(c, "素材/同组"); err != nil || d.Files != 2 || d.Bytes != int64(2*len("乙.txt")) {
		t.Fatalf("usage %#v: %v", d, err)
	}
	if err := run("rm", "素材/同组", "成果/甲.txt"); pcExitCode(err) != 1 {
		t.Fatalf("expected partial refusal: %v", err)
	}
	if r, err := listFolder(c, "成果"); err != nil || len(r.Entries) != 0 {
		t.Fatalf("second operand %#v: %v", r, err)
	}
	if r, err := listFolder(c, "素材/同组"); err != nil || len(r.Entries) != 2 {
		t.Fatalf("retained %#v: %v", r, err)
	}
	if err := run("rm", "-Rf", "成果/甲.txt", "素材/同组"); err != nil {
		t.Fatal(err)
	}
	if r, err := listFolder(c, "素材"); err != nil || len(r.Entries) != 0 {
		t.Fatalf("final %#v: %v", r, err)
	}
}
