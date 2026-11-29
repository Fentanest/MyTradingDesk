package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func eveningCapture(t *testing.T) (preopenSources, []marketdata.LastKnownRecord) {
	t.Helper()
	root := "testdata/last-known-closed-evening-2137"
	raw, e := os.ReadFile(filepath.Join(root, "manifest.json"))
	if e != nil {
		t.Fatal(e)
	}
	var manifest struct {
		Files []struct{ File, Mtime string }
	}
	if e = json.Unmarshal(raw, &manifest); e != nil {
		t.Fatal(e)
	}
	data := preopenSources{rows: map[string][]chartCacheBar{}, observed: map[string]string{}}
	// This fixture serves one symbol at a time, as the production core route does.
	// The caller selects its exact cache key via eveningCore below.
	_ = data
	recordsRaw, e := os.ReadFile(filepath.Join(root, "records.json"))
	if e != nil {
		t.Fatal(e)
	}
	var records []marketdata.LastKnownRecord
	if e = json.Unmarshal(recordsRaw, &records); e != nil {
		t.Fatal(e)
	}
	return data, records
}
func eveningSymbolSources(t *testing.T, symbol string) preopenSources {
	t.Helper()
	root := "testdata/last-known-closed-evening-2137"
	raw, e := os.ReadFile(filepath.Join(root, "manifest.json"))
	if e != nil {
		t.Fatal(e)
	}
	var manifest struct {
		Files []struct{ File, Mtime string }
	}
	if e = json.Unmarshal(raw, &manifest); e != nil {
		t.Fatal(e)
	}
	data := preopenSources{rows: map[string][]chartCacheBar{}, observed: map[string]string{}}
	for _, file := range manifest.Files {
		raw, e = os.ReadFile(filepath.Join(root, file.File))
		if e != nil {
			t.Fatal(e)
		}
		var saved struct {
			Key  chartCacheKey     `json:"key"`
			Bars []json.RawMessage `json:"bars"`
		}
		if e = json.Unmarshal(raw, &saved); e != nil {
			t.Fatal(e)
		}
		if saved.Key.Symbol != symbol {
			continue
		}
		for _, r := range saved.Bars {
			var b chartCacheBar
			if e = json.Unmarshal(r, &b.Candle); e != nil {
				t.Fatal(e)
			}
			data.rows[preopenKey(saved.Key)] = append(data.rows[preopenKey(saved.Key)], b)
		}
		data.observed[preopenKey(saved.Key)] = file.Mtime
	}
	return data
}
func TestClosedEvening2137StoredReplayIsStable(t *testing.T) {
	_, records := eveningCapture(t)
	now, _ := time.Parse(time.RFC3339, "2026-11-12T12:37:34Z")
	wants := map[string][]float64{"krx": {1254000, 208000, 364500}, "nxt": {1241000, 206500, 366500}, "unified": {1241000, 206500, 366500}}
	for _, axis := range []string{"krx", "nxt", "unified"} {
		for i, symbol := range []string{"000660", "005930", "079550"} {
			t.Run(axis+"/"+symbol, func(t *testing.T) {
				data := eveningSymbolSources(t, symbol)
				var normal, stored atomic.Int64
				core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					var in struct {
						Key      chartCacheKey   `json:"key"`
						AsOf     string          `json:"as_of"`
						Retained json.RawMessage `json:"retained_snapshot"`
					}
					raw, _ := io.ReadAll(r.Body)
					r.Body = io.NopCloser(bytes.NewReader(raw))
					_ = json.Unmarshal(raw, &in)
					if in.Key.Timeframe == "30m" {
						normal.Add(1)
						close := f1Bar(time.Date(2026, 11, 12, 15, 30, 0, 0, kstZone), wants[axis][i])
						_ = json.NewEncoder(w).Encode(chartCacheResponse{Key: in.Key, AsOf: in.AsOf,
							Source: "KIS", Health: "healthy", Verified: true, Bars: []chartCacheBar{close}})
						return
					}
					if len(in.Retained) > 0 {
						stored.Add(1)
					} else {
						normal.Add(1)
					}
					reply := httptest.NewRecorder()
					data.serve(reply, r)
					var body map[string]any
					_ = json.Unmarshal(reply.Body.Bytes(), &body)
					if len(in.Retained) == 0 {
						body["provider_calls"] = 1
					}
					w.WriteHeader(reply.Code)
					_ = json.NewEncoder(w).Encode(body)
				}))
				defer core.Close()
				d := preopenDeps(t, "kr", core.URL)
				d.LastKnownQuotes = n14BWriteRecords(t, records...)
				d.OrderAuthority.Calendar = n6Calendar{state: map[string]string{"krx": "KnownOpen", "nxt": "KnownOpen"}}
				var firstReads int64
				for attempt := 0; attempt < 3; attempt++ {
					at := now.Add(time.Duration(attempt) * time.Minute)
					ctx := context.WithValue(context.Background(), lastKnownPollKey{}, time.Minute)
					q := selectLastKnownPrice(ctx, d, "kr", axis, symbol, marketdata.Quote{}, at)
					if attempt == 0 {
						firstReads = stored.Load()
					}
					if q.Price == nil || *q.Price != wants[axis][i] || q.PriceDate != "2026-11-12" || q.ReferenceTradingDate != "2026-11-12" || q.QueryFailed {
						t.Fatalf("attempt %d wrong closed value: %+v", attempt, q)
					}
				}
				wantNormal := int64(0)
				if axis == "krx" && i != 0 {
					wantNormal = 1 // only these captures lack the retained closing auction
				}
				if normal.Load() != wantNormal {
					t.Fatalf("closed value made %d history reads, want %d", normal.Load(), wantNormal)
				}
				if stored.Load() != firstReads {
					t.Fatalf("completed closed source queried again: first=%d total=%d", firstReads, stored.Load())
				}
				if stored.Load() == 0 {
					t.Fatal("no readonly observations selected")
				}
			})
		}
	}
}

