package policy

import (
	"errors"
	"net/netip"
	"testing"
)

func TestParseEgressTarget(t *testing.T) {
	for _, tc := range []struct {
		in   string
		host string
		port int
	}{
		{"egress:example.com:443", "example.com", 443},
		{"egress:93.184.216.34:80", "93.184.216.34", 80},
		{"egress:[2001:4860:4860::8888]:443", "2001:4860:4860::8888", 443},
	} {
		host, port, err := ParseEgressTarget(tc.in)
		if err != nil || host != tc.host || port != tc.port {
			t.Fatalf("ParseEgressTarget(%q) = %q, %d, %v", tc.in, host, port, err)
		}
	}
	for _, in := range []string{"", "listen:example.com:443", "egress:example.com", "egress:example.com:0", "egress:example.com:65536", "egress:bad_name:443", "egress:10.0.0.1:443", "egress:[2001:db8::1]:443"} {
		if _, _, err := ParseEgressTarget(in); err == nil {
			t.Fatalf("ParseEgressTarget(%q) accepted an invalid target", in)
		}
	}
}

func TestCheckIP(t *testing.T) {
	for _, in := range []string{"10.0.0.1", "100.64.0.1", "192.0.2.1", "127.0.0.1", "::1", "2001:db8::1"} {
		if err := CheckIP(netip.MustParseAddr(in)); !errors.Is(err, ErrBlockedEgressIP) {
			t.Fatalf("CheckIP(%s) = %v", in, err)
		}
	}
	if err := CheckIP(netip.MustParseAddr("93.184.216.34")); err != nil {
		t.Fatalf("public address rejected: %v", err)
	}
}
