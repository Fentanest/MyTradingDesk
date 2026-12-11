package handlers

// 미장 지수 보드 첫 화면: 코어 저장 이력(history-cache)에서 읽고, 현재 시세는 LS 경로를 쓴다.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
)

type boardCore struct {
	mu       sync.Mutex
	requests []map[string]any
	calls    atomic.Int32
}

var boardRevision atomic.Uint64

func (b *boardCore) last() map[string]any {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.requests[len(b.requests)-1]
}

// boardServer answers /api/history-cache with whatever handle returns (status 0 = 200).
func boardServer(t *testing.T, handle func(req map[string]any, n int) (int, map[string]any)) (*httptest.Server, *boardCore) {
	t.Helper()
	core := &boardCore{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/history-cache" {
			t.Errorf("unexpected core request: %s", r.URL)
			http.Error(w, "unexpected", http.StatusBadRequest)
			return
		}
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		n := int(core.calls.Add(1))
		core.mu.Lock()
		core.requests = append(core.requests, req)
		core.mu.Unlock()
		status, body := handle(req, n)
		if status == 0 {
			status = 200
		}
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(server.Close)
	return server, core
}

func nyMidnightUTC(daysBack int) int64 {
	zone, _ := time.LoadLocation("America/New_York")
	n := time.Now().In(zone).AddDate(0, 0, -daysBack)
	return time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, time.UTC).Unix()
}

func boardBar(ts int64, close float64, forming, received bool) map[string]any {
	state, settlement := "Closed", ts
	if forming {
		state, settlement = "Forming", time.Now().Add(time.Hour).Unix()
	}
	return map[string]any{
		"candle": map[string]any{"ts": ts, "open": close - 1, "high": close + 2, "low": close - 2, "close": close, "volume": 10},
		"state":  state, "settlement_at": settlement, "provider_received": received,
	}
}

// boardBody builds a healthy core answer. received=true carries the receipt evidence the
// gateway needs before a response may write the observation snapshot / 60 s cache.
func boardBody(req map[string]any, bars []map[string]any, health string, received bool) map[string]any {
	asAny := make([]any, 0, len(bars))
	for _, b := range bars {
		asAny = append(asAny, b)
	}
	body := map[string]any{"key": req["key"], "as_of": req["as_of"], "source": "LS", "health": health,
		"verified": health == "healthy", "bars": asAny, "reason": "", "provider_calls": 2}
	if received && len(bars) > 0 {
		last := bars[len(bars)-1]["candle"].(map[string]any)["ts"]
		body["latest_received"] = map[string]any{"ts": last, "at": time.Now().UTC().Format(time.RFC3339Nano)}
		body["observation_revision"] = map[string]any{"core_epoch": 1, "serial": boardRevision.Add(1)}
	}
	return body
}

func clearBoardKey(t *testing.T, code, timeframe, count string) string {
	t.Helper()
	key := marketCacheKey("overseas-index-ls", code, timeframe, count)
	clear := func() {
		marketDataCache.mu.Lock()
		defer marketDataCache.mu.Unlock()
		delete(marketDataCache.items, key)
		indexObservations.Lock()
		defer indexObservations.Unlock()
		delete(indexObservations.items, key)
	}
	clear()
	t.Cleanup(clear)
	return key
}

