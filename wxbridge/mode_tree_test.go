package wxbridge

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newModeTree(t *testing.T) (*ModeTree, string, string, string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "host")
	mt, err := OpenModeTree(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if e := mt.Close(); e != nil {
			t.Error(e)
		}
	})
	return mt, root, filepath.Join(root, "etc", "workspace-mgr", "wxbridge", "ws02", "mode.json"), filepath.Join(root, "home", "custom", ".wxbridge")
}

func TestModeTreeControlAndReceipt(t *testing.T) {
	mt, root, request, area := newModeTree(t)
	if !mt.Current() {
		t.Fatal("inactive new tree")
	}
	if other, err := OpenModeTree(root); err == nil {
		other.Close()
		t.Fatal("opened an existing deployment")
	}
	if mode, seq, ok := mt.ReadRequest("ws02"); ok || mode != "" || seq != 0 {
		t.Fatal(mode, seq, ok)
	}
	check := func(want bool, n int64, valid bool) {
		t.Helper()
		manual, seq, have, err := mt.State("custom")
		if err != nil || manual != want || seq != n || have != valid {
			t.Fatal(manual, seq, have, err)
		}
		pause, e := mt.Pause("custom")
		if e != nil || pause != want {
			t.Fatal(pause, e)
		}
	}
	check(false, 0, false)
	if _, err := os.Stat(area); !os.IsNotExist(err) {
		t.Fatal("reading created a home")
	}
	if err := mt.Request("ws02", "manual", 0); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(request)
	if err != nil || string(raw) != `{"mode": "manual", "seq": 0}`+"\n" {
		t.Fatal(string(raw), err)
	}
	if mode, seq, ok := mt.ReadRequest("ws02"); !ok || mode != "manual" || seq != 0 {
		t.Fatal(mode, seq, ok)
	}
	check(false, 0, false)
	if err := mt.SetPause("custom", true); err != nil {
		t.Fatal(err)
	}
	check(true, 0, false)
	pause := filepath.Join(area, "pause")
	if err := os.WriteFile(pause, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := mt.SetPause("custom", true); err != nil {
		t.Fatal(err)
	}
	if v, e := os.ReadFile(pause); e != nil || string(v) != "keep" {
		t.Fatal("touch truncated an existing marker")
	}
	if err := mt.SaveSequence("custom", 0); err != nil {
		t.Fatal(err)
	}
	check(true, 0, true)
	if err := mt.Request("ws02", "auto", math.MaxInt64); err != nil {
		t.Fatal(err)
	}
	if mode, seq, ok := mt.ReadRequest("ws02"); !ok || mode != "auto" || seq != math.MaxInt64 {
		t.Fatal(mode, seq, ok)
	}
	if err := mt.SetPause("custom", false); err != nil {
		t.Fatal(err)
	}
	check(false, 0, true)
	if err := mt.SaveSequence("custom", math.MaxInt64); err != nil {
		t.Fatal(err)
	}
	check(false, math.MaxInt64, true)
	if raw, err := os.ReadFile(filepath.Join(area, "modeseq.json")); err != nil || string(raw) != "{\n \"seq\": 9223372036854775807\n}" {
		t.Fatal(string(raw), err)
	}
	if err := mt.Publish("custom", []byte(`{"state":"running"}`)); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(filepath.Join(area, "status.json")); err != nil || string(raw) != `{"state":"running"}` {
		t.Fatal(string(raw), err)
	}
}

func TestModeTreeDocuments(t *testing.T) {
	mt, _, request, area := newModeTree(t)
	if err := mt.Request("ws02", "auto", 42); err != nil {
		t.Fatal(err)
	}
	if err := mt.SetPause("custom", true); err != nil {
		t.Fatal(err)
	}
	write := func(s string) {
		t.Helper()
		for _, file := range []string{request, filepath.Join(area, "modeseq.json")} {
			if err := os.WriteFile(file, []byte(s), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	valid := `{"mode":"manual","seq":7}`
	padded := valid + strings.Repeat(" ", 4096-len(valid))
	for _, bad := range []string{"", "null", "[]", "{}", valid + "x", valid + "\xff", padded + " ", `{"mode":"auto","SEQ":4}`} {
		write(bad)
		if _, _, ok := mt.ReadRequest("ws02"); ok {
			t.Fatal("unexpected request")
		}
		if v, n, ok, e := mt.State("custom"); e != nil || !v || ok || n != 0 {
			t.Fatal(v, n, ok, e)
		}
	}
	for _, n := range []string{"true", "false", "null", "-1", "1e3", "0.0", "[]", "{}", `"5"`, "9223372036854775808", "NaN", "-Infinity"} {
		write(`{"mode":"manual","seq":` + n + "}")
		if _, _, ok := mt.ReadRequest("ws02"); ok {
			t.Fatal(n)
		}
		if v, num, ok, e := mt.State("custom"); e != nil || !v || ok || num != 0 {
			t.Fatal(n, v, num, ok, e)
		}
	}
	for _, doc := range []string{padded, `{"mode":"manual","seq":7,"ignore":NaN}`, `{"seq":2,"mode":"auto","s\u0065q":7,"mode":"manual"}`} {
		write(doc)
		if mode, n, ok := mt.ReadRequest("ws02"); !ok || mode != "manual" || n != 7 {
			t.Fatal(mode, n, ok)
		}
		if v, num, ok, e := mt.State("custom"); e != nil || !v || !ok || num != 7 {
			t.Fatal(v, num, ok, e)
		}
	}
	for _, bad := range []string{`{"mode":"AUTO","seq":1}`, `{"Mode":"auto","seq":1}`, `{"seq":1}`, `{"mode":true,"seq":1}`} {
		write(bad)
		if _, _, ok := mt.ReadRequest("ws02"); ok {
			t.Fatal(bad)
		}
		if _, n, ok, e := mt.State("custom"); e != nil || !ok || n != 1 {
			t.Fatal(n, ok, e)
		}
	}
}

func TestModeTreeTwoPhaseFailure(t *testing.T) {
	mt, _, request, area := newModeTree(t)
	if err := mt.Request("ws02", "manual", 8); err != nil {
		t.Fatal(err)
	}
	if err := mt.SaveSequence("custom", 3); err != nil {
		t.Fatal(err)
	}
	pause, receipt := filepath.Join(area, "pause"), filepath.Join(area, "modeseq.json")
	if err := os.Mkdir(pause, 0700); err != nil {
		t.Fatal(err)
	}
	if mt.SetPause("custom", true) == nil || mt.SetPause("custom", false) == nil {
		t.Fatal("directory treated as flag")
	}
	if _, err := mt.Pause("custom"); err == nil {
		t.Fatal("missing error")
	}
	if v, n, have, e := mt.State("custom"); e != nil || v || !have || n != 3 {
		t.Fatal(v, n, have, e)
	}
	if err := os.Remove(pause); err != nil {
		t.Fatal(err)
	}
	if err := mt.SetPause("custom", true); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(receipt); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(receipt, 0700); err != nil {
		t.Fatal(err)
	}
	if mt.SaveSequence("custom", 8) == nil {
		t.Fatal("overwrote directory")
	}
	if v, n, have, e := mt.State("custom"); e != nil || !v || have || n != 0 {
		t.Fatal(v, n, have, e)
	}
	if mt.Reset("ws02", "custom") == nil {
		t.Fatal("reset with conflict succeeded")
	}
	if _, err := os.Stat(request); err != nil {
		t.Fatal("removed request before checking receipts")
	}
	if err := os.Remove(receipt); err != nil {
		t.Fatal(err)
	}
	if err := mt.SaveSequence("custom", 8); err != nil {
		t.Fatal(err)
	}
	if v, n, have, e := mt.State("custom"); e != nil || !v || !have || n != 8 {
		t.Fatal(v, n, have, e)
	}
}

func TestModeTreeRetire(t *testing.T) {
	mt, _, request, area := newModeTree(t)
	for _, e := range []error{mt.Request("ws02", "manual", 99), mt.SetPause("custom", true), mt.SaveSequence("custom", 99), mt.Publish("custom", []byte("{}")), mt.Request("ws04", "auto", 122), mt.SaveSequence("ws04", 121)} {
		if e != nil {
			t.Fatal(e)
		}
	}
	keep := filepath.Join(area, "keep.txt")
	if err := os.WriteFile(keep, []byte("unchanged"), 0600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := mt.ClearRequest("ws02"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(request); !os.IsNotExist(err) {
		t.Fatal("request survived retirement", err)
	}
	if v, n, have, e := mt.State("custom"); e != nil || !v || !have || n != 99 {
		t.Fatal("kept home changed", v, n, have, e)
	}
	if raw, e := os.ReadFile(filepath.Join(area, "status.json")); e != nil || string(raw) != "{}" {
		t.Fatal("kept heartbeat changed", e)
	}
	if err := mt.Request("ws02", "manual", 100); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := mt.Reset("ws02", "custom"); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{request, filepath.Join(area, "pause"), filepath.Join(area, "modeseq.json"), filepath.Join(area, "status.json")} {
		if _, e := os.Stat(p); !os.IsNotExist(e) {
			t.Fatal(p, e)
		}
	}
	if raw, e := os.ReadFile(keep); e != nil || string(raw) != "unchanged" {
		t.Fatal(e)
	}
	if mode, seq, ok := mt.ReadRequest("ws04"); !ok || mode != "auto" || seq != 122 {
		t.Fatal(mode, seq, ok)
	}
	if v, n, have, e := mt.State("ws04"); e != nil || v || !have || n != 121 {
		t.Fatal(v, n, have, e)
	}
}

func TestModeTreeRejectsSharedTargets(t *testing.T) {
	mt, root, request, area := newModeTree(t)
	if err := mt.Request("ws02", "manual", 4); err != nil {
		t.Fatal(err)
	}
	if err := mt.SetPause("custom", true); err != nil {
		t.Fatal(err)
	}
	pause := filepath.Join(area, "pause")
	for _, p := range []string{request, pause} {
		if err := os.Link(p, p+"-other"); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, ok := mt.ReadRequest("ws02"); ok {
		t.Fatal("read shared control")
	}
	if _, err := mt.Pause("custom"); err == nil {
		t.Fatal("read shared pause")
	}
	if mt.Request("ws02", "auto", 8) == nil || mt.SetPause("custom", false) == nil || mt.Reset("ws02", "custom") == nil || mt.ClearRequest("ws02") == nil {
		t.Fatal("changed shared files")
	}
	for _, name := range []string{"", "..", "../escape", "ws04:bad", "admin", "ws09", "con", "aux", "invalid user"} {
		if mt.SetPause(name, true) == nil || mt.SaveSequence(name, 0) == nil || mt.Publish(name, []byte("{}")) == nil || mt.Request(name, "auto", 1) == nil || mt.Reset("ws02", name) == nil {
			t.Fatal(name)
		}
	}
	if mt.Request("ws03", "bad", 0) == nil || mt.Request("ws03", "auto", -1) == nil || mt.SaveSequence("ws03", -1) == nil {
		t.Fatal("invalid request")
	}
	if _, err := os.Stat(filepath.Join(root, "home", "ws03")); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if e := mt.Close(); e != nil {
		t.Fatal(e)
	}
	if mt.Current() || mt.Request("ws02", "auto", 6) == nil || mt.SetPause("custom", true) == nil {
		t.Fatal("used closed tree")
	}
	if _, _, _, err := mt.State("custom"); !errors.Is(err, ErrStoreUnsafe) {
		t.Fatal(err)
	}
}
