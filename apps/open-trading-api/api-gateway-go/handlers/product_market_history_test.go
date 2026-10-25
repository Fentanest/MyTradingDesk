package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/toss"
)

type productHistoryReplay struct {
	raw              []byte
	err              error
	calls            int
	path, tr, origin string
	query            map[string]string
}

// P3K3-R1 reviewer counterexample, now part of the product regression suite.
func TestReviewerBondNoTradeMustNotBecomeOHLCV(t *testing.T) {
	doc, err := decodeProductMarketDocument(productHistoryFixture(t, "bond-security-daily.json"))
	if err != nil {
		t.Fatal(err)
	}
	chart, err := normalizeKISProductHistory(ProductMarketDataRequest{Product: "bond_security"}, "D", doc)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("official no-trade normalized points: %+v", chart.Points)
	if len(chart.Points) != 0 {
		t.Fatal("official no-trade row became an ordinary OHLCV candle; existing parser classifies and skips this exact shape")
	}
}

func TestProductHistoryTossYieldDirectQueryAndZeroStoreCalls(t *testing.T) {
	storeCalls, tossCalls, tokenCalls := 0, 0, 0
	store := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		storeCalls++
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer store.Close()
	raw, err := os.ReadFile("../../tests/fixtures/product-market-data/toss/bond-yield-daily.json")
	if err != nil {
		t.Fatal(err)
	}
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth2/token":
			tokenCalls++
			_, _ = w.Write([]byte(`{"access_token":"fixture-token","expires_in":3600}`))
		case "/api/v1/market-indicators/KR_BOND_10Y/candles":
			tossCalls++
			if r.Method != http.MethodGet || r.URL.Query().Get("interval") != "1d" || r.URL.Query().Get("count") != "2" || r.URL.Query().Get("before") != "2019-01-03T23:59:59+09:00" {
				t.Errorf("unexpected Toss query: %s %s", r.Method, r.URL.String())
			}
			_, _ = w.Write(raw)
		default:
			t.Errorf("unexpected Toss path: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer provider.Close()
	d := &Deps{RustEngine: store.URL, Toss: toss.NewClient(&config.Config{TossProdAppKey: "fixture-app", TossProdSecretKey: "fixture-secret", TossProdURL: provider.URL})}
	d.HistoricalProductMarket = NewHistoricalProductMarketReader(d)
	app := fiber.New()
	RegisterProductMarketData(app.Group("/api/market-data"), d)
	// The second request proves the same production reader's cache reuses the
	// single provider response; no mock replaces client wiring/authentication.
	for i := 0; i < 2; i++ {
		response, err := app.Test(httptest.NewRequest("GET", "/api/market-data/bond_yield_indicator/chart_1d?broker=toss&symbol=KR_BOND_10Y&from=20190101&to=20190103&limit=2", nil), testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		var result ProductMarketDataEnvelope
		decodeErr := json.NewDecoder(response.Body).Decode(&result)
		response.Body.Close()
		if response.StatusCode != http.StatusOK || decodeErr != nil || result.Payload.Chart == nil {
			t.Fatalf("status=%d decode=%v result=%+v", response.StatusCode, decodeErr, result)
		}
		chart := result.Payload.Chart
		if chart.SeriesKind != "indicator" || chart.Timeframe != "D" || chart.Timezone != "UTC" || len(chart.Points) != 2 || chart.Points[0].Timestamp != time.Date(2019, 1, 2, 0, 0, 0, 0, time.UTC).Unix() || chart.Points[0].Close != "1.947" || chart.Points[0].Value != chart.Points[0].Close || result.Source.Provider != "toss" || result.Source.Selector != "MARKET_INDICATOR_CHART" || result.Source.Transport != "rest" {
			t.Fatalf("yield semantics: %+v source=%+v", chart, result.Source)
		}
	}
	marketDataCache.mu.RLock()
	defer marketDataCache.mu.RUnlock()
	found := false
	for key, entry := range marketDataCache.items {
		if strings.Contains(key, "product-history-toss") && strings.Contains(key, "2019-01-03") {
			found = true
			if ttl := time.Until(entry.expiresAt); ttl > 60*time.Second || ttl < 55*time.Second || !entry.staleUntil.Equal(entry.expiresAt) {
				t.Fatalf("Toss cache TTL/stale boundary: %+v", entry)
			}
		}
	}
	if !found || storeCalls != 0 || tossCalls != 1 || tokenCalls != 1 {
		t.Fatalf("cache=%v store=%d Toss=%d token=%d", found, storeCalls, tossCalls, tokenCalls)
	}
}

func (f *productHistoryReplay) Call(ctx context.Context, _, _, method, path, tr string, q map[string]string, _ any) ([]byte, error) {
	f.calls++
	f.path, f.tr, f.origin, f.query = path, tr, auth.KISOrigin(ctx), q
	if method != http.MethodGet {
		return nil, fmt.Errorf("unexpected method")
	}
	return f.raw, f.err
}
func productHistoryFixture(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "apps/open-trading-api/tests/fixtures/product-market-data/kis", name))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestProductHistoryOfficialQueriesAndZeroStoreCalls(t *testing.T) {
	storeCalls := 0
	store := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { storeCalls++ }))
	defer store.Close()
	adapter := &countingProductMarketAdapter{}
	// One fixture per distinct official response layout, plus all five explicit
	// domestic market axes. Loopback storage must never be reached.
	for _, product := range []string{"domestic_index_future", "domestic_index_option", "domestic_stock_future", "domestic_stock_option", "domestic_commodity_future", "bond_security"} {
		t.Run(product, func(t *testing.T) {
			fixture, symbol := "domestic-derivative-daily.json", "101S06"
			if product == "bond_security" {
				fixture, symbol = "bond-security-daily.json", "KR101501D967"
			}
			replay := &productHistoryReplay{raw: productHistoryFixture(t, fixture)}
			d := &Deps{RustEngine: store.URL, ProductMarketData: adapter}
			reader := NewHistoricalProductMarketReader(d).(*historicalProductMarketReader)
			reader.kis = replay
			d.HistoricalProductMarket = reader
			app := fiber.New()
			RegisterProductMarketData(app.Group("/api/market-data"), d)
			response, err := app.Test(httptest.NewRequest("GET", "/api/market-data/"+product+"/chart_1d?broker=kis&symbol="+symbol+"&from=20200101&to=20261004", nil), testWaitLimitMS(t))
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			want := map[string]string{"domestic_index_future": "F", "domestic_index_option": "O", "domestic_stock_future": "JF", "domestic_stock_option": "JO", "domestic_commodity_future": "CF", "bond_security": "B"}[product]
			if response.StatusCode != 200 || replay.calls != 1 || replay.origin != "market_data" || replay.query["FID_COND_MRKT_DIV_CODE"] != want || replay.query["FID_INPUT_ISCD"] != symbol {
				t.Fatalf("status=%d replay=%+v", response.StatusCode, replay)
			}
			if product == "bond_security" && len(replay.query) != 2 {
				t.Fatalf("bond invented date fields: %v", replay.query)
			}
		})
	}
	replay := &productHistoryReplay{raw: productHistoryFixture(t, "domestic-derivative-minute.json")}
	reader := &historicalProductMarketReader{kis: replay}
	result, err := reader.Read(context.Background(), ProductMarketDataRequest{Broker: "kis", Product: "domestic_index_future", Operation: "chart_intraday", Symbol: "101V09", Profile: "prod", To: "20240417"})
	if err != nil {
		t.Fatal(err)
	}
	if replay.query["FID_HOUR_CLS_CODE"] != "60" || replay.query["FID_PW_DATA_INCU_YN"] != "Y" || replay.query["FID_FAKE_TICK_INCU_YN"] != "N" || replay.query["FID_INPUT_DATE_1"] != "20240417" || replay.query["FID_INPUT_HOUR_1"] != "235959" {
		t.Fatalf("minute query=%v", replay.query)
	}
	point := result.Payload.Chart.Points[0]
	if point.Timestamp != time.Date(2024, 4, 17, 5, 15, 0, 0, time.UTC).Unix() || point.Volume != "0" || result.Source.Provider != "kis" || result.Source.Transport != "rest" || result.Payload.Chart.Timezone != "Asia/Seoul" || point.Finality != "unknown" {
		t.Fatalf("normalization=%+v source=%+v", point, result.Source)
	}
	if storeCalls != 0 || adapter.calls != 0 {
		t.Fatalf("store=%d general adapter=%d", storeCalls, adapter.calls)
	}
}

