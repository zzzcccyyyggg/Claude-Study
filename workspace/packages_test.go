package workspace

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestHostPackageProfiles(t *testing.T) {
	baseline := HostPackageNames("22.04")
	if len(baseline) != 48 || !slices.Equal(baseline, HostPackageNames("unknown")) {
		t.Fatal(baseline)
	}
	for _, tc := range []struct {
		version, xfce, rdp, vnc string
		renames                 int
	}{
		{"22.04", "4.16", "0.9.17", "1.12.0", 0},
		{"24.04", "4.18", "0.9.24", "1.13.2", 8},
		{"26.04", "4.20", "0.10.1", "1.15.0", 8},
		{"", "4.16", "0.9.17", "1.12.0", 0},
	} {
		names := HostPackageNames(tc.version)
		versions := map[string]string{"xfce4": tc.xfce, "xrdp": tc.rdp, "tigervnc-standalone-server": tc.vnc}
		var text strings.Builder
		renamed := 0
		for i, name := range names {
			if name != baseline[i] {
				if name != baseline[i]+"t64" {
					t.Fatal(name)
				}
				renamed++
			}
			if slices.Contains(names[:i], name) {
				t.Fatal("duplicate", name)
			}
			fmt.Fprintf(&text, "%s\t%s-release\tii \r\n", name, versions[name])
		}
		if renamed != tc.renames {
			t.Fatal(tc.version, renamed)
		}
		q := HostPackageRequest{Version: tc.version, Installed: text.String(), ChromeFiles: []string{"google-chrome-stable_demo_amd64.deb"}}
		plan := CheckHostPackages(q)
		if !plan.Ready || len(plan.PackagesMissing) != 0 || len(plan.VersionProblems) != 0 || plan.PrepareXRDP || plan.NeedChrome {
			t.Fatal(plan)
		}
		q.Installed += "xfce4\tbad\tii\nxrdp\tbad\t iiX\ntigervnc-standalone-server\tbad\tii\n"
		q.Installed += "xfce4\tignored\tpartial\nxrdp\tignored\tii\textra\n"
		plan = CheckHostPackages(q)
		if !plan.Ready || !slices.Equal(plan.VersionProblems, []string{"xfce4", "xrdp", "tigervnc-standalone-server"}) || plan.PrepareXRDP {
			t.Fatal(plan)
		}
		q.ChromeFiles = []string{"google-chrome-stable_demo_arm64.deb", "google-chrome-stable_demo_amd64.deb.part"}
		if plan = CheckHostPackages(q); plan.Ready || !plan.NeedChrome || plan.PrepareXRDP {
			t.Fatal(plan)
		}
	}
}

func TestHostPackagesMissing(t *testing.T) {
	p := CheckHostPackages(HostPackageRequest{Installed: "xfce4\t4.16\tii\u2028xrdp\tv\trc\nnomatch\n"})
	if p.Ready || !p.PrepareXRDP || !p.NeedChrome || len(p.VersionProblems) != 0 || !slices.Equal(p.PackagesMissing, HostPackageNames("")[1:]) {
		t.Fatal(p)
	}
	p = CheckHostPackages(HostPackageRequest{Installed: "xrdp\t9\tii"})
	if p.PrepareXRDP || !slices.Equal(p.VersionProblems, []string{"xrdp"}) || slices.Contains(p.PackagesMissing, "xrdp") {
		t.Fatal(p)
	}
}

