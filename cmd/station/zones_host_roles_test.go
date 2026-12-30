package main

import (
	"bytes"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"wscompute/workspace"
	"wscompute/wxbridge"
)

const roleDesktop = hostUnits + "ws02-desktop.service.d/50-workspace-comm.conf"

func newRoleFixture(t *testing.T, backup bool) (wxbridge.BridgeTree, wxbridge.BridgeTree) {
	t.Helper()
	f := collectionStart(t, false)
	f.send(zoneInput{Op: "mode", Mode: "manual", Sequence: 333}, "mode")
	plain, err := f.z.hostFiles(backup)
	if err != nil {
		t.Fatal(err)
	}
	tree, res, err := syncHostRoles(plain)
	if err != nil || !slices.Equal(res.Updated, []string{"ws02"}) || !slices.Equal(res.Reload, res.Updated) || len(tree) != len(plain)+4 || hasHostUnits(plain) {
		t.Fatal(res, err)
	}
	return plain, tree
}

func TestHostRoleOldSeed(t *testing.T) {
	for _, backup := range []bool{true, false} {
		old, roles := newRoleFixture(t, backup)
		if z, err := readRoleSnapshot(t.Context(), old, true); err == nil {
			z.close()
			t.Fatal("strict import accepted missing units")
		}
		next, change, err := syncHostRoles(roles)
		if err != nil || len(change.Updated) != 0 || len(change.Reload) != 0 || !maps.EqualFunc(roles, next, bytes.Equal) {
			t.Fatal(change, err)
		}
		z, err := readHostSnapshot(t.Context(), roles)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(z.close)
		if !backup && (z.history.Host == nil || !maps.EqualFunc(z.history.Host.Files, old, bytes.Equal)) {
			t.Fatal("derived service file leaked into seed")
		}
		f := &collectionFlow{t, z}
		f.restart()
		f.status("ws01", "ws02", 0, true)
		f.reject(zoneInput{Op: "mode", Mode: "auto", Sequence: 332})
	}
}

func TestHostRoleRehashed(t *testing.T) {
	for _, backup := range []bool{true, false} {
		_, roles := newRoleFixture(t, backup)
		idx, err := checkHostFiles(roles)
		if err != nil || !idx.Roles {
			t.Fatal(err)
		}
		for name, mutate := range map[string]func(wxbridge.BridgeTree){
			"unbound": func(x wxbridge.BridgeTree) { delete(x, roleDesktop) },
			"foreign": func(x wxbridge.BridgeTree) {
				x[roleDesktop] = bytes.ReplaceAll(x[roleDesktop], []byte("ws02"), []byte("ws04"))
			},
			"extra":          func(x wxbridge.BridgeTree) { x[roleDesktop] = append(slices.Clone(x[roleDesktop]), '\n') },
			"wrong owner":    func(x wxbridge.BridgeTree) { other, _ := workspace.CommRoleFiles("ws01"); maps.Copy(x, other) },
			"missing home":   func(x wxbridge.BridgeTree) { delete(x, hostControl("ws02")+"target-home") },
			"missing roster": func(x wxbridge.BridgeTree) { delete(x, hostControl("ws02")+"contacts.json") },
			"off":            func(x wxbridge.BridgeTree) { x[hostControl("ws02")+"off"] = []byte{} },
			"wrong home":     func(x wxbridge.BridgeTree) { x[hostControl("ws02")+"target-home"] = []byte("/home/ws04\n") },
		} {
			x := maps.Clone(roles)
			mutate(x)
			reindexRoles(x, idx, true)
			if _, err = checkHostFiles(x); err != nil {
				t.Fatal("invalid test digest", name, err)
			}
			if z, e := readHostSnapshot(t.Context(), x); e == nil {
				z.close()
				t.Fatal("accepted inconsistent role", backup, name)
			}
		}
		x := maps.Clone(roles)
		reindexRoles(x, idx, false)
		if z, e := readHostSnapshot(t.Context(), x); e == nil {
			z.close()
			t.Fatal("unadvertised roles accepted")
		}
	}
}

