package workspace

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

const (
	testAgentConf  = offlineAgentSetup + "/agents.conf"
	testAgentHome  = "home/sample7/"
	testAgentNPM   = testAgentHome + ".npm-global/"
	testAgentCache = testAgentHome + ".config/workspace/agent-versions.json"
	testAgentEntry = "codex|@scope/tool|ignored|tool|unused"
)

func checkOfflineAgentReport(t *testing.T, root, id, expected string, broken ...string) {
	t.Helper()
	status := readOfflineRecord(t, root, id)
	if status.offlineAgentReport == nil {
		t.Fatal("missing agent report")
	}
	got, err := json.Marshal(status.Agents)
	must(t, err)
	var agents, want any
	must(t, json.Unmarshal(got, &agents))
	must(t, json.Unmarshal([]byte(expected), &want))
	if !reflect.DeepEqual(agents, want) || !reflect.DeepEqual(status.AgentsBroken, append([]string{}, broken...)) {
		t.Fatalf("agents=%s broken=%v, want %s broken=%v", got, status.AgentsBroken, expected, broken)
	}
}

func TestOfflineRootRecordStatusConfiguredAgents(t *testing.T) {
	root := newOfflineTest(t)
	putOfflineMemory(t, root, "ws07")
	offlineTestPut(t, root, "study/host.json", []byte("index"))
	offlineTestPut(t, root, "study/session.bin", []byte("history"))
	baseline := readOfflineRecord(t, root, "ws07")
	state := offlineTestGet(t, root, testStatePath)
	conf := strings.Join([]string{
		"# any command/check field is inert",
		"antigravity|native:antigravity|ignored|agy|unused",
		"deepseek|@scope/special|v|special|unused",
		"grok|missing|v|missing|unused",
		"claude|cli|v|claude|unused",
		"codex|@bad/pkg/dir|v|x|unused", "codex|tool|v|../bad|unused",
		testAgentEntry, "codex|other|v|other|unused", "unlisted|x|v|x|unused",
	}, "\r\n")
	offlineTestPut(t, root, testAgentConf, []byte(conf))
	writeAgentFixture(t, root, testAgentNPM+"bin/tool", []byte("x"), 0755)
	writeAgentFixture(t, root, testAgentNPM+"bin/claude", make([]byte, 4095), 0755)
	offlineTestPut(t, root, testAgentNPM+"lib/node_modules/@scope/tool/package.json", []byte(`{"version":"1.2.3-alpha+5","extra":"unused"}`))
	offlineTestPut(t, root, testAgentNPM+"lib/node_modules/cli/package.json", []byte(`{"version":"2.3.4"}`))
	offlineTestPut(t, root, testAgentNPM+"lib/node_modules/@scope/.special-Ab3dEf78/marker", []byte("pending"))
	offlineTestPut(t, root, testAgentCache, []byte(`{"checkedAt":123,"latest":{"codex":"1.2.4","grok":"1.0.0","claude":false,"deepseek":"9.9.9","antigravity":"invalid","unknown":"1.2.3"}}`))
	want := `[
		{"id":"codex","state":"ok","version":"1.2.3-alpha+5","checkedAt":123,"latest":"1.2.4"},
		{"id":"claude","state":"broken","version":"2.3.4","checkedAt":123},
		{"id":"grok","state":"absent","version":null,"checkedAt":123,"latest":"1.0.0"},
		{"id":"deepseek","state":"broken","version":null,"checkedAt":123,"latest":"9.9.9"},
		{"id":"antigravity","state":"absent","version":null,"checkedAt":123}
	]`
	for range 2 {
		checkOfflineAgentReport(t, root, "ws07", want, "claude", "deepseek")
	}
	got := readOfflineRecord(t, root, "ws07")
	data, err := json.Marshal(got)
	must(t, err)
	for _, s := range []string{"sample7", "@scope", "unused", "untrusted", "node_modules", "invalid", "unknown"} {
		if bytes.Contains(data, []byte(s)) {
			t.Fatalf("unexpected private field %q in %s", s, data)
		}
	}
	got.offlineAgentReport = nil
	if !reflect.DeepEqual(got, baseline) || !bytes.Equal(offlineTestGet(t, root, testStatePath), state) ||
		string(offlineTestGet(t, root, testAgentConf)) != conf ||
		string(offlineTestGet(t, root, "study/host.json")) != "index" ||
		string(offlineTestGet(t, root, "study/session.bin")) != "history" {
		t.Fatal("the read changed the record, memory sample or index")
	}
	if _, err := os.Lstat(filepath.Join(root, offlineStateDir, offlineLock)); !os.IsNotExist(err) {
		t.Fatal("status created a lock")
	}
	// The four-slot maintenance API remains unchanged, including its allowlist.
	snapshot, err := InspectAgentTree(AgentTreeRequest{Root: root, Home: "home/sample7", Config: conf, SetupVersion: 2})
	must(t, err)
	if len(snapshot.Agents) != 4 || snapshot.Agents[3].ID != "antigravity" || agentIndex("deepseek") != -1 {
		t.Fatalf("unexpected maintenance slots: %+v", snapshot)
	}
}