func TestProductHistoryCacheCoalescesAndExpiresAndCachesFailures(t *testing.T) {
	replay := &productHistoryReplay{raw: productHistoryFixture(t, "domestic-derivative-daily.json")}
	reader := &historicalProductMarketReader{kis: replay}
	request := ProductMarketDataRequest{Broker: "kis", Product: "domestic_index_future", Operation: "chart_1d", Symbol: "cache-fixture", Profile: "prod", UserID: "cache-test", From: "20220501", To: "20220524"}
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := reader.Read(context.Background(), request); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if replay.calls != 1 {
		t.Fatalf("cold reads=%d", replay.calls)
	}
	marketDataCache.mu.Lock()
	for key, entry := range marketDataCache.items {
		if strings.Contains(key, "cache-test") {
			if time.Until(entry.expiresAt) > kisRestCacheTTL || time.Until(entry.expiresAt) < kisRestCacheTTL-5*time.Second {
				t.Errorf("TTL=%s", time.Until(entry.expiresAt))
			}
			entry.expiresAt = time.Now().Add(-time.Second)
			marketDataCache.items[key] = entry
		}
	}
	marketDataCache.mu.Unlock()
	replay.err = fmt.Errorf("provider unavailable")
	for i := 0; i < 2; i++ {
		if _, err := reader.Read(context.Background(), request); err == nil || !strings.Contains(err.Error(), "provider unavailable") {
			t.Fatalf("failure=%v", err)
		}
	}
	if replay.calls != 2 {
		t.Fatalf("failures escaped 60s cache: calls=%d", replay.calls)
	}
}

