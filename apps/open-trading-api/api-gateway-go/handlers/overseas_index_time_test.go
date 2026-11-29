package handlers

// SPLIT-P3D: series and current quotes use core LS paths; errors stay unavailable.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
)

func TestMarketOverseasIndexSeriesUsesLS(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/api/ls/overseas-index-series/SPX" ||
			r.URL.Query().Get("timeframe") != "15m" || r.URL.Query().Get("count") != "50" {
			t.Errorf("unexpected store request: %s", r.URL.String())
			http.Error(w, "unexpected store request", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"source": "ls-t3518",
			"candles": []any{
				map[string]any{"ts": 1_787_616_000, "open": 6500, "high": 6520, "low": 6490, "close": 6510, "volume": 10},
			},
		})
	}))
	defer server.Close()

	cacheKey := marketCacheKey("overseas-index-ls", "SPX", "15m", "50")
	marketDataCache.mu.Lock()
	delete(marketDataCache.items, cacheKey)
	indexObservations.Lock()
	delete(indexObservations.items, cacheKey)
	indexObservations.Unlock()
	marketDataCache.mu.Unlock()
	defer func() {
		marketDataCache.mu.Lock()
		delete(marketDataCache.items, cacheKey)
		indexObservations.Lock()
		delete(indexObservations.items, cacheKey)
		indexObservations.Unlock()
		marketDataCache.mu.Unlock()
	}()

	app := fiber.New()
	app.Get("/index/:code", marketOverseasIndexSeries(&Deps{RustEngine: server.URL}))
	response, err := app.Test(httptest.NewRequest(http.MethodGet, "/index/SPX?timeframe=15m&count=50", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != fiber.StatusOK {
		t.Fatalf("status=%d", response.StatusCode)
	}
	var body map[string]any
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body["source"] != "ls-t3518" || len(asArray(body["candles"])) != 1 {
		t.Fatalf("unexpected response: %#v", body)
	}
	if calls.Load() != 1 {
		t.Fatalf("store calls=%d, want 1", calls.Load())
	}
}

func TestMarketOverseasIndexSeriesLSFailureRetainsDisplayOnly(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"code":"candle_store_miss","message":"coverage unavailable"}`))
	}))
	defer server.Close()

	cacheKey := marketCacheKey("overseas-index-ls", "SPX", "15m", "50")
	marketDataCache.mu.Lock()
	delete(marketDataCache.items, cacheKey)
	indexObservations.Lock()
	delete(indexObservations.items, cacheKey)
	indexObservations.Unlock()
	marketDataCache.mu.Unlock()
	storeMarketCache(cacheKey, "LS-t3518", fiber.Map{"candles": []any{fiber.Map{"ts": 1, "close": 100}}}, -time.Second, time.Hour)

	app := fiber.New()
	app.Get("/index/:code", marketOverseasIndexSeries(&Deps{RustEngine: server.URL}))
	response, err := app.Test(httptest.NewRequest(http.MethodGet, "/index/SPX?timeframe=15m&count=50", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != fiber.StatusOK {
		t.Fatalf("status=%d, want display response", response.StatusCode)
	}
	var body map[string]any
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body["source"] != "ls-t3518" || body["unavailable"] != true || body["stale"] != true || len(asArray(body["candles"])) != 0 || len(asArray(body["display_bars"])) != 1 {
		t.Fatalf("unexpected miss response: %#v", body)
	}
	if body["diagnostic"] != "ls upstream HTTP 503: coverage unavailable" {
		t.Fatalf("upstream failure was hidden: %#v", body)
	}
	if calls.Load() != 1 {
		t.Fatalf("upstream calls=%d, want one core LS request", calls.Load())
	}
}

func TestMarketOverseasIndexSeriesEmptyDiagnostic(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"candles":[]}`))
	}))
	defer server.Close()
	app := fiber.New()
	app.Get("/index/:code", marketOverseasIndexSeries(&Deps{RustEngine: server.URL}))
	response, err := app.Test(httptest.NewRequest(http.MethodGet, "/index/DJI?timeframe=1m&count=2", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var body map[string]any
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != 503 || body["diagnostic"] != "empty_series" {
		t.Fatalf("empty series confused with upstream error: %#v", body)
	}
}

func TestMarketOverseasIndexQuoteUsesLSForSupportedCodes(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if !strings.HasPrefix(r.URL.Path, "/api/ls/overseas-index-quote/") {
			t.Errorf("unexpected quote request: %s", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"source": "ls-t3521", "data": map[string]any{"t3521OutBlock": map[string]any{"price": "13240.77"}}})
	}))
	defer server.Close()
	app := fiber.New()
	app.Get("/index-quote/:code", marketOverseasIndexQuote(&Deps{RustEngine: server.URL}))
	for _, code := range []string{"SPX", "IXIC", "DJI", "SOXX"} {
		response, err := app.Test(httptest.NewRequest(http.MethodGet, "/index-quote/"+code, nil), testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		var body map[string]any
		err = json.NewDecoder(response.Body).Decode(&body)
		response.Body.Close()
		if err != nil || response.StatusCode != fiber.StatusOK || body["source"] != "ls-t3521" {
			t.Fatalf("%s: status=%d body=%v error=%v", code, response.StatusCode, body, err)
		}
	}
	if calls.Load() != 4 {
		t.Fatalf("quote calls=%d", calls.Load())
	}
}

