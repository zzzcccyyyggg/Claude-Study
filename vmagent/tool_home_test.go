package vmagent

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"runtime"
	"strings"
	"testing"
	"wscompute/vmproto"
)

// These inputs are synthetic. Only exit statuses and output digests from the
// pinned original helper are used as the oracle. Regenerate the comparison
// inside the disposable guest with scripts/vm_tool_proxy_qemu.py.
//
//go:embed testdata/tool_proxy.json
var toolProxyCorpus []byte

func TestToolProxyReference(t *testing.T) {
	var cases []struct {
		Name          string
		Maven, Gradle *string
		MavenB64      []byte `json:"maven_b64"`
		GradleB64     []byte `json:"gradle_b64"`
		Status        [2]int
		SHA256        [2]string
	}
	if err := json.Unmarshal(toolProxyCorpus, &cases); err != nil || len(cases) != 121 {
		t.Fatalf("invalid reference: %d cases, %v", len(cases), err)
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			for i, merger := range [...]toolFileMerge{mergeMaven, mergeGradle} {
				data := [][]byte{c.MavenB64, c.GradleB64}[i]
				if plain := []*string{c.Maven, c.Gradle}[i]; plain != nil {
					if data != nil {
						t.Fatal("two encodings of one input")
					}
					data = []byte(*plain)
				}
				for round, flags := range c.Status {
					next, replaced, err := merger(data)
					status := 0
					if err != nil {
						status = 1 << i
						next = data
					} else if replaced {
						status = 4 << i
					}
					if status != flags&(5<<i) || fmt.Sprintf("%x", sha256.Sum256(next)) != c.SHA256[i] {
						t.Errorf("file %d pass %d status %d want %d, digest %x want %s, error %v", i, round+1, status, flags&(5<<i), sha256.Sum256(next), c.SHA256[i], err)
					}
					data = next
				}
			}
		})
	}
}

