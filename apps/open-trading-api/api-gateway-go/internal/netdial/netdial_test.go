package netdial

import (
	"context"
	"encoding/binary"
	"net"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

func TestNetworkSelection(t *testing.T) {
	for _, tc := range []struct{ network, addr, want string }{
		{"tcp", "openapi.koreainvestment.com:9443", "tcp4"},
		{"tcp", "210.107.75.32:9443", "tcp4"},
		{"tcp", "[::ffff:210.107.75.32]:9443", "tcp4"},
		{"tcp", "[::1]:443", "tcp"},
		{"tcp", "[2001:db8::1]:443", "tcp"},
		{"tcp4", "[::1]:443", "tcp4"},
		{"udp", "example.com:53", "udp"},
	} {
		if got := Network(tc.network, tc.addr); got != tc.want {
			t.Fatalf("Network(%q, %q) = %q, want %q", tc.network, tc.addr, got, tc.want)
		}
	}
}

// The deployed containers reach DNS through a path that never answers AAAA.
// This reproduces the stall with a loopback UDP resolver: A is answered at
// once and AAAA is dropped. The IPv4 dial must finish without any AAAA query;
// the untouched "tcp" network must emit one and fail within the deadline.
func TestIPv4DialDropsAAAAOnUnansweredResolver(t *testing.T) {
	tcpListener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer tcpListener.Close()
	go func() {
		for {
			conn, err := tcpListener.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	port := strconv.Itoa(tcpListener.Addr().(*net.TCPAddr).Port)
	addr := "fixture.invalid:" + port

	dnsConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	var queriesA, queriesAAAA atomic.Int32
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		serveMockDNS(dnsConn, &queriesA, &queriesAAAA)
	}()
	defer func() {
		_ = dnsConn.Close()
		<-stopped
	}()

	resolver := &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "udp4", dnsConn.LocalAddr().String())
		},
	}
	base := &net.Dialer{Timeout: 2 * time.Second, Resolver: resolver}
	ipv4Dial := WrapDialContext(base.DialContext)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	started := time.Now()
	conn, err := ipv4Dial(ctx, "tcp", addr)
	elapsed := time.Since(started)
	if err != nil {
		t.Fatalf("IPv4 dial failed: %v (A=%d AAAA=%d)", err, queriesA.Load(), queriesAAAA.Load())
	}
	_ = conn.Close()
	if elapsed >= 200*time.Millisecond {
		t.Fatalf("IPv4 dial took %v; the A answer alone must complete immediately", elapsed)
	}
	if queriesA.Load() == 0 {
		t.Fatal("mock resolver saw no A query")
	}
	if got := queriesAAAA.Load(); got != 0 {
		t.Fatalf("IPv4 dial emitted %d AAAA queries", got)
	}

	// Control: the original "tcp" network asks AAAA, gets nothing, and stalls.
	queriesA.Store(0)
	queriesAAAA.Store(0)
	short, cancelShort := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancelShort()
	if conn, err := base.DialContext(short, "tcp", addr); err == nil {
		_ = conn.Close()
		t.Fatal("unmodified tcp dial unexpectedly succeeded while AAAA was dropped")
	}
	if queriesAAAA.Load() == 0 {
		t.Fatal("control tcp dial did not emit an AAAA query")
	}
}

func serveMockDNS(conn *net.UDPConn, queriesA, queriesAAAA *atomic.Int32) {
	buf := make([]byte, 512)
	for {
		n, from, err := conn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		if n < 12 {
			continue
		}
		query := append([]byte(nil), buf[:n]...)
		offset := 12
		for offset < len(query) && query[offset] != 0 {
			offset += int(query[offset]) + 1
		}
		if offset+5 > len(query) {
			continue
		}
		qtype := binary.BigEndian.Uint16(query[offset+1 : offset+3])
		switch qtype {
		case 1: // A
			queriesA.Add(1)
			response := append([]byte(nil), query[:offset+5]...)
			response[2], response[3] = 0x81, 0x80          // response, recursion available, no error
			binary.BigEndian.PutUint16(response[6:8], 1)   // ANCOUNT
			binary.BigEndian.PutUint16(response[8:10], 0)  // NSCOUNT
			binary.BigEndian.PutUint16(response[10:12], 0) // ARCOUNT
			// Compressed name pointer, A/IN, TTL 60, RDLENGTH 4, 127.0.0.1.
			response = append(response, 0xC0, 0x0C, 0, 1, 0, 1, 0, 0, 0, 60, 0, 4, 127, 0, 0, 1)
			_, _ = conn.WriteToUDP(response, from)
		case 28: // AAAA: drop, like the deployed resolver path
			queriesAAAA.Add(1)
		}
	}
}
