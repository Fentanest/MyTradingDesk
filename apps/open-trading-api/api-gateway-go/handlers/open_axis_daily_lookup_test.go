package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
)

// openAxisCase polls one open axis (US regular or KR krx) with a fake core.
// mode: fresh | empty_retained | old_quote | missing_quote_time | http_failure | empty_daily
// Returns responses and the number of broker-capable (non-retained) core calls.
func openAxisCase(t *testing.T, market, mode string, symbols, polls int) ([]lastKnownPriceDTO, int32) {
	t.Helper()
	now, _ := time.Parse(time.RFC3339, "2026-11-12T15:30:00Z")
	axis, code := "regular", "AAPL"
	if market == "kr" {
		now, _ = time.Parse(time.RFC3339, "2026-11-12T01:30:00Z")
		axis, code = "krx", "000660"
	}
	data := preopenData()
	brokerData := preopenData() // answers the (broker-capable) daily query with a traded current-day row
	stamp := now.Add(-time.Second).UTC().Format(time.RFC3339Nano)
	brokerData.observed = map[string]string{}
	for key, rows := range brokerData.rows {
		if !strings.Contains(key, "|D|") {
			continue
		}
		for i := range rows {
			if time.Unix(rows[i].Candle.Ts, 0).UTC().Format("2006-01-02") == "2026-11-12" {
				rows[i].Candle.Open, rows[i].Candle.High, rows[i].Candle.Low, rows[i].Candle.Close, rows[i].Candle.Volume = 350, 401, 349, 400, 100
			}
		}
		brokerData.rows[key], brokerData.observed[key] = rows, stamp
	}
	var calls atomic.Int32
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		retained := strings.Contains(string(b), "retained_snapshot")
		if !retained {
			calls.Add(1)
		}
		if retained && mode == "empty_retained" {
			var req struct {
				Key  chartCacheKey `json:"key"`
				AsOf string        `json:"as_of"`
			}
			_ = json.Unmarshal(b, &req)
			_ = json.NewEncoder(w).Encode(chartCacheResponse{Key: req.Key, AsOf: req.AsOf, Source: map[string]string{"kr": "KIS", "us": "LS"}[req.Key.Market], Reason: "retained_traded_observations"})
			return
		}
		if !retained && mode == "http_failure" {
			w.WriteHeader(503)
			return
		}
		r.Body = io.NopCloser(strings.NewReader(string(b)))
		if !retained && (mode == "old_quote" || mode == "missing_quote_time") {
			rec := httptest.NewRecorder()
			brokerData.serve(rec, r)
			var v chartCacheResponse
			_ = json.Unmarshal(rec.Body.Bytes(), &v)
			v.ProviderCalls = 1
			_ = json.NewEncoder(w).Encode(v)
			return
		}
		data.serve(w, r)
	}))
	defer core.Close()
	d := preopenDeps(t, market, core.URL)
	d.OrderAuthority.Now = func() time.Time { return now }
	d.OrderAuthority.Calendar = n6Calendar{state: map[string]string{"krx": "KnownOpen", "regular": "KnownOpen"}}
	names := []string{"AAPL", "MSFT", "AMZN", "NVDA", "META", "GOOG", "TSLA"}
	catalog, codes := []map[string]string{}, []string{}
	for i := 0; i < symbols; i++ {
		s := code
		if symbols > 1 {
			s = names[i]
			if market == "kr" {
				s = fmt.Sprintf("%06d", 660+i)
			}
		}
		codes = append(codes, s)
		catalog = append(catalog, map[string]string{"symbol": s, "exchange": "NAS"})
	}
	raw, _ := json.Marshal(catalog)
	_ = os.WriteFile(filepath.Join(d.DataRoot, "shared/catalog/us/symbols.json"), raw, 0640)
	out := []lastKnownPriceDTO{}
	for p := 0; p < polls; p++ {
		for _, s := range codes {
			q := marketdata.Quote{Code: s, Present: true, Price: 356.5, Open: 350, High: 357, Low: 349, AccVolume: 1000, Change: 1.7, ChangePct: 0.479, RecvTs: now.Add(-2 * time.Second).UnixMilli(), Market: "us", SessionCode: "regular", TZ: "America/New_York", Date: "20261112", TradeTime: "102958"}
			if market == "kr" {
				q.Price, q.Market, q.FeedMode, q.SessionCode, q.TZ = 1291000, "kr", "krx", "", "Asia/Seoul"
			}
			switch mode {
			case "old_quote":
				q.TradeTime = "102900"
			case "missing_quote_time":
				q.TradeTime = ""
			case "http_failure":
				q = marketdata.Quote{}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			out = append(out, selectLastKnownPriceFromRecords(ctx, d, market, axis, s, q, now, nil, nil, true))
			cancel()
		}
	}
	return out, calls.Load()
}