func boardGet(t *testing.T, app *fiber.App, url string) (int, map[string]any) {
	t.Helper()
	response, err := app.Test(httptest.NewRequest(http.MethodGet, url, nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var body map[string]any
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, body
}

func boardApp(url string) *fiber.App {
	app := fiber.New()
	app.Get("/index/:code", marketOverseasIndexSeries(&Deps{RustEngine: url}))
	return app
}

// 첫 화면은 history-cache 를 interactive 레인·3페이지 상한으로 부르고, 분봉 응답에는
// forming_bars 키가 없으며, 60초 안 두 번째 요청은 코어를 부르지 않는다.
func TestIndexBoardMinuteInteractiveLaneNoFormingKeyAndCore60s(t *testing.T) {
	clearBoardKey(t, "SPX", "15m", "50")
	server, core := boardServer(t, func(req map[string]any, n int) (int, map[string]any) {
		return 0, boardBody(req, []map[string]any{boardBar(time.Now().Add(-time.Hour).Unix()/900*900, 6510, false, true)}, "healthy", true)
	})
	app := boardApp(server.URL)
	for i := 0; i < 2; i++ {
		status, body := boardGet(t, app, "/index/SPX?timeframe=15m&count=50")
		if status != 200 || body["source"] != "history-cache:LS" || len(asArray(body["candles"])) != 1 {
			t.Fatalf("status=%d body=%v", status, body)
		}
		if _, exists := body["forming_bars"]; exists {
			t.Fatalf("minute response must not carry forming_bars: %v", body)
		}
	}
	req := core.last()
	key := asMap(req["key"])
	if core.calls.Load() != 1 || req["call_lane"] != "interactive-market-data" || req["max_pages"] != 3.0 ||
		key["symbol"] != "SPI@SPX" || key["timeframe"] != "15m" {
		t.Fatalf("calls=%d req=%v", core.calls.Load(), req)
	}
}

// 휴장·반일장이 섞여도 15m×500 이 500봉을 확보하도록 달력일 lookback 이 넉넉하다.
func TestIndexBoard15m500HolidayLookback(t *testing.T) {
	clearBoardKey(t, "SPX", "15m", "500")
	server, core := boardServer(t, func(req map[string]any, n int) (int, map[string]any) {
		base := time.Now().Add(-time.Hour).Unix() / 900 * 900
		bars := make([]map[string]any, 0, 520)
		for i := 519; i >= 0; i-- {
			bars = append(bars, boardBar(base-int64(i)*900, 6500, false, true))
		}
		return 0, boardBody(req, bars, "healthy", true)
	})
	status, body := boardGet(t, boardApp(server.URL), "/index/SPX?timeframe=15m&count=500")
	if status != 200 || len(asArray(body["candles"])) != 500 {
		t.Fatalf("status=%d candles=%d", status, len(asArray(body["candles"])))
	}
	req := core.last()
	from, _ := time.Parse("2006-01-02", asString(req["from"]))
	to, _ := time.Parse("2006-01-02", asString(req["to"]))
	// 500/26 → 20 거래일 → 20*7/5+14 = 42 달력일.
	if got := int(to.Sub(from).Hours() / 24); got < 42 {
		t.Fatalf("lookback %d calendar days < 42: %v", got, req)
	}
}

func TestIndexBoardDWMFirstScreenFormingBarsAndStaleReplay(t *testing.T) {
	for _, tc := range []struct {
		timeframe, period string
		lastForming       bool
	}{{"1d", "D", true}, {"1w", "W", true}, {"1mo", "M", false}} {
		t.Run(tc.timeframe, func(t *testing.T) {
			clearBoardKey(t, "IXIC", tc.timeframe, "100")
			server, core := boardServer(t, func(req map[string]any, n int) (int, map[string]any) {
				if n > 1 {
					return 503, map[string]any{"error": "rate limited"}
				}
				return 0, boardBody(req, []map[string]any{
					boardBar(nyMidnightUTC(40), 6500, false, true),
					boardBar(nyMidnightUTC(0), 6530, tc.lastForming, true),
				}, "healthy", true)
			})
			app := boardApp(server.URL)
			status, body := boardGet(t, app, "/index/IXIC?timeframe="+tc.timeframe+"&count=100")
			wantForming := 0
			if tc.lastForming {
				wantForming = 1
			}
			if status != 200 || len(asArray(body["candles"])) != 2 || len(asArray(body["forming_bars"])) != wantForming || body["observed_at"] == nil || body["pages"] != 2.0 {
				t.Fatalf("status=%d body=%v", status, body)
			}
			req := core.last()
			if asMap(req["key"])["symbol"] != "NAS@IXIC" || asMap(req["key"])["timeframe"] != tc.period || req["call_lane"] != "interactive-market-data" {
				t.Fatalf("req=%v", req)
			}
			// 60초 신선 캐시를 비우면 코어 실패가 와도 마지막 관측이 stale 로 다시 보인다.
			marketDataCache.mu.Lock()
			delete(marketDataCache.items, marketCacheKey("overseas-index-ls", "IXIC", tc.timeframe, "100"))
			marketDataCache.mu.Unlock()
			status, body = boardGet(t, app, "/index/IXIC?timeframe="+tc.timeframe+"&count=100")
			if status != 200 || body["stale"] != true || body["series_status"] != "query_failed" ||
				len(asArray(body["display_bars"])) != 2 || len(asArray(body["candles"])) != 0 ||
				!strings.Contains(asString(body["diagnostic"]), "HTTP 503") {
				t.Fatalf("core failure: status=%d body=%v", status, body)
			}
		})
	}
}

// 순수 저장분 replay(수신 근거 없음)는 보이되 60초 신선 캐시에 들어가지 않는다.
func TestIndexBoardStoredReplayNotCached(t *testing.T) {
	clearBoardKey(t, "DJI", "1d", "30")
	server, core := boardServer(t, func(req map[string]any, n int) (int, map[string]any) {
		return 0, boardBody(req, []map[string]any{boardBar(nyMidnightUTC(3), 40000, false, false)}, "healthy", false)
	})
	app := boardApp(server.URL)
	for i := 0; i < 2; i++ {
		if status, body := boardGet(t, app, "/index/DJI?timeframe=1d&count=30"); status != 200 || len(asArray(body["candles"])) != 1 {
			t.Fatalf("status=%d body=%v", status, body)
		}
	}
	if core.calls.Load() != 2 {
		t.Fatalf("stored replay was served from the 60 s cache: core calls=%d", core.calls.Load())
	}
}

// 날짜가 바뀐 뒤(요청 from/to 가 달라진 뒤)에도 전날 관측이 stale 로 남는다: 키에 날짜가 없다.
func TestIndexBoardStaleKeyHasNoFromTo(t *testing.T) {
	key := clearBoardKey(t, "SPX", "1d", "100")
	storeMarketCache(key, "LS-index", fiber.Map{"candles": []any{fiber.Map{"ts": 86400, "close": 100}}, "observed_at": "2026-12-09T20:00:00Z"}, -time.Second, time.Hour)
	server, _ := boardServer(t, func(req map[string]any, n int) (int, map[string]any) {
		return 500, map[string]any{"error": "core down"}
	})
	status, body := boardGet(t, boardApp(server.URL), "/index/SPX?timeframe=1d&count=100")
	if status != 200 || body["stale"] != true || len(asArray(body["display_bars"])) != 1 || len(asArray(body["candles"])) != 0 ||
		body["observed_at"] != "2026-12-09T20:00:00Z" || !strings.HasPrefix(asString(body["stale_reason"]), "조회 실패 · 마지막 확인 ") {
		t.Fatalf("status=%d body=%v", status, body)
	}
}

// 진짜 빈 결과는 200 no_data(가짜 봉 0건), 실패는 503 이다.
func TestIndexBoardNoDataIs200FailureIs503(t *testing.T) {
	for _, tc := range []struct {
		name       string
		status     int
		body       func(req map[string]any) map[string]any
		wantStatus int
		wantSeries string
	}{
		{"healthy-empty", 0, func(req map[string]any) map[string]any { return boardBody(req, nil, "healthy", false) }, 200, "no_data"},
		{"gap-empty", 0, func(req map[string]any) map[string]any {
			out := boardBody(req, nil, "gap", false)
			out["reason"] = "insufficient_closed_history"
			return out
		}, 200, "no_data"},
		{"provider_response_invalid", 0, func(req map[string]any) map[string]any {
			out := boardBody(req, nil, "unverified", false)
			out["reason"] = "provider_response_invalid"
			return out
		}, 503, "query_failed"},
		{"query_failed", 0, func(req map[string]any) map[string]any { return boardBody(req, nil, "query_failed", false) }, 503, "query_failed"},
		{"http500", 500, func(req map[string]any) map[string]any { return map[string]any{"error": "x"} }, 503, "query_failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clearBoardKey(t, "DJI", "3m", "2")
			server, _ := boardServer(t, func(req map[string]any, n int) (int, map[string]any) { return tc.status, tc.body(req) })
			status, body := boardGet(t, boardApp(server.URL), "/index/DJI?timeframe=3m&count=2")
			if status != tc.wantStatus || body["series_status"] != tc.wantSeries || len(asArray(body["candles"])) != 0 || body["unavailable"] != true {
				t.Fatalf("status=%d body=%v", status, body)
			}
		})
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

// 마지막으로 확인한 지수 봉은 캐시 보관 한도(12시간)가 지난 뒤 코어 조회가 실패해도 사라지면 안 된다.
// 값은 지어내지 않고 마지막 확인 시각과 「조회 실패」 고정 문구로 밝힌다(보드 첫 화면 경로).
func TestIndexBoardFailureAfterStaleLimitKeepsLastObservedBar(t *testing.T) {
	observed := time.Now().Add(-30 * time.Hour).UTC().Format(time.RFC3339)
	for _, tc := range []struct {
		name  string
		setup func(key string)
	}{
		{"expired_cache_entry", func(key string) {
			at, _ := time.Parse(time.RFC3339, observed)
			marketDataCache.mu.Lock()
			marketDataCache.items[key] = marketCacheEntry{trID: "LS-index",
				payload:   fiber.Map{"candles": []any{fiber.Map{"ts": 86400, "close": 100}}, "observed_at": observed},
				expiresAt: at.Add(time.Minute), staleUntil: at.Add(12 * time.Hour)}
			marketDataCache.mu.Unlock()
		}},
		{"observation_snapshot", func(key string) {
			at, _ := time.Parse(time.RFC3339, observed)
			indexObservations.Lock()
			indexObservations.items[key] = indexSnapshot{candles: []any{fiber.Map{"ts": 86400, "close": 100}},
				observedAt: observed, observedTime: at}
			indexObservations.Unlock()
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			key := clearBoardKey(t, "SPX", "1d", "50")
			tc.setup(key)
			server, _ := boardServer(t, func(req map[string]any, n int) (int, map[string]any) {
				return 503, map[string]any{"code": "provider_throttled", "message": "rate limited"}
			})
			status, body := boardGet(t, boardApp(server.URL), "/index/SPX?timeframe=1d&count=50")
			if status != 200 || len(asArray(body["candles"])) != 0 || len(asArray(body["display_bars"])) != 1 || body["stale"] != true {
				t.Fatalf("last observed bar vanished after the stale limit: status=%d %v", status, body)
			}
			if body["observed_at"] != observed || !strings.HasPrefix(asString(body["stale_reason"]), "조회 실패 · 마지막 확인 ") {
				t.Fatalf("failure notice or last-observed time missing: %v", body)
			}
			if !strings.Contains(asString(body["diagnostic"]), "HTTP 503") || body["series_status"] != "query_failed" {
				t.Fatalf("upstream failure was hidden: %v", body)
			}
		})
	}
}
