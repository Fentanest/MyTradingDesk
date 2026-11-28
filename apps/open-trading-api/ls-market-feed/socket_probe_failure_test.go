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
