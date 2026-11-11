package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
)

func TestMinuteHistoryBackfillIsPendingThenCompletesWithoutCachingUnverifiedBars(t *testing.T) {
	calls := 0
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var in struct {
			Key  chartCacheKey `json:"key"`
			AsOf string        `json:"as_of"`
		}
		if err := json.NewDecoder(req.Body).Decode(&in); err != nil {
			t.Error(err)
			return
		}
		calls++
		out := chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: "KIS", Bars: []chartCacheBar{p3cBar(p3cPinnedNow.Add(-time.Hour).Unix(), 10, "Closed")}, Health: "healthy", Verified: true}
		if calls == 1 {
			out.Health = "unverified"
			out.Verified = false
			out.Reason = "history_backfill_in_progress"
		}
		if calls == 3 {
			out.Health = "query_failed"
			out.Verified = false
			out.Reason = "provider_query_failed"
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	defer core.Close()
	app := fiber.New()
	app.Get("/minute/:code", marketMinuteCandles(p3cPinnedDeps(core.URL)))
	// Explicit dates isolate this test from local calendar files and other caches.
	// A failed response with received rows is HTTP 200 plus an explicit failure kind.
	for i, wantStatus := range []int{202, 200, 200} {
		res, err := app.Test(httptest.NewRequest("GET", "/minute/009150?market=UN&period=60m&from=20261021&to=20261021", nil), -1)
		if err != nil {
			t.Fatal(err)
		}
		var body map[string]any
		if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != wantStatus {
			t.Fatalf("cycle %d: HTTP %d want %d: %+v", i, res.StatusCode, wantStatus, body)
		}
		rows := body["candles"].([]any)
		if len(rows) != 1 || parseFloat64Loose(asMap(rows[0])["c"]) != 70500 || parseFloat64Loose(asMap(rows[0])["v"]) != 10 || int64(parseFloat64Loose(asMap(rows[0])["ts"])) != p3cPinnedNow.Add(-time.Hour).Unix() || body["empty_reason"] != "" {
			t.Fatal("received values or empty-only reason changed", body)
		}
		if i == 0 {
			if len(rows) != 1 || body["empty_kind"] != "history_backfill" || body["backfill_bars"] != float64(1) || body["empty_reason"] != "" || body["provider_error_message"] != "history_backfill_in_progress" {
				t.Fatalf("pending state/bars lost: %+v", body)
			}
		} else if i == 1 {
			if len(rows) != 1 || body["backfill_bars"] != nil {
				t.Fatalf("completion not fresh: %+v", body)
			}
			// Force the next round past the normal successful minute reuse.
			chartMinuteCache.Lock()
			chartMinuteCache.entries = map[string]chartMinuteCacheEntry{}
			chartMinuteCache.Unlock()
		} else if len(rows) != 1 || body["empty_kind"] != "query_failed" || body["provider_error_class"] != "query_failed" {
			t.Fatalf("real failure hidden: %+v", body)
		}
	}
	if calls != 3 {
		t.Fatalf("pending must be refetched, calls=%d", calls)
	}
}

func TestDeskAllSessionHistoryUsesCommonPendingAndFailureClassification(t *testing.T) {
	for _, period := range []string{"1m", "3m", "60m"} {
		t.Run(period, func(t *testing.T) {
			calls := 0
			core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/history-cache" || r.Method != "POST" {
					t.Fatalf("wrong query path: %s %s", r.Method, r.URL)
				}
				var in chartSeriesRequest
				if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
					t.Error(err)
					return
				}
				if in.Key.Session != "all" || in.Key.Timeframe != period || in.Desk == nil {
					t.Errorf("input lost: %+v", in)
				}
				calls++
				out := chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: "LS", Bars: []chartCacheBar{}, Health: "unverified", Reason: "history_backfill_in_progress"}
				if calls == 2 {
					out.Verified = true
					out.Health = "healthy"
					out.Reason = ""
					out.DeskChartResponse = json.RawMessage(`{"symbol":"FRESH","period":"` + period + `","session":"all","candles":[],"desk_chart":{"state":"unavailable","reason":"evidence_unavailable"}}`)
				}
				if calls == 3 {
					out.Health = "query_failed"
					out.Reason = "provider_query_failed"
				}
				json.NewEncoder(w).Encode(out)
			}))
			defer core.Close()
			app := fiber.New()
			RegisterOverseasChart(app.Group("/us"), &Deps{RustEngine: core.URL})
			for i, want := range []int{202, 200, 502} {
				res, err := app.Test(httptest.NewRequest("GET", "/us/candles/FRESH?view=desk_all_sessions_v1&exchange=NAS&period="+period+"&session=all&days=1", nil), -1)
				if err != nil {
					t.Fatal(err)
				}
				var body map[string]any
				json.NewDecoder(res.Body).Decode(&body)
				res.Body.Close()
				if res.StatusCode != want {
					t.Fatalf("cycle %d status=%d: %+v", i, res.StatusCode, body)
				}
				if i == 0 && (body["empty_kind"] != "history_backfill" || len(body["candles"].([]any)) != 0) {
					t.Fatalf("pending lost: %+v", body)
				}
				if i == 2 && body["empty_kind"] != "query_failed" {
					t.Fatalf("failure became pending: %+v", body)
				}
			}
			if calls != 3 {
				t.Fatalf("pending cached: %d", calls)
			}
		})
	}
}