// Fresh requested-axis trades on an open axis: the per-poll daily observation is
// not sent; later polls of the same symbols reuse the day's confirmed lookup.
func TestOpenAxisFreshTradeDoesNotRepeatDailyQuery(t *testing.T) {
	for _, market := range []string{"us", "kr"} {
		t.Run(market, func(t *testing.T) {
			out, calls := openAxisCase(t, market, "fresh", 7, 3)
			for _, q := range out {
				if q.Kind != "live_tick" || q.Source != "ls-redis" || q.QueryFailed || q.DailyCloseReason != "" || q.Price == nil {
					t.Fatalf("%+v", q)
				}
			}
			// One confirmed lookup per symbol only when the retained store lacks the
			// prior regular close; this fixture's store has it, so none at all.
			if calls != 0 {
				t.Fatalf("daily queries: %d", calls)
			}
		})
	}
}

// An empty retained store is normal; the prior regular close must still come from
// real daily data (one confirmed lookup per symbol per day), never the provider delta.
func TestOpenAxisEmptyRetainedStillHasPriorRegularClose(t *testing.T) {
	out, calls := openAxisCase(t, "us", "empty_retained", 1, 3)
	for _, q := range out {
		if q.PreviousClose == nil || *q.PreviousClose != 355.53 || q.PreviousCloseDate != "2026-11-11" || q.QueryFailed {
			t.Fatalf("prior regular close lost: %+v", q)
		}
	}
	if calls != 1 {
		t.Fatalf("confirmed lookup should run once per symbol per day, got %d", calls)
	}
}

// A trade whose own time is old or missing is not fresh by the display rule; it
// must keep losing to the current daily observation exactly as before.
func TestOpenAxisStaleOrUntimedTradeIsNotPromoted(t *testing.T) {
	for _, mode := range []string{"old_quote", "missing_quote_time"} {
		t.Run(mode, func(t *testing.T) {
			out, calls := openAxisCase(t, "us", mode, 1, 1)
			if out[0].Kind == "live_tick" || out[0].StaleReason == "" && out[0].Source == "ls-redis" || calls == 0 {
				t.Fatalf("calls=%d %+v", calls, out[0])
			}
		})
	}
}

// A sent-and-failed daily lookup is a failed query; an empty answer is not.
func TestDailyLookupFailureReachesQueryFailed(t *testing.T) {
	out, _ := openAxisCase(t, "us", "http_failure", 1, 1)
	if !out[0].QueryFailed || out[0].DailyCloseReason != "history_cache_query_failed" {
		t.Fatalf("HTTP failure hidden: %+v", out[0])
	}
	for _, reason := range []string{"", "history_cache_unavailable", "session_daily_close_unavailable", "required_daily_close_unavailable", "history_search_call_budget_exhausted"} {
		if lastKnownDailyLookupFailed(reason) {
			t.Fatalf("%q is not a failed query", reason)
		}
	}
	if !lastKnownDailyLookupFailed("history_search_time_budget_exhausted") {
		t.Fatal("deadline is a failed query")
	}
}
