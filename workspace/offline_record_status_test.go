package workspace

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

func readOfflineRecord(t *testing.T, root, id string) offlineRecordView {
	t.Helper()
	result, err := runOfflineRoot(root, []string{"status", id}, unexpectedStatusInput{t}, func() time.Time {
		t.Fatal("status queried the host clock")
		return time.Time{}
	})
	must(t, err)
	return result.(offlineRecordView)
}

func checkOfflineRecord(t *testing.T, root, id, expected string) {
	t.Helper()
	data, err := json.Marshal(readOfflineRecord(t, root, id))
	must(t, err)
	var got, want any
	must(t, json.Unmarshal(data, &got))
	must(t, json.Unmarshal([]byte(expected), &want))
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s: got %s, want %s", id, data, expected)
	}
}

func TestOfflineRootRecordStatusNoLiveFields(t *testing.T) {
	root := newOfflineTest(t)
	offlineTestPut(t, root, testLimits, []byte{0xff})
	offlineTestPut(t, root, "study/host.json", []byte("index"))
	offlineTestPut(t, root, "study/session.bin", []byte("history"))
	before := offlineTestGet(t, root, testStatePath)
	checkOfflineRecord(t, root, "ws07", `{
		"scope":"offline-record-only","id":"ws07","state":"running","port":7774,"failedStep":null,
		"cpus":3,"memoryMB":4096,"memoryNow":null,"rdpPort":33896,"novncPort":35896,
		"setupVersion":2,"setupMissing":["codex","deepseek"],"link":null,"xfer":null,
		"components":{"desktop":false,"rdp":true,"files":true}
	}`)
	checkOfflineRecord(t, root, "ws02", `{
		"scope":"offline-record-only","id":"ws02","state":"running","port":7769,"failedStep":null,
		"cpus":2,"memoryMB":3072,"memoryNow":null,"rdpPort":33891,"novncPort":35891,
		"setupVersion":0,"setupMissing":[],"link":{"enabled":true,"paired":true},
		"xfer":{"enabled":true,"keyed":true},"components":{"desktop":true,"rdp":true,"files":true,"wxbridge":true}
	}`)
	offlineTestRun(t, root, "", 7, "status", "ws01")
	for _, args := range [][]string{{"status"}, {"status", "ws02", "ws07"}, {"status", "../ws01"}} {
		offlineTestRun(t, root, "", 2, args...)
	}
	if !bytes.Equal(before, offlineTestGet(t, root, testStatePath)) ||
		string(offlineTestGet(t, root, "study/host.json")) != "index" ||
		string(offlineTestGet(t, root, "study/session.bin")) != "history" {
		t.Fatal("modified the source")
	}
	for _, name := range []string{"sys", offlineStateDir + "/" + offlineLock} {
		if _, err := os.Lstat(filepath.Join(root, name)); !os.IsNotExist(err) {
			t.Fatal("unexpected path after status", name, err)
		}
	}
}

func putOfflineMemory(t *testing.T, root, id string) {
	t.Helper()
	base := "sys/fs/cgroup/" + id + ".slice/"
	offlineTestPut(t, root, base+"memory.current", []byte("5242881"+strings.Repeat(" ", 57)+"ignored"))
	offlineTestPut(t, root, base+"memory.high", []byte("max\n"))
	offlineTestPut(t, root, base+"memory.pressure", []byte("some\nfull avg10=0.00 avg60=1.25 avg300=8.09 total=3\n"+strings.Repeat("x", 512)))
}

