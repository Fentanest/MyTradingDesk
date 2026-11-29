package handlers

import (
	"context"
	"encoding/json"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestClosedKRDailyFinalityRefreshOnceAndRetryWithoutLosingValue(t *testing.T) {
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
	for i := 0; i < 2; i++ {
		rows, ok, failed := read("krx", boundary.Add(time.Minute), false)
		if !ok || !failed || rows.Bars[0].Candle.Close != 206500 || calls.Load() != int64(i+1) {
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
	if calls.Load() != 3 {
		t.Fatal("concurrent refresh did not join", calls.Load())
	}
	for i := 0; i < 4; i++ {
		rows, ok, _ = read("krx", boundary.Add(time.Duration(i+3)*time.Minute), false)
		if !ok || rows.Bars[0].Candle.Close != 208000 || calls.Load() != 3 {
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
	if calls.Load() != 5 {
		t.Fatal("axis refresh count", calls.Load())
	}
	for i := 0; i < 2; i++ {
		rows, ok, _ = read("krx", boundary.Add(7*time.Minute), true)
		if !ok || rows.Bars[0].Candle.Close != 208000 {
			t.Fatal(rows)
		}
	}
	if calls.Load() != 6 {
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
		if in.Key.Axis == "J" && in.Key.Timeframe == "D" && !in.Key.Adjusted {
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
	allowRefresh.Store(true)
	check(now.Add(2*time.Second), true, false, "2026-11-26", 2)
	check(now.Add(3*time.Second), true, false, "2026-11-26", 2)
}
