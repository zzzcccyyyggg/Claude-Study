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
	"unicode/utf16"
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
			strings.TrimSuffix(MavenProxyXML("    "), "\n"),
			"  </proxies>",
			"</settings>",
		}, "\n"),
		JavaOptions: "-Dhttp.proxyHost=" + ToolProxyHost +
			" -Dhttp.proxyPort=" + ToolProxyPort +
			" -Dhttps.proxyHost=" + ToolProxyHost +
			" -Dhttps.proxyPort=" + ToolProxyPort +
			" -Dhttp.nonProxyHosts=" + ToolProxyNoProxyJVM +
			" -Djava.net.useSystemProxies=false",
	}
}

// EnvironmentWithAPTConfig adds the live agent's APT_CONFIG entry to the
// proxy environment. The path is supplied by the guest setup because the
// original agent creates its private setup directory dynamically. No path is
// guessed here, and this method has no filesystem or process effect.
func (f ToolProxyFiles) EnvironmentWithAPTConfig(aptConfigPath string) (string, error) {
	if aptConfigPath == "" {
		return f.Environment, nil
	}
	if !path.IsAbs(aptConfigPath) || path.Clean(aptConfigPath) != aptConfigPath || strings.ContainsAny(aptConfigPath, "\x00\r\n") {
		return "", fmt.Errorf("vmagent: invalid APT_CONFIG path %q", aptConfigPath)
	}
	return f.Environment + "APT_CONFIG=" + aptConfigPath + "\n", nil
}

var gradleProxyKeys = map[string]struct{}{
	"systemProp.http.proxyHost":      {},
	"systemProp.http.proxyPort":      {},
	"systemProp.https.proxyHost":     {},
	"systemProp.https.proxyPort":     {},
	"systemProp.http.nonProxyHosts":  {},
	"systemProp.https.nonProxyHosts": {},
	"systemProp.http.proxyUser":      {},
	"systemProp.http.proxyPassword":  {},
	"systemProp.https.proxyUser":     {},
	"systemProp.https.proxyPassword": {},
}

// MergeGradleProxyProperties applies the recovered Gradle proxy keys while
// preserving unrelated properties and comments. Java-properties line
// continuations and the standard backslash escapes used by gradleKey are
// recognized so an escaped key cannot accidentally survive as a duplicate.
func MergeGradleProxyProperties(existing string) string {
	lines := splitToolProxyLines(existing)
	kept := make([]string, 0, len(lines)+6)
	skipContinuation := false
	for _, line := range lines {
		if skipContinuation {
			skipContinuation = propertyLineContinues(line)
			continue
		}
		key, ok := gradlePropertyKey(line)
		if ok {
			if _, remove := gradleProxyKeys[key]; remove {
				skipContinuation = propertyLineContinues(line)
				continue
			}
		}
		kept = append(kept, line)
	}
	result := strings.Join(kept, "")
	if result != "" && !strings.HasSuffix(result, "\n") {
		result += "\n"
	}
	return result + BuildToolProxyFiles().GradleProperties
}

func splitToolProxyLines(s string) []string {
	if s == "" {
		return nil
	}
	var lines []string
	for len(s) > 0 {
		i := strings.IndexByte(s, '\n')
		if i < 0 {
			lines = append(lines, s)
			break
		}
		lines = append(lines, s[:i+1])
		s = s[i+1:]
	}
	return lines
}

func propertyLineContinues(line string) bool {
	line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
	n := 0
	for i := len(line) - 1; i >= 0 && line[i] == '\\'; i-- {
		n++
	}
	return n%2 == 1
}

// gradlePropertyKey mirrors the key scanner used by the original Gradle
// merger. It returns the decoded key before the first unescaped separator.
func gradlePropertyKey(line string) (string, bool) {
	line = strings.TrimLeft(line, " \t\f")
	line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
	if line == "" || line[0] == '#' || line[0] == '!' {
		return "", false
	}
	var out strings.Builder
	for i := 0; i < len(line); i++ {
		c := line[i]
		if c == '=' || c == ':' || c == ' ' || c == '\t' || c == '\f' {
			break
		}
		if c != '\\' {
			out.WriteByte(c)
			continue
		}
		if i+1 >= len(line) {
			break
		}
		i++
		switch line[i] {
		case 't':
			out.WriteByte('\t')
		case 'n':
			out.WriteByte('\n')
		case 'r':
			out.WriteByte('\r')
		case 'f':
			out.WriteByte('\f')
		case 'u':
			if i+4 >= len(line) {
				return "", false
			}
			var value uint16
			for j := 1; j <= 4; j++ {
				digit, ok := hexDigit(line[i+j])
				if !ok {
					return "", false
				}
				value = value<<4 | uint16(digit)
			}
			i += 4
			r := rune(value)
			if utf16.IsSurrogate(r) {
				return "", false
			}
			out.WriteRune(r)
		default:
			out.WriteByte(line[i])
		}
	}
	return out.String(), out.Len() != 0
}

func hexDigit(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	default:
		return 0, false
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
