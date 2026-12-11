// Package netdial pins outbound broker traffic to IPv4 unless the caller named
// an explicit IPv6 literal. The deployed containers have no IPv6 address, so
// letting the resolver emit AAAA queries at a network that never answers them
// adds multi-second DNS stalls to every new connection.
package netdial

import (
	"context"
	"net"
	"net/http"
	"net/netip"
	"time"
)

// Network narrows a "tcp" dial to "tcp4" for hostnames and IPv4 literals. An
// explicit IPv6 literal (including zone forms) keeps the caller's network so
// loopback IPv6 endpoints keep working. Non-TCP networks are untouched.
func Network(network, addr string) string {
	if network != "tcp" {
		return network
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return "tcp4"
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		// A hostname (the normal broker case) is resolved over IPv4 only.
		return "tcp4"
	}
	if ip.Unmap().Is4() {
		return "tcp4"
	}
	return network
}

// DialContext keeps the zero-value net.Dialer semantics and only narrows the
// network. Callers that need timeout/keep-alive/resolver settings should wrap
// their own dialer with WrapDialContext instead.
func DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, Network(network, addr), addr)
}

// WrapDialContext preserves the base dialer's timeout, keep-alive, resolver
// and control hooks while narrowing the network before the actual dial.
func WrapDialContext(base func(ctx context.Context, network, addr string) (net.Conn, error)) func(ctx context.Context, network, addr string) (net.Conn, error) {
	if base == nil {
		base = (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		return base(ctx, Network(network, addr), addr)
	}
}

// Transport clones base (keeping every timeout, keep-alive and proxy setting)
// and wraps its existing dialer with IPv4 selection.
func Transport(base *http.Transport) *http.Transport {
	clone := base.Clone()
	clone.DialContext = WrapDialContext(clone.DialContext)
	return clone
}

// NewTransport clones http.DefaultTransport and pins its dialer to IPv4.
func NewTransport() *http.Transport {
	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		base = &http.Transport{}
	}
	return Transport(base)
}
