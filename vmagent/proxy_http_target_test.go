package vmagent

import (
	"bufio"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"wscompute/policy"
)

func TestParseHTTPProxyTarget(t *testing.T) {
	for _, tc := range []struct {
		name    string
		line    string
		want    string
		connect bool
	}{
		{"http default port", "GET http://example.com/path", "egress:example.com:80", false},
		{"http explicit port", "POST http://example.com:8080/path", "egress:example.com:8080", false},
		{"query and escaped path", "GET http://ExAmPle.COM./a%2Fb?q=1&x=2", "egress:ExAmPle.COM.:80", false},
		{"empty query", "GET http://example.com/path?", "egress:example.com:80", false},
		{"ipv6 default port", "GET http://[2001:4860:4860::8888]/path", "egress:[2001:4860:4860::8888]:80", false},
		{"ipv6 explicit port", "GET http://[2001:4860:4860::8888]:8080/path", "egress:[2001:4860:4860::8888]:8080", false},
		{"connect", "CONNECT example.com:443", "egress:example.com:443", true},
		{"connect ipv6", "CONNECT [2001:4860:4860::8888]:443", "egress:[2001:4860:4860::8888]:443", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := tc.line + " HTTP/1.1\r\nHost: other.example\r\n\r\n"
			req, err := http.ReadRequest(bufio.NewReader(strings.NewReader(raw)))
			if err != nil {
				t.Fatal(err)
			}
			defer req.Body.Close()
			// A server adapter may have populated Host independently.
			req.Host = "other.example:8081"
			before := *req.URL
			got, connect, err := ParseHTTPProxyTarget(req)
			if err != nil || got != tc.want || connect != tc.connect {
				t.Fatalf("ParseHTTPProxyTarget() = %q, %v, %v, want %q, %v", got, connect, err, tc.want, tc.connect)
			}
			if *req.URL != before || req.Host != "other.example:8081" {
				t.Fatalf("request was modified: %v", req.URL)
			}
		})
	}
}

func TestParseHTTPProxyTargetRejects(t *testing.T) {
	connectReq := func(authority string) *http.Request {
		return &http.Request{Method: http.MethodConnect, RequestURI: authority, Host: "example.com:443"}
	}
	plain := func(rawURL string) *http.Request {
		t.Helper()
		u, err := url.Parse(rawURL)
		if err != nil {
			t.Fatal(err)
		}
		return &http.Request{Method: http.MethodGet, URL: u, Host: "example.com"}
	}
	for _, tc := range []struct {
		name string
		req  *http.Request
		err  error
	}{
		{"nil", nil, ErrProxyRequestNil},
		{"missing URL", &http.Request{Method: http.MethodGet}, ErrProxyRequestHost},
		{"missing URL host", plain("http:///path"), ErrProxyRequestHost},
		{"https", plain("https://example.com/"), ErrProxyRequestScheme},
		{"relative", plain("/path"), ErrProxyRequestScheme},
		{"user", plain("http://user@example.com/"), ErrProxyRequestURLParts},
		{"opaque", &http.Request{URL: &url.URL{Scheme: "http", Host: "example.com", Opaque: "value"}}, ErrProxyRequestURLParts},
		{"fragment", plain("http://example.com/?x=1#x"), ErrProxyRequestURLParts},
		{"port", plain("http://example.com:080/"), policy.ErrInvalidEgressPort},
		{"bracketed name", &http.Request{URL: &url.URL{Scheme: "http", Host: "[example.com]"}}, policy.ErrInvalidEgressTarget},
		{"reserved ipv6", plain("http://[2001:db8::1]/"), policy.ErrBlockedEgressIP},
		{"blocked name", plain("http://node.local/?q=1"), policy.ErrBlockedEgressName},
		{"blocked address", plain("http://127.0.0.1/"), policy.ErrBlockedEgressIP},
		{"missing request URI", connectReq(""), ErrProxyRequestHost},
		{"missing port", connectReq("example.com"), policy.ErrInvalidEgressTarget},
		{"invalid port", connectReq("example.com:65536"), policy.ErrInvalidEgressPort},
		{"connect path", connectReq("example.com:443/path"), policy.ErrInvalidEgressPort},
		{"connect query", connectReq("example.com:443?q"), policy.ErrInvalidEgressPort},
		{"connect absolute URI", connectReq("http://example.com:443"), policy.ErrInvalidEgressTarget},
		{"connect blocked name", connectReq("node.internal:443"), policy.ErrBlockedEgressName},
		{"connect blocked ip", connectReq("[2001:db8::1]:443"), policy.ErrBlockedEgressIP},
		{"case sensitive method", &http.Request{Method: "connect", RequestURI: "example.com:443"}, ErrProxyRequestHost},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target, connect, err := ParseHTTPProxyTarget(tc.req)
			wantConnect := tc.req != nil && tc.req.Method == http.MethodConnect
			if target != "" || connect != wantConnect || !errors.Is(err, tc.err) {
				t.Fatalf("got %q, %t, %v, want empty target, %t, %v", target, connect, err, wantConnect, tc.err)
			}
		})
	}
}
