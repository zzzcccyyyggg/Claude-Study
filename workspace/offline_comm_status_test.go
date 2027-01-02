package workspace

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"testing"
)

const commSpecPath = commSpecDir + "/" + commSpecName
const commBridgeSample = commBridgeDir + "/wxbridge"

func TestOfflineRootHostStatusCommManifest(t *testing.T) {
	root := newOfflineTest(t)
	base := readOfflineHost(t, root)
	if base.CommPackages != nil || bytes.Contains(packageJSON(t, base), []byte("commPackages")) {
		t.Fatal("invented a manifest")
	}
	for _, tc := range []struct{ raw, problem string }{
		{"", "没有通讯区软件清单（这台服务器装的 workspace-ctl 不支持通讯区）"},
		{"{}", "通讯区软件清单不对（重新安装 workspace-ctl）"},
		{"not json", "通讯区软件清单不对（重新安装 workspace-ctl）"},
	} {
		offlineTestPut(t, root, commSpecPath, []byte(tc.raw))
		got := readOfflineHost(t, root)
		m := got.CommPackages
		if m == nil || m.Ready == nil || *m.Ready || m.Problem != tc.problem || m.Missing == nil || len(m.Missing) != 0 ||
			m.BridgeInstalled != nil || m.WechatVersion != nil {
			t.Fatalf("invalid manifest %+v", m)
		}
		got.CommPackages = nil
		if !reflect.DeepEqual(base, got) {
			t.Fatal("manifest changed host capacity or features")
		}
	}
	offlineTestPut(t, root, commSpecPath, bytes.Repeat([]byte{'x'}, ManagedReadLimit+1))
	if got := readOfflineHost(t, root); !reflect.DeepEqual(base, got) {
		t.Fatal("oversize file used")
	}
}

func TestOfflineRootHostStatusCommCache(t *testing.T) {
	root := newOfflineTest(t)
	spec := packageFixture()
	raw := packageJSON(t, spec)
	offlineTestPut(t, root, commSpecPath, raw)
	for i, name := range []string{"", "data-2.whl", "demo.deb", "ocr+cpu.whl"} {
		if name != "" {
			offlineTestPut(t, root, commCacheDir+"/"+name, []byte("not the package data"))
		}
		want := [][]string{{"demo.deb", "ocr+cpu.whl", "data-2.whl"}, {"demo.deb", "ocr+cpu.whl"}, {"ocr+cpu.whl"}, {}}[i]
		got := readOfflineHost(t, root).CommPackages
		if got == nil || got.Ready == nil || *got.Ready || got.BridgeInstalled == nil || *got.BridgeInstalled ||
			got.WechatVersion == nil || *got.WechatVersion != "2.4.1" || !reflect.DeepEqual(want, got.Missing) {
			t.Fatalf("%d: %+v", i, got)
		}
		text, err := json.Marshal(got)
		must(t, err)
		if bytes.Contains(text, []byte("example.invalid")) || bytes.Contains(text, []byte(spec.Wechat.SHA256)) || bytes.Contains(text, []byte("problem")) {
			t.Fatal("unexpected manifest content or failure")
		}
	}
	offlineTestPut(t, root, commBridgeSample, []byte("synthetic, never executed"))
	for _, mode := range []os.FileMode{0600, 0700, 0600} {
		if runtime.GOOS == "linux" {
			must(t, os.Chmod(filepath.Join(root, commBridgeSample), mode))
		}
		got := readOfflineHost(t, root).CommPackages
		if got == nil || len(got.Missing) > 0 {
			t.Fatalf("lost inventory %+v", got)
		}
		if runtime.GOOS == "linux" {
			want := mode == 0700
			if got.Ready == nil || got.BridgeInstalled == nil || *got.Ready != want || *got.BridgeInstalled != want {
				t.Fatalf("%o: %+v", mode, got)
			}
		} else if got.Ready != nil || got.BridgeInstalled != nil {
			t.Fatal("inferred Linux executable from Windows file")
		}
	}
	spec.Wheels = append(spec.Wheels, spec.Wheels[1])
	spec.Wheels[2].File = "Data-2.whl"
	offlineTestPut(t, root, commSpecPath, packageJSON(t, spec))
	got := readOfflineHost(t, root).CommPackages
	if got == nil || !slices.Equal(got.Missing, []string{"Data-2.whl"}) || got.Ready == nil || *got.Ready {
		t.Fatalf("case-sensitive inventory %+v", got)
	}
	must(t, os.Mkdir(filepath.Join(root, commCacheDir, "bad.whl"), 0700))
	spec.Wheels[2].File = "bad.whl"
	offlineTestPut(t, root, commSpecPath, packageJSON(t, spec))
	if got := readOfflineHost(t, root).CommPackages; got == nil || !slices.Equal(got.Missing, []string{"bad.whl"}) {
		t.Fatalf("directory %+v", got)
	}
}

func TestOfflineRootHostStatusCommLinks(t *testing.T) {
	t.Run("hard-link", func(t *testing.T) {
		for _, path := range []string{commSpecPath, commCacheDir + "/demo.deb", commBridgeSample} {
			root := newOfflineTest(t)
			raw := packageJSON(t, packageFixture())
			offlineTestPut(t, root, commSpecPath, raw)
			if path != commSpecPath {
				offlineTestPut(t, root, path, []byte("private"))
			}
			must(t, os.Link(filepath.Join(root, path), filepath.Join(root, "alias")))
			got := readOfflineHost(t, root).CommPackages
			if path == commBridgeSample {
				if got == nil || got.BridgeInstalled != nil || got.Ready == nil || *got.Ready {
					t.Fatalf("shared bridge %+v", got)
				}
			} else if got != nil {
				t.Fatal("used shared data", path)
			}
			if !bytes.Equal(offlineTestGet(t, root, commSpecPath), raw) {
				t.Fatal("rewrote manifest")
			}
		}
	})
	t.Run("symlinks", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("covered in Linux guest")
		}
		for _, path := range []string{commSpecPath, commCacheDir, commCacheDir + "/demo.deb", commBridgeSample} {
			root, other := newOfflineTest(t), newOfflineTest(t)
			raw := packageJSON(t, packageFixture())
			if path != commSpecPath {
				offlineTestPut(t, root, commSpecPath, raw)
			}
			target := filepath.Join(other, path)
			if path == commCacheDir {
				must(t, os.MkdirAll(target, 0700))
			} else {
				offlineTestPut(t, other, path, raw)
			}
			link := filepath.Join(root, path)
			must(t, os.MkdirAll(filepath.Dir(link), 0700))
			must(t, os.Symlink(target, link))
			got := readOfflineHost(t, root).CommPackages
			switch path {
			case commBridgeSample:
				if got == nil || got.BridgeInstalled != nil {
					t.Fatalf("followed bridge %+v", got)
				}
			case commCacheDir + "/demo.deb":
				if got == nil || len(got.Missing) != 3 {
					t.Fatalf("followed cached link %+v", got)
				}
			default:
				if got != nil {
					t.Fatal("used linked data", path)
				}
			}
		}
	})
}
