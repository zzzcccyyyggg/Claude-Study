package vmagent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildToolProxyFilesMatchesRecoveredValues(t *testing.T) {
	f := BuildToolProxyFiles()
	for _, want := range []string{
		"http_proxy=http://127.0.0.1:3128",
		"https_proxy=http://127.0.0.1:3128",
		"no_proxy=localhost,127.0.0.1,::1",
	} {
		if !strings.Contains(f.Environment, want) {
			t.Fatalf("environment missing %q", want)
		}
	}
	for _, want := range []string{
		`Acquire::http::Proxy "http://127.0.0.1:3128";`,
		`Acquire::https::Proxy "http://127.0.0.1:3128";`,
		`APT::Get::AllowUnauthenticated "false";`,
	} {
		if !strings.Contains(f.APTConfig, want) {
			t.Fatalf("apt config missing %q", want)
		}
	}
	for _, want := range []string{
		"systemProp.http.proxyHost=127.0.0.1",
		"systemProp.https.proxyPort=3128",
		"systemProp.http.nonProxyHosts=localhost|127.*|[::1]",
	} {
		if !strings.Contains(f.GradleProperties, want) {
			t.Fatalf("gradle config missing %q", want)
		}
	}
	if !strings.Contains(f.MavenSettings, "<settings>") || !strings.Contains(f.MavenSettings, "<active>true</active>") {
		t.Fatalf("maven settings missing proxy structure: %q", f.MavenSettings)
	}
	if f.JavaOptions != "-Dhttp.proxyHost=127.0.0.1 -Dhttp.proxyPort=3128 -Dhttps.proxyHost=127.0.0.1 -Dhttps.proxyPort=3128 -Dhttp.nonProxyHosts=localhost|127.*|[::1] -Djava.net.useSystemProxies=false" {
		t.Fatalf("unexpected java options: %q", f.JavaOptions)
	}
}

func TestWriteToolProxyFilesIsRootBoundAndAtomic(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	f := BuildToolProxyFiles()
	files, err := f.FileSet("etc/environment", "etc/apt.conf", "home/.gradle/gradle.properties", "home/.m2/settings.xml")
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteToolProxyFiles(root, files); err != nil {
		t.Fatal(err)
	}
	got, err := root.ReadFile("home/.gradle/gradle.properties")
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != f.GradleProperties {
		t.Fatalf("gradle file mismatch")
	}
	if _, err := os.Stat(filepath.Join(dir, "home", ".gradle", ".gradle.properties")); !os.IsNotExist(err) {
		t.Fatalf("temporary file leaked: %v", err)
	}
	if err := WriteToolProxyFiles(root, map[string]string{"../escape": "x"}); err == nil {
		t.Fatal("parent traversal accepted")
	}
	if err := WriteToolProxyFiles(root, map[string]string{"/absolute": "x"}); err == nil {
		t.Fatal("absolute path accepted")
	}
}
