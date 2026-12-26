package handlers

import (
	"context"
	"encoding/json"
	"github.com/fentanest/mytradingdesk/pkg/svckit/testkit"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestClosedKRDailyFinalityRefreshOnceAndRetryWithoutLosingValue(t *testing.T) {
	// This test opens the shared refresh itself, so the display reads must
	// observe the flight outcome instead of racing its 50ms budget on a busy
	// host. The product default and the pending result a slow refresh returns
	// are unchanged; that design is asserted deterministically by
	// TestClosedKRDailyFinalityReturnsPendingThenReportsDetachedOutcome.
	restoreWait := dailyFinalityWait
	dailyFinalityWait = 30 * time.Second
	defer func() { dailyFinalityWait = restoreWait }()

	boundary, _ := time.Parse(time.RFC3339, "2026-11-12T21:00:00Z")
	ts := boundary.Add(-21 * time.Hour).Unix()
	var calls atomic.Int64
	var fail atomic.Bool
	var gate atomic.Bool
	entered, release := make(chan struct{}), make(chan struct{})
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Key      chartCacheKey   `json:"key"`
			AsOf     string          `json:"as_of"`
			Retained json.RawMessage `json:"retained_snapshot"`
		}
		if e := json.NewDecoder(r.Body).Decode(&in); e != nil {
			t.Error(e)
			return
		}
		if in.Key.Timeframe == "30m" {
			bar := f1Bar(time.Date(2026, 11, 12, 15, 30, 0, 0, kstZone), 207000)
			_ = json.NewEncoder(w).Encode(chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: "KIS",
				Health: "healthy", Verified: true, Bars: []chartCacheBar{bar}})
			return
		}
		if in.Key.Timeframe != "D" {
			_ = json.NewEncoder(w).Encode(chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: "KIS",
				Health: "healthy", Reason: "retained_traded_observations"})
			return
		}
		at, _ := time.Parse(time.RFC3339, in.AsOf)
		b := chartCacheBar{State: "Forming", Settlement: boundary.Unix(), CurrentBar: at.Before(boundary)}
		b.Candle.Ts, b.Candle.Open, b.Candle.High, b.Candle.Low, b.Candle.Close, b.Candle.Volume = ts, 208500, 214000, 206000, 206500, 19721557
		reason := "retained_traded_observations"
		if len(in.Retained) == 0 {
			calls.Add(1)
			if gate.CompareAndSwap(true, false) {
				close(entered)
				<-release
			}
			if fail.Load() {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			b.Candle.Close, b.State, b.CurrentBar = 208000, "Closed", false
			reason = ""
		}
		_ = json.NewEncoder(w).Encode(chartCacheResponse{Key: in.Key, Source: "KIS", AsOf: in.AsOf, Bars: []chartCacheBar{b}, Reason: reason, Health: "healthy", Verified: true})
	}))
	defer core.Close()
	d := &Deps{RetainedHistory: newRetainedHistoryReader(core.URL, []byte("synthetic-retained-secret-32-bytes")), projectionCloses: &projectionCloseCache{}, OrderAuthority: &OrderAuthority{Calendar: n6Calendar{state: map[string]string{"krx": "KnownOpen", "nxt": "KnownOpen"}}}}
	read := func(axis string, now time.Time, adjusted bool) (chartCacheResponse, bool, bool) {
		state := &lastKnownReadState{}
		ctx := context.WithValue(context.Background(), lastKnownReadStateKey{}, state)
		rows, ok := lastKnownTradedSnapshotAdjusted(ctx, d, "kr", axis, "005930", "D", "", now, adjusted)
		return rows, ok, state.failed
	}
	rows, ok, _ := read("krx", boundary.Add(-time.Minute), false)
	if !ok || rows.Bars[0].Candle.Close != 206500 || calls.Load() != 0 {
		t.Fatal(rows, calls.Load())
	}
	fail.Store(true)
	for _, elapsed := range []time.Duration{time.Minute, time.Minute + 5*time.Second} {
		rows, ok, failed := read("krx", boundary.Add(elapsed), false)
		if !ok || !failed || rows.Bars[0].Candle.Close != 206500 || calls.Load() != 1 {
			t.Fatal("failed refresh changed stored value or hid failure", rows, calls.Load(), failed)
		}
	}
	fail.Store(false)
	gate.Store(true)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rows, ok, failed := read("krx", boundary.Add(2*time.Minute), false)
			if !ok || failed || rows.Bars[0].Candle.Close != 208000 {
				t.Error(rows, ok, failed)
			}
		}()
	}
	<-entered
	close(release)
	wg.Wait()
	if calls.Load() != 2 {
		t.Fatal("concurrent refresh did not join", calls.Load())
	}
	for i := 0; i < 4; i++ {
		rows, ok, _ = read("krx", boundary.Add(time.Duration(i+3)*time.Minute), false)
		if !ok || rows.Bars[0].Candle.Close != 208000 || calls.Load() != 2 {
			t.Fatal(rows, calls.Load())
		}
	}
	// Each selected axis/adjustment coordinate refreshes independently once.
	for _, axis := range []string{"nxt", "unified"} {
		for i := 0; i < 2; i++ {
			rows, ok, _ = read(axis, boundary.Add(7*time.Minute), false)
			if !ok || rows.Bars[0].Candle.Close != 208000 {
				t.Fatal(axis, rows)
			}
		}
	}
	if calls.Load() != 4 {
		t.Fatal("axis refresh count", calls.Load())
	}
	for i := 0; i < 2; i++ {
		rows, ok, _ = read("krx", boundary.Add(7*time.Minute), true)
		if !ok || rows.Bars[0].Candle.Close != 208000 {
			t.Fatal(rows)
		}
	}
	if calls.Load() != 5 {
		t.Fatal("adjustment key not isolated", calls.Load())
	}
	// The KRX card preserves the independently verified closing print while
	// the stored daily bar fails and then recovers its finality refresh.
	d.projectionCloses = &projectionCloseCache{}
	d.LastKnownQuotes = n14BWriteRecords(t)
	d.RustEngine = core.URL
	fail.Store(true)
	value := selectLastKnownPriceFromRecords(context.Background(), d, "kr", "krx", "005930", marketdata.Quote{}, boundary.Add(8*time.Minute), nil, nil, true)
	if value.Price == nil || *value.Price != 207000 || !value.QueryFailed || value.Source != "daily_close" ||
		value.QuotedAt == nil || *value.QuotedAt != "2026-11-12T06:30:00Z" {
		t.Fatal("closed tab lost the closing print during refresh failure", value)
	}
	fail.Store(false)
	value = selectLastKnownPriceFromRecords(context.Background(), d, "kr", "krx", "005930", marketdata.Quote{}, boundary.Add(9*time.Minute), nil, nil, true)
	if value.Price == nil || *value.Price != 207000 || value.QueryFailed || value.Source != "daily_close" {
		t.Fatal("closed tab failed to recover", value)
	}

}