func TestHostRoleResync(t *testing.T) {
	for _, backup := range []bool{false, true} {
		_, roles := newRoleFixture(t, backup)
		for _, units := range []bool{false, true} {
			x := maps.Clone(roles)
			if units {
				x[roleDesktop] = bytes.ReplaceAll(x[roleDesktop], []byte("/tmp/.wxbridge-control"), []byte("/run/wxbridge-control"))
			}
			base := hostControl("ws02")
			delete(x, base+"contacts.json")
			x[base+"off"] = []byte{}
			x[base+"target-home"] = []byte("/home/other\n")
			if _, err := checkHostFiles(x); err == nil {
				t.Fatal("missing digest not noticed")
			}
			fixed, report, err := syncHostRoles(x)
			if err != nil || !maps.EqualFunc(fixed, roles, bytes.Equal) || !slices.Equal(report.Updated, []string{"ws02"}) || (len(report.Reload) == 1) != units {
				t.Fatal(backup, units, report, err)
			}
			if _, ok := x[base+"contacts.json"]; ok {
				t.Fatal("changed source")
			}
			x[base+"mode.json"] = []byte(`{"mode":"auto","seq":334}`)
			if _, _, err = syncHostRoles(x); err == nil {
				t.Fatal("repaired unrelated mode request")
			}
		}
		bad := maps.Clone(roles)
		bad[roleDesktop] = []byte("[Service]\n")
		if _, _, err := syncHostRoles(bad); !errors.Is(err, workspace.ErrUnitConflict) {
			t.Fatal("unmanaged unit", err)
		}
	}
}

func TestHostRoleWithoutIndex(t *testing.T) {
	_, roles := newRoleFixture(t, false)
	// A native source omits all local indexes. A partial index must not
	// silently reuse the current clock in place of its original epoch.
	delete(roles, wxbridge.HostIndexFile)
	if z, err := readRoleSnapshot(t.Context(), roles, true); err == nil {
		z.close()
		t.Fatal("accepted orphan reply index")
	}
	for k := range roles {
		if strings.HasPrefix(k, "study/") {
			delete(roles, k)
		}
	}
	z, err := readRoleSnapshot(t.Context(), roles, true)
	if err != nil {
		t.Fatal(err)
	}
	z.close()
	delete(roles, roleDesktop)
	if z, err = readHostSnapshot(t.Context(), roles); err == nil {
		z.close()
		t.Fatal("incomplete projection")
	}
	out, _, err := syncHostRoles(roles)
	if err != nil || len(out[roleDesktop]) == 0 || len(out[wxbridge.HostIndexFile]) != 0 {
		t.Fatal("created unrequested metadata", err)
	}
}

func TestHostRoleCLI(t *testing.T) {
	tmp := t.TempDir()
	src := filepath.Join(tmp, "store")
	if err := runStored(t.Context(), strings.NewReader("{\"op\":\"status\"}\n"), io.Discard, src); err != nil {
		t.Fatal(err)
	}
	for _, op := range []string{"host-role-export", "host-role-backup"} {
		tree := filepath.Join(tmp, op)
		if err := transferHost(t.Context(), op, src, tree, io.Discard); err != nil {
			t.Fatal(err)
		}
		for _, importOp := range []string{"host-import", "host-role-import"} {
			if err := transferHost(t.Context(), importOp, tree, tree+"-"+importOp, io.Discard); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(tree, filepath.FromSlash(roleDesktop)), []byte("unmanaged"), 0600); err != nil {
			t.Fatal(err)
		}
		for _, importOp := range []string{"host-role-sync", "host-import", "host-role-import"} {
			target := filepath.Join(tmp, "invalid")
			if err := transferHost(t.Context(), importOp, tree, target, io.Discard); err == nil {
				t.Fatal(importOp)
			}
			if _, err := os.Stat(target); !os.IsNotExist(err) {
				t.Fatal("destination created", err)
			}
		}
	}
}