func TestGuestToolProxySetup(t *testing.T) {
	j := testJobs(t)
	home := j.store.root
	guest := j.AttachGuest()
	defer guest.Close()
	guestCall(t, guest, "setup", vmproto.Setup{}, "bad_request")
	if _, ok := guest.ToolProxyStatus(); ok {
		t.Fatal("invalid setup accepted")
	}
	if _, err := home.Stat(".m2"); !os.IsNotExist(err) {
		t.Fatalf("invalid setup wrote files: %v", err)
	}
	check := func(want int) {
		t.Helper()
		configure(t, guest)
		if code, ok := guest.ToolProxyStatus(); !ok || code != want {
			t.Fatalf("status %d ready %v want %d", code, ok, want)
		}
	}
	write := func(name, content string) {
		t.Helper()
		if err := home.WriteFile(name, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(name string) string {
		t.Helper()
		b, err := home.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	check(0)
	before := map[string]os.FileInfo{}
	for name, expected := range BuildToolProxyFiles().HomeFileSet() {
		st, err := home.Lstat(name)
		if err != nil || !st.Mode().IsRegular() || read(name) != expected {
			t.Fatalf("wrong initial config %s: %v", name, err)
		}
		if runtime.GOOS == "linux" && st.Mode().Perm() != 0600 {
			t.Fatalf("bad permissions %s", st.Mode())
		}
		before[name] = st
	}
	check(0)
	for name, st := range before {
		now, err := home.Lstat(name)
		if err != nil || !sameToolFile(st, now) || !st.ModTime().Equal(now.ModTime()) {
			t.Fatalf("rewrote %s", name)
		}
	}
	const m = ToolProxyMavenRelativePath
	const g = ToolProxyGradleRelativePath
	write(m, "")
	write(g, "systemProp.http.proxyPort=9\n")
	check(9) // existing empty Maven file, conflicting Gradle port
	if read(m) != "" || read(g) != BuildToolProxyFiles().GradleProperties {
		t.Fatal("one error suppressed the other update")
	}
	write(m, "<settings><proxies><proxy/></proxies></settings>")
	write(g, "bad=\\uZZZZ\n")
	check(6)
	if !strings.Contains(read(m), "<active>false</active>") || read(g) != "bad=\\uZZZZ\n" {
		t.Fatal("warning handling changed")
	}
	check(2)
	guestCall(t, guest, "setup", vmproto.Setup{}, "bad_request")
	if _, ok := guest.ToolProxyStatus(); ok {
		t.Fatal("stale result on reset")
	}
	check(2)
	j.AttachGuest().Close()
	if _, ok := guest.ToolProxyStatus(); ok {
		t.Fatal("stale result on replacement")
	}
}

func TestToolProxyGuardedUpdate(t *testing.T) {
	for _, tc := range []string{"occupied", "replaced", "readonly", "oversize", "grows", "hardlink", "parent", "leaf"} {
		t.Run(tc, func(t *testing.T) {
			home := openTestDisk(t, t.TempDir()).root
			if err := home.Mkdir(".gradle", 0700); err != nil {
				t.Fatal(err)
			}
			const name = ToolProxyGradleRelativePath
			data := []byte("unchanged=true\n")
			mode := fs.FileMode(0600)
			switch tc {
			case "readonly":
				mode = 0400
			case "oversize":
				data = bytes.Repeat([]byte("x"), maxToolFile+1)
			case "grows":
				data = bytes.Repeat([]byte("x"), maxToolFile)
			case "leaf", "parent":
				if err := home.Remove(".gradle"); err != nil {
					t.Fatal(err)
				}
				if tc == "parent" {
					if err := home.Symlink(".pc", ".gradle"); err != nil {
						t.Skip(err)
					}
				} else {
					if err := home.Mkdir(".gradle", 0700); err != nil {
						t.Fatal(err)
					}
					if err := home.Symlink("absent", name); err != nil {
						t.Skip(err)
					}
				}
				if got := configureToolFiles(home); got != 2 {
					t.Fatalf("link returned %d", got)
				}
				if _, err := home.Lstat(".pc/gradle.properties"); !os.IsNotExist(err) {
					t.Fatal("redirected write")
				}
				if _, err := home.Lstat(".gradle/absent"); !os.IsNotExist(err) {
					t.Fatal("symlink followed")
				}
				return
			}
			if tc != "occupied" {
				if err := home.WriteFile(name, data, mode); err != nil {
					t.Fatal(err)
				}
			}
			if tc == "hardlink" {
				if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
					t.Skip("no link-count adapter")
				}
				if err := home.Link(name, "other"); err != nil {
					t.Skip(err)
				}
			}
			if tc == "occupied" || tc == "replaced" {
				data = []byte("concurrent edit")
				_, err := updateToolFile(home, name, func(source []byte) ([]byte, bool, error) {
					if err := home.WriteFile("new", data, 0600); err != nil {
						t.Fatal(err)
					}
					if err := home.Rename("new", name); err != nil {
						t.Fatal(err)
					}
					return mergeGradle(source)
				})
				if err == nil {
					t.Fatal("accepted concurrent replacement")
				}
			} else if got := configureToolFiles(home); got != 2 {
				t.Fatalf("status %d", got)
			}
			if got, err := home.ReadFile(name); err != nil || !bytes.Equal(got, data) {
				t.Fatalf("file changed on refusal: %v", err)
			}
			if items, err := fs.ReadDir(home.FS(), ".gradle"); err != nil || len(items) != 1 || items[0].Name() != path.Base(name) {
				t.Fatal("temporary file leaked")
			}
		})
	}
}

func TestToolProxyPathValidation(t *testing.T) {
	for _, v := range []string{"", ".", "a/..", "a/../b", "a//file", "sub/./file", "C:/tmp", "..\\file", "bad\npath", "ok\x00no"} {
		if err := validateToolProxyPath(v); err == nil {
			t.Errorf("accepted %q", v)
		}
	}
}
