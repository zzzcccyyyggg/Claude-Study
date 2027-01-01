package vmagent

import "wscompute/policy"

// proxyTarget validates the mux target used by the guest egress stream. The
// live vm-agent delegates this decision to policy.ParseEgressTarget before it
// opens a relay. Keeping the parser pure lets callers reject malformed or
// blocked targets without DNS, dialing, listeners, or side effects.
func proxyTarget(target string) (string, int, error) {
	return policy.ParseEgressTarget(target)
}

// ParseProxyTarget exposes the same offline validation for adapters and tests.
// It deliberately returns only the validated host and TCP port.
func ParseProxyTarget(target string) (string, int, error) {
	return proxyTarget(target)
}
