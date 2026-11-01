package main

import (
	"context"
	"fmt"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/gorilla/websocket"
)

func TestReviewMaskBeforeTruncate(t *testing.T) {
	secret := "abcdefghijklmnopqrstuvwxABCDEFGHIJKLMNOP"
	s := &Shard{kis: &kisSession{approval: secret, htsID: "synthetic-user"}}
	body := strings.Repeat("x ", 96) + secret
	got := s.safeHandshakeBody([]byte(body))
	if strings.Contains(got, secret[:8]) {
		t.Fatalf("synthetic approval prefix leaked after 200-byte truncation: %q", got)
	}
	// Exercise the HTTP body reader as well: it used to cut at 200 before
	// safeHandshakeBody ever saw the complete approval key.
	s.wsURL = rawRejectServer(t, fmt.Sprintf("HTTP/1.1 403 Forbidden\r\nContent-Length: %d\r\n\r\n%s", len(body), body))
	_, err := s.dialWS(context.Background())
	if err == nil || strings.Contains(err.Error(), secret[:8]) {
		t.Fatalf("HTTP reader leaked an approval prefix: %v", err)
	}
	// A short read can end inside the value even before the capture cap.
	got = s.safeHandshakeBody([]byte(strings.Repeat("x ", 96) + secret[:8]))
	if strings.Contains(got, secret[:8]) {
		t.Fatalf("short capture leaked an approval prefix: %q", got)
	}
	// An incomplete capture cannot be safely matched against complete secrets.
	got = s.safeHandshakeBody([]byte(strings.Repeat("x ", handshakeCaptureMaxBytes/2-4) + secret))
	if strings.Contains(got, secret[:8]) || !strings.Contains(got, "capture limit") {
		t.Fatalf("oversized capture was printed: %q", got)
	}
}
func TestReviewMaskedBodyByteLimit(t *testing.T) {
	got := (&Shard{}).safeHandshakeBody([]byte(strings.Repeat("x ", 95) + "x12345678"))
	if len(got) > 200 {
		t.Fatalf("masked body bytes=%d > 200", len(got))
	}
	got = (&Shard{}).safeHandshakeBody([]byte(strings.Repeat("가 ", 70)))
	if len(got) > 200 || !utf8.ValidString(got) {
		t.Fatalf("UTF-8 body boundary invalid: bytes=%d valid=%v", len(got), utf8.ValidString(got))
	}
}
func TestReviewSignalCancelBeforeStopShards(t *testing.T) {
	url, frames, ended := gracefulServer(t)
	bus, _ := observationTestBus(t, observationTestStore())
	s := NewShard(0, Config{WSURL: url, FeedMode: "unified", Subscribe: []string{"trade"}}, "synthetic", []Symbol{{Market: "kospi", Shcode: "005930"}}, bus, func() string { return "본장" }, false)
	parent, signalCancel := context.WithCancel(context.Background())
	defer signalCancel()
	f := newFeed(Config{}, bus, time.UTC)
	child, childCancel := f.processContext(parent)
	defer childCancel()
	shards := []*Shard{s}
	f.shards.Store(&shards)
	f.cancel = childCancel
	f.rootCtx = parent
	f.shardWG.Add(1)
	go func() { defer f.shardWG.Done(); _ = s.serve(child) }()
	select {
	case <-frames:
	case <-time.After(3 * time.Second):
		t.Fatal("no registration")
	}
	// startShards/rebuild can hold rebuildMu while run's deferred stopShards waits.
	f.rebuildMu.Lock()
	signalCancel()
	stopped := make(chan bool, 1)
	go func() { stopped <- f.stopShards(5 * time.Second) }()
	var endErr error
	select {
	case endErr = <-ended:
	case <-time.After(3 * time.Second):
		f.rebuildMu.Unlock()
		t.Fatal("no end")
	}
	f.rebuildMu.Unlock()
	<-stopped
	if !websocket.IsCloseError(endErr, 1000) {
		t.Fatalf("signal shutdown skipped graceful close: %v", endErr)
	}
}

type reviewGateConn struct {
	net.Conn
	enabled atomic.Bool
	entered chan struct{}
	release chan struct{}
}

func (c *reviewGateConn) Write(p []byte) (int, error) {
	if c.enabled.CompareAndSwap(true, false) {
		close(c.entered)
		<-c.release
	}
	return c.Conn.Write(p)
}
func TestReviewKISBusyPongShutdownBudget(t *testing.T) {
	url, _, _ := gracefulServer(t)
	var gate *reviewGateConn
	d := *websocket.DefaultDialer
	d.NetDialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		c, e := (&net.Dialer{}).DialContext(ctx, network, addr)
		if e != nil {
			return nil, e
		}
		gate = &reviewGateConn{Conn: c, entered: make(chan struct{}), release: make(chan struct{})}
		return gate, nil
	}
	c, _, err := d.Dial(url, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	bus, _ := observationTestBus(t, observationTestStore())
	s := NewKISShard(0, Config{}, kisKey{ID: "kis:fixture"}, nil, []Symbol{{Market: "kospi", Shcode: "005930"}}, nil, bus, func() string { return "본장" })
	gate.enabled.Store(true)
	rawPong := []byte(`{"header":{"tr_id":"PINGPONG"},"padding":"` + strings.Repeat("p", 100) + `"}`)
	if _, pong, err := s.decodeKIS(rawPong); err != nil || !pong {
		t.Fatalf("unreachable pong fixture: %v", err)
	}
	pongDone := make(chan error, 1)
	go func() { pongDone <- s.replyKISPing(c, rawPong) }()
	<-gate.entered
	writerExited := make(chan struct{})
	close(writerExited)
	done := make(chan struct{})
	go func() { s.closeGracefully(c, writerExited); close(done) }()
	timedOut := false
	select {
	case <-done:
	case <-time.After(gracefulCloseBudget + 300*time.Millisecond):
		timedOut = true
	}
	close(gate.release)
	<-pongDone
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("cleanup stuck")
	}
	if timedOut {
		t.Fatal("KIS pong writer holds writeMu: closeGracefully exceeded its 2s budget")
	}
}
