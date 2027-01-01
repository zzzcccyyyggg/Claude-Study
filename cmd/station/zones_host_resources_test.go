package main

import (
	"bytes"
	"errors"
	"maps"
	"testing"

	"wscompute/wxbridge"
)

const hostCapacityText = "MAX_RUNNING=3\nMAX_SHARED=0\nHOST_RESERVE_MB=2048\nRESERVED_PORTS=6771,6773\n"

func TestHostTaskPolicyResourceLimits(t *testing.T) {
	tree := policySeed(t, []string{"task"})
	tree[wxbridge.HostLimitsFile] = []byte("# omitted\nRESERVED_PORTS=6773,6771\n" + fullProfile + "MAX_RUNNING=03\nMAX_SHARED=0\nHOST_RESERVE_MB=2048\nRESERVED_PORTS=6771\n")
	before := maps.Clone(tree)
	z, err := readHostSnapshot(t.Context(), tree)
	if err != nil {
		t.Fatal("mixed installation rejected", err)
	}
	t.Cleanup(z.close)
	f := &collectionFlow{t, z}
	check := func(z *zoneSession, prefix string) {
		t.Helper()
		if string(z.installedLimits()) != prefix+hostCapacityText {
			t.Fatal("installation changed", string(z.installedLimits()))
		}
		for _, history := range []bool{false, true} {
			exported, e := z.hostFiles(history)
			if e != nil || !bytes.Equal(exported[wxbridge.HostLimitsFile], z.installedLimits()) {
				t.Fatal("bad exported limits", history, e)
			}
			again, e := readHostSnapshot(t.Context(), exported)
			if e != nil {
				t.Fatal("reopening export", history, e)
			}
			if !bytes.Equal(again.installedLimits(), z.installedLimits()) {
				t.Error("lost capacity", history)
			}
			again.close()
		}
	}
	check(f.z, fullProfile)
	f.restart()
	runProfilePoll(f, row{"hostLimits": "COMM=private,group\nCOMPUTE=off\nCOMPUTE_STATIONS=1\n"}, 0, 1)
	f.restart()
	check(f.z, "COMM=private,group\nCOMPUTE=off\nCOMPUTE_STATIONS=1\n")
	if !maps.EqualFunc(tree, before, bytes.Equal) {
		t.Fatal("input was modified")
	}
}

func TestHostTaskPolicyResourceLegacy(t *testing.T) {
	tree := policySeed(t, []string{"task"})
	tree[wxbridge.HostLimitsFile] = []byte(fullProfile + hostCapacityText)
	z, e := readHostSnapshot(t.Context(), tree)
	if e != nil {
		t.Fatal(e)
	}
	defer z.close()
	if old, e := restoreNativeHost(t.Context(), z.history.Host, z.history.Epoch, 38, false); e == nil {
		old.close()
		t.Fatal("v38 accepted new seed")
	}
	if _, e := z.checkedHostProfile(compatPoll{HostLimits: new(fullProfile + "MAX_RUNNING=2\n")}); e == nil {
		t.Fatal("poll changed capacity")
	}
	files, e := z.hostFiles(false)
	if e != nil {
		t.Fatal(e)
	}
	files[wxbridge.HostLimitsFile] = []byte(fullProfile + "MAX_RUNNING=4\n")
	if other, e := readHostSnapshot(t.Context(), files); e == nil {
		other.close()
		t.Fatal("unchecked changed limits")
	}
	tree[wxbridge.HostLimitsFile] = []byte(fullProfile + "RESERVED_PORTS=7768\n")
	if other, e := readHostSnapshot(t.Context(), tree); e == nil {
		other.close()
		t.Fatal("wrong group accepted")
	}
}

func TestHostTaskPolicyResourcePortGroup(t *testing.T) {
	tree := policySeed(t, []string{"task"})
	z, e := readHostSnapshot(t.Context(), tree)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(z.close)
	f := &collectionFlow{t, z}
	portAdmin(f, `{"portGroup":1,"reservedPorts":[7768]}`, true, "port-group")
	f.restart()
	for _, backup := range []bool{false, true} {
		files, e := f.z.hostFiles(backup)
		if e != nil || string(files[wxbridge.HostLimitsFile]) != fullProfile+"RESERVED_PORTS=7768\n" {
			t.Fatalf("lost reservation %v %v", backup, e)
		}
		again, e := readHostSnapshot(t.Context(), files)
		if e != nil {
			t.Fatal(e)
		}
		if again.manager.PortGroup() != 1 {
			t.Error("wrong port group")
		}
		again.close()
	}
}

func TestHostTaskPolicyResourceEmptyGroup(t *testing.T) {
	f := collectionStart(t, true)
	portAdmin(f, `{"portGroup":2,"reservedPorts":[8768,8775]}`, true, "port-group")
	f.restart()
	for _, backup := range []bool{false, true} {
		files, e := f.z.hostFiles(backup)
		if e != nil {
			t.Fatal(e)
		}
		index, e := checkHostFiles(files)
		if e != nil || index.EmptyPortGroup != 2 {
			t.Fatal("empty port group omitted", e)
		}
		again, e := readHostSnapshot(t.Context(), files)
		if e != nil {
			t.Fatal(e)
		}
		if again.manager.PortGroup() != 2 || !bytes.HasSuffix(again.installedLimits(), []byte("RESERVED_PORTS=8768,8775\n")) {
			t.Error("wrong group or ports")
		}
		again.close()
		withRoles, _, e := syncHostRoles(files)
		if e != nil {
			t.Fatal(e)
		}
		again, e = readRoleSnapshot(t.Context(), withRoles, true)
		if e != nil {
			t.Fatal(e)
		}
		again.close()
		for _, group := range []int{-1, 0, 1, 3, 4} {
			index.EmptyPortGroup = group
			files[wxbridge.HostIndexFile] = nativeJSON(index)
			if next, e := readHostSnapshot(t.Context(), files); e == nil {
				next.close()
				t.Fatal("accepted wrong group", group)
			}
		}
	}
}
func TestHostTaskPolicyResourceInterruptedGroup(t *testing.T) {
	f := collectionStart(t, false)
	portAdmin(f, `{"portGroup":3,"reservedPorts":[9768],"occupiedPorts":[9769,9770,9771,9772,9773,9774,9775]}`, false, "port-group")
	if _, e := f.z.hostFiles(false); !errors.Is(e, errHostReplay) {
		t.Fatal("plain export during incomplete migration", e)
	}
	files, e := f.z.hostFiles(true)
	if e != nil {
		t.Fatal(e)
	}
	z, e := readHostSnapshot(t.Context(), files)
	if e != nil {
		t.Fatal(e)
	}
	defer z.close()
	if z.manager.PortGroup() != 3 || z.manager.List()[0].Port != 6768 {
		t.Fatal("incomplete migration lost")
	}
	g := &collectionFlow{t, z}
	portAdmin(g, "", true, "port-group")
	files, e = g.z.hostFiles(false)
	if e != nil {
		t.Fatal(e)
	}
	again, e := readHostSnapshot(t.Context(), files)
	if e != nil {
		t.Fatal(e)
	}
	again.close()
	index, e := checkHostFiles(files)
	if e != nil {
		t.Fatal(e)
	}
	index.EmptyPortGroup = 3
	files[wxbridge.HostIndexFile] = nativeJSON(index)
	if next, e := readHostSnapshot(t.Context(), files); e == nil {
		next.close()
		t.Fatal("overrode active group")
	}
}
