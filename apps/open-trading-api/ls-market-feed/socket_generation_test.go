package main

import (
	"context"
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

type generationCloseConn struct {
	net.Conn
	once    sync.Once
	started chan struct{}
	allow   <-chan struct{}
	done    *atomic.Bool
	active  *atomic.Int64
	err     error
}

func (c *generationCloseConn) Close() error {
	c.once.Do(func() {
		if c.started != nil {
			close(c.started)
		}
		if c.allow != nil {
			<-c.allow
		}
		c.err = c.Conn.Close()
		c.done.Store(true)
		c.active.Add(-1)
	})
	return c.err
}

func TestGenerationReplacementWaitsForActualSocketClose(t *testing.T) {
	frames := make(chan struct{}, 8)
	accepted := make(chan struct{}, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		accepted <- struct{}{}
		for {
			if _, _, err := c.ReadMessage(); err != nil {
				return
			}
			select {
			case frames <- struct{}{}:
			default:
			}
		}
	}))
	defer server.Close()
	started, allow := make(chan struct{}), make(chan struct{})
	var allowOnce sync.Once
	release := func() { allowOnce.Do(func() { close(allow) }) }
	defer release()
	var oldClosed atomic.Bool
	var active, maximum, dials atomic.Int64
	f := n9PeerMockStartup(t, func() int { return 200 }, func(ctx context.Context, network, _ string) (net.Conn, error) {
		number := dials.Add(1)
		if number > 1 && !oldClosed.Load() {
			t.Error("new dial began before old Close completed")
		}
		raw, err := (&net.Dialer{}).DialContext(ctx, network, strings.TrimPrefix(server.URL, "http://"))
		if err != nil {
			return nil, err
		}
		n := active.Add(1)
		for {
			old := maximum.Load()
			if n <= old || maximum.CompareAndSwap(old, n) {
				break
			}
		}
		closed := &atomic.Bool{}
		conn := &generationCloseConn{Conn: raw, done: closed, active: &active}
		if number == 1 {
			conn.started = started
			conn.allow = allow
			conn.done = &oldClosed
		}
		return conn, nil
	})
	bus, _ := observationTestBus(t, newObservationStore())
	f.bus = bus
	f.cfg.Subscribe = []string{"trade"}
	f.cfg.FeedMode = "unified"
	root, cancel := context.WithCancel(context.Background())
	defer cancel()
	oldCtx, oldCancel := context.WithCancel(root)
	old := NewShard(0, f.cfg, "synthetic-only", []Symbol{{Market: "kospi", Shcode: "000001"}}, bus, f.sessionLabel, false)
	old.wsSessions = f.wsSessions
	old.wsSessionSlot = "0"
	oldShards := []*Shard{old}
	f.shards.Store(&oldShards)
	f.cancel = oldCancel
	f.rootCtx = root
	f.shardWG.Add(1)
	go func() { defer f.shardWG.Done(); old.Run(oldCtx) }()
	defer func() {
		release()
		cancel()
		if !f.stopShards(testWaitLimit(t)) {
			t.Error("shards did not drain")
		}
	}()
	select {
	case <-frames:
	case <-time.After(testWaitLimit(t)):
		t.Fatal("old registration missing")
	}
	finished := make(chan error, 1)
	go func() { finished <- f.startShards(root) }()
	select {
	case <-started:
	case <-time.After(testWaitLimit(t)):
		t.Fatal("old Close not entered")
	}
	if f.getShards()[0] != old {
		t.Fatal("replacement published while old socket still open")
	}
	// Hold a real Close, rather than hoping a slow peer exposes the race.
	select {
	case err := <-finished:
		t.Fatal("replacement returned before old Close", err)
	case <-time.After(50 * time.Millisecond):
	}
	if dials.Load() != 1 || active.Load() != 1 {
		t.Fatal("extra dial during held close", dials.Load(), active.Load())
	}
	release()
	select {
	case err := <-finished:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(testWaitLimit(t)):
		t.Fatal("replacement did not finish")
	}
	// The first accept belongs to the original generation.
	<-accepted
	select {
	case <-accepted:
	case <-time.After(testWaitLimit(t)):
		t.Fatal("replacement socket missing")
	}
	if !oldClosed.Load() || maximum.Load() != 1 || dials.Load() != 2 {
		t.Fatal("socket overlap", oldClosed.Load(), maximum.Load(), dials.Load())
	}
}
