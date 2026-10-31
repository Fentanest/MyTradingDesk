package main

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"

	"github.com/gorilla/websocket"
)

// rawRejectServer answers the first connection with the given raw bytes and closes.
func rawRejectServer(t *testing.T, reply string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		buf := make([]byte, 2048)
		_, _ = conn.Read(buf)
		_, _ = conn.Write([]byte(reply))
	}()
	return "ws://" + ln.Addr().String()
}

func TestDialWSLogsClassifiedMaskedRejectBody(t *testing.T) {
	secret := "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789abcd"
	cases := []struct{ name, reply, label string }{
		{"full", "REJECT FULL\"}}\r\n\r\n", "full"},
		{"in use", "{\"msg1\":\"OPSP8996 ALREADY IN USE appkey\"} x\r\n\r\n", "session_in_use"},
		{"masks secrets", "REJECT " + secret + " FULL\"}}\r\n\r\n", "full"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			shard := &Shard{wsURL: rawRejectServer(t, c.reply)}
			conn, err := shard.dialWS(context.Background())
			if conn != nil || err == nil {
				t.Fatalf("a non-HTTP reply must fail the dial: conn=%v err=%v", conn, err)
			}
			msg := err.Error()
			if !strings.Contains(msg, "malformed HTTP status code") {
				t.Errorf("original error must stay wrapped: %v", err)
			}
			if !strings.Contains(msg, "handshake_reject="+c.label) || !strings.Contains(msg, "body=") {
				t.Errorf("want label %q and body in %q", c.label, msg)
			}
			var rejected *handshakeRejectError
			if !errors.As(err, &rejected) || rejected.Unwrap() == nil {
				t.Errorf("original cause must stay reachable")
			}
			if strings.Contains(msg, secret[:30]) {
				t.Errorf("long token leaked: %q", msg)
			}
		})
	}
}

func TestDialWSBodyIsLengthLimited(t *testing.T) {
	shard := &Shard{wsURL: rawRejectServer(t, "X "+strings.Repeat("a b ", 300)+"\r\n\r\n")}
	_, err := shard.dialWS(context.Background())
	if err == nil {
		t.Fatal("dial must fail")
	}
	i := strings.Index(err.Error(), "body=")
	if i < 0 || len(err.Error())-i > handshakeRejectMaxBytes+16 {
		t.Errorf("body not limited: %d bytes", len(err.Error())-i)
	}
}

func TestDialWSHTTPRejectKeepsBadHandshakeAndLogsBody(t *testing.T) {
	body := "ALREADY IN USE appkey"
	shard := &Shard{wsURL: rawRejectServer(t, "HTTP/1.1 403 Forbidden\r\nContent-Length: 21\r\n\r\n"+body)}
	_, err := shard.dialWS(context.Background())
	if !errors.Is(err, websocket.ErrBadHandshake) {
		t.Fatalf("bad handshake must remain matchable: %v", err)
	}
	if !strings.Contains(err.Error(), "handshake_reject=session_in_use") {
		t.Errorf("missing label: %v", err)
	}
}

func TestDialWSConnectFailureIsUnchanged(t *testing.T) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := ln.Addr().String()
	_ = ln.Close()
	_, err := (&Shard{wsURL: "ws://" + addr}).dialWS(context.Background())
	if err == nil || strings.Contains(err.Error(), "handshake_reject") {
		t.Fatalf("a refused connection has no server reply to log: %v", err)
	}
}
