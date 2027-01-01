package vmagent

import (
	"errors"
	"testing"
	"wscompute/policy"
)

func TestProxyTargetDelegatesEgressPolicy(t *testing.T) {
	for _, tc := range []struct {
		target string
		host   string
		port   int
	}{
		{"egress:example.com:443", "example.com", 443},
		{"egress:93.184.216.34:80", "93.184.216.34", 80},
		{"egress:[2001:4860:4860::8888]:443", "2001:4860:4860::8888", 443},
	} {
		host, port, err := proxyTarget(tc.target)
		if err != nil || host != tc.host || port != tc.port {
			t.Fatalf("proxyTarget(%q) = %q, %d, %v", tc.target, host, port, err)
		}
		host, port, err = ParseProxyTarget(tc.target)
		if err != nil || host != tc.host || port != tc.port {
			t.Fatalf("ParseProxyTarget(%q) = %q, %d, %v", tc.target, host, port, err)
		}
	}
}

func TestProxyTargetPreservesPolicyRejections(t *testing.T) {
	for _, tc := range []struct {
		target string
		class  error
	}{
		{"", policy.ErrInvalidEgressTarget},
		{"tcp:example.com:443", policy.ErrInvalidEgressTarget},
		{"egress:example.com", policy.ErrInvalidEgressTarget},
		{"egress:example.com:0", policy.ErrInvalidEgressPort},
		{"egress:example.com:65536", policy.ErrInvalidEgressPort},
		{"egress:bad_name:443", policy.ErrInvalidEgressName},
		{"egress:10.0.0.1:443", policy.ErrBlockedEgressIP},
		{"egress:[2001:db8::1]:443", policy.ErrBlockedEgressIP},
	} {
		_, _, err := proxyTarget(tc.target)
		if err == nil {
			t.Fatalf("proxyTarget(%q) accepted", tc.target)
		}
		if !errors.Is(err, tc.class) {
			t.Fatalf("proxyTarget(%q) error=%v class=%v", tc.target, err, tc.class)
		}
	}
}
