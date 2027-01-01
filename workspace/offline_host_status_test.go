package workspace

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
	"time"
)

func readOfflineHost(t *testing.T, root string) offlineHostView {
	t.Helper()
	out, err := runOfflineRoot(root, []string{"host-status"}, unexpectedStatusInput{t}, func() time.Time {
		t.Fatal("host-status consulted the clock")
		return time.Time{}
	})
	must(t, err)
	return out.(offlineHostView)
}

func checkOfflineHost(t *testing.T, root, expected string) {
	t.Helper()
	raw, err := json.Marshal(readOfflineHost(t, root))
	must(t, err)
	var got, want any
	must(t, json.Unmarshal(raw, &got))
	must(t, json.Unmarshal([]byte(expected), &want))
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %s, want %s", raw, expected)
	}
}

func TestOfflineRootHostStatusRecordProjection(t *testing.T) {
	root := newOfflineTest(t)
	rows := nativeFixture()
	add := func(id, state string, port, memory int) {
		row := map[string]any{"state": state, "port": port, "createdAt": nativeEpoch, "updatedAt": nativeEpoch}
		if memory != 0 {
			row["memoryMB"] = memory
		}
		rows[id] = row
	}
	add("ws01", "starting", 7768, 0)
	add("ws03", "stopping", 7770, 4097)
	add("ws04", "failed", 7771, 5000)
	add("ws05", "destroying", 7772, 6000)
	add("ws06", "destroyed", 6768, 7000)
	raw := nativeInput(t, rows)
	offlineTestPut(t, root, testStatePath, raw)
	const limits = "MAX_RUNNING=99\r\nMAX_SHARED=0\nHOST_RESERVE_MB=1024\nRESERVED_PORTS=7775,7770\n" +
		"RESERVED_PORTS=7770,7773\r\nCOMM=group\nCOMPUTE=native,task,script\nCOMPUTE_STATIONS=2\n"
	offlineTestPut(t, root, testLimits, []byte(limits))
	offlineTestPut(t, root, "proc/cpuinfo", []byte("processor : 2\nprocessor : 7\n"))
	offlineTestPut(t, root, "proc/meminfo", []byte("MemTotal: 16777216 kB\nMemAvailable: 1048577 kB\n"))
	offlineTestPut(t, root, "study/host.json", []byte("index"))
	offlineTestPut(t, root, "study/session.bin", []byte("history"))
	lock := filepath.Join(root, offlineStateDir, offlineLock)
	must(t, os.Mkdir(lock, 0700))
	// 3072 (starting, legacy) + 4097 (stopping) + 4096 (running).
	// Neither the running comm zone nor the stopped workspace counts.
	checkOfflineHost(t, root, `{
		"scope":"offline-record-only",
		"capacity":{"memAvailableMB":1024,"maxRunning":99,"maxShared":0,"reservedPorts":[7770,7773,7775],
			"cpuCores":2,"memTotalMB":16384,"memReserveMB":1024,"memAllocatableMB":15360,
			"memCommittedMB":11265,"defaultCpus":2,"defaultMemoryMB":3072,"minMemoryMB":1024},
		"features":{"comm":true,"private":false,"group":true,"valid":true,
			"compute":{"enabled":true,"tiers":["task","script","native"],"valid":true,"stations":2}}
	}`)
	if _, err := os.Lstat(lock); err != nil || !bytes.Equal(offlineTestGet(t, root, testStatePath), raw) ||
		string(offlineTestGet(t, root, testLimits)) != limits || string(offlineTestGet(t, root, "study/host.json")) != "index" ||
		string(offlineTestGet(t, root, "study/session.bin")) != "history" {
		t.Fatal("host-status changed the inventory, lock or backup")
	}
}

func TestOfflineRootHostStatusMissingZeroInvalid(t *testing.T) {
	root := bridgeHomeDir(t)
	offlineTestRun(t, root, "", 3, "host-status")
	offlineTestPut(t, root, testStatePath, nativeInput(t, map[string]map[string]any{}))
	checkOfflineHost(t, root, `{
		"scope":"offline-record-only",
		"capacity":{"memAvailableMB":null,"maxRunning":null,"maxShared":1,"reservedPorts":[],
			"cpuCores":null,"memTotalMB":null,"memReserveMB":768,"memAllocatableMB":null,
			"memCommittedMB":0,"defaultCpus":2,"defaultMemoryMB":3072,"minMemoryMB":1024},
		"features":{"comm":true,"private":true,"group":true,"valid":true,
			"compute":{"enabled":false,"tiers":[],"valid":true,"stations":3}}
	}`)
	offlineTestPut(t, root, "proc/cpuinfo", []byte("processor: 0\nprocessor: 0\n"))
	offlineTestPut(t, root, "proc/meminfo", []byte("MemTotal: 0 kB\nMemAvailable: 0 kB\n"))
	offlineTestPut(t, root, testLimits, []byte("MAX_RUNNING=0\nMAX_SHARED=0\nHOST_RESERVE_MB=0\nRESERVED_PORTS=\n"))
	c := readOfflineHost(t, root).Capacity
	for _, ptr := range []*int{c.MemAvailableMB, c.MaxRunning, c.MaxShared, c.MemTotalMB,
		c.MemReserveMB, c.MemAllocatableMB, c.MemCommittedMB} {
		if ptr == nil || *ptr != 0 {
			t.Fatal("lost explicit zero", c)
		}
	}
	if c.CPUCores != nil {
		t.Fatal("duplicate processor sample should be unknown")
	}
	offlineTestPut(t, root, testLimits, []byte("MAX_RUNNING=100\nMAX_SHARED=2\r\nHOST_RESERVE_MB=2\r\n"+
		"RESERVED_PORTS=6770,7770\nCOMM=private\nCOMM=group\nCOMPUTE=native\nCOMPUTE_STATIONS=0\n"))
	view := readOfflineHost(t, root)
	c = view.Capacity
	if c.MaxRunning != nil || c.MaxShared != nil || c.MemReserveMB != nil || c.MemAllocatableMB != nil ||
		len(c.ReservedPorts) != 0 || view.Features.Valid || view.Features.Comm || view.Features.Compute.Valid ||
		view.Features.Compute.Enabled || view.Features.Compute.Stations != 1 {
		t.Fatal("invalid fields appeared usable", view)
	}
}

