package handlers

import (
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
)

func TestDailyLiveRangeReturnsOfficialBarsWhenAftermarketStalls(t *testing.T) {
	now := time.Date(2026, 11, 9, 21, 0, 0, 0, kstZone)
	day, _ := time.Parse("20060102", "20261109")
	first, _ := time.Parse("20060102", "20260513")
	original := httpClientFactory
	var calls []string
	var callsMu sync.Mutex
	resetDailyU9Store()
	budget := dailyU9PerDateBudget
	dailyU9PerDateBudget = 1500 * time.Millisecond
	t.Cleanup(func() {
		// Restore both test overrides only after the worker stops using them.
		for i := 0; i < 200; i++ {
			dailyU9Store.Lock()
			n := len(dailyU9Store.running)
			dailyU9Store.Unlock()
			if n == 0 {
				dailyU9PerDateBudget = budget
				httpClientFactory = original
				resetDailyU9Store()
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatal("daily U9 worker did not exit")
	})
	httpClientFactory = func(timeout time.Duration) *http.Client {
		return &http.Client{Timeout: timeout, Transport: webTransport(func(r *http.Request) (*http.Response, error) {
			var in chartSeriesRequest
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				t.Fatal(err)
			}
			callsMu.Lock()
			calls = append(calls, in.Key.Timeframe)
			callsMu.Unlock()
			if in.Key.Axis != "J" {
				t.Fatalf("changed request axis: %+v", in)
			}
			if in.Key.Timeframe == "30m" {
				// The aftermarket lookup is per date (newest first), never the whole range.
				if in.From != in.To {
					t.Errorf("aftermarket lookup is not a single date: %+v", in)
				}
				// Block until cancellation, with no sleep or provider call.
				<-r.Context().Done()
				return nil, r.Context().Err()
			}
			bar := p3cBar(day.Unix(), 12345, "Forming")
			bar.CurrentBar = true
			body, _ := json.Marshal(chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: "KIS",
				Health: "healthy", Verified: true, Bars: []chartCacheBar{p3cBar(first.Unix(), 100, "Closed"), bar}})
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
				Body: io.NopCloser(strings.NewReader(string(body)))}, nil
		})}
	}
	app := fiber.New()
	app.Get("/daily-candles/:code", marketDailyLiveCandles(&Deps{RustEngine: "http://mock-core",
		OrderAuthority: &OrderAuthority{Now: func() time.Time { return now }}}))
	started := time.Now()
	response, err := app.Test(httptest.NewRequest(http.MethodGet,
		"/daily-candles/005930?market=J&period=D&from=2026-05-13&to=2026-11-09&limit=2000", nil), 2000)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var out struct {
		Candles         []dailyLiveCandle          `json:"candles"`
		Error           string                     `json:"error"`
		CurrentBarState string                     `json:"current_bar_state"`
		Support         DomesticAftermarketSupport `json:"aftermarket_support"`
	}
	if err := json.NewDecoder(response.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(started); elapsed >= 2*time.Second {
		t.Fatalf("optional lookup delayed daily response: %s", elapsed)
	}
	if response.StatusCode != http.StatusOK || out.Error != "" || out.CurrentBarState != "present" ||
		len(out.Candles) != 2 || out.Candles[1].C != 70500 || out.Candles[1].V != 12345 || !out.Candles[1].Unsettled || out.Candles[0].Unsettled {
		t.Fatalf("lost official daily data or current-bar authority: status=%d body=%+v", response.StatusCode, out)
	}
	// Dates not acquired yet are reported as their own state, not as a blanket failure.
	if display := out.Candles[0].DailyDisplay; display == nil || display.Reason != "미확보(불러오는 중)" || display.AfterClose != nil ||
		out.Support.State != "unavailable" || out.Support.Reason != "data_unavailable" {
		t.Fatalf("unavailable overlay was promoted: %+v", out)
	}
	callsMu.Lock()
	defer callsMu.Unlock()
	if len(calls) == 0 || calls[0] != "D" || len(calls) > 3 {
		t.Fatalf("unexpected source requests: %v", calls)
	}
}