func TestOfflineRootRecordStatusSampleIsolation(t *testing.T) {
	root := newOfflineTest(t)
	putOfflineMemory(t, root, "ws07")
	putOfflineMemory(t, root, "ws08")
	if got := readOfflineRecord(t, root, "ws07").MemoryNow; got == nil || got.UsedMB != 5 ||
		got.HighMB != nil || got.FullAvg60 != 1.25 || got.FullAvg300 != 8.09 {
		t.Fatal(got)
	}
	for _, id := range []string{"ws02", "ws08"} {
		if readOfflineRecord(t, root, id).MemoryNow != nil {
			t.Fatal("another or stopped workspace inherited a sample", id)
		}
	}
	const base = "sys/fs/cgroup/ws07.slice/"
	offlineTestPut(t, root, base+"memory.high", []byte("3145727"))
	if got := readOfflineRecord(t, root, "ws07").MemoryNow; got == nil || got.HighMB == nil || *got.HighMB != 2 {
		t.Fatal(got)
	}
	for _, pressure := range []string{"full avg10=0.00 avg60=101.00 avg300=8.09 ",
		strings.Repeat(" ", 511) + "\nfull avg10=0.00 avg60=1.00 avg300=2.00 "} {
		offlineTestPut(t, root, base+"memory.pressure", []byte(pressure))
		if readOfflineRecord(t, root, "ws07").MemoryNow != nil {
			t.Fatal("accepted an invalid or out-of-bounds pressure reading")
		}
	}
	// A complete-file read must not acquire prefix semantics.
	offlineTestPut(t, root, testStatePath, append(offlineTestGet(t, root, testStatePath), bytes.Repeat([]byte(" "), 512<<10)...))
	offlineTestRun(t, root, "", 6, "status", "ws07")
}

func TestOfflineRootRecordStatusRetainsSavedFailure(t *testing.T) {
	root := newOfflineTest(t)
	putOfflineMemory(t, root, "ws08")
	for _, state := range []string{"failed", "destroying", "destroyed"} {
		rows := nativeFixture()
		rows["ws08"]["state"] = state
		if state == "failed" {
			rows["ws08"]["failedStep"] = "环境安装"
		}
		offlineTestPut(t, root, testStatePath, nativeInput(t, rows))
		got := readOfflineRecord(t, root, "ws08")
		if got.State != state || got.MemoryNow != nil || (got.FailedStep != nil) != (state == "failed") ||
			got.FailedStep != nil && *got.FailedStep != "环境安装" {
			t.Fatal(got)
		}
	}
}

func TestOfflineRootRecordStatusAfterResize(t *testing.T) {
	root := newOfflineResize(t)
	before := readOfflineRecord(t, root, "ws07")
	if before.State != "stopped" || before.CPUs != 3 || before.MemoryMB != 4096 {
		t.Fatal(before)
	}
	offlineTestRun(t, root, testQuotaRequest, 0, "set-resources", "ws07")
	written := offlineTestGet(t, root, testStatePath)
	after := readOfflineRecord(t, root, "ws07")
	before.CPUs, before.MemoryMB = 4, 6144
	if !reflect.DeepEqual(before, after) || !bytes.Equal(written, offlineTestGet(t, root, testStatePath)) {
		t.Fatal("status missed the updated quota or changed the saved record", after)
	}
}

func TestOfflineRootRecordStatusBlocksLinkedSamples(t *testing.T) {
	t.Run("hard-link", func(t *testing.T) {
		root := newOfflineTest(t)
		putOfflineMemory(t, root, "ws07")
		other := filepath.Join(t.TempDir(), "sample")
		if err := os.Link(filepath.Join(root, "sys/fs/cgroup/ws07.slice/memory.high"), other); err != nil {
			t.Skipf("hard links unavailable: %v", err)
		}
		if readOfflineRecord(t, root, "ws07").MemoryNow != nil {
			t.Fatal("used a linked memory limit")
		}
		must(t, os.Remove(other))
		if readOfflineRecord(t, root, "ws07").MemoryNow == nil {
			t.Fatal("did not recover after removing the extra link")
		}
	})
	t.Run("linked-tree", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("portable symlink case runs on Unix")
		}
		root, other := newOfflineTest(t), bridgeHomeDir(t)
		putOfflineMemory(t, other, "ws07")
		must(t, os.Symlink(filepath.Join(other, "sys"), filepath.Join(root, "sys")))
		if readOfflineRecord(t, root, "ws07").MemoryNow != nil {
			t.Fatal("read memory from another copy")
		}
	})
}