func TestClosedEveningNormalBudgetExpiryDoesNotEraseAcquiredFacts(t *testing.T) {
	_, records := eveningCapture(t)
	now, _ := time.Parse(time.RFC3339, "2026-11-12T12:37:34Z")
	for i, symbol := range []string{"000660", "005930", "079550"} {
		t.Run(symbol, func(t *testing.T) {
			data := eveningSymbolSources(t, symbol)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var normal atomic.Int64
			core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				r.Body = io.NopCloser(bytes.NewReader(raw))
				var in struct {
					Retained json.RawMessage `json:"retained_snapshot"`
				}
				_ = json.Unmarshal(raw, &in)
				if len(in.Retained) == 0 {
					normal.Add(1)
					cancel()
				}
				data.serve(w, r)
			}))
			defer core.Close()
			d := preopenDeps(t, "kr", core.URL)
			d.LastKnownQuotes = n14BWriteRecords(t, records...)
			d.OrderAuthority.Calendar = n6Calendar{state: map[string]string{"krx": "KnownOpen", "nxt": "KnownOpen"}}
			q := selectLastKnownPrice(ctx, d, "kr", "nxt", symbol, marketdata.Quote{}, now)
			want := []float64{1241000, 206500, 366500}[i]
			if q.Price == nil || *q.Price != want || q.PriceDate != "2026-11-12" || q.ReferenceTradingDate != "2026-11-12" {
				t.Fatalf("acquired facts lost after optional query budget: price=%v axis=%s date=%s reference=%s source=%s reason=%s", q.Price, q.QuoteAxis, q.PriceDate, q.ReferenceTradingDate, q.Source, q.DailyCloseReason)
			}
			if normal.Load() != 0 {
				t.Fatalf("closed request started %d optional collection queries", normal.Load())
			}
		})
	}
}

