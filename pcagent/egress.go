package pcagent

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strconv"
	"time"
	"wscompute/policy"
)

const egressDialTimeout = 5 * time.Second

type lookupEgressIP func(context.Context, string, string) ([]netip.Addr, error)
type dialEgressTCP func(context.Context, string, string) (net.Conn, error)

// DialEgress is the explicit live egress dialer recovered from pc-agent.  It
// is not wired into the default offline Run path.  DNS answers are checked
// before opening a socket so a name cannot silently resolve into a blocked
// address range.
func DialEgress(ctx context.Context, host string, port int) (net.Conn, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	d := net.Dialer{Timeout: egressDialTimeout}
	return dialEgressWith(ctx, host, port, net.DefaultResolver.LookupNetIP, d.DialContext)
}

func dialEgressWith(ctx context.Context, host string, port int, lookup lookupEgressIP, dial dialEgressTCP) (net.Conn, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := policy.CheckName(host, port); err != nil {
		return nil, err
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		if err := policy.CheckIP(addr); err != nil {
			return nil, err
		}
		if dial == nil {
			return nil, errors.New("pcagent: egress dialer unavailable")
		}
		return dial(ctx, "tcp", net.JoinHostPort(addr.String(), strconv.Itoa(port)))
	}
	if lookup == nil {
		return nil, errors.New("pcagent: egress resolver unavailable")
	}
	ips, err := lookup(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	var last error
	for _, addr := range ips {
		if err := policy.CheckIP(addr); err != nil {
			last = err
			continue
		}
		if dial == nil {
			return nil, errors.New("pcagent: egress dialer unavailable")
		}
		conn, err := dial(ctx, "tcp", net.JoinHostPort(addr.String(), strconv.Itoa(port)))
		if err == nil {
			return conn, nil
		}
		last = err
	}
	if last == nil {
		last = errors.New("pcagent: no permitted egress address")
	}
	return nil, last
}
