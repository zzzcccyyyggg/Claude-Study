package vmagent

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"sort"
	"strings"
)

// ToolProxyFiles is the guest-local tool configuration recovered from the
// vm-agent sample. It is only a description of files. Constructing one has no
// filesystem or network effect.
type ToolProxyFiles struct {
	Environment      string
	APTConfig        string
	GradleProperties string
	MavenSettings    string
	JavaOptions      string
}

const (
	ToolProxyURL        = "http://127.0.0.1:3128"
	ToolProxyHost       = "127.0.0.1"
	ToolProxyPort       = "3128"
	ToolProxyNoProxy    = "localhost,127.0.0.1,::1"
	ToolProxyNoProxyJVM = "localhost|127.*|[::1]"

	// These are the two home-relative paths passed by the original
	// configureToolFiles helper. The helper opens the guest home directory
	// first, then invokes updateToolFile with ".m2"/"settings.xml" and
	// ".gradle"/"gradle.properties".
	ToolProxyMavenRelativePath  = ".m2/settings.xml"
	ToolProxyGradleRelativePath = ".gradle/gradle.properties"
)

// BuildToolProxyFiles renders the fixed configuration strings visible in the
// original Linux vm-agent. Only Maven and Gradle are merged into the
// dedicated guest home on setup. The host environment is never changed.
func BuildToolProxyFiles() ToolProxyFiles {
	return ToolProxyFiles{
		Environment: strings.Join([]string{
			"HTTP_PROXY=" + ToolProxyURL,
			"http_proxy=" + ToolProxyURL,
			"HTTPS_PROXY=" + ToolProxyURL,
			"https_proxy=" + ToolProxyURL,
			"NO_PROXY=" + ToolProxyNoProxy,
			"no_proxy=" + ToolProxyNoProxy,
		}, "\n") + "\n",
		APTConfig: strings.Join([]string{
			"Dir::Etc::main \"/dev/null\";",
			"Dir::Etc::preferences \"/dev/null\";",
			"Dir::Cache::pkgcache \"\";",
			"Dir::Cache::srcpkgcache \"\";",
			"Acquire::http::Proxy \"" + ToolProxyURL + "\";",
			"Acquire::https::Proxy \"" + ToolProxyURL + "\";",
			"Acquire::https::Verify-Peer \"true\";",
			"Acquire::https::Verify-Host \"true\";",
			"Acquire::https::AllowRedirect \"false\";",
			"Acquire::Check-Date \"true\";",
			"Acquire::Check-Valid-Until \"true\";",
			"Acquire::AllowInsecureRepositories \"false\";",
			"Acquire::AllowDowngradeToInsecureRepositories \"false\";",
			"APT::Get::AllowUnauthenticated \"false\";",
			"APT::Update::Error-Mode \"any\";",
			"Acquire::Retries \"2\";",
			"Acquire::https::Timeout \"30\";",
			"Acquire::Languages \"none\";",
			"DPkg::Lock::Timeout \"60\";",
			"DPkg::Options { \"--force-confold\"; };",
		}, "\n") + "\n",
		GradleProperties: strings.Join([]string{
			"systemProp.http.proxyHost=" + ToolProxyHost,
			"systemProp.http.proxyPort=" + ToolProxyPort,
			"systemProp.https.proxyHost=" + ToolProxyHost,
			"systemProp.https.proxyPort=" + ToolProxyPort,
			"systemProp.http.nonProxyHosts=" + ToolProxyNoProxyJVM,
		}, "\n") + "\n",
		MavenSettings: "<settings>\n<proxies>\n" + MavenProxyXML("") + "</proxies>\n</settings>\n",
		JavaOptions:   recoveredJavaOptions,
	}
}

// EnvironmentWithAPTConfig adds the live agent's APT_CONFIG entry to the
// proxy environment for callers that want a combined description. The APT
// manager creates a separate temporary policy directory for each run.
func (f ToolProxyFiles) EnvironmentWithAPTConfig(aptConfigPath string) (string, error) {
	if aptConfigPath == "" {
		return f.Environment, nil
	}
	if !path.IsAbs(aptConfigPath) || path.Clean(aptConfigPath) != aptConfigPath || strings.ContainsAny(aptConfigPath, "\x00\r\n") {
		return "", fmt.Errorf("vmagent: invalid APT_CONFIG path %q", aptConfigPath)
	}
	return f.Environment + "APT_CONFIG=" + aptConfigPath + "\n", nil
}

// ToolProxyFileSet maps the guest-relative file names used by the original
// helper to rendered contents. APT_CONFIG is intentionally supplied by the
// caller because its exact private path is part of guest layout, not proxy
// policy.
func (f ToolProxyFiles) FileSet(environmentPath, aptPath, gradlePath, mavenPath string) (map[string]string, error) {
	paths := []string{environmentPath, aptPath, gradlePath, mavenPath}
	seen := make(map[string]struct{}, len(paths))
	for _, name := range paths {
		if err := validateToolProxyPath(name); err != nil {
			return nil, err
		}
		if _, ok := seen[name]; ok {
			return nil, fmt.Errorf("duplicate tool proxy path %q", name)
		}
		seen[name] = struct{}{}
	}
	return map[string]string{
		environmentPath: f.Environment,
		aptPath:         f.APTConfig,
		gradlePath:      f.GradleProperties,
		mavenPath:       f.MavenSettings,
	}, nil
}

// HomeFileSet returns the exact Maven and Gradle files recovered from
// configureToolFiles. The returned names are relative to the guest home
// directory that the caller passes as the os.Root. Environment and APT
// configuration are intentionally omitted because their original roots are
// selected by the surrounding agent setup, not by configureToolFiles.
func (f ToolProxyFiles) HomeFileSet() map[string]string {
	return map[string]string{
		ToolProxyMavenRelativePath:  f.MavenSettings,
		ToolProxyGradleRelativePath: f.GradleProperties,
	}
}

// WriteToolProxyFiles atomically writes a previously rendered file set below
// an explicit private guest root. It never accepts an absolute path or a
// parent traversal. Existing files are replaced only after a complete
// temporary file has been written and closed.
func WriteToolProxyFiles(root *os.Root, files map[string]string) error {
	if root == nil {
		return errors.New("nil tool proxy root")
	}
	if len(files) == 0 {
		return errors.New("empty tool proxy file set")
	}
	names := make([]string, 0, len(files))
	for name := range files {
		if err := validateToolProxyPath(name); err != nil {
			return err
		}
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if err := writeToolProxyFile(root, name, []byte(files[name])); err != nil {
			return err
		}
	}
	return nil
}

func validateToolProxyPath(name string) error {
	if name == "." || !fs.ValidPath(name) || strings.ContainsAny(name, "\\:\x00\r\n") {
		return fmt.Errorf("invalid tool proxy path %q", name)
	}
	return nil
}

func writeToolProxyFile(root *os.Root, name string, data []byte) error {
	parent, leaf, err := copyParent(root, name, true)
	if err != nil {
		return err
	}
	defer parent.Close()
	tmp, err := stageToolFile(parent, data)
	if err != nil {
		return err
	}
	if err = parent.Rename(tmp, leaf); err != nil {
		_ = parent.Remove(tmp)
	}
	return err
}
