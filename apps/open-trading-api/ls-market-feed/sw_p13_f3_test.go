package main

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestSWP13F3AuthorizedTradePersistsOnlyAcceptedOwner(t *testing.T) {
	rdb := testRedis(t)
	ctx := context.Background()
	authority := openTestAuthority(t, rdb, lastKey("005930"))
	receipt := allocateAuthorityReceipt(t, authority, authorityTestSink("005930"))
	if err := authority.Activate(ctx, receipt); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	writer, err := OpenLastKnownWriter(root)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	bus := &RedisBus{rdb: rdb, authority: authority, lastKnown: writer}
	snap := map[string]string{"shcode": "005930", "market": "kospi", "kind": "trade", "feed_mode": "unified", "source": "kis", "price": "70000", "date": "20261020", "trade_time": "195959", "tz": "Asia/Seoul", "recv_ts": "1792493999000"}
	if outcome, err := bus.publishTickAuthorized(ctx, snap, observationRef{}, receipt); err != nil || outcome != WriterAccepted {
		t.Fatalf("%s %v", outcome, err)
	}
	writer.flush()
	writer.mu.Lock()
	saved := writer.latest["equity\x00kr\x00005930\x00unified\x00trade"]
	writer.mu.Unlock()
	if saved.Payload["price"] != "70000" || saved.Payload["source"] != "kis" || saved.QuotedAt == nil {
		t.Fatalf("accepted trade absent: %+v", saved)
	}
	if !authority.Retire(ctx, receipt) {
		t.Fatal("retire")
	}
	snap["price"] = "99999"
	if outcome, _ := bus.publishTickAuthorized(ctx, snap, observationRef{}, receipt); outcome != WriterRejectedRetired {
		t.Fatal(outcome)
	}
	writer.Close()
	restored, err := OpenLastKnownWriter(root)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if !reflect.DeepEqual(restored.latest[saved.key()], saved) {
		t.Fatal("retired frame changed last value or restart changed date/time/source")
	}
}

func TestSWP13F3WriterFailureRecoveryAndStoppedHealth(t *testing.T) {
	root := t.TempDir()
	w, err := OpenLastKnownWriter(root)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	// Keep the background loop idle for deterministic I/O fault injection.
	w.Close()
	w = &LastKnownWriter{root: root, now: time.Now, lastRun: time.Now(), latest: map[string]lastKnownRecord{}, dirty: map[string]lastKnownRecord{}, stop: make(chan struct{}), done: make(chan struct{})}
	snap := map[string]string{"shcode": "005930", "market": "kospi", "kind": "orderbook", "feed_mode": "unified", "date": "20261020", "hotime": "195959", "tz": "Asia/Seoul"}
	journal := filepath.Join(root, "journal.jsonl")
	if err := os.Mkdir(journal, 0700); err != nil {
		t.Fatal(err)
	}
	if err := w.Observe(snap); err != nil {
		t.Fatal(err)
	}
	w.flush()
	if s := w.Status(); s["status"] != "degraded" || s["last_error_class"] != "write_error" || s["dirty_keys"] != 1 {
		t.Fatalf("I/O failure hidden: %v", s)
	}
	if err := os.Remove(journal); err != nil {
		t.Fatal(err)
	}
	w.flush()
	if s := w.Status(); s["status"] != "ok" || s["keys"] != 1 || s["last_durable_at"] == "" {
		t.Fatalf("retry did not recover: %v", s)
	}
	// Idle after market close is healthy; a stalled loop and a stopped loop are not.
	w.mu.Lock()
	w.lastRun = time.Now().Add(-6 * lastKnownFlushEvery)
	w.mu.Unlock()
	if s := w.Status(); s["last_error_class"] != "writer_stalled" {
		t.Fatalf("stall hidden: %v", s)
	}
	close(w.stop)
	if err := w.Observe(snap); err == nil {
		t.Fatal("closed writer admitted data")
	}
	bus, _ := observationTestBus(t, nil)
	bus.lastKnown = w
	feed := newFeed(Config{}, bus, kstZone)
	shard := &Shard{}
	shard.connected.Store(true)
	shards := []*Shard{shard}
	feed.shards.Store(&shards)
	feed.setInitState("streaming", nil)
	payload, ready := feed.healthPayload()
	if ready || payload["status"] != "degraded" || payload["last_known_quotes"].(map[string]any)["last_error_class"] != "writer_stopped" {
		t.Fatalf("health: %v", payload)
	}
	restored, err := OpenLastKnownWriter(root)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if len(restored.latest) != 1 {
		t.Fatal("recovered write not durable")
	}
	bus.lastKnown = restored
	if payload, ready := feed.healthPayload(); !ready || payload["status"] != "ok" {
		t.Fatalf("idle restored writer must be healthy: %v", payload)
	}
}

