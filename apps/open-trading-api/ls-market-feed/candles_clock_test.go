package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func clockRows(t *testing.T, rdb *redis.Client, code string) []minuteBar {
	t.Helper()
	raw, err := rdb.LRange(context.Background(), candleKey(code), 0, -1).Result()
	if err != nil {
		t.Fatal(err)
	}
	rows := make([]minuteBar, len(raw))
	for i, body := range raw {
		if err := json.Unmarshal([]byte(body), &rows[i]); err != nil {
			t.Fatal(err)
		}
	}
	return rows
}

func TestClockClosesObservedMinuteAndEmitsNoTradeWithoutAnOHLCRow(t *testing.T) {
	rdb := testRedis(t)
	ctx := context.Background()
	base := time.Now().Truncate(time.Minute).Add(-3 * time.Minute)
	for _, market := range []string{"kr", "us"} {
		t.Run(market, func(t *testing.T) {
			name := fmt.Sprintf("clock_%s_%d", market, time.Now().UnixNano())
			candleTestKey(t, rdb, name)
			code := "__test_" + name
			r := NewMinuteRoller(rdb)
			received := base.Add(2 * time.Second)
			r.MarkCaptureStart(ctx, code, base.Add(-time.Second))
			r.observeWithOwnerAt(ctx, code, 123, 7, received, received, "regular", observationRef{})
			if !r.closeElapsed(ctx, base.Add(59*time.Second)) {
				t.Fatal("unexpected flush failure")
			}
			if got := clockRows(t, rdb, code); len(got) != 1 || got[0].Finality != "forming" {
				t.Fatalf("closed too early: %+v", got)
			}
			if !r.closeElapsed(ctx, base.Add(time.Minute)) {
				t.Fatal("clock flush failed")
			}
			got := clockRows(t, rdb, code)
			if len(got) != 1 || got[0].Ts != base.Unix() || got[0].Cls != 123 || got[0].Vol != 7 || got[0].Finality != "final" || got[0].ObservedAt != received.UTC().Format(time.RFC3339Nano) {
				t.Fatalf("wrong final atom: %+v", got)
			}
			first := r.boundarySnapshot()
			if len(first) != 1 || first[0].MinuteEndUTC != base.Add(time.Minute).Unix() || !first[0].ObservedTrade || first[0].State != "emitted" || first[0].OwnerID != "" {
				t.Fatal(first)
			}
			if !r.closeElapsed(ctx, base.Add(2*time.Minute)) {
				t.Fatal("no-trade boundary failed")
			}
			second := r.boundarySnapshot()
			if len(second) != 1 || second[0].ObservedTrade || second[0].MinuteEndUTC != base.Add(2*time.Minute).Unix() {
				t.Fatal(second)
			}
			if got := clockRows(t, rdb, code); len(got) != 1 || got[0].Cls != 123 || got[0].Vol != 7 {
				t.Fatalf("invented no-trade OHLC: %+v", got)
			}
			// First tick of the next minute can win the timer race. It already
			// flushed the previous atom, which must still be marked observed.
			r.observeWithOwnerAt(ctx, code, 200, 3, base.Add(2*time.Minute+time.Second), base.Add(2*time.Minute+time.Second), "regular", observationRef{})
			r.observeWithOwnerAt(ctx, code, 210, 4, base.Add(3*time.Minute), base.Add(3*time.Minute), "regular", observationRef{})
			if !r.closeElapsed(ctx, base.Add(3*time.Minute+time.Millisecond)) {
				t.Fatal("tick-before-clock boundary failed")
			}
			third := r.boundarySnapshot()
			if len(third) != 1 || !third[0].ObservedTrade {
				t.Fatal(third)
			}
			got = clockRows(t, rdb, code)
			if len(got) != 3 || got[1].Ts != base.Add(2*time.Minute).Unix() || got[1].Cls != 200 || got[1].Finality != "final" || got[2].Cls != 210 {
				t.Fatalf("lost observed atoms: %+v", got)
			}
		})
	}
}

func TestClockFlushFailureStaysUnconfirmedUntilTheSameBarIsCommitted(t *testing.T) {
	hook := &observationRedisHook{flushErr: errors.New("fixture Redis unavailable"), flushResult: []any{"update", int64(1), int64(0), int64(0)}}
	rdb := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", MaxRetries: -1})
	rdb.AddHook(hook)
	defer rdb.Close()
	r := NewMinuteRoller(rdb)
	ctx := context.Background()
	base := time.Now().Truncate(time.Minute).Add(-time.Minute)
	r.observeWithOwnerAt(ctx, "fixture", 100, 5, base, base, "regular", observationRef{})
	end := base.Add(time.Minute)
	if r.closeElapsed(ctx, end) {
		t.Fatal("failed write claimed emitted")
	}
	if got := r.boundarySnapshot(); len(got) != 1 || got[0].State != "flush_failed" || !got[0].ObservedTrade {
		t.Fatal(got)
	}
	hook.flushErr = nil
	if !r.closeElapsed(ctx, end.Add(formingBarPublishInterval)) {
		t.Fatal("failed to resume")
	}
	if got := r.boundarySnapshot(); len(got) != 1 || got[0].State != "emitted" || !got[0].ObservedTrade {
		t.Fatal(got)
	}
	hook.mu.Lock()
	last := hook.flushes[len(hook.flushes)-1]
	hook.mu.Unlock()
	var bar minuteBar
	if err := json.Unmarshal(last[4].([]byte), &bar); err != nil {
		t.Fatal(err)
	}
	if bar.Ts != base.Unix() || bar.Cls != 100 || bar.Vol != 5 || bar.Finality != "final" || bar.ObservedAt != base.UTC().Format(time.RFC3339Nano) {
		t.Fatal(bar)
	}
}

