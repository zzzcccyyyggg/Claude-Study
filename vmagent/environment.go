package vmagent

import (
	"sort"
	"strings"
	"wscompute/vmproto"
)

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
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+values[k])
	}
	return out, nil
}
