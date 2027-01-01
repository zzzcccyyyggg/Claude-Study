package pcagent

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"strings"
	"testing"
	"wscompute/policy"
)

func TestDialEgressWithSkipsBlockedDNSAnswers(t *testing.T) {
	var calls []string
	lookup := func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{
			netip.MustParseAddr("10.0.0.7"),
			netip.MustParseAddr("93.184.216.34"),
		}, nil
	}
	left, right := net.Pipe()
	defer right.Close()
	dial := func(_ context.Context, network, address string) (net.Conn, error) {
		calls = append(calls, network+" "+address)
		return left, nil
	}
	conn, err := dialEgressWith(context.Background(), "example.com", 443, lookup, dial)
	if err != nil || conn != left {
		t.Fatalf("conn=%v err=%v", conn, err)
	}
	_ = conn.Close()
	if len(calls) != 1 || calls[0] != "tcp 93.184.216.34:443" {
		t.Fatalf("calls=%v", calls)
	}
}

func TestDialEgressWithRejectsAllBlockedDNSAnswers(t *testing.T) {
	dialed := false
	lookup := func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("127.0.0.1"), netip.MustParseAddr("192.0.2.9")}, nil
	}
	dial := func(context.Context, string, string) (net.Conn, error) {
		dialed = true
		return nil, nil
	}
	_, err := dialEgressWith(context.Background(), "example.com", 443, lookup, dial)
	if !errors.Is(err, policy.ErrBlockedEgressIP) && !strings.Contains(err.Error(), "blocked egress") {
		t.Fatalf("err=%v", err)
	}
	if dialed {
		t.Fatal("dialed a blocked answer")
	}
}

func TestDialEgressWithLiteralChecksBeforeDial(t *testing.T) {
	dialed := false
	dial := func(context.Context, string, string) (net.Conn, error) {
		dialed = true
		return nil, nil
	}
	_, err := dialEgressWith(context.Background(), "10.0.0.7", 443, nil, dial)
	if !errors.Is(err, policy.ErrBlockedEgressIP) && !strings.Contains(err.Error(), "blocked egress") {
		t.Fatalf("err=%v", err)
	}
	if dialed {
		t.Fatal("dialed a blocked literal")
	}
}

func TestDialEgressWithHonorsContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	lookup := func(ctx context.Context, _, _ string) ([]netip.Addr, error) {
		return nil, ctx.Err()
	}
	_, err := dialEgressWith(ctx, "example.com", 443, lookup, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err=%v", err)
	}
}

func TestDialEgressWithPreservesDialError(t *testing.T) {
	want := errors.New("connection refused")
	lookup := func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	}
	dial := func(context.Context, string, string) (net.Conn, error) { return nil, want }
	_, err := dialEgressWith(context.Background(), "example.com", 443, lookup, dial)
	if !errors.Is(err, want) {
		t.Fatalf("err=%v", err)
	}
	if err == nil || errors.Is(err, io.EOF) {
		t.Fatalf("unexpected error=%v", err)
	}
}