func TestOfflineRootRecordStatusAgentScope(t *testing.T) {
	root := newOfflineTest(t)
	for _, data := range [][]byte{nil, {0xff}, bytes.Repeat([]byte("a"), 64<<10+1)} {
		if data != nil {
			offlineTestPut(t, root, testAgentConf, data)
		}
		result, err := json.Marshal(readOfflineRecord(t, root, "ws07"))
		must(t, err)
		if bytes.Contains(result, []byte(`"agents`)) {
			t.Fatalf("without a safe config: %s", result)
		}
	}
	offlineTestPut(t, root, testAgentConf, []byte(testAgentEntry))
	// Only the validated user is trusted, never state.home or another ID.
	for _, name := range []string{"home/ws07", "home/untrusted", "untrusted", "home/ws02", "home/ws08"} {
		writeAgentFixture(t, root, name+"/.npm-global/bin/tool", []byte("x"), 0755)
	}
	checkOfflineAgentReport(t, root, "ws07", "[]")
	checkOfflineAgentReport(t, root, "ws08", "[]")
	must(t, os.MkdirAll(filepath.Join(root, "home", "sample7"), 0700))
	checkOfflineAgentReport(t, root, "ws07", `[{"id":"codex","state":"absent","version":null}]`)
	for _, conf := range []string{"", "# comment", "unknown|tool|v|tool|check", "antigravity|tool|v|tool|check", "codex|tool|v|tool"} {
		offlineTestPut(t, root, testAgentConf, []byte(conf))
		checkOfflineAgentReport(t, root, "ws07", "[]")
	}
	offlineTestPut(t, root, testAgentConf, []byte(testAgentEntry))
	for _, state := range []string{"stopped", "failed", "destroying", "destroyed"} {
		rows := nativeFixture()
		rows["ws08"]["setupVersion"] = 1
		rows["ws08"]["state"] = state
		rows["ws02"]["setupVersion"] = 1
		offlineTestPut(t, root, testStatePath, nativeInput(t, rows))
		checkOfflineAgentReport(t, root, "ws02", "[]")
		want := `[{"id":"codex","state":"ok","version":null}]`
		if state == "destroyed" {
			want = "[]"
		}
		checkOfflineAgentReport(t, root, "ws08", want)
	}
}

