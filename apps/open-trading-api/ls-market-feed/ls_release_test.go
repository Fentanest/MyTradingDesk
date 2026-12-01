package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

// 9/24 user decision: LS releases one registration at a time. Removing a
// symbol sends tr_type 4 for its registrations, retires its trade receipt so a
// late frame can never re-activate it, and the late frame is dropped.
func TestLSReleaseRetiresTheReceiptAndDropsLateFrames(t *testing.T) {
	rdb := testRedis(t)
	ctx := context.Background()
	keep := Symbol{Shcode: "005930", Market: "kospi"}
	gone := Symbol{Shcode: "000660", Market: "kospi"}
	authority := openTestAuthority(t, rdb, lastKey(keep.Shcode), lastKey(gone.Shcode))
	store := newObservationStore()
	bus := &RedisBus{rdb: rdb, roller: newMinuteRollerWithObservations(rdb, store), observations: store}
	bus.AttachWriterAuthority(authority)
	bus.defaultRealtime.axis.Store("unified")
	shard := NewShard(0, Config{Subscribe: []string{"trade", "quote"}, FeedMode: "unified"}, "fixture-token",
		[]Symbol{keep, gone}, bus, func() string { return "본장" }, false)
	shard.quotes.setLive("kr:000660", true) // trade + orderbook
	writers, err := newWriterGeneration(ctx, authority, shard)
	if err != nil {
		t.Fatal(err)
	}
	goneTrade := Sub{unifiedTradeTR, realtimeKey("unified", gone.Shcode)}
	receipt, ok := writers.find(goneTrade.TrCd, goneTrade.TrKey, gone.Shcode, false)
	if !ok {
		t.Fatal("no receipt for the symbol to release")
	}
	if _, err := writers.activate(ctx, goneTrade.TrCd, goneTrade.TrKey, gone.Shcode); err != nil {
		t.Fatal(err)
	}
	sent := map[Sub]struct{}{}
	for _, sub := range shard.registrations() {
		sent[sub] = struct{}{}
	}
	if len(sent) != 3 {
		t.Fatalf("registrations=%v", sent)
	}

	shard.RemoveSymbols([]Symbol{gone})
	client, peer := observationPair(t)
	if err := shard.releaseRegistrations(ctx, client, sent, writers); err != nil {
		t.Fatal(err)
	}
	var released []string
	for i := 0; i < 2; i++ {
		_ = peer.SetReadDeadline(time.Now().Add(testWaitLimit(t)))
		_, raw, err := peer.ReadMessage()
		if err != nil {
			t.Fatal(err)
		}
		released = append(released, string(raw))
	}
	for _, raw := range released {
		if !strings.Contains(raw, `"tr_type":"4"`) || !strings.Contains(raw, "000660") {
			t.Fatalf("release frame=%s", raw)
		}
	}
	if len(sent) != 1 {
		t.Fatalf("only the kept symbol stays registered: %v", sent)
	}
	if _, ok := writers.find(goneTrade.TrCd, goneTrade.TrKey, gone.Shcode, false); ok {
		t.Fatal("the released receipt must leave the generation")
	}
	if _, err := rdb.HGet(ctx, writerAuthorityRedisActive, receipt.Sink.key()).Result(); !errors.Is(err, redis.Nil) {
		t.Fatalf("the released receipt must be retired in Redis: %v", err)
	}

	late := map[string]any{"shcode": gone.Shcode, "price": "180000", "cvolume": "1", "chetime": "093001"}
	header := map[string]any{"tr_cd": unifiedTradeTR, "tr_key": goneTrade.TrKey}
	if err := shard.handleFrame(ctx, 1, writers, unifiedTradeTR, header, late, time.Now()); err != nil {
		t.Fatalf("a late frame must be dropped, not fail the socket: %v", err)
	}
	if shard.releasedFrames.Load() != 1 || shard.ticks.Load() != 0 {
		t.Fatalf("released=%d ticks=%d", shard.releasedFrames.Load(), shard.ticks.Load())
	}
	if _, err := rdb.HGet(ctx, writerAuthorityRedisActive, receipt.Sink.key()).Result(); !errors.Is(err, redis.Nil) {
		t.Fatal("a late frame must not re-activate the retired receipt")
	}
}

func TestRegistrationPacerKeepsTheProcessUnderTheIPLimit(t *testing.T) {
	pacer := &registrationPacer{gap: time.Second / 80}
	start := time.Date(2026, 9, 24, 7, 55, 0, 0, time.UTC)
	var last time.Time
	for i := 0; i < 160; i++ { // two sessions' worth at once
		last = pacer.reserve(start)
	}
	if got := last.Sub(start); got < 1980*time.Millisecond {
		t.Fatalf("160 registrations must spread over ~2s at 80/s, took %s", got)
	}
}

func TestDeskOrderbooksUseTheReservedLSSlots(t *testing.T) {
	var symbols []Symbol
	demand := map[string]time.Time{}
	now := time.Now()
	for i, code := range []string{"000001", "000002", "000003", "000004", "000005", "000006", "000007"} {
		symbols = append(symbols, krSymbol(code))
		demand["kr:"+code] = now.Add(time.Duration(i) * time.Second)
	}
	shard := NewShard(0, Config{Subscribe: []string{"trade", "quote"}, FeedMode: "unified"}, "t", symbols, nil, func() string { return "본장" }, false)
	shard.quotes.setLive("kr:000007", true) // already has its orderbook
	picked := shard.pickDeskOrderbooks(demand)
	if len(picked) != lsDeskOrderbookSlots || picked[0] != "kr:000006" || picked[4] != "kr:000002" {
		t.Fatalf("picked=%v", picked)
	}
	shard.quotes.setDesk(picked)
	quotes := 0
	for _, sub := range shard.registrations() {
		if quoteTRs[sub.TrCd] {
			quotes++
		}
	}
	if quotes != lsDeskOrderbookSlots+1 {
		t.Fatalf("orderbooks=%d, want %d desk + 1 live", quotes, lsDeskOrderbookSlots)
	}
}
