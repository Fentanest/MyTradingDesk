package main

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

// Prepared against the agreed common coordinate API; apply in the C unit,
// after the validated helper dependency. Explicit fixture keys are assertions,
// never a second production key formatter.
func TestClockKeepsSameSymbolPhysicalAxesSeparate(t *testing.T) {
	rdb := testRedis(t)
	ctx := context.Background()
	const code = "000660"
	const krxKey = "md:candle:kr:kospi:000660:krx:1m"
	const nxtKey = "md:candle:kr:kospi:000660:nxt:1m"
	authority := openTestAuthority(t, rdb, krxKey, nxtKey, candleKey(code))
	krx := authorityTestSink(code)
	krx.FeedAxis = "krx"
	krx.TR = "S3_"
	nxt := authorityTestSink(code)
	nxt.FeedAxis = "nxt"
	nxt.TR = "NS3"
	a := allocateAuthorityReceipt(t, authority, krx)
	b := allocateAuthorityReceipt(t, authority, nxt)
	for _, receipt := range []WriterReceipt{a, b} {
		if err := authority.Activate(ctx, receipt); err != nil {
			t.Fatal(err)
		}
	}
	r := NewMinuteRoller(rdb)
	r.authority = authority
	base := time.Now().Truncate(time.Minute).Add(-time.Minute)
	r.MarkCaptureStartAuthorized(ctx, code, base.Add(-time.Second), a)
	r.MarkCaptureStartAuthorized(ctx, code, base.Add(-time.Second), b)
	for _, tick := range []struct {
		receipt       WriterReceipt
		price, volume float64
		second        int
	}{
		{a, 100, 2, 1}, {b, 200, 7, 2}, {a, 110, 3, 15}, {b, 190, 11, 25},
	} {
		at := base.Add(time.Duration(tick.second) * time.Second)
		r.observeWithAuthorityAt(ctx, code, tick.price, tick.volume, at, at, "regular", observationRef{}, tick.receipt)
	}
	if !r.closeElapsed(ctx, base.Add(time.Minute)) {
		t.Fatal("both physical closes must persist")
	}
	rows := func(key string) []minuteBar {
		raw, err := rdb.LRange(ctx, key, 0, -1).Result()
		if err != nil {
			t.Fatal(err)
		}
		bars := make([]minuteBar, 0, len(raw))
		for _, s := range raw {
			var bar minuteBar
			if err := json.Unmarshal([]byte(s), &bar); err != nil {
				t.Fatal(err)
			}
			bars = append(bars, bar)
		}
		return bars
	}
	for _, want := range []struct {
		key                            string
		receipt                        WriterReceipt
		open, high, low, close, volume float64
	}{
		{krxKey, a, 100, 110, 100, 110, 5}, {nxtKey, b, 200, 200, 190, 190, 18},
	} {
		got := rows(want.key)
		if len(got) != 1 {
			t.Fatalf("%s expected exactly its physical atom, got %+v", want.key, got)
		}
		q := got[0]
		if q.Ts != base.Unix() || q.Open != want.open || q.High != want.high || q.Low != want.low || q.Cls != want.close || q.Vol != want.volume || q.OwnerID != want.receipt.OwnerID || q.Finality != "final" {
			t.Fatalf("mixed physical atom %s: %+v", want.key, q)
		}
	}
	facts := r.boundarySnapshot()
	if len(facts) != 2 {
		t.Fatalf("missing physical boundary: %+v", facts)
	}
	for _, receipt := range []WriterReceipt{a, b} {
		found := false
		for _, fact := range facts {
			if fact.OwnerID == receipt.OwnerID && fact.Sink == receipt.Sink {
				found = true
				if fact.MinuteEndUTC != base.Add(time.Minute).Unix() || fact.State != "emitted" || !fact.ObservedTrade {
					t.Fatal(fact)
				}
			}
		}
		if !found {
			t.Fatalf("missing exact sink %+v", receipt.Sink)
		}
	}
	// Nil never guesses a default axis. Re-publish the same received atoms
	// after the explicit configuration callback; only KRX may mirror bare.
	if raw, err := rdb.LRange(ctx, candleKey(code), 0, -1).Result(); err != nil || len(raw) != 0 {
		t.Fatal("nil selector created a legacy mirror", raw, err)
	}
	newFeed(Config{FeedMode: "krx"}, &RedisBus{roller: r}, kstZone)
	for _, receipt := range []WriterReceipt{a, b} {
		stateKey, err := r.rollerStateKey(code, receipt)
		if err != nil {
			t.Fatal(err)
		}
		r.mu.Lock()
		copy := *r.cur[stateKey]
		r.mu.Unlock()
		authority.transition.Lock()
		ok := r.flush(ctx, code, &copy)
		authority.transition.Unlock()
		if !ok {
			t.Fatal("repeat materialization failed")
		}
	}
	if got := rows(candleKey(code)); len(got) != 1 || got[0].Cls != 110 || got[0].Vol != 5 || got[0].OwnerID != a.OwnerID {
		t.Fatal("nondefault axis overwrote legacy mirror", got)
	}
	// Only NXT trades in the next minute. KRX gets a boundary, not a fake OHLC.
	at := base.Add(time.Minute + time.Second)
	r.observeWithAuthorityAt(ctx, code, 195, 13, at, at, "regular", observationRef{}, b)
	if !r.closeElapsed(ctx, base.Add(2*time.Minute)) {
		t.Fatal("second physical boundary failed")
	}
	if got := rows(krxKey); len(got) != 1 || got[0].Cls != 110 || got[0].Vol != 5 {
		t.Fatal(got)
	}
	if got := rows(nxtKey); len(got) != 2 || got[1].Ts != base.Add(time.Minute).Unix() || got[1].Cls != 195 || got[1].Vol != 13 || got[1].Finality != "final" {
		t.Fatal(got)
	}
	facts = r.boundarySnapshot()
	if len(facts) != 2 {
		t.Fatal(facts)
	}
	for _, fact := range facts {
		if fact.MinuteEndUTC != base.Add(2*time.Minute).Unix() || fact.State != "emitted" {
			t.Fatal(fact)
		}
		switch fact.OwnerID {
		case a.OwnerID:
			if fact.ObservedTrade {
				t.Fatal("KRX no-trade minute became a trade")
			}
		case b.OwnerID:
			if !fact.ObservedTrade {
				t.Fatal("NXT trade missing")
			}
		default:
			t.Fatal("unrelated owner", fact)
		}
	}
	// Retiring one physical owner cannot erase or reopen the other's closed bar.
	if !authority.retire(ctx, a, r) {
		t.Fatal("KRX retirement failed")
	}
	if !r.closeElapsed(ctx, base.Add(3*time.Minute)) {
		t.Fatal("NXT continuation failed")
	}
	facts = r.boundarySnapshot()
	if len(facts) != 1 || facts[0].OwnerID != b.OwnerID || facts[0].Sink != b.Sink || facts[0].ObservedTrade {
		t.Fatal(facts)
	}
	if got := rows(nxtKey); len(got) != 2 || got[1].Cls != 195 || got[1].Vol != 13 || got[1].Finality != "final" {
		t.Fatal(got)
	}
}