func TestOfflineRootRecordStatusAgentFileChanges(t *testing.T) {
	root := newOfflineTest(t)
	offlineTestPut(t, root, testAgentConf, []byte(testAgentEntry+"\nclaude|cli||claude|\n"))
	// Neither a retired directory in the wrong parent nor a regular file in
	// the right one proves an interrupted upgrade.
	modules := testAgentNPM + "lib/node_modules/"
	for _, leaf := range []string{".tool-a1B2c3D4/item", "@scope/.tool-a1B2c3D4", "@scope/.tool-a1B2c3D-/item", "@scope/.tool-a1B2c3D/item"} {
		offlineTestPut(t, root, modules+leaf, []byte("x"))
	}
	writeAgentFixture(t, root, testAgentNPM+"bin/claude", make([]byte, 4096), 0755)
	checkOfflineAgentReport(t, root, "ws07", `[{"id":"codex","state":"absent","version":null},{"id":"claude","state":"ok","version":null}]`)
	offlineTestPut(t, root, modules+"@scope/.tool-A1234bCD/item", []byte("x"))
	broken := `[{"id":"codex","state":"broken","version":null},{"id":"claude","state":"ok","version":null}]`
	checkOfflineAgentReport(t, root, "ws07", broken, "codex")
	writeAgentFixture(t, root, testAgentNPM+"bin/tool", nil, 0755)
	checkOfflineAgentReport(t, root, "ws07", broken, "codex")
	writeAgentFixture(t, root, testAgentNPM+"bin/tool", []byte("x"), 0755)
	offlineTestPut(t, root, testAgentConf, []byte(testAgentEntry))
	pkg := modules + "@scope/tool/package.json"
	valid := `{"version":"3.0.0"}`
	invalid := `[{"id":"codex","state":"ok","version":null}]`
	for _, data := range []string{"", "[]", `{"VERSION":"3.0.0"}`, `{"version":"fake"}`,
		`{"version":"3.0.0","x":"` + "\xff" + `"}`, valid + strings.Repeat(" ", (64<<10)+1-len(valid))} {
		offlineTestPut(t, root, pkg, []byte(data))
		checkOfflineAgentReport(t, root, "ws07", invalid)
	}
	offlineTestPut(t, root, pkg, []byte(valid+strings.Repeat(" ", (64<<10)-len(valid))))
	checkOfflineAgentReport(t, root, "ws07", `[{"id":"codex","state":"ok","version":"3.0.0"}]`)
	// Present command entries without an executable bit fail the Unix check.
	if runtime.GOOS != "windows" {
		must(t, os.Chmod(filepath.Join(root, testAgentNPM, "bin", "tool"), 0600))
		checkOfflineAgentReport(t, root, "ws07", `[{"id":"codex","state":"broken","version":"3.0.0"}]`, "codex")
	}
}

func TestOfflineRootRecordStatusAgentCache(t *testing.T) {
	root := newOfflineTest(t)
	offlineTestPut(t, root, testAgentConf, []byte("antigravity|native:antigravity|v|agy|unused"))
	path := testAgentHome + ".local/bin/agy"
	writeAgentFixture(t, root, path, make([]byte, (1<<20)-1), 0755)
	checkOfflineAgentReport(t, root, "ws07", `[{"id":"antigravity","state":"broken","version":null}]`, "antigravity")
	file := writeAgentFixture(t, root, path, make([]byte, 1<<20), 0755)
	info, err := os.Stat(file)
	must(t, err)
	native := fmt.Sprintf(`{"version":"4.3.2","size":1048576,"mtime":%d}`, info.ModTime().Unix())
	cache := func(at, record string) string {
		return fmt.Sprintf(`{"checkedAt":%s,"latest":{"antigravity":"4.4.0"},"native":{"antigravity":%s}}`, at, record)
	}
	for _, bad := range []string{"false", "null", "0", "-1", "1.0", "1099511627776", `"123"`} {
		offlineTestPut(t, root, testAgentCache, []byte(cache(bad, native)))
		checkOfflineAgentReport(t, root, "ws07", `[{"id":"antigravity","state":"ok","version":"4.3.2"}]`)
	}
	for _, bad := range []string{strings.Replace(native, "1048576", "1048577", 1),
		`{"version":"4.3.2","size":1048576,"mtime":1}`, `{"size":1048576}`, "null", "false"} {
		offlineTestPut(t, root, testAgentCache, []byte(cache("1", bad)))
		checkOfflineAgentReport(t, root, "ws07", `[{"id":"antigravity","state":"ok","version":null,"checkedAt":1,"latest":"4.4.0"}]`)
	}
	s := cache("1099511627775", native)
	s += strings.Repeat(" ", (16<<10)-len(s))
	offlineTestPut(t, root, testAgentCache, []byte(s))
	checkOfflineAgentReport(t, root, "ws07", `[{"id":"antigravity","state":"ok","version":"4.3.2","checkedAt":1099511627775,"latest":"4.4.0"}]`)
	for _, bad := range []string{s + " ", "{", "null", "[]", `{"checkedAt":1,"x":"` + "\xff" + `"}`} {
		offlineTestPut(t, root, testAgentCache, []byte(bad))
		checkOfflineAgentReport(t, root, "ws07", `[{"id":"antigravity","state":"ok","version":null}]`)
	}
}