// 확정봉 경로(/api/domestic-stock/quote/daily → fetchDailyChartFromStore)는 절대
// include_today 를 붙이지 않는다. 코어엔진 기본값이 0(확정봉만)이므로, 이 테스트가
// 확정 history 응답에는 미확정 오늘 봉이 새지 않는다.
func TestConfirmedDailyStorePathNeverOptsIntoToday(t *testing.T) {
	resetDailyStoreNegativeCache()
	t.Cleanup(resetDailyStoreNegativeCache)

	var seen atomic.Value
	seen.Store("")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.Store(r.URL.RequestURI())
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"candles":[{"date":"20260731","ts":1785456000,"open":1,"high":2,"low":1,"close":2,"volume":10,"unsettled":false}]}`))
	}))
	defer server.Close()

	deps := &Deps{RustEngine: server.URL}
	if rows := fetchDailyChartFromStore(deps, "000660", "J", "D", "", "", 0); len(rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(rows))
	}
	if uri := seen.Load().(string); strings.Contains(uri, "include_today") {
		t.Fatalf("confirmed-bar path must not opt into today's bar: %s", uri)
	}
}

func TestDailyLiveMdLastSeedRequiresEveryExactAxisGuard(t *testing.T) {
	now := time.Date(2026, 9, 4, 8, 20, 0, 0, time.FixedZone("KST", 9*60*60))
	facts := engineSeriesFacts{
		CurrentBarState: "missing_retryable", TradingDate: "2026-09-04",
		ExpectedSourceAxis: "N", LiveLegOutcome: "no_row",
	}
	status := map[string]string{
		"feed_mode": "nxt", "startup_state": "streaming", "shards": "2",
		"connected_shards": "2", "subscribed": "100",
		"observed_at_unix_ms": strconv.FormatInt(now.UnixMilli(), 10),
	}
	quote := marketdata.Quote{
		Code: "005930", FeedMode: "nxt", Price: 71000, Open: 70000, High: 72000,
		Low: 69000, AccVolume: 1234, Date: "20260904", TZ: "Asia/Seoul",
		RecvTs: now.UnixMilli(), Present: true,
	}
	seeded, source, gotFacts, ok := seedDomesticDailyFromSnapshot(
		[]dailyLiveCandle{{Ts: 1, Date: "20260903", O: 1, H: 1, L: 1, C: 1, V: 1}},
		quote, status, "nxt", "D", 10, facts, now,
	)
	if !ok || source != "md_last_seed" || len(seeded) != 2 || !seeded[1].Unsettled {
		t.Fatalf("valid exact-axis seed rejected: ok=%v source=%q candles=%+v", ok, source, seeded)
	}
	if gotFacts.CurrentBarState != "seeded" || gotFacts.CurrentBarSource != "md_last_seed" ||
		gotFacts.LiveLegOutcome != "no_row" || gotFacts.LiveLegRows != 0 {
		t.Fatalf("seed must preserve provider outcome and mark authority: %+v", gotFacts)
	}

	tests := []struct {
		name   string
		period string
		venue  string
		mutate func(*marketdata.Quote, map[string]string, *engineSeriesFacts)
	}{
		{name: "W is never seeded", period: "W", venue: "nxt"},
		{name: "snapshot axis mismatch", period: "D", venue: "nxt", mutate: func(q *marketdata.Quote, _ map[string]string, _ *engineSeriesFacts) { q.FeedMode = "unified" }},
		{name: "feed status axis mismatch", period: "D", venue: "nxt", mutate: func(_ *marketdata.Quote, s map[string]string, _ *engineSeriesFacts) { s["feed_mode"] = "unified" }},
		{name: "feed status alias is not exact", period: "D", venue: "nxt", mutate: func(_ *marketdata.Quote, s map[string]string, _ *engineSeriesFacts) { s["feed_mode"] = "N" }},
		{name: "feed dead", period: "D", venue: "nxt", mutate: func(_ *marketdata.Quote, s map[string]string, _ *engineSeriesFacts) { s["connected_shards"] = "1" }},
		{name: "feed status stale", period: "D", venue: "nxt", mutate: func(_ *marketdata.Quote, s map[string]string, _ *engineSeriesFacts) {
			s["observed_at_unix_ms"] = strconv.FormatInt(now.Add(-21*time.Second).UnixMilli(), 10)
		}},
		{name: "wrong trading date", period: "D", venue: "nxt", mutate: func(q *marketdata.Quote, _ map[string]string, _ *engineSeriesFacts) { q.Date = "20260903" }},
		{name: "snapshot alias is not exact", period: "D", venue: "nxt", mutate: func(q *marketdata.Quote, _ map[string]string, _ *engineSeriesFacts) { q.FeedMode = "N" }},
		{name: "snapshot stale", period: "D", venue: "nxt", mutate: func(q *marketdata.Quote, _ map[string]string, _ *engineSeriesFacts) {
			q.RecvTs = now.Add(-12*time.Hour - time.Millisecond).UnixMilli()
		}},
		{name: "snapshot from future", period: "D", venue: "nxt", mutate: func(q *marketdata.Quote, _ map[string]string, _ *engineSeriesFacts) {
			q.RecvTs = now.Add(6 * time.Second).UnixMilli()
		}},
		{name: "invalid OHLC", period: "D", venue: "nxt", mutate: func(q *marketdata.Quote, _ map[string]string, _ *engineSeriesFacts) { q.High = q.Price - 1 }},
		{name: "zero volume", period: "D", venue: "nxt", mutate: func(q *marketdata.Quote, _ map[string]string, _ *engineSeriesFacts) { q.AccVolume = 0 }},
		{name: "skipped provider leg", period: "D", venue: "nxt", mutate: func(_ *marketdata.Quote, _ map[string]string, f *engineSeriesFacts) { f.LiveLegOutcome = "skipped" }},
		{name: "requested axis mismatch", period: "D", venue: "krx"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			q, s, f := quote, maps.Clone(status), facts
			if tc.mutate != nil {
				tc.mutate(&q, s, &f)
			}
			if _, _, _, ok := seedDomesticDailyFromSnapshot(nil, q, s, tc.venue, tc.period, 10, f, now); ok {
				t.Fatal("guard failure unexpectedly seeded")
			}
		})
	}
}

func TestDailyLiveMdLastSeedNeverRelabelsAnyExactAxis(t *testing.T) {
	now := time.Date(2026, 9, 4, 9, 1, 0, 0, time.FixedZone("KST", 9*60*60))
	for _, tc := range []struct {
		venue string
		axis  string
	}{{"krx", "K"}, {"nxt", "N"}, {"unified", "U"}} {
		t.Run(tc.venue, func(t *testing.T) {
			facts := engineSeriesFacts{
				CurrentBarState: "missing_retryable", TradingDate: "2026-09-04",
				ExpectedSourceAxis: tc.axis, LiveLegOutcome: "error",
			}
			status := map[string]string{
				"feed_mode": tc.venue, "startup_state": "streaming", "shards": "1",
				"connected_shards": "1", "subscribed": "1",
				"observed_at_unix_ms": strconv.FormatInt(now.UnixMilli(), 10),
			}
			quote := marketdata.Quote{
				Present: true, FeedMode: tc.venue, Date: "20260904", TZ: "Asia/Seoul",
				RecvTs: now.UnixMilli(), Open: 100, High: 110, Low: 90, Price: 105, AccVolume: 1,
			}
			_, _, _, ok := seedDomesticDailyFromSnapshot(nil, quote, status, tc.venue, "D", 10, facts, now)
			if !ok {
				t.Fatal("exact axis was not seeded")
			}
			for _, wrongVenue := range []string{"krx", "nxt", "unified"} {
				if wrongVenue == tc.venue {
					continue
				}
				if _, _, _, wrongOK := seedDomesticDailyFromSnapshot(nil, quote, status, wrongVenue, "D", 10, facts, now); wrongOK {
					t.Fatalf("%s snapshot was relabeled as %s", tc.venue, wrongVenue)
				}
			}
		})
	}
}

// 라이브 경로만 명시적으로 옵트인하고, 요청 축(market)을 그대로 venue 로 넘긴다 —
// P3-c replaces the LS/store live hop, retaining each selected cache identity.
func TestDailyLiveCandlesKeepsTheRequestedCacheAxis(t *testing.T) {
	for _, venue := range []string{"krx", "nxt", "unified"} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			now := time.Now()
			ts := time.Date(now.In(kstZone).Year(), now.In(kstZone).Month(), now.In(kstZone).Day(), 0, 0, 0, 0, time.UTC).Add(-24 * time.Hour).Unix()
			p3cCacheWire(t, w, r, []chartCacheBar{p3cBar(ts, 4, "Forming")}, "healthy")
		}))
		bars, source, err, _ := fetchDailyLiveCandles(&Deps{RustEngine: server.URL}, "000660", venue, "D", 10, "", "")
		server.Close()
		if err != "" || source != "KIS" || len(bars) != 1 || !bars[0].Unsettled {
			t.Fatal(venue, err, bars)
		}
	}
}

func TestDailyLiveVenueMappingKeepsSessionAxis(t *testing.T) {
	for market, want := range map[string]string{"J": "krx", "NX": "nxt", "UN": "unified", "": "krx"} {
		if got := venueForMarket(market); got != want {
			t.Fatalf("venueForMarket(%q) = %q, want %q", market, got, want)
		}
	}
}

// 일봉 계열 period 정규화 — 분봉 토큰이 흘러들어와도 D 로 떨어져 이 경로가 분봉을
// 흉내내지 않는다(분봉은 /minute-candles 가 따로 처리).
func TestNormalizeDailyPeriod(t *testing.T) {
	for raw, want := range map[string]string{
		"": "D", "d": "D", "D": "D", "1d": "D",
		"w": "W", "weekly": "W", "1mo": "M", "M": "M", "y": "Y", "1y": "Y",
		"15m": "D",
	} {
		if got := normalizeDailyPeriod(raw); got != want {
			t.Fatalf("normalizeDailyPeriod(%q) = %q, want %q", raw, got, want)
		}
	}
}

// 코어엔진이 응답하지 않으면 **빈 배열이 아니라 사유**가 나가야 한다.
// 사유 없이 빈 배열을 주면 클라이언트가 "이 축엔 봉이 없다"로 읽고 세션 폴백을
// 타서 통합 차트가 말없이 정규장 차트로 바뀐다(CLAUDE.md 11).
func TestDailyLiveReportsFetchFailureInsteadOfSilentlyEmptying(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	candles, _, fetchErr, _ := fetchDailyLiveCandles(&Deps{RustEngine: server.URL}, "000660", "unified", "D", 6000, "", "")
	if len(candles) != 0 {
		t.Fatalf("실패했는데 봉이 나왔다: %+v", candles)
	}
	if fetchErr == "" {
		t.Fatal("실패 사유가 비어 있다 — 조용한 세션 폴백이 다시 생긴다")
	}
	if fetchErr != "조회 실패" {
		t.Fatalf("public failure leaked diagnostics: %q", fetchErr)
	}
}
