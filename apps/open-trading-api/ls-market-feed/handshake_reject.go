package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"

	"github.com/gorilla/websocket"
)

const handshakeRejectMaxBytes = 200

// handshakeCapture keeps the first bytes the server sent on the dialed socket.
// The websocket library reports a non-HTTP reply (e.g. a JSON reject body) only
// as `malformed HTTP status code "FULL\"}}"`, which hides the server's reason.
type handshakeCapture struct {
	net.Conn
	mu  sync.Mutex
	buf []byte
}

func (c *handshakeCapture) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.mu.Lock()
	if room := 4*handshakeRejectMaxBytes - len(c.buf); room > 0 && n > 0 {
		c.buf = append(c.buf, p[:min(n, room)]...)
	}
	c.mu.Unlock()
	return n, err
}

func (c *handshakeCapture) captured() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]byte(nil), c.buf...)
}

// dialWS dials like websocket.DefaultDialer. On a failed handshake it appends a
// masked, length-limited copy of the server's reply and a reason label to the
// error. The original error stays wrapped, so retry behaviour is unchanged.
func (s *Shard) dialWS(ctx context.Context) (*websocket.Conn, error) {
	var capture *handshakeCapture
	dialer := *websocket.DefaultDialer
	dialer.NetDialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		capture = &handshakeCapture{Conn: conn}
		return capture, nil
	}
	conn, resp, err := dialer.DialContext(ctx, s.wsURL, nil)
	if err == nil {
		return conn, nil
	}
	var raw []byte
	if resp != nil && resp.Body != nil {
		raw, _ = io.ReadAll(io.LimitReader(resp.Body, handshakeRejectMaxBytes))
	}
	if len(raw) == 0 && capture != nil && !errors.Is(err, context.Canceled) {
		raw = capture.captured()
	}
	body := s.safeHandshakeBody(raw)
	if body == "" {
		return nil, err
	}
	return nil, &handshakeRejectError{
		cause: err,
		text:  fmt.Sprintf("%s [handshake_reject=%s body=%q]", s.safeNoticeResponse(err.Error()), classifyHandshakeReject(raw), body),
	}
}

// handshakeRejectError prints a masked message (the library echoes server bytes
// in its own text) while errors.Is/As still reach the original cause.
type handshakeRejectError struct {
	cause error
	text  string
}

func (e *handshakeRejectError) Error() string { return e.text }
func (e *handshakeRejectError) Unwrap() error { return e.cause }

// safeHandshakeBody masks secrets/long tokens and keeps at most 200 bytes.
func (s *Shard) safeHandshakeBody(raw []byte) string {
	if len(raw) > handshakeRejectMaxBytes {
		raw = raw[:handshakeRejectMaxBytes]
	}
	body := strings.ToValidUTF8(string(raw), "?")
	return strings.TrimSpace(s.safeNoticeResponse(body))
}

// classifyHandshakeReject labels the reason from the server's own words.
func classifyHandshakeReject(raw []byte) string {
	text := strings.ToUpper(string(raw))
	switch {
	case strings.Contains(text, "ALREADY IN USE") || strings.Contains(text, "OPSP8996"):
		return "session_in_use"
	case strings.Contains(text, "FULL"):
		return "full"
	case strings.Contains(text, "MAX SUBSCRIBE") || strings.Contains(text, "OPSP0008"):
		return "subscribe_limit"
	}
	return "unknown"
}
