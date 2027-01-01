package vmagent

import (
	"errors"
	"net/http"
	"net/url"
	"testing"
)

func TestParseHTTPProxyTarget(t *testing.T) {
	for _, tc := range []struct {
		name    string
		req     *http.Request
		want    string
		connect bool
	}{
		{name: "http default port", req: mustProxyRequest(t, "GET", "http://example.com/path", ""), want: "egress:example.com:80"},
		{name: "http explicit port", req: mustProxyRequest(t, "GET", "http://example.com:8080/path", ""), want: "egress:example.com:8080"},
		{name: "ipv6 default port", req: mustProxyRequest(t, "GET", "http://[2001:db8::1]/path", ""), want: "egress:[2001:db8::1]:80"},
		{name: "ipv6 explicit port", req: mustProxyRequest(t, "GET", "http://[2001:db8::1]:8080/path", ""), want: "egress:[2001:db8::1]:8080"},
		{name: "connect", req: mustProxyRequest(t, http.MethodConnect, "", "example.com:443"), want: "egress:example.com:443", connect: true},
		{name: "connect ipv6", req: mustProxyRequest(t, http.MethodConnect, "", "[2001:db8::1]:443"), want: "egress:[2001:db8::1]:443", connect: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, connect, err := ParseHTTPProxyTarget(tc.req)
			if err != nil || got != tc.want || connect != tc.connect {
				t.Fatalf("ParseHTTPProxyTarget() = %q, %v, %v, want %q, %v", got, connect, err, tc.want, tc.connect)
			}
		})
	}
}

func TestParseHTTPProxyTargetRejectsUnconfirmedShapes(t *testing.T) {
	for _, tc := range []struct {
		name string
		req  *http.Request
		err  error
	}{
		{name: "nil", req: nil, err: ErrProxyRequestNil},
		{name: "missing connect host", req: mustProxyRequest(t, http.MethodConnect, "", ""), err: ErrProxyRequestHost},
		{name: "https", req: mustProxyRequest(t, "GET", "https://example.com/", ""), err: ErrProxyRequestScheme},
		{name: "relative", req: mustProxyRequest(t, "GET", "/path", ""), err: ErrProxyRequestScheme},
		{name: "user", req: mustProxyRequest(t, "GET", "http://user@example.com/", ""), err: ErrProxyRequestURLParts},
		{name: "query", req: mustProxyRequest(t, "GET", "http://example.com/?x=1", ""), err: ErrProxyRequestURLParts},
		{name: "fragment", req: mustProxyRequest(t, "GET", "http://example.com/#x", ""), err: ErrProxyRequestURLParts},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := ParseHTTPProxyTarget(tc.req)
			if !errors.Is(err, tc.err) {
				t.Fatalf("error = %v, want %v", err, tc.err)
			}
		})
	}
}

func mustProxyRequest(t *testing.T, method, rawURL, host string) *http.Request {
	t.Helper()
	var parsed *url.URL
	if rawURL != "" {
		var err error
		parsed, err = url.Parse(rawURL)
		if err != nil {
			t.Fatal(err)
		}
	}
	return &http.Request{Method: method, URL: parsed, Host: host}
}
