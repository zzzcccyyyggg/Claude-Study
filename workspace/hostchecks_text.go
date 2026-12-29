package workspace

import (
	"regexp"
	"slices"
	"strings"
)

// These are symbolic observations. No caller-supplied address, hostname
// or configuration value is resolved or returned by these checks.
var labAddress = regexp.MustCompile(`^lab-(public4|public6|multicast4|reserved4|private4|private6|loop4|loop6|link4|shared4|zero4|zero6)(?:-[a-z0-9-]{1,32})?$`)

func labScope(token string) string {
	if match := labAddress.FindStringSubmatch(token); match != nil {
		return match[1]
	}
	return ""
}

func observationLines(s string) []string {
	return strings.FieldsFunc(s, func(ch rune) bool {
		return strings.ContainsRune("\n\r\v\f\x1c\x1d\x1e\u0085\u2028\u2029", ch)
	})
}

type DNSCheck struct {
	Valid     bool     `json:"valid"`
	Reason    string   `json:"reason,omitempty"`
	Host      []string `json:"host"`
	Desired   []string `json:"desired"`
	Current   []string `json:"current"`
	Effective []string `json:"effective"`
}

func dnsFields(line string) []string {
	if i := strings.IndexAny(line, "#;"); i >= 0 {
		line = line[:i]
	}
	return strings.Fields(line)
}

// CheckDNS parses ordered fixture lines. Host discovery is permissive and
// deduplicates. Validation of the workspace copy preserves duplicate rows.
// A valid older copy remains usable until a separate refresh observation.
func CheckDNS(hosts []string, current *string) DNSCheck {
	fallback := []string{"lab-public4-default-a", "lab-public4-default-b"}
	r := DNSCheck{Host: []string{}, Current: []string{}, Effective: fallback}
	seen := make(map[string]bool)
	for _, snapshot := range hosts {
		for _, line := range observationLines(snapshot) {
			f := dnsFields(line)
			if len(f) >= 2 && f[0] == "nameserver" && labScope(f[1]) == "public4" && !seen[f[1]] {
				r.Host = append(r.Host, f[1])
				seen[f[1]] = true
			}
		}
	}
	r.Desired = slices.Clone(r.Host[:min(2, len(r.Host))])
	for _, v := range fallback {
		if len(r.Desired) < 3 && !slices.Contains(r.Desired, v) {
			r.Desired = append(r.Desired, v)
		}
	}
	if current == nil {
		r.Reason = "missing"
		return r
	}
	var found []string
	for _, line := range observationLines(*current) {
		f := dnsFields(line)
		if len(f) == 0 {
			continue
		}
		if len(f) != 2 || f[0] != "nameserver" {
			r.Reason = "format"
			return r
		}
		if labScope(f[1]) != "public4" {
			r.Reason = "scope"
			return r
		}
		if len(found) < 4 {
			found = append(found, f[1])
		}
	}
	if len(found) < 1 || len(found) > 3 {
		r.Reason = "count"
		return r
	}
	r.Valid = true
	r.Current = found
	r.Effective = slices.Clone(found)
	return r
}

type ProxySample struct {
	Label   string `json:"label"`
	Profile bool   `json:"profile,omitempty"`
	Regular bool   `json:"regular"`
	Managed bool   `json:"managed,omitempty"`
	Text    string `json:"text"`
}
type ProxyCheck struct {
	Files []string `json:"files"`
}

var (
	proxyAssignment = regexp.MustCompile(`(?i)^\s*(?:export\s+)?(?:http|https|ftp|all|rsync)_proxy\s*=\s*(\S+)`)
	proxyLabel      = regexp.MustCompile(`^lab-[A-Za-z0-9_-]{1,64}(?:\.sh)?$`)
)

func proxyUnreachable(value string) bool {
	value, _, _ = strings.Cut(value, ";")
	value = strings.Trim(strings.TrimSpace(value), "\"'")
	if value == "" || strings.ContainsAny(value, "$`@") {
		return false
	}
	if _, rest, ok := strings.Cut(value, "://"); ok {
		value = rest
	}
	if strings.HasPrefix(value, "[") {
		value, _, _ = strings.Cut(value[1:], "]")
	} else if i := strings.IndexAny(value, ":/"); i >= 0 {
		value = value[:i]
	}
	host := strings.TrimRight(strings.ToLower(value), ".")
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	switch labScope(host) {
	case "private4", "loop4", "loop6", "zero4", "zero6", "link4", "shared4":
		return true
	}
	return false
}

// CheckHostProxy inspects only supplied assignment fragments. A match is
// an advisory. No profile is sourced and no variable is expanded.
func CheckHostProxy(samples []ProxySample) ProxyCheck {
	r := ProxyCheck{Files: []string{}}
	for _, profile := range []bool{false, true} {
		for _, f := range samples {
			if f.Profile != profile || !f.Regular || !proxyLabel.MatchString(f.Label) {
				continue
			}
			if profile && (f.Managed || !strings.HasSuffix(f.Label, ".sh")) {
				continue
			}
			for _, line := range observationLines(f.Text) {
				if m := proxyAssignment.FindStringSubmatch(line); len(m) != 0 && proxyUnreachable(m[1]) {
					r.Files = append(r.Files, f.Label)
					if len(r.Files) == 5 {
						return r
					}
					break
				}
			}
		}
	}
	return r
}