func TestBoundaryPublicationCannotCreateOrReviveFeedLiveness(t *testing.T) {
	rdb := testRedis(t)
	key := candleTestKey(t, rdb, fmt.Sprintf("boundary_status_%d", time.Now().UnixNano()))
	ctx := context.Background()
	r := NewMinuteRoller(rdb)
	if r.publishBoundaries(ctx, key) || rdb.Exists(ctx, key).Val() != 0 {
		t.Fatal("created a liveness hash")
	}
	if err := rdb.HSet(ctx, key, "observed_at_unix_ms", "fixture").Err(); err != nil {
		t.Fatal(err)
	}
	if err := rdb.Expire(ctx, key, 20*time.Second).Err(); err != nil {
		t.Fatal(err)
	}
	before := rdb.PTTL(ctx, key).Val()
	if !r.publishBoundaries(ctx, key) {
		t.Fatal("existing status publication failed")
	}
	after := rdb.PTTL(ctx, key).Val()
	if after > before || after <= 0 || rdb.HGet(ctx, key, "observed_at_unix_ms").Val() != "fixture" || rdb.HGet(ctx, key, "minute_boundaries").Val() != "[]" {
		t.Fatalf("revived or rewrote liveness: before=%s after=%s", before, after)
	}
}

func TestRealMinuteClockClosesWithoutAnyFollowingTick(t *testing.T) {
	rdb := testRedis(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	name := fmt.Sprintf("real_clock_%d", time.Now().UnixNano())
	candleTestKey(t, rdb, name)
	code := "__test_" + name
	status := candleTestKey(t, rdb, name+"_status")
	start := time.Now()
	end := start.Truncate(time.Minute).Add(time.Minute)
	rdb.HSet(ctx, status, "observed_at_unix_ms", "fixture")
	rdb.Expire(ctx, status, time.Until(end)+10*time.Second)
	r := NewMinuteRoller(rdb)
	r.MarkCaptureStart(ctx, code, start)
	r.observeWithOwnerAt(ctx, code, 321, 8, start, start, "regular", observationRef{})
	done := make(chan struct{})
	go func() { defer close(done); r.runClockForStatus(ctx, status) }()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("clock did not stop")
		}
	}()
	deadline := end.Add(2 * time.Second)
	for time.Now().Before(deadline) {
		raw, err := rdb.HGet(ctx, status, "minute_boundaries").Result()
		if err == nil {
			var rows []minuteBoundary
			if json.Unmarshal([]byte(raw), &rows) == nil && len(rows) == 1 && rows[0].MinuteEndUTC == end.Unix() {
				got := clockRows(t, rdb, code)
				if len(got) != 1 || got[0].Cls != 321 || got[0].Vol != 8 || got[0].Finality != "final" || !rows[0].ObservedTrade {
					t.Fatalf("bad clock delivery: bars=%+v marker=%+v", got, rows)
				}
				t.Logf("boundary-to-Redis=%s, following ticks=0, source-observed-at=%s", time.Since(end), got[0].ObservedAt)
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("minute clock did not deliver the observed bar")
}

func TestMinuteWakeupFollowsSuccessfulBoundaryAndFacts(t *testing.T) {
	rdb := testRedis(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	status := candleTestKey(t, rdb, fmt.Sprintf("wake_%d", time.Now().UnixNano()))
	if err := rdb.HSet(ctx, status, "fixture", "ready").Err(); err != nil {
		t.Fatal(err)
	}
	if err := rdb.Expire(ctx, status, time.Minute).Err(); err != nil {
		t.Fatal(err)
	}
	subscriber := rdb.Subscribe(ctx, "md:wts:minute-boundary")
	defer subscriber.Close()
	if _, err := subscriber.Receive(ctx); err != nil {
		t.Fatal(err)
	}
	roller := NewMinuteRoller(rdb)
	end := time.Now().Truncate(time.Minute)
	if roller.publishClosedMinute(ctx, status, end, func(context.Context) error {
		return errors.New("fixture facts write failed")
	}) {
		t.Fatal("failed facts were published as a wake-up")
	}
	if !roller.publishClosedMinute(ctx, status, end.Add(time.Minute), func(ctx context.Context) error {
		return rdb.HSet(ctx, status, "subscription_facts", "fixture").Err()
	}) {
		t.Fatal("completed boundary did not publish a wake-up")
	}
	msg, err := subscriber.ReceiveMessage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if msg.Payload != fmt.Sprint(end.Add(time.Minute).Unix()) ||
		rdb.HGet(ctx, status, "minute_boundaries").Val() != "[]" ||
		rdb.HGet(ctx, status, "subscription_facts").Val() != "fixture" {
		t.Fatalf("wake-up without both successful writes: %+v", msg)
	}
}

func TestLateFrameCannotReopenAClockClosedMinute(t *testing.T) {
	hook := &observationRedisHook{flushResult: []any{"update", int64(1), int64(0), int64(0)}}
	rdb := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", MaxRetries: -1})
	rdb.AddHook(hook)
	defer rdb.Close()
	r := NewMinuteRoller(rdb)
	ctx := context.Background()
	base := time.Now().Truncate(time.Minute).Add(-2 * time.Minute)
	r.observeWithOwnerAt(ctx, "late", 100, 5, base, base, "regular", observationRef{})
	if !r.closeElapsed(ctx, base.Add(time.Minute)) {
		t.Fatal("clock close failed")
	}
	received := base.Add(65 * time.Second)
	r.observeWithOwnerAt(ctx, "late", 110, 1, base.Add(55*time.Second), received, "regular", observationRef{})
	hook.mu.Lock()
	last := hook.flushes[len(hook.flushes)-1]
	hook.mu.Unlock()
	var bar minuteBar
	if err := json.Unmarshal(last[4].([]byte), &bar); err != nil {
		t.Fatal(err)
	}
	if bar.Finality != "final" || bar.Ts != base.Unix() || bar.Cls != 110 || bar.Vol != 6 || bar.ObservedAt != received.UTC().Format(time.RFC3339Nano) {
		t.Fatalf("late frame reopened or changed the closed atom: %+v", bar)
	}
}

func TestClockBoundaryBindsExistingAuthorityOwnerAndRetiresItsOldMarker(t *testing.T) {
	rdb := testRedis(t)
	ctx := context.Background()
	code := fmt.Sprintf("__clock_owner_%d", time.Now().UnixNano())
	authority := openTestAuthority(t, rdb, candleKey(code))
	receipt := allocateAuthorityReceipt(t, authority, authorityTestSink(code))
	if err := authority.Activate(ctx, receipt); err != nil {
		t.Fatal(err)
	}
	r := NewMinuteRoller(rdb)
	r.authority = authority
	configureTestLegacyCandleDefault(r)
	base := time.Now().Truncate(time.Minute).Add(-time.Minute)
	r.MarkCaptureStartAuthorized(ctx, code, base.Add(-time.Second), receipt)
	r.observeWithAuthorityAt(ctx, code, 456, 9, base.Add(time.Second), base.Add(time.Second), "regular", observationRef{}, receipt)
	if !r.closeElapsed(ctx, base.Add(time.Minute)) {
		t.Fatal("authorized clock close failed")
	}
	rows := clockRows(t, rdb, code)
	facts := r.boundarySnapshot()
	if len(rows) != 1 || rows[0].Cls != 456 || rows[0].Vol != 9 || rows[0].Finality != "final" || rows[0].OwnerID != receipt.OwnerID || rows[0].FlushSeq == 0 {
		t.Fatalf("wrong authorized atom: %+v", rows)
	}
	if len(facts) != 1 || facts[0].OwnerID != receipt.OwnerID || facts[0].Sink != receipt.Sink || !facts[0].ObservedTrade || facts[0].State != "emitted" {
		t.Fatalf("wrong owner binding: %+v", facts)
	}
	raw, err := json.Marshal(facts)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), receipt.Token) {
		t.Fatal("private allocator token reached boundary output")
	}
	if !authority.retire(ctx, receipt, r) {
		t.Fatal("owner retirement failed")
	}
	next := allocateAuthorityReceipt(t, authority, receipt.Sink)
	if err := authority.Activate(ctx, next); err != nil {
		t.Fatal(err)
	}
	r.MarkCaptureStartAuthorized(ctx, code, base.Add(time.Minute), next)
	if !r.closeElapsed(ctx, base.Add(2*time.Minute)) {
		t.Fatal("new owner boundary failed")
	}
	facts = r.boundarySnapshot()
	if len(facts) != 1 || facts[0].OwnerID != next.OwnerID || facts[0].ObservedTrade {
		t.Fatalf("retired owner survived or invented trade: %+v", facts)
	}
	if rows = clockRows(t, rdb, code); len(rows) != 1 || rows[0].Cls != 456 || rows[0].Vol != 9 || rows[0].Finality != "final" {
		t.Fatal(rows)
	}
}
