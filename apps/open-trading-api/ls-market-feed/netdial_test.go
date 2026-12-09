package main

import (
	"context"
	"net"
	"testing"
)

func TestIPv4NetworkSelection(t *testing.T) {
	for _, tc := range []struct{ network, addr, want string }{
		{"tcp", "openapi.koreainvestment.com:9443", "tcp4"},
		{"tcp", "210.107.75.32:9443", "tcp4"},
		{"tcp", "[::1]:9443", "tcp"},
		{"tcp4", "[::1]:9443", "tcp4"},
	} {
		if got := ipv4Network(tc.network, tc.addr); got != tc.want {
			t.Fatalf("ipv4Network(%q, %q) = %q, want %q", tc.network, tc.addr, got, tc.want)
		}
	}
}

func TestIPv4DialWrapperNarrowsOnlyHostnames(t *testing.T) {
	var seen string
	wrapped := wrapIPv4Dial(func(_ context.Context, network, _ string) (net.Conn, error) {
		seen = network
		return nil, nil
	})
	_, _ = wrapped(context.Background(), "tcp", "openapi.koreainvestment.com:9443")
	if seen != "tcp4" {
		t.Fatalf("hostname dial network = %q, want tcp4", seen)
	}
	_, _ = wrapped(context.Background(), "tcp", "[::1]:9443")
	if seen != "tcp" {
		t.Fatalf("IPv6 literal dial network = %q, want tcp", seen)
	}
	if ipv4Transport().DialContext == nil {
		t.Fatal("IPv4 transport has no dialer")
	}
}