func packageFixture() CommSpec {
	item := func(name, data string) CommPackage {
		return CommPackage{File: name, URL: "https://example.invalid/artifact", SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(data)))}
	}
	app := item("demo.deb", "app")
	app.Version = "2.4.1"
	return CommSpec{Wechat: app, Wheels: []CommPackage{item("ocr+cpu.whl", "one"), item("data-2.whl", "")}}
}
func packageJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestCommManifest(t *testing.T) {
	original := packageFixture()
	valid := packageJSON(t, original)
	if got, err := ParseCommSpec(valid); err != nil || got.Wechat != original.Wechat || !slices.Equal(got.Wheels, original.Wheels) {
		t.Fatal(got, err)
	}
	if _, err := ParseCommSpec(nil); err != ErrCommSpecMissing {
		t.Fatal(err)
	}
	for _, bad := range []string{" ", "null", "[]", "{}", "{", string(valid) + "{}",
		strings.Replace(string(valid), "wechat", "WECHAT", 1), strings.Replace(string(valid), `"version":"2.4.1"`, `"version":1`, 1)} {
		if _, err := ParseCommSpec([]byte(bad)); err != ErrCommSpecInvalid {
			t.Fatal("accepted invalid manifest")
		}
	}
	for _, tc := range []struct {
		key, value string
		valid      bool
	}{
		{"file", "a.deb", true}, {"file", "../a.deb", false}, {"file", "a.DEB", false}, {"file", "x.deb.part", false},
		{"file", "a.deb.sha256", false}, {"file", "-app.deb", false}, {"file", "样本.deb", false},
		{"file", strings.Repeat("x", 197) + ".deb", true}, {"file", strings.Repeat("x", 198) + ".deb", false},
		{"url", "http://example.invalid/demo", false}, {"url", "https://example.invalid/one two", false},
		{"url", "https://test\u3000", false}, {"url", "https://x\u001f", false},
		{"url", "https://" + strings.Repeat("字", 992), true}, {"url", "https://" + strings.Repeat("字", 993), false},
		{"version", "1", false}, {"version", "1.1", true}, {"version", "1.02.03.04", true}, {"version", "1.2.3.4.5", false},
		{"version", "1.0-dev", false}, {"hash", strings.Repeat("a", 64), true}, {"hash", strings.Repeat("b", 63), false}, {"hash", strings.Repeat("A", 64), false},
	} {
		m := packageFixture()
		switch tc.key {
		case "file":
			m.Wechat.File = tc.value
		case "url":
			m.Wechat.URL = tc.value
		case "version":
			m.Wechat.Version = tc.value
		case "hash":
			m.Wechat.SHA256 = tc.value
		}
		if _, err := ParseCommSpec(packageJSON(t, m)); (err == nil) != tc.valid {
			t.Fatalf("%s (%d bytes): %v", tc.key, len(tc.value), err)
		}
	}
	for _, wheels := range [][]CommPackage{nil, {}, {original.Wechat}, {original.Wheels[0], original.Wheels[0]}} {
		m := packageFixture()
		m.Wheels = wheels
		if _, err := ParseCommSpec(packageJSON(t, m)); err != ErrCommSpecInvalid {
			t.Fatal(wheels, err)
		}
	}
	extra := bytes.Replace(valid, []byte(`"wechat":{`), []byte(`"tag":true,"wechat":{"extra":"ignored",`), 1)
	if _, err := ParseCommSpec(extra); err != nil {
		t.Fatal(err)
	}
}

func TestCommPackagePlan(t *testing.T) {
	for _, raw := range []json.RawMessage{nil, json.RawMessage("null")} {
		p := CheckCommPackages(CommPackageRequest{Spec: raw, BridgeInstalled: true})
		if p.Ready || p.Problem == "" || p.WechatVersion != nil || p.BridgeInstalled != nil || p.CanPrepare || p.Missing == nil {
			t.Fatal(p)
		}
		if b := string(packageJSON(t, p)); strings.Contains(b, "bridgeInstalled") || !strings.Contains(b, `"wechatVersion":null`) {
			t.Fatal(b)
		}
	}
	q := CommPackageRequest{Spec: packageJSON(t, packageFixture()), BridgeInstalled: true,
		Cached:   []string{"demo.deb", "unknown"},
		Uploads:  map[string][]byte{"demo.deb": []byte("ignored"), "ocr+cpu.whl": []byte("wrong"), "data-2.whl": {}},
		Fallback: map[string][]byte{"ocr+cpu.whl": []byte("one"), "data-2.whl": []byte("wrong")}}
	p := CheckCommPackages(q)
	if p.Ready || !p.CanPrepare || p.Problem != "" || p.Failure != "" || p.WechatVersion == nil || *p.WechatVersion != "2.4.1" || p.BridgeInstalled == nil || !*p.BridgeInstalled {
		t.Fatal(p)
	}
	if !slices.Equal(p.Missing, []string{"ocr+cpu.whl", "data-2.whl"}) || len(p.Remaining) != 0 || len(p.Steps) != 3 ||
		p.Steps[0].Source != "cache" || !p.Steps[1].UploadRejected || p.Steps[1].Source != "fallback" || p.Steps[2].Source != "upload" {
		t.Fatal(p)
	}
	if len(q.Cached) != 2 || string(q.Uploads["ocr+cpu.whl"]) != "wrong" {
		t.Fatal("mutated inputs")
	}
	q.Fallback["ocr+cpu.whl"] = []byte("wrong")
	p = CheckCommPackages(q)
	if p.CanPrepare || p.Failure != "hash-mismatch" || len(p.Steps) != 2 || !slices.Equal(p.Missing, p.Remaining) {
		t.Fatal(p)
	}
	q.Fallback = nil
	if p = CheckCommPackages(q); p.Failure != "missing" || p.Steps[1].Source != "none" || !p.Steps[1].UploadRejected {
		t.Fatal(p)
	}
	q.Cached = append(q.Cached, "ocr+cpu.whl", "data-2.whl")
	q.BridgeInstalled = false
	if p = CheckCommPackages(q); p.Ready || p.CanPrepare || len(p.Missing) != 0 || p.Failure != "bridge-unavailable" {
		t.Fatal(p)
	}
	q.BridgeInstalled = true
	if p = CheckCommPackages(q); !p.Ready || !p.CanPrepare || len(p.Missing) != 0 {
		t.Fatal(p)
	}
	if bytes.Contains(packageJSON(t, p), []byte("https://")) {
		t.Fatal("plan leaked metadata")
	}
}
