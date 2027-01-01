package vmagent

import (
	"fmt"
	pathpkg "path"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
	"wscompute/vmproto"
)

const (
	recoveredDefaultHome     = "/home/dev"
	recoveredToolGlob        = "/opt/tools/*/bin"
	recoveredDefaultLang     = "C.UTF-8"
	recoveredDefaultTimezone = "America/Los_Angeles"
	recoveredJavaOptions     = "-Dhttp.proxyHost=127.0.0.1 -Dhttp.proxyPort=3128 -Dhttps.proxyHost=127.0.0.1 -Dhttps.proxyPort=3128 -Dhttp.nonProxyHosts=localhost|127.*|[::1] -Djava.net.useSystemProxies=false"
)

var recoveredFixedPath = []string{"/usr/local/bin", "/usr/bin", "/bin"}

// RecoveredEnvironmentOptions supplies the per-guest values that the live
// agent stores on Agent before constructing an exec environment. Empty fields
// use the defaults recovered from the deployment templates.
type RecoveredEnvironmentOptions struct {
	Home     string
	Path     string
	ToolGlob string
	Lang     string
	Timezone string
}

func (o RecoveredEnvironmentOptions) normalized() (RecoveredEnvironmentOptions, error) {
	if o.Home == "" {
		o.Home = recoveredDefaultHome
	}
	if o.ToolGlob == "" {
		o.ToolGlob = recoveredToolGlob
	}
	if o.Lang == "" {
		o.Lang = recoveredDefaultLang
	}
	if o.Timezone == "" {
		o.Timezone = recoveredDefaultTimezone
	}
	for name, value := range map[string]string{
		"HOME": o.Home, "PATH": o.Path, "TOOL_GLOB": o.ToolGlob, "LANG": o.Lang, "TZ": o.Timezone,
	} {
		if !utf8.ValidString(value) || strings.ContainsRune(value, 0) {
			return RecoveredEnvironmentOptions{}, fmt.Errorf("vmagent: invalid %s", name)
		}
	}
	if !pathpkg.IsAbs(o.ToolGlob) && !filepath.IsAbs(o.ToolGlob) {
		return RecoveredEnvironmentOptions{}, fmt.Errorf("vmagent: invalid TOOL_GLOB")
	}
	return o, nil
}

// RecoveredToolPath reproduces the path construction in Agent.environ. The
// live agent expands /opt/tools/*/bin, sorts the matches, appends the three
// fixed system directories, and joins the result with ':'. An explicit glob
// is useful for a disposable guest root or a deterministic test fixture.
func RecoveredToolPath(toolGlob string) (string, error) {
	if toolGlob == "" {
		toolGlob = recoveredToolGlob
	}
	if !utf8.ValidString(toolGlob) || strings.ContainsRune(toolGlob, 0) || (!pathpkg.IsAbs(toolGlob) && !filepath.IsAbs(toolGlob)) {
		return "", fmt.Errorf("vmagent: invalid tool glob")
	}
	matches, err := filepath.Glob(toolGlob)
	if err != nil {
		return "", fmt.Errorf("vmagent: glob tools: %w", err)
	}
	for i := range matches {
		matches[i] = filepath.ToSlash(matches[i])
	}
	sort.Strings(matches)
	matches = append(matches, recoveredFixedPath...)
	return strings.Join(matches, ":"), nil
}

// BuildRecoveredEnvironment reproduces the fixed environment assignments
// observed in the live Agent.environ function. It is an explicit adapter for
// a disposable guest. It does not inherit the host environment or start a
// process. When Path is empty it performs the same bounded filesystem glob as
// the live agent to discover installed tool bins. BuildOfflineEnvironment
// remains the default safe replay path and deliberately excludes these live
// proxy values.
func BuildRecoveredEnvironment(q vmproto.ExecStart, options RecoveredEnvironmentOptions) ([]string, error) {
	if err := q.Validate(); err != nil {
		return nil, err
	}
	options, err := options.normalized()
	if err != nil {
		return nil, err
	}
	if options.Path == "" {
		options.Path, err = RecoveredToolPath(options.ToolGlob)
		if err != nil {
			return nil, err
		}
	}
	values := map[string]string{
		"HOME":              options.Home,
		"LANG":              options.Lang,
		"PATH":              options.Path,
		"TZ":                options.Timezone,
		"USER":              "dev",
		"LOGNAME":           "dev",
		"SHELL":             "/bin/bash",
		"TERM":              "dumb",
		"HTTP_PROXY":        ToolProxyURL,
		"http_proxy":        ToolProxyURL,
		"HTTPS_PROXY":       ToolProxyURL,
		"https_proxy":       ToolProxyURL,
		"NO_PROXY":          ToolProxyNoProxy,
		"no_proxy":          ToolProxyNoProxy,
		"JAVA_TOOL_OPTIONS": recoveredJavaOptions,
	}
	for _, item := range q.Env {
		k, v, _ := strings.Cut(item, "=")
		values[k] = v
	}
	// Agent.environ assigns these values after request entries. Keep the
	// reserved runtime values authoritative even when a caller supplied a
	// conflicting ordinary variable such as HOME or TZ.
	values["HOME"] = options.Home
	values["PATH"] = options.Path
	values["LANG"] = options.Lang
	values["TZ"] = options.Timezone
	values["USER"] = "dev"
	values["LOGNAME"] = "dev"
	values["SHELL"] = "/bin/bash"
	values["TERM"] = "dumb"
	values["HTTP_PROXY"] = ToolProxyURL
	values["http_proxy"] = ToolProxyURL
	values["HTTPS_PROXY"] = ToolProxyURL
	values["https_proxy"] = ToolProxyURL
	values["NO_PROXY"] = ToolProxyNoProxy
	values["no_proxy"] = ToolProxyNoProxy
	values["JAVA_TOOL_OPTIONS"] = recoveredJavaOptions
	if _, present := values["LANGUAGE"]; !present {
		// Agent.environ checks these locale variables in this order and calls
		// languagePreference on the first non-empty value. C/POSIX locales
		// intentionally produce no LANGUAGE entry.
		for _, key := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
			if language, ok := values[key]; ok {
				if preference := languagePreference(language); preference != "" {
					values["LANGUAGE"] = preference
					break
				}
			}
		}
	}
	return sortedEnvironment(values), nil
}

func sortedEnvironment(values map[string]string) []string {
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+values[k])
	}
	return out
}

// BuildOfflineEnvironment mirrors the recovered vm-agent environment boundary
// without inheriting the host process environment. The live guest agent adds
// its fixed PATH/HOME/LANG values before applying validated request entries.
// Proxy variables and JAVA_TOOL_OPTIONS are rejected by vmproto.ExecStart.
// This helper performs no process or network operation.
func BuildOfflineEnvironment(q vmproto.ExecStart) ([]string, error) {
	if err := q.Validate(); err != nil {
		return nil, err
	}
	values := map[string]string{
		"HOME":       "/home/dev",
		"LANG":       "C.UTF-8",
		"GOMAXPROCS": "1",
		"PATH":       "/usr/sbin:/usr/bin:/sbin:/bin",
	}
	for _, item := range q.Env {
		k, v, _ := strings.Cut(item, "=")
		values[k] = v
	}
	return sortedEnvironment(values), nil
}
