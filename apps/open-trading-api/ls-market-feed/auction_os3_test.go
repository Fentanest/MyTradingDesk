package main

// OS-3 (onswitch-followups-plan v3): M7 — each Ready gate is observable on its
// own. beginAuction is called directly (no send barrier), and its start I/O is
// stalled so the activation is present with Ready=false while the frame path
// and the maintenance path run.
import (
	"context"
	"github.com/fentanest/mytradingdesk/pkg/svckit/testkit"
	"sync"
	"testing"
	"time"
)

type stalledStartStore struct {
	mu                      sync.Mutex
	entered, release        chan struct{}
	writes, renews, retires int
}

func (s *stalledStartStore) startAuction(context.Context, map[string]string) error {
	close(s.entered)
	<-s.release
	return nil
}
func (s *stalledStartStore) writeAuction(context.Context, map[string]string) error {
	s.mu.Lock()
	s.writes++
	s.mu.Unlock()
	return nil
}
func (s *stalledStartStore) renewAuction(context.Context, map[string]string) error {
	s.mu.Lock()
	s.renews++
	s.mu.Unlock()
	return nil
}
func (s *stalledStartStore) retireAuction(context.Context, map[string]string, string) error {
	s.mu.Lock()
	s.retires++
	s.mu.Unlock()
	return nil
}
func (s *stalledStartStore) counts() (int, int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.writes, s.renews, s.retires
}

// stallStart parks beginAuction inside startAuction and returns a function
// that lets it finish.
func stallStart(t *testing.T, s *Shard, sub Sub, now time.Time) (*stalledStartStore, func()) {
	t.Helper()
	store := &stalledStartStore{entered: make(chan struct{}), release: make(chan struct{})}
	s.auction.store = store
	done := make(chan error, 1)
	go func() { done <- s.beginAuction(context.Background(), sub, 1, now) }()
	select {
	case <-store.entered:
	case <-time.After(testWaitLimit(t)):
		t.Fatal("start I/O not reached")
	}
	v := os2Active(s, sub)
	if v.Ready || v.Fields["state"] != "pending" {
		t.Fatalf("setup: want active Ready=false, got %+v", v)
	}
	return store, func() {
		close(store.release)
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(testWaitLimit(t)):
			t.Fatal("start did not finish")
		}
	}
}

// M7 frame gate (auctionFrame `!v.Ready`).
func TestOS3ReadyGateRejectsFrameDuringStalledStart(t *testing.T) {
	s, _ := auctionTestShard()
	sub := Sub{"YS3", "005930"}
	now := testkit.KST(2026, time.September, 25, 8, 50, 0)
	store, finish := stallStart(t, s, sub, now)
	if testAuctionFrame(s, sub, 1, "085000", now) {
		t.Fatal("frame adopted before start I/O completed (Ready=false)")
	}
	v := os2Active(s, sub)
	if v.Confirmed || !v.LastSource.IsZero() || v.Fields["state"] != "pending" {
		t.Fatalf("not-ready activation advanced: %+v", v)
	}
	if writes, _, _ := store.counts(); writes != 0 {
		t.Fatalf("value written before start: %d", writes)
	}
	finish()
	if !testAuctionFrame(s, sub, 1, "085001", now.Add(time.Second)) {
		t.Fatal("ready activation rejected a valid frame")
	}
}

// M7 maintenance gate (maintainAuctions `!v.Ready`).
func TestOS3ReadyGateSkipsMaintenanceDuringStalledStart(t *testing.T) {
	s, _ := auctionTestShard()
	sub := Sub{"YS3", "005930"}
	now := testkit.KST(2026, time.September, 25, 8, 50, 0)
	store, finish := stallStart(t, s, sub, now)
	ctx := context.Background()
	s.maintainAuctions(ctx, now.Add(auctionNoFrameTimeout+time.Second))     // would be no_frame
	s.maintainAuctions(ctx, testkit.KST(2026, time.September, 25, 9, 0, 0)) // would be ended + retire
	writes, renews, retires := store.counts()
	v := os2Active(s, sub)
	s.auction.mu.Lock()
	_, suspended := s.auction.suspended[sub]
	s.auction.mu.Unlock()
	if writes != 0 || renews != 0 || retires != 0 || suspended || v.Fields["state"] != "pending" {
		t.Fatalf("maintenance touched a not-ready activation: writes=%d renews=%d retires=%d suspended=%v fields=%v", writes, renews, retires, suspended, v.Fields)
	}
	finish()
	s.maintainAuctions(ctx, now.Add(auctionNoFrameTimeout+time.Second))
	if v := os2Active(s, sub); v.Fields["reason"] != "no_frame" {
		t.Fatalf("ready activation skipped by maintenance: %v", v.Fields)
	}
}
