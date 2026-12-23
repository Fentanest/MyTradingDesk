// IPv4-only outbound dialing for this container. The deployed network has no
// IPv6 address, so AAAA lookups at an unreachable resolver stall every new
// broker connection. Explicit IPv6 literals keep their original network.
package main

import (
	"context"
	"net"
	"net/http"

	"github.com/fentanest/mytradingdesk/pkg/svckit/netdial"
)

func ipv4Network(network, addr string) string {
	return netdial.IPv4Network(network, addr)
}

func wrapIPv4Dial(base func(ctx context.Context, network, addr string) (net.Conn, error)) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return netdial.WrapIPv4Dial(base)
}

func ipv4Transport() *http.Transport {
	return netdial.IPv4Transport()
}