func eveningOwnBar(start, end, acquired string, price float64) lastKnownPriceDTO {
	return lastKnownPriceDTO{Market: "kr", Symbol: "000660", QuoteAxis: "krx", Price: &price, PriceDate: "2026-11-12", Source: "minute_close", BasisStart: &start, BasisEnd: &end, CacheObservedAt: &acquired}
}
func eveningClosedDeps(t *testing.T, records ...marketdata.LastKnownRecord) *Deps {
	return &Deps{LastKnownQuotes: n14BWriteRecords(t, records...), projectionCloses: &projectionCloseCache{}, OrderAuthority: &OrderAuthority{Calendar: n6Calendar{state: map[string]string{"krx": "KnownOpen", "nxt": "KnownOpen"}}}}
}
func TestClosedEveningOnlyAfter1540DoesNotReplaceTheRegularAxis(t *testing.T) {
	now, _ := time.Parse(time.RFC3339, "2026-11-12T12:37:34Z")
	record := n14BRecord("kr", "000660", "unified", "2026-11-12", "2026-11-12T06:40:00Z", 1251000)
	d := eveningClosedDeps(t, record)
	own := eveningOwnBar("2026-11-12T01:54:00Z", "2026-11-12T01:57:00Z", "2026-11-12T01:54:01Z", 1292000)
	got, replaced := lastKnownClosedFallback(context.Background(), d, "kr", "krx", "000660", own, now)
	if replaced || got.Price == nil || *got.Price != 1292000 || got.QuoteAxis != "krx" || got.BasisStart == nil || *got.BasisStart != "2026-11-12T01:54:00Z" {
		t.Fatal("another session replaced the axis", got, replaced)
	}
	// A previous-day trade is not evidence inside this requested session either.
	d = eveningClosedDeps(t, n14BRecord("kr", "000660", "unified", "2026-11-11", "2026-11-11T06:30:11Z", 1277000), record)
	other, _ := lastKnownRecordDTO(record)
	got, replaced = lastKnownClosedFallback(context.Background(), d, "kr", "krx", "000660", other, now)
	if replaced || got.Price != nil || got.Source != "unavailable" {
		t.Fatal("missing own/session value invented", got, replaced)
	}
}
func TestClosedEveningHealthyAxisCloseWinsAndStopLogIsATransition(t *testing.T) {
	now, _ := time.Parse(time.RFC3339, "2026-11-12T12:37:34Z")
	d := eveningClosedDeps(t, n14BRecord("kr", "000660", "unified", "2026-11-12", "2026-11-12T06:30:11Z", 1255000))
	healthy := eveningOwnBar("2026-11-12T06:30:00Z", "2026-11-12T06:33:00Z", "2026-11-12T06:33:01Z", 1254000)
	got, replaced := lastKnownClosedFallback(context.Background(), d, "kr", "krx", "000660", healthy, now)
	if replaced || got.Price == nil || *got.Price != 1254000 || got.QuoteAxis != "krx" {
		t.Fatal("healthy axis displaced (M4)", got, replaced)
	}
	stale := eveningOwnBar("2026-11-12T01:54:00Z", "2026-11-12T01:57:00Z", "2026-11-12T01:54:01Z", 1292000)
	var logs bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(previous)
	for i := 0; i < 3; i++ {
		lastKnownClosedFallback(context.Background(), d, "kr", "krx", "000660", stale, now)
	}
	if strings.Count(logs.String(), "state=axis_source_stopped_before_close") != 1 {
		t.Fatal("repeated polling log", logs.String())
	}
	lastKnownClosedFallback(context.Background(), d, "kr", "krx", "000660", healthy, now)
	lastKnownClosedFallback(context.Background(), d, "kr", "krx", "000660", stale, now)
	if strings.Count(logs.String(), "state=axis_source_stopped_before_close") != 2 {
		t.Fatal("recovery/stop transition missing", logs.String())
	}
	for _, field := range []string{"symbol=000660", "axis=krx", "last_axis_at=2026-11-12T01:54:00Z", "session_end_at=2026-11-12T06:30:00Z"} {
		if !strings.Contains(logs.String(), field) {
			t.Fatal("missing diagnostic", field, logs.String())
		}
	}
}
func TestClosedEveningCompletedValueIsNotReusedAfterNextOpening(t *testing.T) {
	now, _ := time.Parse(time.RFC3339, "2026-11-12T12:37:34Z")
	d := eveningClosedDeps(t)
	q := eveningOwnBar("2026-11-12T06:30:00Z", "2026-11-12T06:33:00Z", "2026-11-12T06:33:01Z", 1254000)
	lastKnownCacheClosed(context.Background(), d, "kr", "krx", "000660", q, now)
	if value, hit := lastKnownCachedClosed(d, "kr", "krx", "000660", nil, now.Add(time.Hour)); !hit || value.Price == nil || *value.Price != 1254000 {
		t.Fatal("completed close not reused", value, hit)
	}
	midnight, _ := time.Parse(time.RFC3339, "2026-11-12T15:01:00Z")
	if _, hit := lastKnownCachedClosed(d, "kr", "krx", "000660", nil, midnight); hit {
		t.Fatal("closed cache survived market trading-day rollover")
	}
	// A separately populated prior-day entry cannot leak past reopening either.
	lastKnownCacheClosed(context.Background(), d, "kr", "krx", "000660", q, now)
	opened, _ := time.Parse(time.RFC3339, "2026-11-13T00:01:00Z")
	if _, hit := lastKnownCachedClosed(d, "kr", "krx", "000660", nil, opened); hit {
		t.Fatal("closed cache survived next session opening")
	}
	live := marketdata.Quote{Code: "000660", Market: "kospi", FeedMode: "krx", Present: true, Price: 1260000, Date: "20261113", TradeTime: "090100", TZ: "Asia/Seoul", RecvTs: opened.UnixMilli()}
	got := selectLastKnownPriceFromRecords(context.Background(), d, "kr", "krx", "000660", live, opened, nil, nil, false)
	if got.Price == nil || *got.Price != 1260000 || got.PriceDate != "2026-11-13" || got.QuoteAxis != "krx" {
		t.Fatal("next-session tick lost to closed value", got)
	}
}