func TestSWP13F3USOrderbookPersistsSessionTimeAndSource(t *testing.T) {
	for _, tc := range []struct{ clock, session string }{{"100000", "regular"}, {"170000", "after"}} {
		t.Run(tc.session, func(t *testing.T) {
			at, err := time.ParseInLocation("20060102150405", "20260807"+tc.clock, nyLoc)
			if err != nil {
				t.Fatal(err)
			}
			snap := normalizeQuoteAt("AAPL", "us-nasdaq", map[string]any{"loctime": tc.clock, "offerho1": "101", "bidho1": "100", "offerrem1": "3", "bidrem1": "4"}, "unified", at)
			if snap["session_code"] != tc.session {
				t.Fatalf("session: %v", snap)
			}
			root := t.TempDir()
			w, err := OpenLastKnownWriter(root)
			if err != nil {
				t.Fatal(err)
			}
			bus, _ := observationTestBus(t, nil)
			bus.lastKnown = w
			if err := bus.PublishOrderbook(context.Background(), snap); err != nil {
				t.Fatal(err)
			}
			w.Close()
			restored, err := OpenLastKnownWriter(root)
			if err != nil {
				t.Fatal(err)
			}
			defer restored.Close()
			key := "equity\x00us\x00AAPL\x00" + tc.session + "\x00orderbook"
			saved := restored.latest[key]
			if saved.PriceDate != "2026-08-07" || saved.QuotedAt == nil || *saved.QuotedAt != at.UTC().Format(time.RFC3339Nano) || saved.Payload["source"] != "ls" || saved.Payload["ask_prices"] != snap["ask_prices"] {
				t.Fatalf("US durable book missing: %+v", saved)
			}
			// Reading after close and calendar rollover cannot re-date the old quote.
			restored.now = func() time.Time { return at.Add(48 * time.Hour) }
			delete(snap, "session_code")
			if err := restored.Observe(snap); err != nil {
				t.Fatal(err)
			}
			restored.flush()
			if !reflect.DeepEqual(restored.latest[key], saved) {
				t.Fatal("unknown session replaced last exact book")
			}
		})
	}
}

func TestSWP13F3KRDeskFullKISProducesAndKeepsLastBook(t *testing.T) {
	feed, kis, _, _, codes, _ := swP13F2FullFeed(t)
	bus, _ := observationTestBus(t, nil)
	kis.bus = bus
	root := t.TempDir()
	w, err := OpenLastKnownWriter(root)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	bus.lastKnown = w
	feed.applyDeskOrderbookDemand(map[string]time.Time{"kr:" + codes[0]: time.Now().Add(time.Minute)})
	subs := kis.registrations()
	found := false
	for _, sub := range subs {
		if sub.TrCd == "H0UNASP0" && sub.TrKey == codes[0] {
			found = true
		}
	}
	if !found || len(subs) != 41 {
		t.Fatalf("full KIS desk slot missing: %v", subs)
	}
	body := map[string]any{"shcode": codes[0], "hotime": "195959", "offerho1": "101", "bidho1": "100", "offerrem1": "3", "bidrem1": "4"}
	if err := kis.handleFrame(context.Background(), 1, nil, "H0UNASP0", map[string]any{"tr_key": codes[0]}, body, time.Now()); err != nil {
		t.Fatal(err)
	}
	w.flush()
	if len(w.latest) != 1 || kis.obticks.Load() != 1 {
		t.Fatalf("book absent: records=%d ticks=%d", len(w.latest), kis.obticks.Load())
	}
	var saved lastKnownRecord
	for _, r := range w.latest {
		saved = r
	}
	if saved.QuotedAt == nil || saved.Payload["source"] != "kis" || saved.QuoteAxis != "unified" {
		t.Fatalf("metadata missing: %+v", saved)
	}
	feed.applyDeskOrderbookDemand(nil)
	if len(kis.registrations()) != 40 {
		t.Fatal("desk close did not release")
	}
	w.Close()
	restored, err := OpenLastKnownWriter(root)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if !reflect.DeepEqual(restored.latest[saved.key()], saved) {
		t.Fatal("desk close/restart lost last book")
	}
}

