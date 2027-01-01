package vmproto

import (
	"fmt"
	"path"
	"regexp"
	"strings"
	"unicode/utf8"
)

var envName = regexp.MustCompile("^[A-Za-z_][A-Za-z0-9_]{0,127}$")

// ValidEnvironmentName checks the name alone. Reserved names can be read
// from the guest environment, but they cannot be assigned in ExecStart.
func ValidEnvironmentName(name string) bool { return envName.MatchString(name) }

func noNUL(s string) bool { return utf8.ValidString(s) && !strings.ContainsRune(s, 0) }
func reservedEnv(s string) bool {
	switch s {
	case "HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "no_proxy", "all_proxy", "JAVA_TOOL_OPTIONS":
		return true
	}
	return false
}
func (q ExecStart) Validate() error {
	if !jobID.MatchString(q.ID) {
		return bad("id")
	}
	if len(q.Argv) == 0 || len(q.Argv) > 4096 {
		return bad("argv count")
	}
	size := 0
	for _, arg := range q.Argv {
		if !noNUL(arg) {
			return bad("argv")
		}
		size += len(arg) + 1
	}
	if q.Argv[0] == "" || size > 512<<10 {
		return bad("argv size")
	}
	d := q.Dir
	if d == "" {
		d = "/home/dev"
	}
	if !noNUL(d) || !path.IsAbs(d) || path.Clean(d) != d || d != "/home/dev" && !strings.HasPrefix(d, "/home/dev/") {
		return bad("dir")
	}
	if len(q.Env) > 32 {
		return bad("env count")
	}
	seen := map[string]bool{}
	for _, item := range q.Env {
		k, v, ok := strings.Cut(item, "=")
		if !ok || !ValidEnvironmentName(k) || reservedEnv(k) || seen[k] {
			return bad(fmt.Sprintf("env %q", k))
		}
		if len(v) > 32<<10 || !noNUL(v) {
			return bad("env value")
		}
		seen[k] = true
	}
	if q.TimeoutSec < 0 || q.TimeoutSec > 8*3600 {
		return bad("timeout")
	}
	return nil
}