func TestClosedKRStaleRegularDailyRefreshPreservesDurableBasisOnFailure(t *testing.T) {
	restoreWait := dailyFinalityWait
	dailyFinalityWait = chartCoreTimeout
	defer func() { dailyFinalityWait = restoreWait }()

	now := time.Date(2026, 11, 29, 12, 0, 0, 0, kstZone)
	old := preopenBar("2026-11-13T00:00:00Z", 172500, 100)
	fresh := preopenBar("2026-11-26T00:00:00Z", 160200, 100)
	oldClock, refreshedClock := "2026-11-14T02:00:00Z", now.UTC().Format(time.RFC3339)
	var calls atomic.Int64
	var allowRefresh, written atomic.Bool
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Key      chartCacheKey   `json:"key"`
			AsOf     string          `json:"as_of"`
			Retained json.RawMessage `json:"retained_snapshot"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		out := chartCacheResponse{Key: in.Key, Source: "KIS", AsOf: in.AsOf, Health: "healthy"}
		if (in.Key.Axis == "J" || in.Key.Axis == "UN") && in.Key.Timeframe == "D" && !in.Key.Adjusted {
			out.Bars, out.CacheObservedAt = []chartCacheBar{old}, &oldClock
			if written.Load() {
				out.Bars, out.CacheObservedAt = []chartCacheBar{old, fresh}, &refreshedClock
			}
		}
		if len(in.Retained) > 0 {
			out.Reason = "retained_traded_observations"
		} else {
			calls.Add(1)
			if !allowRefresh.Load() {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			if in.Key.Axis != "J" || in.Key.Timeframe != "D" || in.Key.Adjusted {
				t.Errorf("refresh used wrong cache coordinate: %+v", in.Key)
			}
			written.Store(true)
			// The ordinary core response does not carry the file observation clock.
			out.Bars, out.CacheObservedAt, out.Verified = []chartCacheBar{old, fresh}, nil, true
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	defer core.Close()
	d := preopenDeps(t, "kr", core.URL)
	calendar := n14ICalendar{}
	for _, venue := range []string{"krx", "nxt"} {
		n14IAddCalendarDays(calendar, "kr", venue, map[string]string{
			"20261127": calendarRuleOpen, "20261128": calendarRuleClosed, "20261129": calendarRuleClosed,
			"20261130": calendarRuleOpen,
		})
	}
	d.OrderAuthority.Calendar = calendar
	scope, closed := lastKnownClosedSessionAt(d, "kr", "krx", now)
	if !closed || scope.end.In(kstZone).Format("2006-01-02") != "2026-11-27" {
		t.Fatalf("fixture lacks the closed Friday session: %+v %t", scope, closed)
	}
	record := n14BRecord("kr", "035420", "unified", "2026-11-27", "2026-11-27T10:59:59Z", 164000)
	record.Payload["change"], record.Payload["change_pct"] = "3800", "2.37"
	records := map[string]marketdata.LastKnownRecord{"unified": record}
	check := func(at time.Time, withDaily, failed bool, date string, expectedCalls int64) {
		t.Helper()
		value := selectLastKnownPriceFromRecords(context.Background(), d, "kr", "unified", "035420", marketdata.Quote{}, at, records, nil, withDaily)
		if value.Price == nil || *value.Price != 164000 || value.PriceDate != "2026-11-27" ||
			value.PreviousClose == nil || *value.PreviousClose != 160200 || value.PreviousCloseDate != date ||
			value.QueryFailed != failed || calls.Load() != expectedCalls {
			t.Fatalf("price=%+v basis-date=%q failed=%t refreshes=%d; want date=%q failed=%t refreshes=%d",
				value, value.PreviousCloseDate, value.QueryFailed, calls.Load(), date, failed, expectedCalls)
		}
	}
	check(now, false, false, "", 0)
	check(now.Add(time.Second), true, true, "", 1)
	failExpires := storedDailyFinalityExpires(t, d.projectionCloses, "035420", "J", now.Add(time.Second+dailyFinalityFailTTL))
	allowRefresh.Store(true)
	check(failExpires.Add(-time.Second), true, true, "", 1)
	check(failExpires, true, false, "2026-11-26", 2)
	check(failExpires.Add(time.Second), true, false, "2026-11-26", 2)
}

func storedDailyFinalityExpires(t *testing.T, cache *projectionCloseCache, symbol, axis string, minExpires time.Time) time.Time {
	t.Helper()
	cache.mu.Lock()
	defer cache.mu.Unlock()
	for key, entry := range cache.entries {
		if key.symbol == symbol && entry.reason != "" && (axis == "" || strings.Contains(key.axis, ":"+axis+":")) {
			if entry.expires.Before(minExpires) {
				t.Fatalf("failure cache expired too early: %v < %v", entry.expires, minExpires)
			}
			return entry.expires
		}
	}
	t.Fatalf("missing failure cache entry for %s/%s", symbol, axis)
	return time.Time{}
}

func TestClosedKRDailyFinalityReturnsPendingThenReportsDetachedOutcome(t *testing.T) {
	for _, fail := range []bool{false, true} {
		name := "success"
		if fail {
			name = "503"
		}
		t.Run(name, func(t *testing.T) {
			restoreWait := dailyFinalityWait
			defer func() { dailyFinalityWait = restoreWait }()

			now := time.Date(2026, 11, 13, 6, 11, 0, 0, kstZone)
			var calls atomic.Int32
			var failing atomic.Bool
			failing.Store(fail)
			entered, release := make(chan struct{}), make(chan struct{})
			ctx := testkit.NewManualDeadline(context.Background())
			var unblock sync.Once
			openGate := func() { unblock.Do(func() { close(release) }) }
			core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var in struct {
					Key      chartCacheKey
					AsOf     string          `json:"as_of"`
					Retained json.RawMessage `json:"retained_snapshot"`
				}
				_ = json.NewDecoder(r.Body).Decode(&in)
				out := chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: "KIS", Health: "healthy", Verified: true, Reason: "retained_traded_observations"}
				if in.Key.Timeframe == "D" && in.Key.Axis == "NX" && !in.Key.Adjusted {
					bar := preopenBar("2026-11-12T00:00:00Z", 100, 10)
					bar.State = "Forming"
					bar.Settlement = time.Date(2026, 11, 13, 6, 0, 0, 0, kstZone).Unix()
					if len(in.Retained) == 0 {
						if calls.Add(1) == 1 {
							close(entered)
							ctx.Expire()
							<-release
						}
						if failing.Load() {
							w.WriteHeader(http.StatusServiceUnavailable)
							return
						}
						out.Reason = ""
						bar.State, bar.Candle.Close = "Closed", 101
					}
					out.Bars = []chartCacheBar{bar}
				}
				_ = json.NewEncoder(w).Encode(out)
			}))
			defer core.Close()
			defer openGate()
			d := preopenDeps(t, "kr", core.URL)
			d.OrderAuthority.Calendar = n6Calendar{state: map[string]string{"krx": "KnownOpen", "nxt": "KnownOpen"}}
			check := func(ctx context.Context, at time.Time, want float64, source, reason string, failed bool) {
				t.Helper()
				got := selectLastKnownPrice(ctx, d, "kr", "nxt", "005930", marketdata.Quote{}, at)
				if got.Price == nil || *got.Price != want || got.Source != source || got.DailyCloseReason != reason || got.QueryFailed != failed {
					t.Fatalf("price=%v source=%s reason=%s failed=%t, want %.0f/%s/%s/%t", got.Price, got.Source, got.DailyCloseReason, got.QueryFailed, want, source, reason, failed)
				}
			}
			// Wait strictly on ctx.Expire() (fired after Core receives the detached
			// collection) so host speed never races the 50ms display wait budget.
			dailyFinalityWait = chartCoreTimeout
			check(ctx, now, 100, "daily_observation", dailyFinalityPending, false)
			select {
			case <-entered:
			default:
				t.Fatal("detached collection never reached Core before pending return")
			}
			// With the flight pinned behind release, the product wait timer must
			// return pending without starting a second collection.
			dailyFinalityWait = restoreWait
			check(context.Background(), now.Add(time.Second), 100, "daily_observation", dailyFinalityPending, false)
			if calls.Load() != 1 {
				t.Fatalf("joined poll started %d collections", calls.Load())
			}
			d.projectionCloses.mu.Lock()
			var done <-chan struct{}
			for _, flight := range d.projectionCloses.finalityFlights {
				done = flight.done
			}
			d.projectionCloses.mu.Unlock()
			if done == nil {
				t.Fatal("display cancellation stopped the detached collection")
			}
			openGate()
			<-done
			dailyFinalityWait = chartCoreTimeout
			if fail {
				failExpires := storedDailyFinalityExpires(t, d.projectionCloses, "005930", "NX", now.Add(dailyFinalityFailTTL))
				check(context.Background(), now.Add(2*time.Second), 100, "daily_observation", "history_cache_query_failed", true)
				failing.Store(false)
				check(context.Background(), failExpires.Add(-time.Second), 100, "daily_observation", "history_cache_query_failed", true)
				if calls.Load() != 1 {
					t.Fatal("failure was queried again inside its TTL")
				}
				check(context.Background(), failExpires, 101, "daily_close", "", false)
				if calls.Load() != 2 {
					t.Fatal("expired failure did not refresh")
				}
			} else {
				check(context.Background(), now.Add(2*time.Second), 101, "daily_close", "", false)
				if calls.Load() != 1 {
					t.Fatal("successful collection was repeated")
				}
			}
		})
	}
}
