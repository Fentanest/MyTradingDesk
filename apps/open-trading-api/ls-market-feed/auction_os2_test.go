package main

// OS-2 (onswitch-followups-plan v3): a frame's Confirmed/LastSource/Window/
// Fields and its retry deletion are adopted only after the lock-outside value
// write succeeded AND the same activation still has no newer adopted state. A
// failed or late write never rolls back a replaced activation, a higher
// revision, or a retry created by a newer error ACK.
import (
	"context"
	"errors"
	"github.com/fentanest/mytradingdesk/pkg/svckit/testkit"
	"sync"
	"testing"
	"time"
)

var errOS2RedisDown = errors.New("os2: injected redis failure")

// gatedAuctionStore blocks the next value write until release delivers its
// result; every other write returns fail immediately. No sockets.
type gatedAuctionStore struct {
	mu      sync.Mutex
	gate    bool
	fail    error
	entered chan struct{}
	release chan error
	writes  []map[string]string
	retired []map[string]string
	inner   auctionStore // optional delegate (real RedisBus in the opt-in test)
}

func newGatedAuctionStore() *gatedAuctionStore {
	return &gatedAuctionStore{entered: make(chan struct{}), release: make(chan error, 1)}
}
func (g *gatedAuctionStore) armGate() {
	g.mu.Lock()
	g.gate = true
	g.mu.Unlock()
}
func (g *gatedAuctionStore) startAuction(ctx context.Context, f map[string]string) error {
	if g.inner != nil {
		return g.inner.startAuction(ctx, f)
	}
	return nil
}
func (g *gatedAuctionStore) writeAuction(ctx context.Context, f map[string]string) error {
	g.mu.Lock()
	gate, fail := g.gate, g.fail
	g.gate = false
	g.writes = append(g.writes, f)
	g.mu.Unlock()
	if gate {
		close(g.entered)
		if err := <-g.release; err != nil {
			return err
		}
	} else if fail != nil {
		return fail
	}
	if g.inner != nil {
		return g.inner.writeAuction(ctx, f)
	}
	return nil
}
func (g *gatedAuctionStore) renewAuction(ctx context.Context, f map[string]string) error {
	if g.inner != nil {
		return g.inner.renewAuction(ctx, f)
	}
	return nil
}
func (g *gatedAuctionStore) retireAuction(ctx context.Context, f map[string]string, reason string) error {
	g.mu.Lock()
	g.retired = append(g.retired, f)
	g.mu.Unlock()
	if g.inner != nil {
		return g.inner.retireAuction(ctx, f, reason)
	}
	return nil
}

// startGatedFrame runs a frame whose value write parks inside the store with
// mu released, then returns a function that delivers the write result and
// reports whether the frame was adopted.
func startGatedFrame(t *testing.T, s *Shard, store *gatedAuctionStore, sub Sub, generation uint64, hotime string, now time.Time) func(error) bool {
	t.Helper()
	store.armGate()
	result := make(chan bool, 1)
	go func() { result <- testAuctionFrame(s, sub, generation, hotime, now) }()
	select {
	case <-store.entered:
	case <-time.After(testWaitLimit(t)):
		t.Fatal("frame write never reached the store")
	}
	return func(err error) bool {
		store.release <- err
		select {
		case got := <-result:
			return got
		case <-time.After(testWaitLimit(t)):
			t.Fatal("frame did not finish")
			return false
		}
	}
}

func os2Active(s *Shard, sub Sub) auctionActivation {
	s.auction.mu.Lock()
	defer s.auction.mu.Unlock()
	return *s.auction.active[sub]
}
func os2Retry(s *Shard, tr string) (auctionRetry, bool) {
	s.auction.mu.Lock()
	defer s.auction.mu.Unlock()
	r, ok := s.auction.retry[tr]
	return r, ok
}