func TestOfflineRootRecordStatusAgentLinkedFiles(t *testing.T) {
	root := newOfflineTest(t)
	link := func(rel, data string) {
		t.Helper()
		name := writeAgentFixture(t, root, rel, []byte(data), 0755)
		must(t, os.Link(name, filepath.Join(root, "copy-"+filepath.Base(name))))
	}
	offlineTestPut(t, root, testAgentConf, []byte(testAgentEntry))
	link(testAgentCache, `{"checkedAt":100,"latest":{"codex":"4.2.1"}}`)
	link(testAgentNPM+"lib/node_modules/@scope/tool/package.json", `{"version":"3.2.1"}`)
	link(testAgentNPM+"bin/tool", "x")
	checkOfflineAgentReport(t, root, "ws07", `[{"id":"codex","state":"broken","version":null}]`, "codex")
	must(t, os.Link(filepath.Join(root, testAgentConf), filepath.Join(root, "copy-conf")))
	if readOfflineRecord(t, root, "ws07").offlineAgentReport != nil {
		t.Fatal("hard-linked config enabled the report")
	}
}

func TestOfflineRootRecordStatusAgentInvalidDirectories(t *testing.T) {
	for _, invalid := range []string{".npm-global", ".npm-global/bin", ".npm-global/lib", ".npm-global/lib/node_modules/@scope", ".npm-global/lib/node_modules/@scope/tool", ".npm-global/bin/tool"} {
		t.Run(invalid, func(t *testing.T) {
			root := newOfflineTest(t)
			offlineTestPut(t, root, testAgentConf, []byte(testAgentEntry))
			if invalid == ".npm-global/bin/tool" {
				must(t, os.MkdirAll(filepath.Join(root, testAgentHome, invalid), 0700))
			} else {
				offlineTestPut(t, root, testAgentHome+invalid, []byte("file"))
			}
			checkOfflineAgentReport(t, root, "ws07", `[{"id":"codex","state":"broken","version":null}]`, "codex")
		})
	}
}

func TestOfflineRootRecordStatusAgentLinkResolution(t *testing.T) {
	base := "lib/node_modules/@scope/tool"
	for _, tc := range []struct{ from, link, want string }{
		{"bin", "../" + base + "/dist/tool", base + "/dist/tool"},
		{base + "/dist", "./tool-native", base + "/dist/tool-native"},
		{"bin", "/" + base + "/tool", ""},
		{"bin", "../../.npm-global/" + base + "/tool", ""},
		{"bin", "../lib/node_modules/..", ""},
		{"bin", "../lib/other/tool", ""},
		{"bin", "../lib/node_modules/tool name", ""},
		{"bin", "../lib/node_modules/" + strings.Repeat("a", 129), ""},
		{"bin", "../lib/node_modules/" + strings.Repeat("pkg/", 110) + "t", ""},
	} {
		if got := agentTreeTarget(tc.from, tc.link); got != tc.want {
			t.Fatalf("resolve %q from %q = %q, want %q", tc.link, tc.from, got, tc.want)
		}
	}
}

