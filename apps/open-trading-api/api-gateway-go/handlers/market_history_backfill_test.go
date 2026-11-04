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
	for i, wantStatus := range []int{202, 200, 502} {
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
		if i == 0 {
			if len(rows) != 0 || body["empty_kind"] != "history_backfill" || body["backfill_bars"] != float64(1) || body["empty_reason"] != "과거 봉 채우는 중" || body["provider_error_message"] != "history_backfill_in_progress" {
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
		} else if len(rows) != 0 || body["empty_kind"] != "query_failed" {
			t.Fatalf("real failure hidden: %+v", body)
		}
	}
	if calls != 3 {
		t.Fatalf("pending must be refetched, calls=%d", calls)
	}
}