func TestOfflineRootHostStatusEmptyAndMixedGroups(t *testing.T) {
	root := newOfflineTest(t)
	rows := nativeFixture()
	rows["ws08"]["port"] = 6768
	offlineTestPut(t, root, testStatePath, nativeInput(t, rows))
	offlineTestPut(t, root, testLimits, []byte("RESERVED_PORTS=7771\n"))
	offlineTestRun(t, root, "", 3, "host-status")
	rows["ws08"]["state"] = "destroyed"
	delete(rows, "ws02")
	delete(rows, "ws07")
	offlineTestPut(t, root, testStatePath, nativeInput(t, rows))
	if got := readOfflineHost(t, root).Capacity.ReservedPorts; len(got) != 0 {
		t.Fatal("inferred a nonzero group from a reservation alone", got)
	}
	for _, bad := range []string{
		`{"version":1,"empty_port_group":4}`, `{"version":1,"empty_port_group":null}`,
		`{"version":1,"empty_port_group":1,"empty_port_group":0}`, `{"version":2,"empty_port_group":1}`,
	} {
		offlineTestPut(t, root, "study/host.json", []byte(bad))
		offlineTestRun(t, root, "", 3, "host-status")
	}
	offlineTestPut(t, root, "study/host.json", []byte(`{"version":1,"empty_port_group":1}`))
	if got := readOfflineHost(t, root).Capacity.ReservedPorts; !reflect.DeepEqual(got, []int{7771}) {
		t.Fatal("lost group of the empty inventory", got)
	}
}

func TestOfflineRootHostStatusRefusesUnsafeInput(t *testing.T) {
	root := newOfflineTest(t)
	state := offlineTestGet(t, root, testStatePath)
	offlineTestRun(t, root, "", 2, "host-status", "ws01")
	offlineTestPut(t, root, testStatePath, []byte(`{"version":1,`))
	offlineTestRun(t, root, "", 6, "host-status")
	offlineTestPut(t, root, testStatePath, state)
	for _, bad := range [][]byte{{0xff}, bytes.Repeat([]byte(" "), ManagedReadLimit+1)} {
		offlineTestPut(t, root, testLimits, bad)
		offlineTestRun(t, root, "", 3, "host-status")
	}
	offlineTestPut(t, root, testLimits, []byte("MAX_RUNNING=9\n"))
	if n := readOfflineHost(t, root).Capacity.MaxRunning; n == nil || *n != 9 {
		t.Fatal("could not recover from repaired inputs")
	}
	t.Run("hard-link", func(t *testing.T) {
		second := filepath.Join(t.TempDir(), "other")
		if err := os.Link(filepath.Join(root, testLimits), second); err != nil {
			t.Skipf("hard links unavailable: %v", err)
		}
		offlineTestRun(t, root, "", 3, "host-status")
		must(t, os.Remove(second))
		offlineTestPut(t, root, "proc/meminfo", []byte("MemTotal: 4096 kB\n"))
		must(t, os.Link(filepath.Join(root, "proc/meminfo"), second))
		if readOfflineHost(t, root).Capacity.MemTotalMB != nil {
			t.Fatal("read multiply linked sample")
		}
		must(t, os.Remove(second))
		if n := readOfflineHost(t, root).Capacity.MemTotalMB; n == nil || *n != 4 {
			t.Fatal("sample stayed unavailable")
		}
	})
	t.Run("linked-proc", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("portable symlink case runs on Unix")
		}
		root, other := newOfflineTest(t), bridgeHomeDir(t)
		offlineTestPut(t, other, "proc/meminfo", []byte("MemTotal: 8192 kB\n"))
		offlineTestPut(t, other, "proc/cpuinfo", []byte("processor: 0\n"))
		must(t, os.Symlink(filepath.Join(other, "proc"), filepath.Join(root, "proc")))
		c := readOfflineHost(t, root).Capacity
		if c.MemTotalMB != nil || c.CPUCores != nil {
			t.Fatal("used samples from another copy")
		}
	})
}