func TestProductHistoryUnsupportedAndInvalidInputsSendNothing(t *testing.T) {
	replay := &productHistoryReplay{}
	reader := &historicalProductMarketReader{kis: replay}
	for _, request := range []ProductMarketDataRequest{
		{Broker: "kis", Product: "bond_yield_indicator", Operation: "chart_1d"},
		{Broker: "kis", Product: "overseas_future", Operation: "chart_1d"},
		{Broker: "kis", Product: "bond_security", Operation: "chart_intraday"},
		{Broker: "ls", Product: "domestic_index_future", Operation: "chart_1d"},
		{Broker: "kis", Product: "domestic_index_future", Operation: "chart_1d", Profile: "prod", Symbol: "101S06", Timeframe: "1m"},
		{Broker: "kis", Product: "domestic_index_future", Operation: "chart_intraday", Profile: "prod", Symbol: "101S06", From: "20260102", To: "20260101"},
	} {
		if _, err := reader.Read(context.Background(), request); err == nil {
			t.Fatalf("accepted %+v", request)
		}
	}
	if replay.calls != 0 {
		t.Fatalf("invalid sends=%d", replay.calls)
	}
	for _, cell := range productMarketCapabilities() {
		if isChartOperation(cell.Operation) && !cell.Available && (cell.Status != "unsupported" || !strings.Contains(cell.UnavailableReason, "미지원")) {
			t.Fatalf("unsupported reason=%+v", cell)
		}
	}
}

func TestProductHistoryPreservesEmptyOptionalValuesAndDateBounds(t *testing.T) {
	doc, err := decodeProductMarketDocument([]byte(`{"output2":[{"stck_bsop_date":"20260101","futs_prpr":"1.25"},{"stck_bsop_date":"20251231","futs_prpr":"1.20"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	request := ProductMarketDataRequest{Broker: "kis", Product: "domestic_index_future", Operation: "chart_1d", Symbol: "bounds-fixture", Profile: "prod", UserID: "bounds-test", From: "20260101", To: "20260101", Limit: "1"}
	chart, err := normalizeKISProductHistory(request, "D", doc)
	if err != nil {
		t.Fatal(err)
	}
	if chart.Points[1].Timestamp != time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Unix() || chart.Points[1].Open != "" || chart.Points[1].Volume != "" {
		t.Fatalf("invented value or shifted date: %+v", chart.Points)
	}
	replay := &productHistoryReplay{raw: []byte(`{"rt_cd":"0","output2":[{"stck_bsop_date":"20260101","futs_prpr":"1.25"},{"stck_bsop_date":"20251231","futs_prpr":"1.20"}]}`)}
	result, err := (&historicalProductMarketReader{kis: replay}).Read(context.Background(), request)
	if err != nil || len(result.Payload.Chart.Points) != 1 || result.Payload.Chart.Points[0].Close != "1.25" {
		t.Fatalf("bounds: %+v %v", result, err)
	}
	doc["output2"] = []any{}
	chart, err = normalizeKISProductHistory(request, "D", doc)
	if err != nil || len(chart.Points) != 0 {
		t.Fatalf("empty chart=%+v %v", chart, err)
	}
	doc["output2"] = []any{map[string]any{"stck_bsop_date": "invalid"}}
	if _, err = normalizeKISProductHistory(request, "D", doc); err == nil {
		t.Fatal("malformed timestamp accepted")
	}
}
