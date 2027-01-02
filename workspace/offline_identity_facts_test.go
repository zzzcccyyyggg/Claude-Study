package workspace

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestOfflineRootRecordStatusFacts(t *testing.T) {
	root := newOfflineTest(t)
	state := offlineTestGet(t, root, testStatePath)
	offlineTestPut(t, root, "study/host.json", []byte("index"))
	offlineTestPut(t, root, "study/session.bin", []byte("history"))
	// A saved workspace region and an unrelated ID file do not identify
	// shared host facts. The response must remain unchanged.
	offlineTestPut(t, root, "etc/machine-id", bytes.Repeat([]byte("a"), 32))
	if readOfflineRecord(t, root, "ws07").Identity != nil {
		t.Fatal("unexpected host identity without a sample")
	}
	const hostname = "proc/sys/kernel/hostname"
	offlineTestPut(t, root, hostname, nil)
	if got := readOfflineRecord(t, root, "ws07").Identity; got == nil || got.Facts != (offlineIdentityFacts{}) {
		t.Fatal("empty sample should yield unknown facts")
	}
	for path, body := range map[string]string{
		hostname:                    "  demo-node \r\nignore",
		"proc/sys/kernel/osrelease": "demo-kernel\rignore",
		"etc/os-release":            "NAME=ignored\nPRETTY_NAME=\"  测试OS  \"\nPRETTY_NAME=ignore",
		"proc/cpuinfo":              "processor : 0\nmodel name : Test CPU: A\nprocessor : 5\nmodel name : ignore",
		"proc/meminfo":              "MemTotal:\t8388609 kB\n",
		"etc/timezone":              "\u2003Etc/GMT+1 \n",
	} {
		offlineTestPut(t, root, path, []byte(body))
	}
	const expected = `{"facts":{"hostname":"demo-node","kernel":"demo-kernel","os":"测试OS","cpuModel":"Test CPU: A","hostCpus":2,"hostMemoryMB":8192,"hostTimezone":"Etc/GMT+1"}}`
	for _, id := range []string{"ws07", "ws02", "ws08"} {
		v := readOfflineRecord(t, root, id)
		raw, e := json.Marshal(v.Identity)
		must(t, e)
		if string(raw) != expected {
			t.Fatalf("%s shared facts %s", id, raw)
		}
		if id == "ws07" && (v.CPUs != 3 || v.MemoryMB != 4096 || v.MemoryNow != nil) {
			t.Fatal("host facts replaced workspace quota")
		}
	}
	if !bytes.Equal(offlineTestGet(t, root, testStatePath), state) || string(offlineTestGet(t, root, "study/host.json")) != "index" || string(offlineTestGet(t, root, "study/session.bin")) != "history" {
		t.Fatal("status changed the source")
	}
	if _, err := os.Lstat(filepath.Join(root, offlineStateDir, offlineLock)); !os.IsNotExist(err) {
		t.Fatal("read created a lock")
	}
}

func TestOfflineRootRecordStatusFactsParsing(t *testing.T) {
	root := newOfflineTest(t)
	read := func() offlineIdentityFacts {
		t.Helper()
		got := readOfflineRecord(t, root, "ws07").Identity
		if got == nil {
			t.Fatal("lost readable samples")
		}
		return got.Facts
	}
	put := func(name, text string) { t.Helper(); offlineTestPut(t, root, name, []byte(text)) }
	put("proc/sys/kernel/hostname", "\r\nsecond")
	put("proc/sys/kernel/osrelease", "internal\tcontrol")
	put("etc/timezone", strings.Repeat("界", 121))
	put("etc/os-release", "PRETTY_NAME=\"\"\nPRETTY_NAME=ignored")
	put("proc/cpuinfo", "processor : 0\nprocessor : 0\nmodel name\nmodel name: ignored")
	put("proc/meminfo", " MemTotal: 1 kB\nMemTotal:123 kB\nMemTotal: 42 KB\nMemTotal: 10 kB \nMemTotal: 1234567890123 kB\n")
	if read() != (offlineIdentityFacts{}) {
		t.Fatal("malformed facts were accepted or a second display row was used")
	}
	put("proc/sys/kernel/hostname", "\x1f"+strings.Repeat("界", 120)+"\u2028ignore")
	put("proc/sys/kernel/osrelease", "v1\x7f")
	put("etc/timezone", "bad\x00entry")
	put("etc/os-release", " PRETTY_NAME=no\nPRETTY_NAME=\"prefix-\xe2\x82")
	put("proc/cpuinfo", "processor : -2\nmodel name\t: present\n")
	put("proc/meminfo", "MemTotal: 1024 MiB\rMemTotal:\u2003１２３４ kB\rMemTotal: 10240 kB")
	f := read()
	if f.Hostname == nil || *f.Hostname != strings.Repeat("界", 120) || f.Kernel != nil || f.HostTimezone != nil || f.OS == nil || *f.OS != "prefix-�" ||
		f.CPUModel == nil || *f.CPUModel != "present" || f.HostCPUs != nil || f.HostMemoryMB == nil || *f.HostMemoryMB != 1 {
		t.Fatal("first row, UTF-8 replacement or strict unit parsing")
	}
	for _, tc := range []struct {
		number string
		want   int
	}{{"0", 0}, {"1023", 0}, {"000000001024", 1}, {"999999999999", 976562499}} {
		put("proc/meminfo", "MemTotal: "+tc.number+" kB\n")
		if got := read().HostMemoryMB; got == nil || *got != tc.want {
			t.Fatalf("unexpected memory total for %s", tc.number)
		}
	}
}