func TestOfflineRootRecordStatusAgentUnixLinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows synthetic copies reject reparse points")
	}
	root := newOfflineTest(t)
	offlineTestPut(t, root, testAgentConf, []byte(testAgentEntry+"\nantigravity|native:antigravity|v|agy|unused"))
	link := func(rel, dest string) {
		t.Helper()
		path := filepath.Join(root, rel)
		must(t, os.MkdirAll(filepath.Dir(path), 0700))
		must(t, os.Symlink(dest, path))
	}
	modules := testAgentNPM + "lib/node_modules/"
	bin := testAgentNPM + "bin/tool"
	writeAgentFixture(t, root, modules+"@scope/tool/native", []byte("x"), 0755)
	writeAgentFixture(t, root, testAgentHome+".local/bin/other", make([]byte, 1<<20), 0755)
	offlineTestPut(t, root, modules+"@scope/tool/other.json", []byte(`{"version":"1.2.3"}`))
	offlineTestPut(t, root, testAgentHome+".config/workspace/other.json", []byte(`{"checkedAt":100}`))
	link(modules+"@scope/tool/package.json", "other.json")
	link(testAgentCache, "other.json")
	link(testAgentHome+".local/bin/agy", "other")
	link(bin, "../lib/node_modules/@scope/tool/x")
	link(modules+"@scope/tool/x", "./y")
	link(modules+"@scope/tool/y", "z")
	link(modules+"@scope/tool/z", "native")
	checkOfflineAgentReport(t, root, "ws07", `[{"id":"codex","state":"ok","version":null},{"id":"antigravity","state":"broken","version":null}]`, "antigravity")
	link(modules+"@scope/tool/fifth", "x")
	link(modules+"@scope/alias", "tool")
	for _, target := range []string{"../lib/node_modules/@scope/tool/fifth", "../lib/node_modules/@scope/alias/native", "../lib/node_modules/@scope/tool/missing"} {
		must(t, os.Remove(filepath.Join(root, bin)))
		link(bin, target)
		checkOfflineAgentReport(t, root, "ws07", `[{"id":"codex","state":"broken","version":null},{"id":"antigravity","state":"broken","version":null}]`, "codex", "antigravity")
	}
	other := newOfflineTest(t)
	offlineTestPut(t, other, testAgentConf, []byte(testAgentEntry))
	must(t, os.MkdirAll(filepath.Join(other, "home"), 0700))
	must(t, os.Symlink(filepath.Join(root, testAgentHome), filepath.Join(other, testAgentHome)))
	checkOfflineAgentReport(t, other, "ws07", "[]")
}

func TestInspectAgentTreeOwnerIsolationAndBrokenVersion(t *testing.T) {
	root := bridgeHomeDir(t)
	offlineTestPut(t, root, testAgentCache, []byte(`{"checkedAt":5,"latest":{"codex":"2.0.0"}}`))
	offlineTestPut(t, root, testAgentNPM+"lib/node_modules/@scope/tool/package.json", []byte(`{"version":"1.0.0"}`))
	writeAgentFixture(t, root, testAgentNPM+"bin/tool", []byte("x"), 0755)
	q := AgentTreeRequest{Root: root, Home: "home/sample7", SetupVersion: 1, Config: testAgentEntry}
	q.Owner = func(file os.FileInfo) bool { return file.Name() != "tool" }
	snap, err := InspectAgentTree(q)
	must(t, err)
	item := snap.Agents[0]
	if item.State != "broken" || item.Version == nil || *item.Version != "1.0.0" || item.CheckedAt != 5 || item.Latest != "2.0.0" {
		t.Fatalf("expected broken with version: %+v", item)
	}
	q.Owner = func(file os.FileInfo) bool { return file.Name() == "tool" }
	snap, err = InspectAgentTree(q)
	must(t, err)
	item = snap.Agents[0]
	if item.State != "ok" || item.Version != nil || item.CheckedAt != 0 || item.Latest != "" {
		t.Fatalf("owner-mismatched cache or package: %+v", item)
	}
}