func TestCandleDiscardInstrumentationJoinsTheSingleReceiverFactProducer(t *testing.T) {
	rdb := testRedis(t)
	store := newObservationStore()
	if store.SubscriptionFacts().InternalDiscardTrackingComplete {
		t.Fatal("unbound producer claimed candle instrumentation")
	}
	generation := store.BeginGeneration(0)
	r := newMinuteRollerWithObservations(rdb, store)
	if !store.SubscriptionFacts().InternalDiscardTrackingComplete {
		t.Fatal("instrumented constructor did not publish readiness")
	}
	r.observeWithOwnerAt(context.Background(), "000660", 100, 1, time.Now().Add(10*time.Minute), time.Now(), "regular", observationRef{})
	facts := store.SubscriptionFacts()
	if len(facts.Generations) != 1 || facts.Generations[0].SocketGeneration != generation || facts.Generations[0].Count != 1 || facts.Generations[0].Reason != "unattributed_future_tick_rejected" {
		t.Fatal("roller loss absent from single producer", facts)
	}
	if len(r.cur) != 0 {
		t.Fatal("rejected future frame materialized")
	}
	r.observeWithOwnerAt(context.Background(), "000660", 0, 1, time.Now(), time.Now(), "regular", observationRef{})
	facts = store.SubscriptionFacts()
	if len(facts.Generations) != 1 || facts.Generations[0].Count != 2 || facts.Generations[0].Reason != "unattributed_invalid_candle_input" {
		t.Fatal("invalid-price roller loss was hidden", facts)
	}
}

// Legacy fixtures explicitly select their former default physical feed. Exact
// coordinate tests leave the selector nil or set a different default above.
func configureTestLegacyCandleDefault(r *MinuteRoller) {
	newFeed(Config{FeedMode: "unified"}, &RedisBus{roller: r}, kstZone)
}
