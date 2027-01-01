package vmagent

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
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
)

// BuildToolProxyFiles renders the fixed configuration strings visible in the
// original Linux vm-agent. The caller must explicitly apply the returned data
// to a private guest root. The replay guest never calls this function from
// setup, which keeps proxy configuration opt-in.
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
		MavenSettings: strings.Join([]string{
			"<settings>",
			"  <proxies>",
			"    <proxy>",
			"      <id>vm-agent</id>",
			"      <active>true</active>",
			"      <protocol>http</protocol>",
			"      <host>" + ToolProxyHost + "</host>",
			"      <port>" + ToolProxyPort + "</port>",
			"      <nonProxyHosts>" + ToolProxyNoProxyJVM + "</nonProxyHosts>",
			"    </proxy>",
			"  </proxies>",
			"</settings>",
		}, "\n") + "\n",
		JavaOptions: "-Dhttp.proxyHost=" + ToolProxyHost +
			" -Dhttp.proxyPort=" + ToolProxyPort +
			" -Dhttps.proxyHost=" + ToolProxyHost +
			" -Dhttps.proxyPort=" + ToolProxyPort +
			" -Dhttp.nonProxyHosts=" + ToolProxyNoProxyJVM +
			" -Djava.net.useSystemProxies=false",
	}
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
	if name == "" || path.IsAbs(name) || strings.ContainsRune(name, '\x00') {
		return fmt.Errorf("invalid tool proxy path %q", name)
	}
	clean := path.Clean(name)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return fmt.Errorf("tool proxy path escapes root: %q", name)
	}
	return nil
}

func writeToolProxyFile(root *os.Root, name string, data []byte) error {
	parent := path.Dir(name)
	if parent != "." {
		if err := root.MkdirAll(parent, 0700); err != nil {
			return err
		}
	}
	var token [8]byte
	if _, err := rand.Read(token[:]); err != nil {
		return err
	}
	tmp := path.Join(parent, "."+path.Base(name)+".tmp-"+hex.EncodeToString(token[:]))
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		_ = root.Remove(tmp)
		return err
	}
	if err := root.Rename(tmp, name); err != nil {
		_ = root.Remove(tmp)
		return err
	}
	return nil
}