// Failure injection: nothing advances, so a later error ACK still marks the
// symbol unconfirmed; a later frame recovers (even an earlier hotime than the
// frame Redis never received) and only then clears the retry.
func TestOS2FailedFrameWriteAdvancesNothing(t *testing.T) {
	s, _ := auctionTestShard()
	store := newGatedAuctionStore()
	s.auction.store = store
	ctx := context.Background()
	sub := Sub{"YS3", "005930"}
	// Registered before the window: the frame alone would set Window.
	beginTestAuction(t, s, sub, 1, testkit.KST(2026, time.September, 25, 8, 29, 59))
	s.auctionACK(ctx, 9, "YS3", "99999", testkit.KST(2026, time.September, 25, 8, 30, 0)) // other connection: retry only
	if _, ok := os2Retry(s, "YS3"); !ok {
		t.Fatal("setup retry")
	}
	store.fail = errOS2RedisDown
	now := testkit.KST(2026, time.September, 25, 8, 50, 1)
	if testAuctionFrame(s, sub, 1, "085001", now) {
		t.Fatal("failed write reported as accepted")
	}
	v := os2Active(s, sub)
	if v.Confirmed || !v.LastSource.IsZero() || !v.Window.End.IsZero() || v.Fields["state"] != "pending" || v.Fields["expected_price"] != "" {
		t.Fatalf("failed write advanced memory: confirmed=%v last=%v window=%v fields=%v", v.Confirmed, v.LastSource, v.Window, v.Fields)
	}
	if _, ok := os2Retry(s, "YS3"); !ok {
		t.Fatal("failed write cleared the retry")
	}
	store.fail = nil
	s.auctionACK(ctx, 1, "YS3", "99999", now)
	if v := os2Active(s, sub); v.Fields["state"] != "unconfirmed" || v.Fields["reason"] != "provider_error_ack" {
		t.Fatalf("error ACK after failed write lost unconfirmed marking: %v", v.Fields)
	}
	// Recovery: Redis never saw 085001, so 085000 is not a regression.
	if !testAuctionFrame(s, sub, 1, "085000", now) {
		t.Fatal("recovery frame rejected")
	}
	v = os2Active(s, sub)
	if !v.Confirmed || v.Fields["state"] != "available" || v.LastSource.Format("150405") != "085000" || v.Window.End.IsZero() {
		t.Fatalf("recovery not adopted: %+v", v)
	}
	if _, ok := os2Retry(s, "YS3"); ok {
		t.Fatal("successful frame kept the stale retry")
	}
	s.auctionACK(ctx, 1, "YS3", "99999", now)
	if os2Active(s, sub).Fields["state"] != "available" {
		t.Fatal("confirmed symbol invalidated by later error ACK")
	}
}

// A write parked in Redis while newer state lands: whether it then fails or
// succeeds, the newer state, activation and retry survive.
func TestOS2LateFrameWriteNeverRollsBackNewerState(t *testing.T) {
	type scenario struct {
		name string
		// during runs while the frame write is parked; it returns the Sub whose
		// activation must be untouched by the late completion.
		during func(t *testing.T, s *Shard, sub Sub) Sub
		check  func(t *testing.T, s *Shard, sub Sub, late error, adopted bool)
	}
	ctx := context.Background()
	base := testkit.KST(2026, time.September, 25, 8, 50, 0)
	scenarios := []scenario{{
		name: "no_frame",
		during: func(t *testing.T, s *Shard, sub Sub) Sub {
			s.maintainAuctions(ctx, base.Add(auctionNoFrameTimeout+time.Second))
			return sub
		},
		check: func(t *testing.T, s *Shard, sub Sub, late error, adopted bool) {
			v := os2Active(s, sub)
			if adopted || v.Fields["reason"] != "no_frame" || !v.LastSource.IsZero() || v.Confirmed {
				t.Fatalf("late write rolled back no_frame: adopted=%v %v", adopted, v.Fields)
			}
			// A later valid frame still turns no_frame into available.
			if !testAuctionFrame(s, sub, 1, "085017", base.Add(17*time.Second)) || os2Active(s, sub).Fields["state"] != "available" {
				t.Fatal("recovery after no_frame")
			}
		},
	}, {
		name: "end_reconnect",
		during: func(t *testing.T, s *Shard, sub Sub) Sub {
			s.endAuctions(ctx, 1)
			beginTestAuction(t, s, sub, 2, base.Add(2*time.Second))
			return sub
		},
		check: func(t *testing.T, s *Shard, sub Sub, late error, adopted bool) {
			v := os2Active(s, sub)
			if adopted || v.Generation != 2 || v.Confirmed || !v.LastSource.IsZero() || v.Fields["state"] != "pending" {
				t.Fatalf("old activation's late write touched the new one: adopted=%v %+v", adopted, v)
			}
			if _, ok := os2Retry(s, "YS3"); !ok {
				t.Fatal("replaced activation cleared the retry")
			}
		},
	}, {
		name: "retire_reactivate_same_connection",
		during: func(t *testing.T, s *Shard, sub Sub) Sub {
			s.retireAuction(ctx, sub, "selection_changed")
			beginTestAuction(t, s, sub, 1, base.Add(2*time.Second))
			return sub
		},
		check: func(t *testing.T, s *Shard, sub Sub, late error, adopted bool) {
			v := os2Active(s, sub)
			if adopted || v.Confirmed || !v.LastSource.IsZero() || v.Fields["state"] != "pending" || v.Boundary.IsZero() {
				t.Fatalf("late write leaked into reactivation: adopted=%v %+v", adopted, v)
			}
			if _, ok := os2Retry(s, "YS3"); !ok {
				t.Fatal("replaced activation cleared the retry")
			}
		},
	}, {
		// A new connection's activation may replace the entry before the old
		// connection's endAuctions ran: the old write has no newer revision on
		// its own activation, so only the activation identity stops it.
		name: "replaced_before_end",
		during: func(t *testing.T, s *Shard, sub Sub) Sub {
			beginTestAuction(t, s, sub, 2, base.Add(2*time.Second))
			return sub
		},
		check: func(t *testing.T, s *Shard, sub Sub, late error, adopted bool) {
			v := os2Active(s, sub)
			if adopted || v.Generation != 2 || v.Confirmed || v.Fields["state"] != "pending" {
				t.Fatalf("replaced activation adopted a late write: adopted=%v %+v", adopted, v)
			}
			if _, ok := os2Retry(s, "YS3"); !ok {
				t.Fatal("replaced activation's late write cleared the retry")
			}
		},
	}, {
		name: "error_ack_same_connection",
		during: func(t *testing.T, s *Shard, sub Sub) Sub {
			s.auctionACK(ctx, 1, "YS3", "99999", base.Add(time.Second))
			return sub
		},
		check: func(t *testing.T, s *Shard, sub Sub, late error, adopted bool) {
			v := os2Active(s, sub)
			if adopted || v.Fields["reason"] != "provider_error_ack" || v.Confirmed || !v.LastSource.IsZero() {
				t.Fatalf("late write rolled back the error ACK state: adopted=%v %v", adopted, v.Fields)
			}
			if r, ok := os2Retry(s, "YS3"); !ok || r.Failures != 2 {
				t.Fatalf("newer error ACK retry cleared: %+v %v", r, ok)
			}
		},
	}, {
		// No state change (other connection), only a newer retry: a successful
		// frame is adopted but must keep the retry the newer ACK created.
		name: "error_ack_other_connection",
		during: func(t *testing.T, s *Shard, sub Sub) Sub {
			s.auctionACK(ctx, 9, "YS3", "99999", base.Add(time.Second))
			return sub
		},
		check: func(t *testing.T, s *Shard, sub Sub, late error, adopted bool) {
			v := os2Active(s, sub)
			if late == nil && (!adopted || v.Fields["state"] != "available" || !v.Confirmed) {
				t.Fatalf("valid late success not adopted: %v", v.Fields)
			}
			if late != nil && (adopted || v.Confirmed || v.Fields["state"] != "pending") {
				t.Fatalf("failed write adopted: %v", v.Fields)
			}
			if r, ok := os2Retry(s, "YS3"); !ok || r.Failures != 2 {
				t.Fatalf("newer error ACK retry cleared by the older frame: %+v %v", r, ok)
			}
		},
	}}
	for _, sc := range scenarios {
		for _, late := range []error{errOS2RedisDown, nil} {
			name := sc.name + "/late_success"
			if late != nil {
				name = sc.name + "/late_failure"
			}
			t.Run(name, func(t *testing.T) {
				s, _ := auctionTestShard()
				store := newGatedAuctionStore()
				s.auction.store = store
				sub := Sub{"YS3", "005930"}
				beginTestAuction(t, s, sub, 1, base)
				s.auctionACK(ctx, 8, "YS3", "99999", base) // pre-existing retry, Failures=1
				finish := startGatedFrame(t, s, store, sub, 1, "085001", base.Add(time.Second))
				sc.during(t, s, sub)
				adopted := finish(late)
				sc.check(t, s, sub, late, adopted)
			})
		}
	}
}

