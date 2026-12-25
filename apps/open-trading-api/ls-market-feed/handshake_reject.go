package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"github.com/fentanest/mytradingdesk/pkg/svckit/netdial"
	"github.com/gorilla/websocket"
)

const (
	handshakeRejectMaxBytes  = 200
	handshakeCaptureMaxBytes = 4 * handshakeRejectMaxBytes
)

// handshakeCapture keeps the first bytes the server sent on the dialed socket.
// The websocket library reports a non-HTTP reply (e.g. a JSON reject body) only
// as `malformed HTTP status code "FULL\"}}"`, which hides the server's reason.
type handshakeCapture struct {
	net.Conn
	mu        sync.Mutex
	buf       []byte
	closeDone atomic.Bool
}

// TLS Close can report an alert-write error after closing the underlying TCP
// socket. Track the actual net.Conn close, not the outer TLS return value.
func (c *handshakeCapture) Close() error {
	err := c.Conn.Close()
	if err == nil || errors.Is(err, net.ErrClosed) {
		c.closeDone.Store(true)
	}
	return err
}

func (c *handshakeCapture) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.mu.Lock()
	if room := handshakeCaptureMaxBytes + 1 - len(c.buf); room > 0 && n > 0 {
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
	conn, _, err := s.dialWSWithCloseProof(ctx)
	return conn, err
}

func (s *Shard) dialWSWithCloseProof(ctx context.Context) (*websocket.Conn, *handshakeCapture, error) {
	var capture *handshakeCapture
	dialer := *websocket.DefaultDialer
	netDial := dialer.NetDialContext
	if netDial == nil {
		if dialer.NetDial != nil {
			netDial = func(_ context.Context, network, addr string) (net.Conn, error) {
				return dialer.NetDial(network, addr)
			}
		} else {
			netDial = (&net.Dialer{}).DialContext
		}
	}
	dialer.NetDialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := netDial(ctx, netdial.IPv4Network(network, addr), addr)
		if err != nil {
			return nil, err
		}
		capture = &handshakeCapture{Conn: conn}
		return capture, nil
	}
	conn, resp, err := dialer.DialContext(ctx, s.wsURL, nil)
	if err == nil {
		return conn, capture, nil
	}
	var raw []byte
	if resp != nil && resp.Body != nil {
		raw, _ = io.ReadAll(io.LimitReader(resp.Body, handshakeCaptureMaxBytes+1))
	}
	if len(raw) == 0 && capture != nil && !errors.Is(err, context.Canceled) {
		raw = capture.captured()
	}
	body := s.safeHandshakeBody(raw)
	if body == "" {
		return nil, capture, err
	}
	reason := classifyHandshakeReject(raw)
	return nil, capture, &handshakeRejectError{
		cause:  err,
		reason: reason,
		text:   fmt.Sprintf("%s [handshake_reject=%s body=%q]", s.safeNoticeResponse(err.Error()), reason, body),
	}
}

// handshakeRejectError prints a masked message (the library echoes server bytes
// in its own text) while errors.Is/As still reach the original cause.
type handshakeRejectError struct {
	cause  error
	reason string
	text   string
}

func (e *handshakeRejectError) Error() string { return e.text }
func (e *handshakeRejectError) Unwrap() error { return e.cause }

// safeHandshakeBody masks before limiting the output, including UTF-8 boundaries.
func (s *Shard) safeHandshakeBody(raw []byte) string {
	if len(raw) > handshakeCaptureMaxBytes {
		// The capture may end inside a secret or token. Never print a partial
		// capture: exact-secret masking cannot recognize an incomplete value.
		return "[response exceeded capture limit]"
	}
	body := strings.ToValidUTF8(string(raw), "?")
	// A socket read may end before the capture cap, in the middle of a value.
	// Mask known-secret suffix prefixes before the ordinary exact masking.
	secrets := []string{s.token}
	if s.kis != nil {
		secrets = append(secrets, s.kis.approval, s.kis.htsID)
	}
	for _, secret := range secrets {
		for n := min(len(secret), len(body)); n > 0; n-- {
			if strings.HasSuffix(body, secret[:n]) {
				body = body[:len(body)-n] + "[redacted]"
				break
			}
		}
	}
	// An unterminated generic token can be shorter than the normal token
	// threshold too. Its final fragment is not useful rejection evidence.
	body = handshakeTrailingToken.ReplaceAllString(body, "[redacted]")
	body = strings.TrimSpace(s.safeNoticeResponse(body))
	if len(body) > handshakeRejectMaxBytes {
		body = body[:handshakeRejectMaxBytes]
		for !utf8.ValidString(body) {
			body = body[:len(body)-1]
		}
	}
	return body
}

var handshakeTrailingToken = regexp.MustCompile(`[A-Za-z0-9_-]+$`)

// A provider capacity reason is a whole token, including next to punctuation.
var handshakeFullToken = regexp.MustCompile(`(^|[^\pL\pN_-])FULL($|[^\pL\pN_-])`)

// classifyHandshakeReject labels the reason from the server's own words.
func classifyHandshakeReject(raw []byte) string {
	text := strings.ToUpper(string(raw))
	switch {
	case strings.Contains(text, "ALREADY IN USE") || strings.Contains(text, "OPSP8996"):
		return "session_in_use"
	case handshakeFullToken.MatchString(text):
		return "full"
	case strings.Contains(text, "MAX SUBSCRIBE") || strings.Contains(text, "OPSP0008"):
		return "subscribe_limit"
	}
	return "unknown"
}