func TestClosedEveningQueryFailureUsesOwnedSessionFacts(t *testing.T) {
	_, records := eveningCapture(t)
	now, _ := time.Parse(time.RFC3339, "2026-11-12T12:37:34Z")
	for _, mode := range []string{"cancelled", "budget_exhausted", "fetch_failed"} {
		for _, axis := range []string{"krx", "nxt"} {
			t.Run(mode+"/"+axis, func(t *testing.T) {
				core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					http.Error(w, "fixture cache transport unavailable", http.StatusServiceUnavailable)
				}))
				defer core.Close()
				d := preopenDeps(t, "kr", core.URL)
				d.LastKnownQuotes = n14BWriteRecords(t, records...)
				d.OrderAuthority.Calendar = n6Calendar{state: map[string]string{"krx": "KnownOpen", "nxt": "KnownOpen"}}
				ctx := context.Background()
				if mode == "cancelled" {
					var cancel context.CancelFunc
					ctx, cancel = context.WithCancel(ctx)
					cancel()
				} else if mode == "budget_exhausted" {
					var cancel context.CancelFunc
					ctx, cancel = context.WithDeadline(ctx, time.Now().Add(-time.Second))
					defer cancel()
				}
				for i, symbol := range []string{"000660", "005930", "079550"} {
					q := selectLastKnownPrice(ctx, d, "kr", axis, symbol, marketdata.Quote{}, now)
					want := []float64{1241000, 206500, 366500}[i]
					if axis == "krx" {
						want = []float64{1254000, 208000, 364500}[i]
					}
					if q.Price == nil || *q.Price != want || q.PriceDate != "2026-11-12" || q.ReferenceTradingDate != "2026-11-12" || !q.QueryFailed {
						t.Fatalf("owned close changed under %s: price=%v date=%s reference=%s failed=%v", mode, q.Price, q.PriceDate, q.ReferenceTradingDate, q.QueryFailed)
					}
				}
			})
		}
	}
}
func TestClosedEveningNXAndUSSessionsUseTheSameClosingRule(t *testing.T) {
	for _, tc := range []struct{ market, axis, at, start, end, inside, outside, other string }{
		{"kr", "nxt", "2026-11-12T21:37:00+09:00", "2026-11-12T18:27:00+09:00", "2026-11-12T18:30:00+09:00", "2026-11-12T19:59:59+09:00", "2026-11-13T08:00:00+09:00", "unified"},
		{"us", "regular", "2026-11-12T17:00:00-05:00", "2026-11-12T15:00:00-05:00", "2026-11-12T15:03:00-05:00", "2026-11-12T15:59:59-05:00", "2026-11-12T16:00:00-05:00", "after"},
		{"us", "premarket", "2026-11-12T10:00:00-05:00", "2026-11-12T08:00:00-05:00", "2026-11-12T08:03:00-05:00", "2026-11-12T09:29:59-05:00", "2026-11-12T09:30:00-05:00", "regular"},
		{"us", "after", "2026-11-12T21:00:00-05:00", "2026-11-12T17:00:00-05:00", "2026-11-12T17:03:00-05:00", "2026-11-12T19:59:59-05:00", "2026-11-12T20:00:00-05:00", "daytime"},
		{"us", "daytime", "2026-11-12T08:00:00-05:00", "2026-11-12T02:00:00-05:00", "2026-11-12T02:03:00-05:00", "2026-11-12T03:59:59-05:00", "2026-11-12T04:00:00-05:00", "premarket"},
	} {
		t.Run(tc.market+"/"+tc.axis, func(t *testing.T) {
			at, _ := time.Parse(time.RFC3339, tc.at)
			code := "MSFT"
			nativeAxis := tc.axis
			if tc.market == "kr" {
				code = "000660"
				nativeAxis = "unified"
			}
			records := []marketdata.LastKnownRecord{n14BRecord(tc.market, code, nativeAxis, "2026-11-12", tc.inside, 521), n14BRecord(tc.market, code, tc.other, "2026-11-12", tc.outside, 999)}
			d := &Deps{LastKnownQuotes: n14BWriteRecords(t, records...), OrderAuthority: &OrderAuthority{Calendar: n6Calendar{state: map[string]string{"krx": "KnownOpen", "nxt": "KnownOpen", "regular": "KnownOpen"}}}}
			price := 510.0
			own := lastKnownPriceDTO{Market: tc.market, Symbol: code, QuoteAxis: tc.axis, Price: &price, PriceDate: "2026-11-12", Source: "minute_close", BasisStart: &tc.start, BasisEnd: &tc.end, CacheObservedAt: &tc.end}
			got, replaced := lastKnownClosedFallback(context.Background(), d, tc.market, tc.axis, code, own, at)
			if !replaced || got.Price == nil || *got.Price != 521 || got.QuotedAt == nil || *got.QuotedAt != tc.inside {
				t.Fatal("wrong session close", got, replaced)
			}
		})
	}
}

