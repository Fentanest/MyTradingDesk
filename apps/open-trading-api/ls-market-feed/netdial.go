// IPv4-only outbound dialing for this container. The deployed network has no
// IPv6 address, so AAAA lookups at an unreachable resolver stall every new
// broker connection. Explicit IPv6 literals keep their original network.
package main

import (
	"context"
	"net"
	"net/http"
	"net/netip"
	"time"
)

func ipv4Network(network, addr string) string {
	if network != "tcp" {
		return network
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return "tcp4"
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return "tcp4"
	}
	if ip.Unmap().Is4() {
		return "tcp4"
	}
	return network
}

func wrapIPv4Dial(base func(ctx context.Context, network, addr string) (net.Conn, error)) func(ctx context.Context, network, addr string) (net.Conn, error) {
	if base == nil {
		base = (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		return base(ctx, ipv4Network(network, addr), addr)
	}
}

func ipv4Transport() *http.Transport {
	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		base = &http.Transport{}
	}
	t := base.Clone()
	t.DialContext = wrapIPv4Dial(t.DialContext)
	return t
}
