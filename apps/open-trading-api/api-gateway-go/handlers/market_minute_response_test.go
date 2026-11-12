package handlers

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
	"github.com/redis/go-redis/v9"
)

// Exercise both production handlers, not a second copy of their projection.
// Only the dedicated synthetic feed key in the approved test DB is written.
func TestMinuteResponseHandlersPreserveStateAndWire(t *testing.T) {
	redisURL := os.Getenv("REDIS_TEST_URL")
	opt, err := redis.ParseURL(redisURL)
	if err != nil {
		t.Fatalf("isolated REDIS_TEST_URL required: %v", err)
	}
	host, port, err := net.SplitHostPort(opt.Addr)
	ip := net.ParseIP(host)
	if err != nil || ip == nil || !ip.IsLoopback() || port == "6379" || opt.DB != 15 {
		t.Fatal("minute response test requires an isolated loopback Redis port and DB 15")
	}
	rdb := redis.NewClient(opt)
	defer rdb.Close()
	ctx := context.Background()
	if err := rdb.Ping(ctx).Err(); err != nil {
		t.Fatal(err)
	}
	const feedKey = "md:candle:K6BTEST:1m"
	if n, err := rdb.Exists(ctx, feedKey).Result(); err != nil || n != 0 {
		t.Fatalf("synthetic key must be unused: exists=%d err=%v", n, err)
	}
	now := atET(2026, 10, 21, 11, 0)
	ts := now.Add(-time.Minute).Unix()
	for _, tc := range []struct {
		name, market, rowState, feedState, source, current string
		storeFailed, feedFailed                            bool
		status                                             int
	}{
		{name: "kr_current", market: "kr", rowState: "Forming", source: "history-cache:KIS", current: "present", status: 200},
		{name: "kr_no_current", market: "kr", rowState: "Closed", source: "history-cache:KIS", current: "not_expected", status: 200},
		{name: "kr_failed", market: "kr", storeFailed: true, source: "history-cache:KIS", current: "not_expected", status: 502},
		{name: "us_store_failed_current", market: "us", storeFailed: true, feedState: "forming", source: "feed", current: "present", status: 200},
		{name: "us_store_failed_no_current", market: "us", storeFailed: true, feedState: "final", source: "feed", current: "missing_retryable", status: 200},
		{name: "us_feed_failed_current", market: "us", rowState: "Forming", feedFailed: true, source: "history-cache:LS", current: "present", status: 200},
		{name: "us_both_failed", market: "us", storeFailed: true, feedFailed: true, source: "none", current: "missing_retryable", status: 502},
	} {
		t.Run(tc.name, func(t *testing.T) {
			core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Method != http.MethodPost || req.URL.Path != "/api/history-cache" {
					t.Errorf("unexpected core call: %s %s", req.Method, req.URL.Path)
				}
				if tc.storeFailed {
					http.Error(w, "synthetic provider failure", http.StatusServiceUnavailable)
					return
				}
				var in struct {
					Key  chartCacheKey `json:"key"`
					AsOf string        `json:"as_of"`
				}
				if err := json.NewDecoder(req.Body).Decode(&in); err != nil {
					t.Error(err)
					return
				}
				json.NewEncoder(w).Encode(chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: map[string]string{"kr": "KIS", "us": "LS"}[tc.market],
					Verified: true, Health: "healthy", Bars: []chartCacheBar{p3cBar(ts, 123, tc.rowState)}})
			}))
			defer core.Close()
			d := &Deps{RustEngine: core.URL, DataRoot: t.TempDir(), OrderAuthority: &OrderAuthority{Now: func() time.Time { return now }}}
			if tc.market == "us" && !tc.feedFailed {
				md, err := marketdata.New(redisURL)
				if err != nil {
					t.Fatal(err)
				}
				defer md.Close()
				d.MarketData = md
				wire, _ := json.Marshal(marketdata.MinuteBar{Ts: ts, Open: 10, High: 12, Low: 9, Cls: 11, Vol: 5,
					Session: "regular", Finality: tc.feedState, CaptureCoverage: "complete", Source: "ls_realtime_capture"})
				if err := rdb.RPush(ctx, feedKey, wire).Err(); err != nil {
					t.Fatal(err)
				}
				defer rdb.Del(ctx, feedKey)
			}
			app := fiber.New()
			app.Get("/minute/:code", marketMinuteCandles(d))
			path := "/minute/005930?market=J&period=1m&from=20261021&to=20261021"
			if tc.market == "us" {
				path = "/minute/K6BTEST?market=us&exchange=NAS&session=regular&period=1m&from=20261021&to=20261021"
			}
			resp, err := app.Test(httptest.NewRequest(http.MethodGet, path, nil), testWaitLimitMS(t))
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("HTTP_WIRE status=%d body=%s", resp.StatusCode, body)
			var out map[string]any
			if err := json.Unmarshal(body, &out); err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != tc.status || out["source"] != tc.source || out["current_bar_state"] != tc.current {
				t.Fatalf("state/status changed: status=%d payload=%s", resp.StatusCode, body)
			}
			if tc.current == "present" {
				if out["current_bar_ts"] != float64(ts) || out["current_bar_finality"] != "forming" {
					t.Fatalf("forming row lost authority: %s", body)
				}
			} else if out["current_bar_ts"] != nil {
				t.Fatalf("closed/failed input became current: %s", body)
			}
			if tc.market == "us" {
				if out["partial"] != true || out["query_failed"] != (tc.storeFailed && tc.feedFailed) ||
					out["store_query_failed"] != tc.storeFailed || out["feed_query_failed"] != tc.feedFailed ||
					out["provider_finality"] != "unknown" || out["provider_captured_at"] != nil {
					t.Fatalf("leg failure or unavailable provider proof changed: %s", body)
				}
			} else {
				if _, exists := out["query_failed"]; exists || out["feed_overlay"] != false || out["state_as_of"] != now.UTC().Format(time.RFC3339Nano) && !tc.storeFailed {
					t.Fatalf("KR wire/fallback changed: %s", body)
				}
				if tc.storeFailed && (out["error"] != "조회 실패" || out["empty_kind"] != "fetch_failed") {
					t.Fatalf("provider failure lost: %s", body)
				}
			}
		})
	}
}
