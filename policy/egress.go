// Package policy contains the small, shared policy checks used by the
// computer-side agents.  The checks are deliberately pure.  They do not
// resolve names or open sockets.
package policy

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"unicode/utf8"
)

const maxEgressTarget = 260

var (
	ErrInvalidEgressTarget = errors.New("policy: invalid egress target")
	ErrInvalidEgressName   = errors.New("policy: invalid egress name")
	ErrInvalidEgressPort   = errors.New("policy: invalid egress port")
	ErrBlockedEgress       = errors.New("policy: blocked egress")
	ErrBlockedEgressName   = fmt.Errorf("%w name", ErrBlockedEgress)
	ErrBlockedEgressIP     = fmt.Errorf("%w address", ErrBlockedEgress)
)

// ParseEgressTarget validates the wire form shared by pc-agent and vm-agent.
// The authority must round-trip exactly, including IPv6 brackets and the
// decimal port. Preserve the original host spelling on success.
func ParseEgressTarget(target string) (string, int, error) {
	body, ok := strings.CutPrefix(target, "egress:")
	if !ok || body == "" || len(body) > maxEgressTarget || !utf8.ValidString(body) {
		return "", 0, ErrInvalidEgressTarget
	}
	host, portText, err := net.SplitHostPort(body)
	if err != nil || host == "" || net.JoinHostPort(host, portText) != body {
		return "", 0, ErrInvalidEgressTarget
	}
	if portText == "" || len(portText) > 5 {
		return "", 0, ErrInvalidEgressPort
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 || strconv.Itoa(port) != portText {
		return "", 0, ErrInvalidEgressPort
	}
	if err := CheckName(host, port); err != nil {
		return "", 0, err
	}
	return host, port, nil
}

// Exact suffixes from the installed policy's 28-entry table. Match only
// complete DNS labels after validating and normalizing the input.
var blockedEgressNames = map[string]bool{
	"localhost":                         true,
	"local":                             true,
	"home.arpa":                         true,
	"internal":                          true,
	"anthropic.com":                     true,
	"claude.ai":                         true,
	"claude.com":                        true,
	"openai.com":                        true,
	"chatgpt.com":                       true,
	"openai.azure.com":                  true,
	"generativelanguage.googleapis.com": true,
	"aiplatform.googleapis.com":         true,
	"deepseek.com":                      true,
	"dashscope.aliyuncs.com":            true,
	"dashscope-intl.aliyuncs.com":       true,
	"dashscope-us.aliyuncs.com":         true,
	"maas.aliyuncs.com":                 true,
	"moonshot.cn":                       true,
	"moonshot.ai":                       true,
	"kimi.com":                          true,
	"bigmodel.cn":                       true,
	"z.ai":                              true,
	"ark.cn-beijing.volces.com":         true,
	"ark.ap-southeast.bytepluses.com":   true,
	"mistral.ai":                        true,
	"x.ai":                              true,
	"openrouter.ai":                     true,
	"groq.com":                          true,
}

// CheckName validates a host name and port without doing DNS resolution.
// Literal IP addresses are passed through CheckIP. DNS names must have at
// least two ASCII labels and a nonnumeric final label.
func CheckName(host string, port int) error {
	if port < 1 || port > 65535 {
		return ErrInvalidEgressPort
	}
	if host == "" || len(host) > 254 || !utf8.ValidString(host) {
		return ErrInvalidEgressName
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		return CheckIP(addr)
	}
	host = strings.TrimSuffix(host, ".")
	if len(host) > 253 || !strings.Contains(host, ".") {
		return ErrInvalidEgressName
	}
	for label := range strings.SplitSeq(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return ErrInvalidEgressName
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' {
				continue
			}
			return ErrInvalidEgressName
		}
	}
	host = strings.ToLower(host)
	last := host[strings.LastIndexByte(host, '.')+1:]
	if strings.Trim(last, "0123456789") == "" ||
		(strings.HasPrefix(last, "0x") && strings.Trim(last[2:], "0123456789abcdef") == "") {
		return ErrInvalidEgressName
	}
	if strings.HasSuffix(host, "-aiplatform.googleapis.com") {
		return ErrBlockedEgressName
	}
	for host != "" {
		if blockedEgressNames[host] {
			return ErrBlockedEgressName
		}
		_, host, _ = strings.Cut(host, ".")
	}
	return nil
}

var globalIPv6 = netip.MustParsePrefix("2000::/3")

var blockedEgressPrefixes = [...]netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("168.63.129.16/32"),
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("224.0.0.0/4"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3ffe::/16"),
	netip.MustParsePrefix("3fff::/20"),
}

// CheckIP rejects addresses that cannot be used as a public egress target.
// This is intentionally stricter than netip.Addr.IsGlobalUnicast because Go
// treats RFC1918 and carrier-grade NAT space as global unicast.
func CheckIP(addr netip.Addr) error {
	if !addr.IsValid() || addr.Zone() != "" {
		return ErrBlockedEgressIP
	}
	addr = addr.Unmap()
	if !addr.IsGlobalUnicast() || addr.IsPrivate() || addr.IsLoopback() || addr.IsLinkLocalUnicast() || addr.IsUnspecified() || addr.IsMulticast() {
		return ErrBlockedEgressIP
	}
	if addr.Is6() && !globalIPv6.Contains(addr) {
		return ErrBlockedEgressIP
	}
	for _, p := range blockedEgressPrefixes {
		if p.Contains(addr) {
			return fmt.Errorf("%w: %s", ErrBlockedEgressIP, p)
		}
	}
	return nil
}