func TestSWP13F3MK2MeasuredIndexUsesSeparateBusAndOriginalTime(t *testing.T) {
	rdb := testRedis(t)
	ctx := context.Background()
	key := "md:index:NAS@IXIC"
	t.Cleanup(func() { rdb.Del(ctx, key) })
	rdb.Del(ctx, key)
	bus := &RedisBus{rdb: rdb}
	shard := NewShard(0, Config{}, "fixture-token", nil, bus, nil, true)
	found := false
	for _, sub := range shard.registrations() {
		if sub == (Sub{"MK2", "NAS@IXIC        "}) {
			found = true
		}
	}
	if !found {
		t.Fatal("MK2 not registered on system shard")
	}
	other := NewShard(1, Config{}, "fixture-token", nil, bus, nil, false)
	for _, sub := range other.registrations() {
		if sub.TrCd == "MK2" {
			t.Fatal("duplicate MK2 on symbol shard")
		}
	}
	header := map[string]any{"tr_key": "NAS@IXIC        "}
	body := map[string]any{"xsymbol": "NAS@IXIC", "date": "20261020", "time": "124114", "kodate": "20261021", "kotime": "014114", "price": "26489.64", "open": "26332.92", "high": "26601.72", "low": "26179.74", "sign": "2", "change": "+58.75", "uprate": "+0.22", "volume": "0"}
	received := time.Date(2026, 10, 20, 16, 56, 14, 0, time.UTC)
	if err := shard.handleFrame(ctx, 1, nil, "MK2", header, body, received); err != nil {
		t.Fatal(err)
	}
	snap, err := rdb.HGetAll(ctx, key).Result()
	if err != nil {
		t.Fatal(err)
	}
	if snap["quoted_at"] != "2026-10-20T16:41:14Z" || snap["recv_ts"] != "1792515374000" || snap["source"] != "ls" || snap["price"] != "26489.64" || shard.indexticks.Load() != 1 {
		t.Fatalf("index value/time lost: %v", snap)
	}
	if ttl := rdb.TTL(ctx, key).Val(); ttl < snapshotKeyTTL-time.Second || ttl > snapshotKeyTTL {
		t.Fatalf("ttl %s", ttl)
	}
	// An identity mismatch / invalid timestamp cannot replace the measured index.
	body["date"] = "20261021"
	shard.handleFrame(ctx, 1, nil, "MK2", header, body, received)
	body["date"] = "20261020"
	body["xsymbol"] = "SPI@SPX"
	shard.handleFrame(ctx, 1, nil, "MK2", header, body, received)
	if shard.indexticks.Load() != 1 {
		t.Fatal("invalid index frame counted")
	}
	if got := rdb.HGetAll(ctx, key).Val(); !reflect.DeepEqual(got, snap) {
		t.Fatal("invalid frame replaced original")
	}
	if got := rdb.Exists(ctx, "md:last:IXIC").Val(); got != 0 {
		t.Fatal("index entered equity bus")
	}
}