func TestOfflineRootRecordStatusFactsReadLimit(t *testing.T) {
	root := newOfflineTest(t)
	offlineTestPut(t, root, "proc/cpuinfo", []byte("processor: 1\nmodel name : malformed-\xff\n"))
	if got := readOfflineRecord(t, root, "ws07").Identity.Facts; got.HostCPUs != nil || got.CPUModel == nil || *got.CPUModel != "malformed-\ufffd" {
		t.Fatal("invalid processor inventory should supply a display name only")
	}
	const begin = "processor: 1\nmodel name : prefix\n"
	cpu := begin + strings.Repeat(" ", ManagedReadLimit-len(begin))
	offlineTestPut(t, root, "proc/cpuinfo", []byte(cpu))
	if count := readOfflineRecord(t, root, "ws07").Identity.Facts.HostCPUs; count == nil || *count != 1 {
		t.Fatal("complete processor sample at the limit")
	}
	offlineTestPut(t, root, "proc/cpuinfo", []byte(cpu+"\nprocessor: 2\n"))
	offlineTestPut(t, root, "proc/meminfo", []byte(strings.Repeat(" ", ManagedReadLimit)+"\nMemTotal: 1024 kB\n"))
	const release = "PRETTY_NAME=\"123"
	offlineTestPut(t, root, "etc/os-release", []byte(strings.Repeat(" ", ManagedReadLimit-len(release)-3)+"\n"+release+"\xe2\x82\xac\"\n"))
	f := readOfflineRecord(t, root, "ws07").Identity.Facts
	if f.HostCPUs != nil || f.CPUModel == nil || *f.CPUModel != "prefix" || f.HostMemoryMB != nil || f.OS == nil || *f.OS != "123�" {
		t.Fatal("prefix semantics or partial CPU inventory")
	}
}

func TestOfflineRootRecordStatusFactsLinks(t *testing.T) {
	t.Run("hard-link", func(t *testing.T) {
		root := newOfflineTest(t)
		offlineTestPut(t, root, "etc/timezone", []byte("UTC\n"))
		other := filepath.Join(t.TempDir(), "sample")
		if err := os.Link(filepath.Join(root, "etc/timezone"), other); err != nil {
			t.Skipf("hard links unavailable: %v", err)
		}
		if readOfflineRecord(t, root, "ws07").Identity != nil {
			t.Fatal("used a shared file")
		}
		offlineTestPut(t, root, "proc/meminfo", []byte("MemTotal: 1024 kB\n"))
		f := readOfflineRecord(t, root, "ws07").Identity.Facts
		if f.HostTimezone != nil || f.HostMemoryMB == nil || *f.HostMemoryMB != 1 {
			t.Fatal("one shared file obscured another sample")
		}
		must(t, os.Remove(other))
		if zone := readOfflineRecord(t, root, "ws07").Identity.Facts.HostTimezone; zone == nil || *zone != "UTC" {
			t.Fatal("did not recover after removing a hard link")
		}
	})
	t.Run("symbolic-links", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("Unix symlink fixture")
		}
		root, other := newOfflineTest(t), bridgeHomeDir(t)
		offlineTestPut(t, other, "kernel/hostname", []byte("outside"))
		offlineTestPut(t, root, "etc/other", []byte("PRETTY_NAME=inside"))
		must(t, os.MkdirAll(filepath.Join(root, "proc/sys"), 0700))
		must(t, os.Symlink(filepath.Join(other, "kernel"), filepath.Join(root, "proc/sys/kernel")))
		must(t, os.Symlink("other", filepath.Join(root, "etc/os-release")))
		must(t, os.Symlink(filepath.Join(other, "kernel/hostname"), filepath.Join(root, "etc/timezone")))
		if readOfflineRecord(t, root, "ws07").Identity != nil {
			t.Fatal("followed a directory or leaf link")
		}
		must(t, os.Remove(filepath.Join(root, "proc/sys/kernel")))
		offlineTestPut(t, root, "proc/sys/kernel/hostname", []byte("recovered\n"))
		f := readOfflineRecord(t, root, "ws07").Identity.Facts
		if f.Hostname == nil || *f.Hostname != "recovered" || f.OS != nil || f.HostTimezone != nil {
			t.Fatal("link isolation or recovery failed")
		}
	})
}
