package vmagent

import (
	"errors"
	"net/http"
	"strings"
)

// Errors returned by ParseHTTPProxyTarget. The function is deliberately pure.
// It only converts the request shape observed in the guest proxy into the
// mux target string and never resolves, dials, or checks station authorization.
var (
	ErrProxyRequestNil      = errors.New("vmagent: nil proxy http request")
	ErrProxyRequestScheme   = errors.New("vmagent: proxy request requires http scheme")
	ErrProxyRequestHost     = errors.New("vmagent: proxy request requires host")
	ErrProxyRequestURLParts = errors.New("vmagent: proxy request has unsupported URL parts")
)

// ParseHTTPProxyTarget reproduces the target-shape portion of the original
// guest proxy. It returns an egress target suitable for mux.Session.Open and a
// flag identifying CONNECT. Ordinary requests must use an absolute http URL,
// must have a host, and must not contain user information, a query, or a
// fragment. A missing ordinary HTTP port is filled with 80. CONNECT keeps the
// request host exactly as supplied so a missing port remains visible to the
// policy parser instead of being guessed here.
//
// This helper has no side effects. Authorization, DNS, dialing and CONNECT
// hijacking remain explicit caller responsibilities.
func ParseHTTPProxyTarget(req *http.Request) (target string, connect bool, err error) {
	if req == nil {
		return "", false, ErrProxyRequestNil
	}
	if req.Method == http.MethodConnect {
		if req.Host == "" {
			return "", true, ErrProxyRequestHost
		}
		return "egress:" + req.Host, true, nil
	}
	if req.URL == nil {
		return "", false, ErrProxyRequestHost
	}
	if req.URL.Scheme != "http" {
		return "", false, ErrProxyRequestScheme
	}
	if req.URL.Host == "" {
		return "", false, ErrProxyRequestHost
	}
	if req.URL.User != nil || req.URL.RawQuery != "" || req.URL.Fragment != "" {
		return "", false, ErrProxyRequestURLParts
	}
	host := req.URL.Host
	if needsHTTPProxyPort(host) {
		host += ":80"
	}
	return "egress:" + host, false, nil
}

func needsHTTPProxyPort(host string) bool {
	if !strings.Contains(host, ":") {
		return true
	}
	return strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]")
}
