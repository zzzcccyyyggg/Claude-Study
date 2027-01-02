package workspace

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

const testManagerConfig = "opt/workspace-mgr/config.json"

func requireOfflineBadGroup(t *testing.T, root string, args ...string) {
	t.Helper()
	_, err := runOfflineRoot(root, args, unexpectedStatusInput{t}, func() time.Time {
		t.Fatal("invalid manager config reached a handler")
		return time.Time{}
	})
	var step *SetupError
	if !errors.As(err, &step) || *step != (SetupError{3, "端口组", "端口组配置无效"}) {
		t.Fatalf("%v returned %v", args, err)
	}
}

func TestOfflineRootPortGroupSelection(t *testing.T) {
	root := newOfflineTest(t)
	state := offlineTestGet(t, root, testStatePath)
	check := func(want ...int) {
		t.Helper()
		got := readOfflineHost(t, root).Capacity.ReservedPorts
		if got == nil || !slices.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
	offlineTestPut(t, root, testLimits, []byte("RESERVED_PORTS=7771\n"))
	check(7771) // old unindexed copy, live inventory in group 1
	for group := 0; group <= 3; group++ {
		lo := 6768 + group*1000
		config := []byte(fmt.Sprintf("{\"note\":\"PRIVATE_SAMPLE\",\"portGroup\":%d,\"nested\":{\"portGroup\":9}}", group))
		offlineTestPut(t, root, testManagerConfig, config)
		offlineTestPut(t, root, testLimits, []byte(fmt.Sprintf("RESERVED_PORTS=%d,%d\r\nRESERVED_PORTS=%d\n", lo+7, lo, lo)))
		check(lo, lo+7)
		report, err := json.Marshal(readOfflineHost(t, root))
		must(t, err)
		if bytes.Contains(report, []byte("PRIVATE_SAMPLE")) || bytes.Contains(report, []byte("portGroup")) ||
			readOfflineRecord(t, root, "ws07").Port != 7774 || !bytes.Equal(config, offlineTestGet(t, root, testManagerConfig)) {
			t.Fatal("exposed config metadata or migrated a recorded port")
		}
	}
	if !bytes.Equal(offlineTestGet(t, root, testStatePath), state) {
		t.Fatal("state changed")
	}
	offlineTestPut(t, root, testStatePath, nativeInput(t, map[string]map[string]any{}))
	check(9768, 9775) // explicit group 3 with no active rows
	for _, raw := range []string{"{}", "{\"portgroup\":1}", "{\"portGroup\":0}"} {
		offlineTestPut(t, root, testManagerConfig, []byte(raw))
		check()
		offlineTestPut(t, root, testLimits, []byte("RESERVED_PORTS=6768,6775\n"))
		check(6768, 6775)
		offlineTestPut(t, root, testLimits, []byte("RESERVED_PORTS=7768,7775\n"))
	}
	offlineTestPut(t, root, testStatePath, nativeInput(t, retiredSummaryRows()))
	check()
	offlineTestPut(t, root, testManagerConfig, []byte("{\"portGroup\":1}"))
	check(7768, 7775)
	offlineTestRun(t, root, "", 6, "status", "ws02") // no broader access to the retired target
}

func TestOfflineRootPortGroupIndex(t *testing.T) {
	root := newOfflineTest(t)
	offlineTestPut(t, root, testLimits, []byte("RESERVED_PORTS=8768\n"))
	offlineTestPut(t, root, testManagerConfig, []byte("{\"portGroup\":2}"))
	mixed := nativeFixture()
	mixed["ws08"]["port"] = 8769
	offlineTestPut(t, root, testStatePath, nativeInput(t, mixed))
	requireOfflineBadGroup(t, root, "host-status")
	offlineTestPut(t, root, testStatePath, nativeInput(t, nativeFixture()))
	index := []byte("{\"version\":1,\"empty_port_group\":2}")
	offlineTestPut(t, root, "study/host.json", index)
	requireOfflineBadGroup(t, root, "host-status")
	offlineTestPut(t, root, testStatePath, nativeInput(t, map[string]map[string]any{}))
	if !slices.Equal(readOfflineHost(t, root).Capacity.ReservedPorts, []int{8768}) {
		t.Fatal("lost indexed group")
	}
	offlineTestRun(t, root, "", 3, "fw-compat")
	offlineTestPut(t, root, testManagerConfig, []byte("{}"))
	requireOfflineBadGroup(t, root, "host-status")
	if !bytes.Equal(index, offlineTestGet(t, root, "study/host.json")) {
		t.Fatal("index changed")
	}
	must(t, os.Remove(filepath.Join(root, testManagerConfig)))
	if !slices.Equal(readOfflineHost(t, root).Capacity.ReservedPorts, []int{8768}) {
		t.Fatal("lost legacy index fallback")
	}
}

func TestOfflineRootPortGroupPreflight(t *testing.T) {
	root := newOfflineTest(t)
	offlineTestPut(t, root, testManagerConfig, []byte("{\"portGroup\":true}"))
	// Even a locked or damaged copy must first pass CLI argument validation
	// and the manager config check. No body should be consumed before these.
	offlineTestPut(t, root, testStatePath, []byte("not-json"))
	lock := filepath.Join(root, offlineStateDir, offlineLock)
	must(t, os.Mkdir(lock, 0700))
	for _, command := range []string{
		"host-status", "files-list", "status ws01", "wxbridge-status ws02", "compute status ws07",
		"set-contacts ws02", "set-resources ws08", "compute set ws07", "compute stations ws07",
		"set-component ws08 files on", "set-component ws02 wxbridge on", "wxbridge-mode ws02 manual", "fw-compat",
	} {
		requireOfflineBadGroup(t, root, strings.Fields(command)...)
	}
	offlineTestRun(t, root, "", 2, "status", "ws00")
	offlineTestRun(t, root, "", 2, "start", "ws01")
	must(t, os.Remove(lock))
	offlineTestPut(t, root, testManagerConfig, []byte("{}"))
	offlineTestRun(t, root, "", 6, "host-status")
}

func TestOfflineRootPortGroupInput(t *testing.T) {
	root := newOfflineTest(t)
	for _, raw := range [][]byte{
		{}, {0xff}, []byte("[]"), []byte("null"), []byte("{}{}"), []byte("{"),
		[]byte("{\"portGroup\":null}"), []byte("{\"portGroup\":1.0}"),
		[]byte("{\"portGroup\":1e0}"), []byte("{\"portGroup\":-1}"), []byte("{\"portGroup\":4}"),
		[]byte("{\"portGroup\":\"1\"}"), []byte("{\"portGroup\":1,\"port\\u0047roup\":2}"),
		append([]byte("{}"), bytes.Repeat([]byte(" "), ManagedReadLimit-1)...),
	} {
		offlineTestPut(t, root, testManagerConfig, raw)
		requireOfflineBadGroup(t, root, "wxbridge-mode", "ws02", "manual")
	}
	for _, path := range []string{testCommPath + "mode.json", offlineStateDir + "/" + offlineLock} {
		if _, e := os.Lstat(filepath.Join(root, path)); !os.IsNotExist(e) {
			t.Fatal(path, e)
		}
	}
	offlineTestPut(t, root, testManagerConfig, append([]byte("{}"), bytes.Repeat([]byte(" "), ManagedReadLimit-2)...))
	readOfflineHost(t, root)
	offlineTestPut(t, root, testManagerConfig, []byte("{\"portGroup\":1}"))
	offlineTestRun(t, root, "", 0, "wxbridge-mode", "ws02", "manual")
	if !bytes.Contains(offlineTestGet(t, root, testCommPath+"mode.json"), []byte("manual")) {
		t.Fatal("write failed after repair")
	}
}

func TestOfflineRootPortGroupChangesDuringWrite(t *testing.T) {
	for _, next := range []string{"missing", "changed", "bad", "added"} {
		t.Run(next, func(t *testing.T) {
			root := newOfflineTest(t)
			state := offlineTestGet(t, root, testStatePath)
			if next != "added" {
				offlineTestPut(t, root, testManagerConfig, []byte("{\"portGroup\":1}"))
			}
			_, err := runOfflineRoot(root, []string{"set-contacts", "ws02"}, strings.NewReader("{\"contacts\":[{\"name\":\"new\"}]}"), func() time.Time {
				switch next {
				case "missing":
					must(t, os.Remove(filepath.Join(root, testManagerConfig)))
				case "changed":
					offlineTestPut(t, root, testManagerConfig, []byte("{\"portGroup\":2}"))
				case "bad":
					offlineTestPut(t, root, testManagerConfig, []byte("null"))
				case "added":
					offlineTestPut(t, root, testManagerConfig, []byte("{}"))
				}
				return offlineTestClock()
			})
			var step *SetupError
			if !errors.As(err, &step) || step.Code != 3 || step.Step != "端口组" || !bytes.Equal(state, offlineTestGet(t, root, testStatePath)) {
				t.Fatal("changed selection reached roster write", err)
			}
			for _, path := range []string{testCommPath, offlineStateDir + "/" + offlineLock} {
				if _, e := os.Lstat(filepath.Join(root, path)); !os.IsNotExist(e) {
					t.Fatal(path, e)
				}
			}
		})
	}
}

func TestOfflineRootPortGroupLinks(t *testing.T) {
	for _, path := range []string{"opt", "opt/workspace-mgr", testManagerConfig} {
		t.Run(path, func(t *testing.T) {
			root := newOfflineTest(t)
			local := filepath.Join(root, path)
			// An invalid path component must not be treated as missing.
			if path == testManagerConfig {
				must(t, os.MkdirAll(local, 0700))
			} else {
				offlineTestPut(t, root, path, []byte("{}"))
			}
			requireOfflineBadGroup(t, root, "files-list")
		})
	}
	t.Run("hard-link", func(t *testing.T) {
		root := newOfflineTest(t)
		second := filepath.Join(t.TempDir(), "second")
		offlineTestPut(t, root, testManagerConfig, []byte("{}"))
		if err := os.Link(filepath.Join(root, testManagerConfig), second); err != nil {
			t.Skipf("hard links unavailable: %v", err)
		}
		requireOfflineBadGroup(t, root, "host-status")
		requireOfflineBadGroup(t, root, "wxbridge-mode", "ws02", "auto")
		must(t, os.Remove(second))
		readOfflineHost(t, root)
	})
	t.Run("symlinks", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("portable symlink case runs on Unix")
		}
		other := bridgeHomeDir(t)
		offlineTestPut(t, other, testManagerConfig, []byte("{\"portGroup\":1}"))
		for _, path := range []string{"opt", "opt/workspace-mgr", testManagerConfig} {
			root := newOfflineTest(t)
			local := filepath.Join(root, path)
			must(t, os.MkdirAll(filepath.Dir(local), 0700))
			must(t, os.Symlink(filepath.Join(other, path), local))
			requireOfflineBadGroup(t, root, "host-status")
			requireOfflineBadGroup(t, root, "fw-compat")
		}
	})
}
