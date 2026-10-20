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
	marketDataCache.mu.Unlock()
	defer func() {
		marketDataCache.mu.Lock()
		delete(marketDataCache.items, cacheKey)
		marketDataCache.mu.Unlock()
	}()

	app := fiber.New()
	app.Get("/index/:code", marketOverseasIndexSeries(&Deps{RustEngine: server.URL}))
	response, err := app.Test(httptest.NewRequest(http.MethodGet, "/index/SPX?timeframe=15m&count=50", nil))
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

func TestMarketOverseasIndexSeriesLSFailureIsUnavailable(t *testing.T) {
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
	marketDataCache.mu.Unlock()
	storeMarketCache(cacheKey, "LS-t3518", fiber.Map{"candles": []any{fiber.Map{"ts": 1, "close": 100}}}, -time.Second, time.Hour)

	app := fiber.New()
	app.Get("/index/:code", marketOverseasIndexSeries(&Deps{RustEngine: server.URL}))
	response, err := app.Test(httptest.NewRequest(http.MethodGet, "/index/SPX?timeframe=15m&count=50", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != fiber.StatusServiceUnavailable {
		t.Fatalf("status=%d, want %d", response.StatusCode, fiber.StatusServiceUnavailable)
	}
	var body map[string]any
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body["source"] != "ls-t3518" || body["unavailable"] != true {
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
	response, err := app.Test(httptest.NewRequest(http.MethodGet, "/index/DJI?timeframe=1m&count=2", nil))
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
		response, err := app.Test(httptest.NewRequest(http.MethodGet, "/index-quote/"+code, nil))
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
