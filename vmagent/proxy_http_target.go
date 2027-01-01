package vmagent

import (
	"errors"
	"net/http"
	"strings"
)

// Request-shape errors are separate from the shared egress policy errors.
var (
	ErrProxyRequestNil      = errors.New("vmagent: nil proxy http request")
	ErrProxyRequestScheme   = errors.New("vmagent: proxy request requires http scheme")
	ErrProxyRequestHost     = errors.New("vmagent: proxy request requires host")
	ErrProxyRequestURLParts = errors.New("vmagent: proxy request has unsupported URL parts")
)

// ParseHTTPProxyTarget extracts and validates the egress target from a server
// request. CONNECT uses the request-line authority verbatim. Ordinary HTTP
// uses URL.Host and defaults to port 80. The path and query stay on the
// request and never enter the target.
//
// Successful parsing grants no permission to open a stream. This helper
// does not resolve names, authorize a station, or open a connection.
func ParseHTTPProxyTarget(req *http.Request) (target string, connect bool, err error) {
	if req == nil {
		return "", false, ErrProxyRequestNil
	}
	connect = req.Method == http.MethodConnect
	authority := req.RequestURI
	if !connect {
		u := req.URL
		if u == nil {
			return "", false, ErrProxyRequestHost
		}
		if u.Scheme != "http" {
			return "", false, ErrProxyRequestScheme
		}
		if u.Host == "" {
			return "", false, ErrProxyRequestHost
		}
		if u.User != nil || u.Opaque != "" || u.Fragment != "" {
			return "", false, ErrProxyRequestURLParts
		}
		authority = u.Host
		if needsHTTPProxyPort(authority) {
			authority += ":80"
		}
	} else if authority == "" {
		return "", true, ErrProxyRequestHost
	}
	target = "egress:" + authority
	if _, _, err := ParseProxyTarget(target); err != nil {
		return "", connect, err
	}
	return target, connect, nil
}

func needsHTTPProxyPort(host string) bool {
	if !strings.Contains(host, ":") {
		return true
	}
	return strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]")
}