// Opt-in real Redis (REDIS_TEST_URL, an isolated DB): the production Lua
// rejects the late lower-revision frame write; memory then keeps the newer
// no_frame state instead of adopting the rejected frame, and a later frame
// recovers through the same script.
func TestOS2RevisionRejectedFrameIsNotAdoptedRedis(t *testing.T) {
	rdb := testRedis(t)
	ctx := context.Background()
	const code = "999990"
	keys := auctionRedisKeys(map[string]string{"venue": "krx", "symbol": code})
	cleanup := func() { _ = rdb.Del(ctx, keys[0], keys[1]).Err() }
	cleanup()
	t.Cleanup(cleanup)
	s, _ := auctionTestShard()
	store := newGatedAuctionStore()
	store.inner = &RedisBus{rdb: rdb}
	s.auction.store = store
	sub := Sub{"YS3", code}
	base := testkit.KST(2026, time.September, 25, 8, 50, 0)
	beginTestAuction(t, s, sub, 1, base)
	finish := startGatedFrame(t, s, store, sub, 1, "085001", base.Add(time.Second))
	s.maintainAuctions(ctx, base.Add(auctionNoFrameTimeout+time.Second)) // higher revision lands first
	if finish(nil) {
		t.Fatal("frame adopted although Redis rejected its lower revision")
	}
	hash, err := rdb.HGetAll(ctx, keys[1]).Result()
	if err != nil {
		t.Fatal(err)
	}
	v := os2Active(s, sub)
	if hash["reason"] != "no_frame" || hash["expected_price"] != "" || v.Fields["reason"] != "no_frame" || hash["lifecycle_revision"] != v.Fields["lifecycle_revision"] || v.Confirmed || !v.LastSource.IsZero() {
		t.Fatalf("memory/Redis diverged: redis=%v memory=%v", hash, v.Fields)
	}
	if !testAuctionFrame(s, sub, 1, "085017", base.Add(17*time.Second)) {
		t.Fatal("recovery frame rejected")
	}
	hash, _ = rdb.HGetAll(ctx, keys[1]).Result()
	v = os2Active(s, sub)
	if hash["state"] != "available" || hash["expected_price"] != "70000" || hash["lifecycle_revision"] != v.Fields["lifecycle_revision"] || !v.Confirmed {
		t.Fatalf("recovery: redis=%v memory=%v", hash, v.Fields)
	}
}