func TestTodayHistoryBackfillUsesPendingWithoutHidingProviderFailure(t *testing.T) {
	calls := 0
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var in chartSeriesRequest
		if err := json.NewDecoder(req.Body).Decode(&in); err != nil {
			t.Error(err)
			return
		}
		calls++
		out := chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: "KIS", Bars: []chartCacheBar{}, Health: "unverified", Reason: "history_backfill_in_progress"}
		if calls == 2 {
			out.Health = "healthy"
			out.Reason = ""
			out.Verified = true
		}
		if calls == 3 {
			out.Health = "query_failed"
			out.Reason = "provider_query_failed"
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	defer core.Close()
	app := fiber.New()
	app.Get("/minute/:code", marketMinuteCandles(p3cPinnedDeps(core.URL)))
	for i, status := range []int{202, 200, 502} {
		res, err := app.Test(httptest.NewRequest("GET", "/minute/086280?market=UN&period=3m&window=today", nil), -1)
		if err != nil {
			t.Fatal(err)
		}
		var body map[string]any
		if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != status {
			t.Fatalf("cycle %d: HTTP %d want %d: %+v", i, res.StatusCode, status, body)
		}
		if i == 0 && (body["empty_kind"] != "history_backfill" || body["backfill_bars"] != float64(0) || len(body["candles"].([]any)) != 0) {
			t.Fatalf("pending disclosed rows or lost classification: %+v", body)
		}
		if i == 2 && body["empty_kind"] != "query_failed" {
			t.Fatalf("provider failure hidden: %+v", body)
		}
		chartMinuteCache.Lock()
		chartMinuteCache.entries = map[string]chartMinuteCacheEntry{}
		chartMinuteCache.Unlock()
	}
}

func TestDeskHistoryKeepsReceivedRowsAndSharedGapNotice(t *testing.T) {
	health := "gap"
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in chartSeriesRequest
		json.NewDecoder(r.Body).Decode(&in)
		now, _ := time.Parse(time.RFC3339, in.AsOf)
		b := p3cBar(now.Add(-time.Minute).Unix(), 3, "Closed")
		json.NewEncoder(w).Encode(chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: "LS", Health: health, Reason: "sample gap", Bars: []chartCacheBar{b}})
	}))
	defer core.Close()
	app := fiber.New()
	RegisterOverseasChart(app.Group("/us"), &Deps{RustEngine: core.URL})
	for _, state := range []string{"gap", "query_failed"} {
		health = state
		resp, err := app.Test(httptest.NewRequest("GET", "/us/candles/FRESH?view=desk_all_sessions_v1&exchange=NAS&period=1m&session=all&days=1", nil), testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		var out map[string]any
		json.NewDecoder(resp.Body).Decode(&out)
		resp.Body.Close()
		want := 200
		if state == "query_failed" && (out["empty_kind"] != "query_failed" || out["provider_error_class"] != "query_failed") {
			t.Fatal("received rows must retain the failure classification", out)
		}
		rows := asArray(out["candles"])
		if resp.StatusCode != want || len(rows) != 1 || parseFloat64Loose(asMap(rows[0])["c"]) != 70500 || parseFloat64Loose(asMap(rows[0])["v"]) != 3 || out["empty_reason"] != "" || out["cache_verified"] != false {
			t.Fatal(state, resp.StatusCode, out)
		}
		if state == "gap" && out["provider_failure_reason"] != "일부 구간을 받지 못했습니다" {
			t.Fatal(out)
		}
	}
}
