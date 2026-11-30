package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// Only the next control-ping write fails. The transport remains readable, so
// closing it on this write error is observable independently of the error.
type probeFaultConn struct {
	net.Conn
	failPing             atomic.Bool
	blockPing            atomic.Bool
	closeCalls           atomic.Int64
	writeDeadline        atomic.Int64
	deadlineExpired      atomic.Bool
	readLimit            time.Duration
	readDeadlines        chan time.Time
	closed               chan struct{}
	blocked              chan struct{}
	closeOnce, blockOnce sync.Once
}

func (c *probeFaultConn) Write(raw []byte) (int, error) {
	if len(raw) > 0 && raw[0]&15 == websocket.PingMessage {
		if c.failPing.CompareAndSwap(true, false) {
			return 0, errors.New("injected control ping write failure")
		}
		if c.blockPing.Load() {
			c.blockOnce.Do(func() { close(c.blocked) })
			timer := time.NewTimer(time.Until(time.Unix(0, c.writeDeadline.Load())))
			defer timer.Stop()
			select {
			case <-c.closed:
				return 0, net.ErrClosed
			case <-timer.C:
				c.deadlineExpired.Store(true)
				return 0, context.DeadlineExceeded
			}
		}
	}
	return c.Conn.Write(raw)
}
func (c *probeFaultConn) SetWriteDeadline(at time.Time) error {
	c.writeDeadline.Store(at.UnixNano())
	return c.Conn.SetWriteDeadline(at)
}
func (c *probeFaultConn) SetReadDeadline(at time.Time) error {
	if c.readDeadlines != nil {
		c.readDeadlines <- at
		at = time.Now().Add(c.readLimit)
	}
	return c.Conn.SetReadDeadline(at)
}
func (c *probeFaultConn) Close() error {
	c.closeCalls.Add(1)
	c.closeOnce.Do(func() { close(c.closed) })
	return c.Conn.Close()
}
func probeFaultPair(t *testing.T) (*websocket.Conn, *websocket.Conn, *probeFaultConn) {
	t.Helper()
	accepted := make(chan *websocket.Conn, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, e := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if e == nil {
			accepted <- conn
		}
	}))
	t.Cleanup(server.Close)
	var transport *probeFaultConn
	dialer := websocket.Dialer{NetDialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, e := (&net.Dialer{}).DialContext(ctx, network, address)
		if e != nil {
			return nil, e
		}
		transport = &probeFaultConn{Conn: conn, closed: make(chan struct{}), blocked: make(chan struct{})}
		return transport, nil
	}}
	client, _, e := dialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if e != nil {
		t.Fatal(e)
	}
	peer := <-accepted
	t.Cleanup(func() { client.Close(); peer.Close() })
	return client, peer, transport
}
func TestSocketProbeWriteFailureKeepsSocketAndPublishesTrade(t *testing.T) {
	store := newObservationStore()
	bus, hook := observationTestBus(t, store)
	symbol := Symbol{Market: "kospi", Shcode: "005930"}
	shard := NewShard(0, Config{FeedMode: "unified", Subscribe: []string{"trade"}}, "fixture", []Symbol{symbol}, bus, func() string { return "본장" }, false)
	gen := store.BeginGeneration(0)
	store.PrepareRegistration(0, gen, Sub{"US3", "U005930   "}, "unified", []Symbol{symbol})
	client, peer, transport := probeFaultPair(t)
	probe := shard.newSocketProbe(client, gen)
	done := make(chan error, 1)
	go func() { done <- shard.receiveWithAuthority(context.Background(), client, gen, nil, probe) }()
	transport.failPing.Store(true)
	probe.send()
	f := store.SubscriptionFacts().Generations[0]
	if f.PingWriteErrorCount != 1 || f.PingsSent != 0 || f.PongMissingCount != 0 || transport.closeCalls.Load() != 0 || f.EndedAt != nil || shard.reconnects.Load() != 0 {
		t.Fatal("ping write failure changed connection", f, transport.closeCalls.Load(), shard.reconnects.Load())
	}
	frame := observationFixture(t, "US3")
	if e := peer.WriteJSON(frame.Response); e != nil {
		t.Fatal(e)
	}
	waitProbe(t, func() bool { return shard.ticks.Load() == 1 })
	waitReadFact(t, store, time.Time{})
	hook.mu.Lock()
	published := append([]string(nil), hook.published...)
	hook.mu.Unlock()
	gotTrade := false
	for _, event := range published {
		if strings.HasPrefix(event, "md:tick:005930|") && strings.Contains(event, `"price":"`+toStr(frame.Response.Body["price"])+`"`) {
			gotTrade = true
		}
	}
	f = store.SubscriptionFacts().Generations[0]
	if !gotTrade || f.PingWriteErrorCount != 1 || transport.closeCalls.Load() != 0 || f.EndedAt != nil || shard.reconnects.Load() != 0 {
		t.Fatal("same socket did not keep publishing", gotTrade, f, transport.closeCalls.Load(), shard.reconnects.Load(), published)
	}
	peer.Close()
	select {
	case <-done:
	case <-time.After(testWaitLimit(t)):
		t.Fatal("reader did not finish")
	}
}
func TestServeConnClosesSocketBeforeJoiningBlockedProbe(t *testing.T) {
	boundary := time.Now().UTC().Truncate(time.Minute).Add(time.Minute)
	var once sync.Once
	var start time.Time
	now := func() time.Time {
		once.Do(func() { start = time.Now() })
		return boundary.Add(-100 * time.Millisecond).Add(time.Since(start))
	}
	store := newObservationStoreWithClock(now)
	bus, _ := observationTestBus(t, store)
	shard := NewShard(0, Config{FeedMode: "unified"}, "fixture", nil, bus, nil, false)
	shard.noticeClock = now
	client, peer, transport := probeFaultPair(t)
	transport.blockPing.Store(true)
	done := make(chan error, 1)
	go func() { done <- shard.serveConn(context.Background(), client) }()
	select {
	case <-transport.blocked:
	case <-time.After(testWaitLimit(t)):
		t.Fatal("probe write did not block")
	}
	peer.Close()
	select {
	case <-done:
	case <-time.After(testWaitLimit(t)):
		t.Fatal("serve did not finish")
	}
	f := store.SubscriptionFacts().Generations[0]
	if transport.deadlineExpired.Load() || transport.closeCalls.Load() == 0 || f.EndedAt == nil {
		t.Fatal("socket was closed only after probe timeout", transport.deadlineExpired.Load(), transport.closeCalls.Load(), f)
	}
}