func TestClosedEveningUnifiedKeepsTheActualTradeClock(t *testing.T) {
	data := preopenData()
	data.observed = map[string]string{}
	for _, adjusted := range []bool{false, true} {
		key := preopenKey(chartCacheKey{Market: "kr", Axis: "UN", Session: "UN", Timeframe: "D", Adjusted: adjusted})
		rows := data.rows[key]
		rows[2].Candle.Close = 1241000
		rows[2].Candle.Volume = 100
		data.rows[key] = rows
		data.observed[key] = "2026-11-12T17:33:00Z"
	}
	core := httptest.NewServer(http.HandlerFunc(data.serve))
	defer core.Close()
	d := preopenDeps(t, "kr", core.URL)
	d.OrderAuthority.Calendar = n6Calendar{state: map[string]string{"krx": "KnownOpen", "nxt": "KnownOpen"}}
	native := n14BRecord("kr", "000660", "unified", "2026-11-12", "2026-11-12T10:59:59Z", 1241000)
	d.LastKnownQuotes = n14BWriteRecords(t, native)
	now, _ := time.Parse(time.RFC3339, "2026-11-12T22:19:00Z")
	q := selectLastKnownPrice(context.Background(), d, "kr", "unified", "000660", marketdata.Quote{}, now)
	if q.Price == nil || *q.Price != 1241000 || q.Source != "feed_snapshot" || q.QuotedAt == nil || *q.QuotedAt != "2026-11-12T10:59:59Z" {
		t.Fatal("daily date hid the actual unified trade clock", q)
	}
}
