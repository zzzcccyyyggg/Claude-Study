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
	if strings.Count(f.MavenSettings, "<id>wscompute-http</id>") != 1 ||
		strings.Count(f.MavenSettings, "<id>wscompute-https</id>") != 1 ||
		strings.Count(f.MavenSettings, "<protocol>http</protocol>") != 1 ||
		strings.Count(f.MavenSettings, "<protocol>https</protocol>") != 1 {
		t.Fatalf("maven settings missing recovered http/https proxy pair: %q", f.MavenSettings)
	}
	if f.JavaOptions != "-Dhttp.proxyHost=127.0.0.1 -Dhttp.proxyPort=3128 -Dhttps.proxyHost=127.0.0.1 -Dhttps.proxyPort=3128 -Dhttp.nonProxyHosts=localhost|127.*|[::1] -Djava.net.useSystemProxies=false" {
		t.Fatalf("unexpected java options: %q", f.JavaOptions)
	}
}

func TestEnvironmentWithAPTConfigUsesExplicitAbsolutePath(t *testing.T) {
	f := BuildToolProxyFiles()
	got, err := f.EnvironmentWithAPTConfig("/run/wscompute/apt-policy-123/apt.conf")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(got, "APT_CONFIG=/run/wscompute/apt-policy-123/apt.conf\n") {
		t.Fatalf("environment=%q", got)
	}
	for _, bad := range []string{"apt.conf", "/home/dev/../apt.conf", "/home/dev/apt\nconf", "/home/dev/apt\x00conf"} {
		if _, err := f.EnvironmentWithAPTConfig(bad); err == nil {
			t.Fatalf("accepted invalid APT_CONFIG path %q", bad)
		}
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

func TestHomeFileSetMatchesConfigureToolFilesLayout(t *testing.T) {
	f := BuildToolProxyFiles()
	files := f.HomeFileSet()
	if len(files) != 2 {
		t.Fatalf("home file set has %d entries, want 2", len(files))
	}
	if files[ToolProxyMavenRelativePath] != f.MavenSettings {
		t.Fatalf("Maven home path %q missing or has wrong content", ToolProxyMavenRelativePath)
	}
	if files[ToolProxyGradleRelativePath] != f.GradleProperties {
		t.Fatalf("Gradle home path %q missing or has wrong content", ToolProxyGradleRelativePath)
	}
	for name := range files {
		if filepath.IsAbs(name) || strings.HasPrefix(filepath.ToSlash(name), "../") {
			t.Fatalf("home path is not relative: %q", name)
		}
	}
}

func TestMergeGradleProxyPropertiesPreservesUnrelatedValues(t *testing.T) {
	existing := "# keep this comment\norg.gradle.jvmargs=-Xmx1g\n" +
		"systemProp.http.proxyHost=old\n" +
		"systemProp.http.proxyPort=8080\n" +
		"escaped\\u002eproxy=keep\n" +
		"systemProp.https.proxyHost=old\\\n" + "  continued\n"
	got := MergeGradleProxyProperties(existing)
	if !strings.Contains(got, "# keep this comment\norg.gradle.jvmargs=-Xmx1g\n") {
		t.Fatalf("unrelated Gradle properties were not preserved: %q", got)
	}
	if !strings.Contains(got, "escaped\\u002eproxy=keep\n") {
		t.Fatalf("escaped unrelated key was lost: %q", got)
	}
	if strings.Contains(got, "proxyHost=old") || strings.Contains(got, "proxyPort=8080") || strings.Contains(got, "continued") {
		t.Fatalf("old proxy value survived: %q", got)
	}
	if strings.Count(got, "systemProp.http.proxyHost=") != 1 || strings.Count(got, "systemProp.https.proxyHost=") != 1 {
		t.Fatalf("proxy keys were duplicated: %q", got)
	}
}

func TestGradlePropertyKeyDecodesJavaEscapes(t *testing.T) {
	for _, tc := range []struct {
		line string
		want string
	}{
		{`systemProp.http.proxyHost = old`, "systemProp.http.proxyHost"},
		{`systemProp.http.\u0070roxyPort: old`, "systemProp.http.proxyPort"},
		{`! comment`, ""},
		{`other\ key=value`, "other key"},
	} {
		got, ok := gradlePropertyKey(tc.line)
		if tc.want == "" {
			if ok {
				t.Fatalf("gradlePropertyKey(%q) unexpectedly accepted %q", tc.line, got)
			}
			continue
		}
		if !ok || got != tc.want {
			t.Fatalf("gradlePropertyKey(%q) = %q, %v, want %q", tc.line, got, ok, tc.want)
		}
	}
}

func TestMergeMavenProxySettingsPreservesDocument(t *testing.T) {
	existing := "<?xml version=\"1.0\"?>\n<settings>\n  <localRepository>/cache</localRepository>\n  <proxies>\n    <proxy>\n      <id>other</id>\n      <active>true</active>\n    </proxy>\n  </proxies>\n</settings>\n"
	got, err := MergeMavenProxySettings(existing)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "<localRepository>/cache</localRepository>") || !strings.Contains(got, "<id>other</id>") {
		t.Fatalf("unrelated Maven settings were lost: %q", got)
	}
	if !strings.Contains(got, "<id>wscompute-http</id>") || !strings.Contains(got, "<id>wscompute-https</id>") || !strings.Contains(got, "<port>3128</port>") {
		t.Fatalf("proxy was not inserted: %q", got)
	}
	want := strings.Replace(existing, "<active>true</active>", "<active>false</active>", 1)
	want = strings.Replace(want, "</proxies>", MavenProxyXML("")+"</proxies>", 1)
	if got != want {
		t.Fatalf("unexpected edit outside proxy block or different insertion point: %q", got)
	}
	if strings.Count(got, "<id>wscompute-http</id>") != 1 || strings.Count(got, "<id>wscompute-https</id>") != 1 {
		t.Fatalf("proxy was duplicated: %q", got)
	}
}

func TestMergeMavenProxySettingsRetainsUnmanagedInactiveProxy(t *testing.T) {
	existing := "<settings><proxies><proxy><id>vm-agent</id><active>false</active><host>old</host><port>8080</port></proxy></proxies></settings>"
	got, err := MergeMavenProxySettings(existing)
	if err != nil {
		t.Fatal(err)
	}
	if want := strings.Replace(existing, "</proxies>", MavenProxyXML("")+"</proxies>", 1); got != want {
		t.Fatalf("inactive user proxy should survive: %q", got)
	}
}

func TestMergeMavenProxySettingsReplacesManagedProxyOnly(t *testing.T) {
	existing := "<settings><proxies><proxy><id>wscompute-http</id><host>old</host></proxy><!--keep--></proxies></settings>"
	want := "<settings><proxies><proxy><id>wscompute-http</id><active>true</active><protocol>http</protocol><host>127.0.0.1</host><port>3128</port><nonProxyHosts>localhost|127.*|[::1]</nonProxyHosts></proxy><!--keep-->" +
		"<proxy><id>wscompute-https</id><active>true</active><protocol>https</protocol><host>127.0.0.1</host><port>3128</port><nonProxyHosts>localhost|127.*|[::1]</nonProxyHosts></proxy>\n</proxies></settings>"
	got, replaced, err := mergeMaven([]byte(existing))
	if err != nil || !replaced || string(got) != want {
		t.Fatalf("first edit %q replaced=%t, %v", got, replaced, err)
	}
	got, replaced, err = mergeMaven(got)
	if err != nil || replaced || string(got) != want {
		t.Fatalf("second edit %q replaced=%t, %v", got, replaced, err)
	}
}

func TestMergeMavenProxySettingsRejectsMalformedXML(t *testing.T) {
	if _, err := MergeMavenProxySettings("<settings><proxies>"); err == nil {
		t.Fatal("malformed Maven XML accepted")
	}
}