func TestSWP14OverseasNoDataIs200QueryFailedRemains503(t *testing.T) {
	for _, diagnostic := range []string{"ls t3518 no_data: rsp_cd=00000, rsp_msg=자료가 존재하지 않습니다.", "ls t3518 response missing expected block"} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(503)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": diagnostic})
		}))
		app := fiber.New()
		app.Get("/index/:code", marketOverseasIndexSeries(&Deps{RustEngine: server.URL}))
		resp, err := app.Test(httptest.NewRequest("GET", "/index/DJI?timeframe=3m&count=2", nil), testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		var body map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&body)
		resp.Body.Close()
		server.Close()
		want, wantStatus := "query_failed", 503
		if strings.Contains(diagnostic, "no_data:") {
			want, wantStatus = "no_data", 200
		}
		if resp.StatusCode != wantStatus || body["series_status"] != want || len(asArray(body["candles"])) != 0 {
			t.Fatalf("%#v status=%d", body, resp.StatusCode)
		}
	}
}

// 감사 N1(나): 마지막으로 확인한 지수 봉(형성 중 포함)은 캐시 보관 한도(12시간)가 지난 뒤
// 공급자 조회가 실패해도 화면에서 사라지면 안 된다. 값은 지어내지 않고 마지막 확인 시각과
// 「조회 실패」 고정 문구로 밝힌다.
func TestMarketOverseasIndexSeriesFailureAfterStaleLimitKeepsLastObservedBar(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"code":"provider_throttled","message":"rate limited"}`))
	}))
	defer server.Close()

	cacheKey := marketCacheKey("overseas-index-ls", "SPX", "1d", "50")
	observed := time.Now().Add(-30 * time.Hour)
	marketDataCache.mu.Lock()
	delete(marketDataCache.items, cacheKey)
	indexObservations.Lock()
	delete(indexObservations.items, cacheKey)
	indexObservations.Unlock()
	marketDataCache.items[cacheKey] = marketCacheEntry{
		trID:       "LS-t3518",
		payload:    fiber.Map{"candles": []any{fiber.Map{"ts": 86400, "close": 100}}, "observed_at": observed.UTC().Format(time.RFC3339)},
		expiresAt:  observed.Add(time.Minute),
		staleUntil: observed.Add(12 * time.Hour),
	}
	marketDataCache.mu.Unlock()
	defer func() {
		marketDataCache.mu.Lock()
		delete(marketDataCache.items, cacheKey)
		indexObservations.Lock()
		delete(indexObservations.items, cacheKey)
		indexObservations.Unlock()
		marketDataCache.mu.Unlock()
	}()

	app := fiber.New()
	app.Get("/index/:code", marketOverseasIndexSeries(&Deps{RustEngine: server.URL}))
	response, err := app.Test(httptest.NewRequest(http.MethodGet, "/index/SPX?timeframe=1d&count=50", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var body map[string]any
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != fiber.StatusOK || len(asArray(body["candles"])) != 0 || len(asArray(body["display_bars"])) != 1 || body["stale"] != true {
		t.Fatalf("last observed bar vanished after the stale limit: status=%d %#v", response.StatusCode, body)
	}
	if body["observed_at"] != observed.UTC().Format(time.RFC3339) || !strings.HasPrefix(asString(body["stale_reason"]), "조회 실패 · 마지막 확인 ") {
		t.Fatalf("failure notice or last-observed time missing: %#v", body)
	}
	if !strings.Contains(asString(body["diagnostic"]), "rate limited") {
		t.Fatalf("upstream failure was hidden: %#v", body)
	}
}
