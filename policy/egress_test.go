package policy

import (
	"errors"
	"net/netip"
	"strings"
	"testing"
)

func TestParseEgressTarget(t *testing.T) {
	for _, tc := range []struct {
		in   string
		host string
		port int
	}{
		{"egress:example.com:443", "example.com", 443},
		{"egress:ExAmPle.COM.:65535", "ExAmPle.COM.", 65535},
		{"egress:93.184.216.34:80", "93.184.216.34", 80},
		{"egress:[2001:4860:4860::8888]:443", "2001:4860:4860::8888", 443},
	} {
		host, port, err := ParseEgressTarget(tc.in)
		if err != nil || host != tc.host || port != tc.port {
			t.Fatalf("ParseEgressTarget(%q) = %q, %d, %v", tc.in, host, port, err)
		}
	}
}

func TestParseEgressTargetRejects(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want error
	}{
		{"", ErrInvalidEgressTarget},
		{"listen:example.com:443", ErrInvalidEgressTarget},
		{"egress:example.com", ErrInvalidEgressTarget},
		{"egress:[example.com]:443", ErrInvalidEgressTarget},
		{"egress:[93.184.216.34]:443", ErrInvalidEgressTarget},
		{"egress:2001:4860:4860::8888:443", ErrInvalidEgressTarget},
		{"egress:example.com:0", ErrInvalidEgressPort},
		{"egress:example.com:65536", ErrInvalidEgressPort},
		{"egress:example.com:080", ErrInvalidEgressPort},
		{"egress:example.com:+80", ErrInvalidEgressPort},
		{"egress:example.com:443/path", ErrInvalidEgressPort},
		{"egress:bad_name:443", ErrInvalidEgressName},
		{"egress:server.internal:443", ErrBlockedEgressName},
		{"egress:10.0.0.1:443", ErrBlockedEgressIP},
		{"egress:[2001:db8::1]:443", ErrBlockedEgressIP},
		{"egress:[::ffff:192.0.2.1]:443", ErrBlockedEgressIP},
		{"egress:[2001:4860:4860::8888%eth0]:443", ErrBlockedEgressIP},
	} {
		host, port, err := ParseEgressTarget(tc.in)
		if host != "" || port != 0 || !errors.Is(err, tc.want) {
			t.Errorf("ParseEgressTarget(%q) = %q, %d, %v, want empty target and %v", tc.in, host, port, err, tc.want)
		}
		wantBlocked := tc.want == ErrBlockedEgressName || tc.want == ErrBlockedEgressIP
		if errors.Is(err, ErrBlockedEgress) != wantBlocked {
			t.Errorf("ParseEgressTarget(%q) error class = %v, want blocked=%t", tc.in, err, wantBlocked)
		}
	}
}

func TestCheckNameSyntax(t *testing.T) {
	for _, host := range []string{
		"", "host", "host.", ".example", "example..com", "example.com..",
		"-test.example", "test-.example", "ex_ample.com", "a.例", "\xff.example",
		"example.123", "example.0XfF.", "example.0x", "192.0.2.1.",
		strings.Repeat("a", 64) + ".test",
	} {
		if err := CheckName(host, 443); !errors.Is(err, ErrInvalidEgressName) {
			t.Errorf("CheckName(%q) = %v, want invalid name", host, err)
		}
	}
	for _, port := range []int{-1, 0, 65536} {
		if err := CheckName("example.com", port); !errors.Is(err, ErrInvalidEgressPort) {
			t.Errorf("CheckName port %d = %v", port, err)
		}
	}
}

func TestParseEgressTargetLength(t *testing.T) {
	name := strings.Repeat(strings.Repeat("a", 63)+".", 3) + strings.Repeat("b", 61)
	for _, host := range []string{name, name + "."} {
		got, port, err := ParseEgressTarget("egress:" + host + ":65535")
		if err != nil || got != host || port != 65535 {
			t.Fatalf("valid host length %d rejected: %q, %d, %v", len(host), got, port, err)
		}
	}
	if err := CheckName(name+"b", 1); !errors.Is(err, ErrInvalidEgressName) {
		t.Fatalf("overlong name = %v", err)
	}
	if _, _, err := ParseEgressTarget("egress:" + name + "b.:65535"); !errors.Is(err, ErrInvalidEgressTarget) {
		t.Fatalf("overlong authority = %v", err)
	}
}

func TestCheckNameDeniedSuffixes(t *testing.T) {
	for _, suffix := range []string{
		"localhost", "local", "home.arpa", "internal",
		"anthropic.com", "claude.ai", "claude.com", "openai.com", "chatgpt.com",
		"openai.azure.com", "generativelanguage.googleapis.com", "aiplatform.googleapis.com",
		"deepseek.com", "dashscope.aliyuncs.com", "dashscope-intl.aliyuncs.com",
		"dashscope-us.aliyuncs.com", "maas.aliyuncs.com", "moonshot.cn", "moonshot.ai",
		"kimi.com", "bigmodel.cn", "z.ai", "ark.cn-beijing.volces.com",
		"ark.ap-southeast.bytepluses.com", "mistral.ai", "x.ai", "openrouter.ai", "groq.com",
		"test-aiplatform.googleapis.com",
	} {
		for _, host := range []string{suffix, "node.child." + strings.ToUpper(suffix) + "."} {
			want := ErrBlockedEgressName
			if !strings.Contains(host, ".") {
				// Single-label names fail syntax validation before the suffix table.
				want = ErrInvalidEgressName
			}
			if err := CheckName(host, 443); !errors.Is(err, want) {
				t.Errorf("CheckName(%q) = %v, want %v", host, err, want)
			}
		}
	}
}

func TestCheckIP(t *testing.T) {
	if err := CheckIP(netip.Addr{}); !errors.Is(err, ErrBlockedEgressIP) {
		t.Errorf("invalid address = %v", err)
	}
	for _, in := range []string{
		"0.1.2.3", "10.0.0.1", "100.64.0.1", "127.0.0.1", "168.63.129.16", "169.254.0.1",
		"192.0.0.1", "192.0.2.1", "192.88.99.1", "198.19.0.1", "198.51.100.1",
		"203.0.113.1", "224.0.0.1", "240.0.0.1", "::", "::1", "fc00::1", "fe80::1", "ff02::1",
		"::ffff:100.64.0.1", "::ffff:168.63.129.16", "::ffff:198.51.100.1",
		"64:ff9b::1", "2001::1", "2001:1ff::1", "2001:db8::1", "2002::1", "3ffe::1", "3fff:fff::1",
		"4000::1", "2001:4860:4860::8888%eth0",
	} {
		if err := CheckIP(netip.MustParseAddr(in)); !errors.Is(err, ErrBlockedEgressIP) || !errors.Is(err, ErrBlockedEgress) {
			t.Fatalf("CheckIP(%s) = %v", in, err)
		}
	}
	for _, in := range []string{"93.184.216.34", "2001:4860:4860::8888"} {
		if err := CheckIP(netip.MustParseAddr(in)); err != nil {
			t.Errorf("CheckIP(%s) = %v", in, err)
		}
	}
}
