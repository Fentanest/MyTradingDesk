package main

import (
	"context"
	"fmt"
	"github.com/fentanest/mytradingdesk/pkg/svckit/testkit"
	"testing"
	"time"
)

type blockedAuctionStore struct {
	operation        string
	entered, release chan struct{}
}

func (b *blockedAuctionStore) block(op string) error {
	if op == b.operation {
		close(b.entered)
		<-b.release
	}
	return nil
}
func (b *blockedAuctionStore) startAuction(context.Context, map[string]string) error {
	return b.block("start")
}
func (b *blockedAuctionStore) writeAuction(context.Context, map[string]string) error {
	return b.block("write")
}
func (b *blockedAuctionStore) renewAuction(context.Context, map[string]string) error {
	return b.block("renew")
}
func (b *blockedAuctionStore) retireAuction(context.Context, map[string]string, string) error {
	return b.block("retire")
}

func TestN13R6FixIOLeavesRegistrationDecisionsFree(t *testing.T) {
	for _, op := range []string{"start", "frame", "ack", "retire", "end", "renew", "no_frame", "ended", "socket"} {
		t.Run(op, func(t *testing.T) {
			s, _ := auctionTestShard()
			s.system = true
			sub := Sub{"YS3", "005930"}
			s.auction.selected = []Sub{sub}
			now := testkit.KST(2026, time.September, 25, 8, 50, 0)
			if op != "start" && op != "socket" {
				beginTestAuction(t, s, sub, 1, now)
			}
			operation := map[string]string{"frame": "write", "ack": "write", "end": "retire", "no_frame": "write", "ended": "renew"}[op]
			if operation == "" {
				operation = op
			}
			store := &blockedAuctionStore{operation, make(chan struct{}), make(chan struct{})}
			s.auction.store = store
			done := make(chan struct{})
			go func() {
				defer close(done)
				switch op {
				case "start":
					_ = s.beginAuction(context.Background(), sub, 1, now)
				case "frame":
					testAuctionFrame(s, sub, 1, "085000", now)
				case "ack":
					s.auctionACK(context.Background(), 1, "YS3", "99999", now)
				case "retire":
					s.retireAuction(context.Background(), sub, "selection_changed")
				case "end":
					s.endAuctions(context.Background(), 1)
				case "renew":
					s.maintainAuctions(context.Background(), now)
				case "no_frame":
					s.maintainAuctions(context.Background(), now.Add(16*time.Second))
				case "ended":
					s.maintainAuctions(context.Background(), testkit.KST(2026, time.September, 25, 9, 0, 0))
				case "socket":
					_ = s.sendAuctionRegistration(context.Background(), sub, 1, func() error { return store.block("socket") })
				}
			}()
			defer func() { close(store.release); <-done }()
			select {
			case <-store.entered:
			case <-time.After(testWaitLimit(t)):
				t.Fatal("I/O was not reached")
			}
			registrations := make(chan []Sub, 1)
			go func() { registrations <- s.registrations() }()
			select {
			case got := <-registrations:
				if len(got) < 2 || got[0].TrCd != "SC1" || got[1].TrCd != "AS1" {
					t.Fatal(got)
				}
			case <-time.After(testWaitLimit(t)):
				t.Fatal("Redis/socket delay blocked SC1/AS1 decisions")
			}
		})
	}
}

func TestN13R6FixBudgetReservesOnlyOnce(t *testing.T) {
	s, _ := auctionTestShard()
	s.system = true
	s.kinds = []string{"trade", "quote"}
	s.symbols = nil
	var desks []string
	var auctions []Sub
	// integ-5: the system session carries the 16 F2-18 LS account TRs (was
	// SC1/AS1 = 2 when this test was written against 188 symbols). Fill the
	// same 190-row base: system rows + trade rows.
	symbols := 190 - len(lsAccountTROrder) - 1 // MK2 index also consumes one system slot
	for i := 0; i < symbols; i++ {
		symbol := Symbol{Shcode: fmt.Sprintf("%06d", i), Market: "kospi"}
		s.AddSymbols([]Symbol{symbol})
		if i < 5 {
			desks = append(desks, symbolIdentityKey(symbol))
			auctions = append(auctions, Sub{"YS3", symbol.Shcode})
		}
	}
	s.quotes.setDesk(desks)
	s.auction.selected = auctions
	if got := s.planningRegistrationCount(); got != 190 {
		t.Fatalf("base incl system=%d", got)
	}
	if got := len(s.registrations()); got != 200 {
		t.Fatalf("190+5+5=%d", got)
	}
	s.RemoveSymbols([]Symbol{{Shcode: fmt.Sprintf("%06d", symbols-1), Market: "kospi"}})
	candidate := Symbol{Shcode: "999999", Market: "kospi"}
	if s.planningRegistrationCount()+s.costFor(candidate, false) != s.subscriptionBudget() {
		t.Fatal("reserved channels charged twice")
	}
	s.quotes.setLive(desks[0], true)
	if s.planningRegistrationCount() != 190 {
		t.Fatal("live-bot book excluded from base budget")
	}
	s.auction.enabled = false
	if s.subscriptionBudget() != 195 || s.planningRegistrationCount() != len(s.registrations()) {
		t.Fatal("off accounting changed")
	}
}

func TestN13R6FixReaderExitJoinOnlyOn(t *testing.T) {
	for _, on := range []bool{false, true} {
		t.Run(fmt.Sprint(on), func(t *testing.T) {
			s, _ := auctionTestShard()
			s.auction.enabled = on
			writer := make(chan error)
			closed := make(chan struct{}, 1)
			returned := make(chan struct{})
			go func() {
				s.joinAuctionWriter(func() error { closed <- struct{}{}; return nil }, writer)
				close(returned)
			}()
			if !on {
				select {
				case <-returned:
				case <-time.After(testWaitLimit(t)):
					t.Fatal("off waited for writer")
				}
				select {
				case <-closed:
					t.Fatal("off closed socket")
				default:
				}
			} else {
				select {
				case <-closed:
				case <-time.After(testWaitLimit(t)):
					t.Fatal("on did not unblock writer")
				}
				select {
				case <-returned:
					t.Fatal("on retired before writer ended")
				default:
				}
				writer <- nil
				select {
				case <-returned:
				case <-time.After(testWaitLimit(t)):
					t.Fatal("on did not finish")
				}
			}
		})
	}
}

func TestN13R6FixAuthorityBoundaryWake(t *testing.T) {
	edge := testkit.KST(2026, time.September, 25, 8, 30, 0)
	state := SessionState{TsKST: edge.Add(-time.Second).Format(time.RFC3339), NextBoundary: map[string]time.Time{"krx": edge}}
	if got := sessionBoundaryDelay(state, edge.Add(-100*time.Millisecond)); got != 100*time.Millisecond {
		t.Fatal(got)
	}
	if got := sessionBoundaryDelay(state, edge.Add(100*time.Millisecond)); got != 0 {
		t.Fatal("edge crossed during I/O", got)
	}
	state.TsKST = edge.Format(time.RFC3339)
	if got := sessionBoundaryDelay(state, edge); got != time.Second {
		t.Fatal("stale boundary spins", got)
	}
	if got := sessionBoundaryDelay(SessionState{}, edge); got != sessionPublishInterval {
		t.Fatal("unknown schedule guessed", got)
	}
}