func TestServeConnEndsGenerationOnConsecutiveProbeFailures(t *testing.T) {
	for _, reason := range []string{"probe_timeout", "probe_write_error"} {
		t.Run(reason, func(t *testing.T) {
			t.Parallel()
			store := newObservationStore()
			bus, _ := observationTestBus(t, store)
			shard := NewShard(0, Config{FeedMode: "unified"}, "fixture", nil, bus, nil, false)
			client, peer, transport := probeFaultPair(t)
			peer.SetPingHandler(func(string) error { return nil })
			transport.failPing.Store(reason == "probe_write_error")
			// Gorilla retains the first transport write error, so the next two
			// WriteControl attempts fail without disrupting the reader.
			peerDone := make(chan error, 1)
			go func() { _, _, err := peer.ReadMessage(); peerDone <- err }()
			done := make(chan error, 1)
			go func() { done <- shard.serveConn(context.Background(), client) }()
			select {
			case err := <-done:
				var probeErr *socketProbeError
				if !errors.As(err, &probeErr) || probeErr.reason != reason {
					t.Fatalf("serveConn error = %v, want %s", err, reason)
				}
			case <-time.After(socketReadDeadline + testWaitLimit(t)):
				t.Fatal("serveConn did not end after probe failures")
			}
			f := store.SubscriptionFacts().Generations[0]
			if f.EndReason != reason || f.EndedAt == nil || transport.closeCalls.Load() == 0 {
				t.Fatal(f)
			}
			if reason == "probe_timeout" && f.PongMissingCount != 3 ||
				reason == "probe_write_error" && f.PingWriteErrorCount != 3 {
				t.Fatal(f)
			}
			select {
			case err := <-peerDone:
				if err == nil {
					t.Fatal("peer read returned without a close error")
				}
			case <-time.After(testWaitLimit(t)):
				t.Fatal("peer socket did not close")
			}
		})
	}
}

func TestServeConnRefreshesReadDeadlineAndEndsOnIdleTimeout(t *testing.T) {
	store := newObservationStore()
	bus, _ := observationTestBus(t, store)
	shard := NewKISShard(0, Config{}, kisKey{ID: "kis:fixture"}, nil, nil, nil, bus, nil)
	client, peer, transport := probeFaultPair(t)
	transport.readDeadlines = make(chan time.Time, 4)
	transport.readLimit = 500 * time.Millisecond
	started := time.Now()
	done := make(chan error, 1)
	go func() { done <- shard.serveConn(context.Background(), client) }()
	nextDeadline := func() time.Time {
		t.Helper()
		select {
		case at := <-transport.readDeadlines:
			return at
		case <-time.After(testWaitLimit(t)):
			t.Fatal("reader did not set its deadline")
			return time.Time{}
		}
	}
	first := nextDeadline()
	if first.Before(started.Add(socketReadDeadline)) || first.After(time.Now().Add(socketReadDeadline)) {
		t.Fatal("unexpected initial read deadline", first)
	}
	if err := peer.WriteControl(websocket.PongMessage, []byte("heartbeat"), time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if refreshed := nextDeadline(); !refreshed.After(first) {
		t.Fatal("pong did not extend read deadline", first, refreshed)
	}
	select {
	case err := <-done:
		if reason := generationEndReason(context.Background(), err); reason != "read_timeout" {
			t.Fatal(reason, err)
		}
	case <-time.After(testWaitLimit(t)):
		t.Fatal("idle read did not time out")
	}
	f := store.SubscriptionFacts().Generations[0]
	if f.EndReason != "read_timeout" || f.EndedAt == nil || f.LastReadAt == nil || transport.closeCalls.Load() == 0 {
		t.Fatal(f)
	}
}
