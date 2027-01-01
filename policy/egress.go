// Package policy contains the small, shared policy checks used by the
// computer-side agents.  The checks are deliberately pure.  They do not
// resolve names or open sockets.
package policy

import (
	"errors"
	"fmt"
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
	ErrBlockedEgressIP     = errors.New("policy: blocked egress address")
)

// ParseEgressTarget parses the wire form used by pc-agent.  The binary uses
// the egress: prefix and returns a host, a numeric TCP port, and an error.
// Bracketed IPv6 targets follow net.SplitHostPort semantics.
func ParseEgressTarget(target string) (string, int, error) {
	if !strings.HasPrefix(target, "egress:") {
		return "", 0, ErrInvalidEgressTarget
	}
	body := strings.TrimPrefix(target, "egress:")
	if body == "" || len(body) > maxEgressTarget || !utf8.ValidString(body) {
		return "", 0, ErrInvalidEgressTarget
	}
	var host, portText string
	if strings.HasPrefix(body, "[") {
		close := strings.IndexByte(body, ']')
		if close < 0 || close+1 >= len(body) || body[close+1] != ':' {
			return "", 0, ErrInvalidEgressTarget
		}
		host = body[1:close]
		portText = body[close+2:]
	} else {
		// Split on the final colon, then reject any remaining colon so an
		// unbracketed IPv6 literal cannot be mistaken for host:port.
		cut := strings.LastIndexByte(body, ':')
		if cut <= 0 || cut == len(body)-1 {
			return "", 0, ErrInvalidEgressTarget
		}
		host, portText = body[:cut], body[cut+1:]
		if strings.Contains(host, ":") {
			return "", 0, ErrInvalidEgressTarget
		}
	}
	if host == "" || strings.Contains(host, "[") || strings.Contains(host, "]") || strings.Contains(portText, ":") {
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

// CheckName validates a host name and port without doing DNS resolution.
// Literal IP addresses are passed through CheckIP.  Names use the ordinary
// DNS presentation form with ASCII labels and no leading/trailing hyphens.
func CheckName(host string, port int) error {
	if host == "" || len(host) > 254 || port < 1 || port > 65535 || !utf8.ValidString(host) {
		if port < 1 || port > 65535 {
			return ErrInvalidEgressPort
		}
		return ErrInvalidEgressName
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		return CheckIP(addr)
	}
	if strings.HasSuffix(host, ".") {
		host = strings.TrimSuffix(host, ".")
	}
	if host == "" || len(host) > 253 {
		return ErrInvalidEgressName
	}
	for _, label := range strings.Split(host, ".") {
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
	return nil
}

// CheckIP rejects addresses that cannot be used as a public egress target.
// This is intentionally stricter than netip.Addr.IsGlobalUnicast because Go
// treats RFC1918 and carrier-grade NAT space as global unicast.
func CheckIP(addr netip.Addr) error {
	if !addr.IsValid() || !addr.IsGlobalUnicast() || addr.IsPrivate() || addr.IsLoopback() || addr.IsLinkLocalUnicast() || addr.IsUnspecified() || addr.IsMulticast() {
		return ErrBlockedEgressIP
	}
	blocked := []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"),
		netip.MustParsePrefix("127.0.0.0/8"),
		netip.MustParsePrefix("169.254.0.0/16"),
		netip.MustParsePrefix("100.64.0.0/10"),
		netip.MustParsePrefix("192.0.0.0/24"),
		netip.MustParsePrefix("192.0.2.0/24"),
		netip.MustParsePrefix("192.88.99.0/24"),
		netip.MustParsePrefix("198.18.0.0/15"),
		netip.MustParsePrefix("198.51.100.0/24"),
		netip.MustParsePrefix("203.0.113.0/24"),
		netip.MustParsePrefix("224.0.0.0/4"),
		netip.MustParsePrefix("240.0.0.0/4"),
		netip.MustParsePrefix("168.63.129.16/32"),
		netip.MustParsePrefix("2001:db8::/32"),
	}
	for _, p := range blocked {
		if p.Contains(addr) {
			return fmt.Errorf("%w: %s", ErrBlockedEgressIP, p)
		}
	}
	return nil
}
