package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
)

func indexMinuteTestTS(year int, month time.Month, day, hour, minute int) int64 {
	kst := time.FixedZone("KST", 9*60*60)
	return time.Date(year, month, day, hour, minute, 0, 0, kst).Unix()
}

func TestSWP14IndexBoundaryAtCloseMidnightAndOpen(t *testing.T) {
	root := t.TempDir()
	entries := []marketCalendarLedgerEntry{}
	for _, date := range []string{"20261019", "20261020"} {
		e := marketCalendarLedgerEntry{Market: "kr", Venue: "krx", Date: date, State: calendarConfirmedOpen, Source: "fixture"}
		e.Proof.ProofID = "fixture-" + date
		entries = append(entries, e)
	}
	writeP3GIndexArtifact(t, root, entries)
	for _, tc := range []struct{ at, want string }{
		{"2026-10-19T23:00:00+09:00", "20261019"},
		{"2026-10-20T00:01:00+09:00", "20261019"},
		{"2026-10-20T11:00:00+09:00", "20261020"},
	} {
		app := fiber.New()
		app.Get("/", func(c *fiber.Ctx) error {
			now, _ := time.Parse(time.RFC3339, tc.at)
			got, err := indexMinuteBoundary(c, &Deps{DataRoot: root}, now)
			if err != nil || got.Date != tc.want {
				t.Errorf("%s: got %+v err=%v, want %s", tc.at, got, err, tc.want)
			}
			return c.SendStatus(200)
		})
		resp, err := app.Test(httptest.NewRequest("GET", "/", nil), testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
}

func TestIndexMinuteCandlesToKISOutputKeepsLatestKSTDayAndDerivesChange(t *testing.T) {
	rows := indexMinuteCandlesToKISOutput([]any{
		map[string]any{"ts": indexMinuteTestTS(2026, 8, 21, 15, 30), "open": 99.0, "high": 101.0, "low": 98.0, "close": 100.0, "volume": 7.0},
		map[string]any{"ts": indexMinuteTestTS(2026, 8, 24, 9, 0), "open": 104.0, "high": 106.0, "low": 103.0, "close": 105.0, "volume": 10.0},
		map[string]any{"ts": indexMinuteTestTS(2026, 8, 24, 9, 5), "open": 105.0, "high": 111.0, "low": 105.0, "close": 110.0, "volume": 20.0},
	})
	if len(rows) != 2 {
		t.Fatalf("latest day rows=%d, want 2", len(rows))
	}
	first := asMap(rows[0])
	last := asMap(rows[1])
	if asString(first["stck_bsop_date"]) != "20260824" || asString(first["bsop_hour"]) != "090000" {
		t.Fatalf("unexpected first axis: %#v", first)
	}
	if got := parseFloat64Loose(last["bstp_nmix_prdy_vrss"]); got != 10 {
		t.Fatalf("change=%v, want 10", got)
	}
	if got := parseFloat64Loose(last["bstp_nmix_prdy_ctrt"]); got != 10 {
		t.Fatalf("change pct=%v, want 10", got)
	}
	if got := parseFloat64Loose(first["cntg_vol"]); got != 10 {
		t.Fatalf("first interval volume=%v, want 10", got)
	}
	if got := parseFloat64Loose(last["cntg_vol"]); got != 20 {
		t.Fatalf("last interval volume=%v, want 20", got)
	}
	if got := parseFloat64Loose(last["acml_vol"]); got != 30 {
		t.Fatalf("cumulative volume=%v, want 30", got)
	}
	intervalSum := 0.0
	for _, row := range rows {
		intervalSum += parseFloat64Loose(asMap(row)["cntg_vol"])
	}
	if cumulative := parseFloat64Loose(last["acml_vol"]); intervalSum != cumulative {
		t.Fatalf("interval volume sum=%v, cumulative volume=%v", intervalSum, cumulative)
	}
}

func TestIndexRootQuoteToKISOutputDerivesSignedChangeFromOfficialValues(t *testing.T) {
	now := time.Date(2026, 9, 3, 16, 41, 0, 0, time.FixedZone("KST", 9*60*60))
	row := indexRootQuoteToKISOutput(map[string]any{
		"upcode": "301", "index_value": 790.21, "prev_index": 803.98,
		"change": 13.77, "diff_pct": 1.71, "open": 814.31,
		"high": 815.79, "low": 782.87, "volume": 554329,
	}, "301", now)
	if row == nil {
		t.Fatal("official root quote must map")
	}
	if got := parseFloat64Loose(row["bstp_nmix_prdy_vrss"]); got >= 0 {
		t.Fatalf("derived change=%v, want negative", got)
	}
	if got := asString(row["stck_bsop_date"]); got != "20260903" {
		t.Fatalf("quote date=%s", got)
	}
	if indexRootQuoteToKISOutput(map[string]any{"upcode": "101", "index_value": 1}, "301", now) != nil {
		t.Fatal("cross-series upcode echo must be rejected")
	}
}

func TestMarketIndexTimepriceUsesCoreCacheWithoutStoreFallback(t *testing.T) {
	for _, tc := range []struct {
		symbol, upcode, health, reason string
		verified                       bool
	}{
		{"0001", "001", "healthy", "", true},
		{"1001", "301", "missing", "synthetic missing minute", true},
		{"2001", "101", "query_failed", "synthetic provider failure", false},
		{"0001", "001", "unverified", "overlap_verification_unavailable", false},
	} {
		t.Run(tc.symbol, func(t *testing.T) {
			now := time.Now()
			boundary, _ := indexMinuteBoundary(nil, nil, now)
			observed, _ := time.ParseInLocation("20060102", boundary.Date, kstZone)
			observed = observed.Add(8*time.Hour + 55*time.Minute)
			date := boundary.Date
			currentDate := now.In(kstZone).Format("20060102")
			var calls, storeCalls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				switch r.URL.Path {
				case "/api/ls/index-quote/" + tc.upcode:
					payload := map[string]any{
						"upcode": tc.upcode, "index_value": 110, "prev_index": 100,
						"open": 104, "high": 111, "low": 103, "volume": 30,
					}
					_ = json.NewEncoder(w).Encode(payload)
				case "/api/history-cache":
					var input struct {
						Key      chartCacheKey `json:"key"`
						From, To string
						AsOf     string `json:"as_of"`
						MinBars  int    `json:"min_bars"`
					}
					if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
						t.Fatal(err)
					}
					if r.Method != http.MethodPost || input.Key != (chartCacheKey{"kr", "J", tc.symbol, "5m", true, "J"}) || input.To != observed.Format("2006-01-02") || input.From != input.To || input.MinBars != 1 || input.AsOf == "" {
						t.Errorf("unexpected cache request: %s %#v", r.Method, input)
					}
					// Even abnormal replies contain a real bar: it must not be
					// promoted into a normal chart or trigger a store fallback.
					payload := map[string]any{
						"key": input.Key, "as_of": input.AsOf, "source": "KIS",
						"health": tc.health, "verified": tc.verified, "reason": tc.reason,
						"bars": []any{map[string]any{
							"candle": map[string]any{"ts": observed.Unix(), "open": 104, "high": 106, "low": 103, "close": 105, "volume": 10},
							"state":  "Closed", "settlement_at": observed.Add(time.Minute).Unix(),
						}},
					}
					if tc.reason == "overlap_verification_unavailable" || tc.health == "query_failed" {
						payload["display_bars"] = payload["bars"]
						payload["bars"] = []any{}
					}
					_ = json.NewEncoder(w).Encode(payload)
				default:
					storeCalls.Add(1)
					t.Errorf("unexpected core/store request: %s", r.URL.String())
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			deps := &Deps{RustEngine: server.URL, DataRoot: t.TempDir()}
			cacheKey := marketCacheKey("index-root-live", tc.upcode, "5")
			marketDataCache.mu.Lock()
			delete(marketDataCache.items, cacheKey)
			marketDataCache.mu.Unlock()
			defer func() {
				marketDataCache.mu.Lock()
				delete(marketDataCache.items, cacheKey)
				marketDataCache.mu.Unlock()
			}()
			app := fiber.New()
			app.Get("/index", marketIndexTimeprice(deps))
			for attempt := 0; attempt < 2; attempt++ {
				response, err := app.Test(httptest.NewRequest(http.MethodGet, "/index?FID_INPUT_HOUR_1=300&FID_INPUT_ISCD="+tc.symbol+"&FID_COND_MRKT_DIV_CODE=U", nil), testWaitLimitMS(t))
				if err != nil {
					t.Fatal(err)
				}
				var body map[string]any
				err = json.NewDecoder(response.Body).Decode(&body)
				_ = response.Body.Close()
				if err != nil {
					t.Fatal(err)
				}
				if response.StatusCode != 200 || body["chart_source"] != "history-cache:KIS" || body["freshness"] != "fresh" || parseFloat64Loose(asMap(body["live_quote"])["bstp_nmix_prpr"]) != 110 {
					t.Fatalf("unexpected quote/owner: %#v", body)
				}
				expectedOutput := 1
				if attempt == 1 && date != currentDate {
					expectedOutput = 0
				}
				if tc.health == "healthy" {
					if len(asArray(body["output"])) != expectedOutput || body["chart_freshness"] != "fresh" || body["chart_data_as_of"] != date {
						t.Fatalf("healthy chart: %#v", body)
					}
				} else if tc.reason == "overlap_verification_unavailable" || tc.health == "query_failed" {
					if len(asArray(body["output"])) != 0 || len(asArray(body["display_bars"])) != 1 || body["chart_freshness"] != "stale" || body["chart_cache_verified"] != false || body["chart_data_as_of"] != date {
						t.Fatalf("display must retain source date without verification: %#v", body)
					}
				} else if len(asArray(body["output"])) != expectedOutput || body["chart_cache_health"] != tc.health {
					t.Fatalf("abnormal cache must expose reason without filling: %#v", body)
				}
				rows := asArray(body["output"])
				if len(rows) == 0 {
					rows = asArray(body["display_bars"])
				}
				if len(rows) != 1 || parseFloat64Loose(asMap(rows[0])["bstp_nmix_prpr"]) != 105 {
					t.Fatalf("received price lost: %#v", body)
				}
			}
			// Fresh replies use the 15s cache; stale/unavailable replies are not
			// cached, so the retry must query the core again.
			wantCalls := int32(2)
			if tc.health == "query_failed" || tc.reason == "overlap_verification_unavailable" {
				wantCalls = 4
			}
			if calls.Load() != wantCalls || storeCalls.Load() != 0 {
				t.Fatalf("core calls=%d store calls=%d; want %d calls, zero store", calls.Load(), storeCalls.Load(), wantCalls)
			}
		})
	}
}

// UI-059: minute authority follows confirmed today before daily finality;
// the daily boundary and a holiday's previous day keep their own meanings.
func TestIndexMinuteBoundaryUsesConfirmedTodayBeforeDailyFinality(t *testing.T) {
	deps, cleanup := indexCalendarTestDeps(t, "", "20261013")
	defer cleanup()
	now := time.Date(2026, 10, 13, 11, 0, 0, 0, kstZone)
	if _, err := latestConfirmedKRXTradingDay(context.Background(), deps, now); err == nil {
		t.Fatal("daily boundary must still wait for finality")
	}
	app := fiber.New()
	app.Get("/boundary", func(c *fiber.Ctx) error {
		boundary, err := indexMinuteBoundary(c, deps, now)
		if err != nil || boundary.Date != "20261013" {
			t.Fatalf("minute boundary=%#v err=%v", boundary, err)
		}
		return c.SendStatus(200)
	})
	response, err := app.Test(httptest.NewRequest(http.MethodGet, "/boundary", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
}

func TestSWP14IndexStaleQuoteCacheDoesNotFeedBenchmark(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) }))
	defer server.Close()
	key := marketCacheKey("index-root-live", "001", "1")
	row := fiber.Map{"bstp_nmix_prpr": 100, "stck_bsop_date": "20261020", "bsop_hour": "153000"}
	storeMarketCache(key, domesticIndexTimepriceTRID, fiber.Map{"output": []any{row}, "live_quote": row, "chart_data_as_of": "20261020"}, -time.Second, time.Hour)
	defer func() { marketDataCache.mu.Lock(); delete(marketDataCache.items, key); marketDataCache.mu.Unlock() }()
	app := fiber.New()
	app.Get("/index", marketIndexTimeprice(&Deps{RustEngine: server.URL}))
	resp, err := app.Test(httptest.NewRequest("GET", "/index?FID_INPUT_HOUR_1=60&FID_INPUT_ISCD=0001&FID_COND_MRKT_DIV_CODE=U", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 || len(asArray(body["output"])) != 0 || len(asArray(body["display_bars"])) != 1 || body["freshness"] != "stale" {
		t.Fatalf("cached observation leaked to current benchmark input: %#v", body)
	}
}

func TestIndexMinuteBoundaryUsesReceivedDateWithoutCalendar(t *testing.T) {
	now := time.Date(2026, 10, 20, 11, 0, 0, 0, kstZone)
	boundary, err := indexMinuteBoundary(nil, &Deps{DataRoot: t.TempDir()}, now,
		p3cBar(indexMinuteTestTS(2026, 10, 19, 15, 30), 1, "Closed"),
		p3cBar(indexMinuteTestTS(2026, 10, 16, 15, 30), 1, "Closed"))
	if err != nil || boundary.Date != "20261019" {
		t.Fatalf("received date changed: %+v %v", boundary, err)
	}
	boundary, err = indexMinuteBoundary(nil, nil, time.Date(2026, 10, 19, 8, 59, 0, 0, kstZone))
	if err != nil || boundary.Date != "20261016" {
		t.Fatalf("Monday before open: %+v %v", boundary, err)
	}

	var failQuote atomic.Bool
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/ls/index-quote/101" {
			if failQuote.Load() {
				w.WriteHeader(503)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"upcode": "101", "index_value": 110, "prev_index": 100})
			return
		}
		var in chartSeriesRequest
		json.NewDecoder(r.Body).Decode(&in)
		day, _ := time.ParseInLocation("2006-01-02", in.From, kstZone)
		bar := p3cBar(day.Add(8*time.Hour+55*time.Minute).Unix(), 3, "Closed")
		bar.Candle.Open, bar.Candle.High, bar.Candle.Low, bar.Candle.Close = 105, 105, 105, 105
		json.NewEncoder(w).Encode(chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: "KIS", Health: "healthy", Verified: true, Bars: []chartCacheBar{bar}})
	}))
	defer core.Close()
	key := marketCacheKey("index-root-live", "101", "1")
	marketDataCache.mu.Lock()
	delete(marketDataCache.items, key)
	marketDataCache.mu.Unlock()
	defer func() { marketDataCache.mu.Lock(); delete(marketDataCache.items, key); marketDataCache.mu.Unlock() }()
	app := fiber.New()
	app.Get("/index", marketIndexTimeprice(&Deps{RustEngine: core.URL, DataRoot: t.TempDir()}))
	for _, stale := range []bool{false, true} {
		if stale {
			failQuote.Store(true)
			marketDataCache.mu.Lock()
			e := marketDataCache.items[key]
			e.expiresAt = time.Now().Add(-time.Second)
			marketDataCache.items[key] = e
			marketDataCache.mu.Unlock()
		}
		resp, err := app.Test(httptest.NewRequest("GET", "/index?FID_INPUT_HOUR_1=60&FID_INPUT_ISCD=2001&FID_COND_MRKT_DIV_CODE=U", nil), testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		var out map[string]any
		json.NewDecoder(resp.Body).Decode(&out)
		resp.Body.Close()
		field, other := "output", "display_bars"
		if stale {
			field, other = other, field
		}
		rows := asArray(out[field])
		if resp.StatusCode != 200 || len(rows) != 1 || parseFloat64Loose(asMap(rows[0])["bstp_nmix_prpr"]) != 105 || len(asArray(out[other])) != 0 {
			t.Fatal("C105 position changed", stale, out)
		}
	}
}

func writeIndexCalendarFixture(t *testing.T, days ...[2]string) *Deps {
	t.Helper()
	root := t.TempDir()
	entries := make([]marketCalendarLedgerEntry, 0, len(days))
	for _, day := range days {
		entry := marketCalendarLedgerEntry{
			Market: "kr", Venue: "krx", Date: day[0], State: day[1],
			Source: "kis:CTCA0903R/opnd_yn",
		}
		entry.Proof.ProofID = "fixture-" + day[0]
		entries = append(entries, entry)
	}
	writeP3GIndexArtifact(t, root, entries)
	return &Deps{DataRoot: root}
}

func TestIndexMinuteBoundaryBacktracksOnWeekendAndKRXHoliday(t *testing.T) {
	for _, tc := range []struct {
		name string
		now  time.Time
		days [][2]string
		want string
	}{
		{
			name: "saturday_after_open",
			now:  time.Date(2026, 12, 19, 14, 0, 0, 0, kstZone),
			days: [][2]string{{"20261218", calendarConfirmedOpen}},
			want: "20261218",
		},
		{
			name: "weekday_krx_holiday",
			now:  time.Date(2026, 12, 18, 11, 0, 0, 0, kstZone),
			days: [][2]string{
				{"20261217", calendarConfirmedOpen},
				{"20261218", calendarConfirmedClosed},
			},
			want: "20261217",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			deps := writeIndexCalendarFixture(t, tc.days...)
			boundary, err := indexMinuteBoundary(nil, deps, tc.now)
			if err != nil || boundary.Date != tc.want {
				t.Fatalf("boundary=%+v err=%v, want %s", boundary, err, tc.want)
			}
		})
	}
}

func TestMarketIndexTimepriceOnWeekendAndKRXHolidayUsesPreviousConfirmed5mBars(t *testing.T) {
	for _, tc := range []struct {
		name     string
		now      time.Time
		days     [][2]string
		want     string
		barAtKST time.Time
	}{
		{
			name:     "saturday_after_open",
			now:      time.Date(2026, 12, 19, 14, 0, 0, 0, kstZone),
			days:     [][2]string{{"20261218", calendarConfirmedOpen}},
			want:     "20261218",
			barAtKST: time.Date(2026, 12, 18, 15, 30, 0, 0, kstZone),
		},
		{
			name: "weekday_krx_holiday",
			now:  time.Date(2026, 12, 18, 11, 0, 0, 0, kstZone),
			days: [][2]string{
				{"20261217", calendarConfirmedOpen},
				{"20261218", calendarConfirmedClosed},
			},
			want:     "20261217",
			barAtKST: time.Date(2026, 12, 17, 15, 30, 0, 0, kstZone),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			originalNow := marketIndexNow
			marketIndexNow = func() time.Time { return tc.now }
			defer func() { marketIndexNow = originalNow }()

			var quoteCalls, cacheCalls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/ls/index-quote/001":
					quoteCalls.Add(1)
					_ = json.NewEncoder(w).Encode(map[string]any{
						"upcode": "001", "index_value": 110, "prev_index": 100,
						"open": 104, "high": 111, "low": 103, "volume": 30,
					})
				case "/api/history-cache":
					cacheCalls.Add(1)
					var input struct {
						Key      chartCacheKey `json:"key"`
						From, To string
						AsOf     string `json:"as_of"`
						MinBars  int    `json:"min_bars"`
					}
					if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
						t.Fatal(err)
					}
					wantKey := chartCacheKey{"kr", "J", "0001", "5m", true, "J"}
					wantDate, _ := time.Parse("20060102", tc.want)
					if input.Key != wantKey || input.From != wantDate.Format("2006-01-02") || input.To != wantDate.Format("2006-01-02") || input.AsOf == "" || input.MinBars != 1 {
						t.Errorf("unexpected history-cache request: %+v", input)
					}
					payload := map[string]any{
						"key": input.Key, "as_of": input.AsOf, "source": "KIS",
						"health": "healthy", "verified": true,
						"bars": []any{map[string]any{
							"candle": map[string]any{
								"ts": tc.barAtKST.Unix(), "open": 104, "high": 106,
								"low": 103, "close": 105, "volume": 10,
							},
							"state": "Closed", "settlement_at": tc.barAtKST.Add(5 * time.Minute).Unix(),
						}},
					}
					_ = json.NewEncoder(w).Encode(payload)
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			deps := writeIndexCalendarFixture(t, tc.days...)
			deps.RustEngine = server.URL
			key := marketCacheKey("index-root-live", "001", "5")
			marketDataCache.mu.Lock()
			delete(marketDataCache.items, key)
			marketDataCache.mu.Unlock()
			defer func() {
				marketDataCache.mu.Lock()
				delete(marketDataCache.items, key)
				marketDataCache.mu.Unlock()
			}()

			app := fiber.New()
			app.Get("/index", marketIndexTimeprice(deps))
			for attempt := 0; attempt < 2; attempt++ {
				response, err := app.Test(httptest.NewRequest(http.MethodGet,
					"/index?FID_INPUT_HOUR_1=300&FID_INPUT_ISCD=0001&FID_COND_MRKT_DIV_CODE=U", nil), testWaitLimitMS(t))
				if err != nil {
					t.Fatal(err)
				}
				var body map[string]any
				err = json.NewDecoder(response.Body).Decode(&body)
				_ = response.Body.Close()
				if err != nil {
					t.Fatal(err)
				}
				if response.StatusCode != 200 || body["chart_source"] != "history-cache:KIS" ||
					body["chart_data_as_of"] != tc.want || body["chart_cache_verified"] != true ||
					parseFloat64Loose(asMap(body["live_quote"])["bstp_nmix_prpr"]) != 110 {
					t.Fatalf("attempt %d unexpected body: %#v", attempt+1, body)
				}
				field, other := "output", "display_bars"
				if attempt == 1 {
					field, other = other, field
				}
				rows := asArray(body[field])
				if len(rows) != 1 || parseFloat64Loose(asMap(rows[0])["bstp_nmix_prpr"]) != 105 || len(asArray(body[other])) != 0 {
					t.Fatalf("attempt %d rows=%d other=%d: %#v", attempt+1, len(rows), len(asArray(body[other])), body)
				}
			}
			if quoteCalls.Load() != 1 || cacheCalls.Load() != 1 {
				t.Fatalf("quote calls=%d cache calls=%d, want 1/1", quoteCalls.Load(), cacheCalls.Load())
			}
		})
	}
}

func TestMarketIndexTimepriceRecoversAfterUncachedFailureAndKeepsFreshCache(t *testing.T) {
	originalNow := marketIndexNow
	now := time.Date(2026, 12, 18, 11, 0, 0, 0, kstZone)
	marketIndexNow = func() time.Time { return now }
	defer func() { marketIndexNow = originalNow }()

	bar := p3cBar(indexMinuteTestTS(2026, 12, 18, 9, 0), 10, "Closed")
	bar.Candle.Open, bar.Candle.High, bar.Candle.Low, bar.Candle.Close = 105, 105, 105, 105

	for _, tc := range []struct {
		name      string
		first     string
		wantCalls int32
	}{
		{"transient_503_recovers_immediately", "503", 2},
		{"stale_reply_recovers_immediately", "stale", 2},
		{"fresh_reply_uses_15s_cache", "fresh", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var quoteCalls, cacheCalls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/ls/index-quote/001":
					quoteCalls.Add(1)
					_ = json.NewEncoder(w).Encode(map[string]any{
						"upcode": "001", "index_value": 110, "prev_index": 100,
						"open": 104, "high": 111, "low": 103, "volume": 30,
					})
				case "/api/history-cache":
					call := cacheCalls.Add(1)
					var in struct {
						Key  chartCacheKey `json:"key"`
						AsOf string        `json:"as_of"`
					}
					if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
						t.Errorf("decode history-cache request: %v", err)
						http.Error(w, "bad request", http.StatusBadRequest)
						return
					}
					if call == 1 && tc.first == "503" {
						http.Error(w, "synthetic core failure", http.StatusServiceUnavailable)
						return
					}
					if call == 1 && tc.first == "stale" {
						_ = json.NewEncoder(w).Encode(map[string]any{
							"key": in.Key, "as_of": in.AsOf, "source": "KIS",
							"health": "query_failed", "verified": false, "reason": "synthetic provider failure",
							"bars": []any{},
							"display_bars": []any{map[string]any{
								"candle": map[string]any{
									"ts": bar.Candle.Ts, "open": bar.Candle.Open, "high": bar.Candle.High,
									"low": bar.Candle.Low, "close": bar.Candle.Close, "volume": bar.Candle.Volume,
								},
								"state": "Closed", "settlement_at": bar.Settlement,
							}},
						})
						return
					}
					_ = json.NewEncoder(w).Encode(chartCacheResponse{
						Key: in.Key, AsOf: in.AsOf, Source: "KIS",
						Health: "healthy", Verified: true, Bars: []chartCacheBar{bar},
					})
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			deps := writeIndexCalendarFixture(t, [2]string{"20261218", calendarConfirmedOpen})
			deps.RustEngine = server.URL
			key := marketCacheKey("index-root-live", "001", "5")
			marketDataCache.mu.Lock()
			delete(marketDataCache.items, key)
			marketDataCache.mu.Unlock()
			defer func() {
				marketDataCache.mu.Lock()
				delete(marketDataCache.items, key)
				marketDataCache.mu.Unlock()
			}()

			app := fiber.New()
			app.Get("/index", marketIndexTimeprice(deps))
			request := func() map[string]any {
				t.Helper()
				resp, err := app.Test(httptest.NewRequest(http.MethodGet,
					"/index?FID_INPUT_HOUR_1=300&FID_INPUT_ISCD=0001&FID_COND_MRKT_DIV_CODE=U", nil), testWaitLimitMS(t))
				if err != nil {
					t.Fatal(err)
				}
				defer resp.Body.Close()
				var body map[string]any
				if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
					t.Fatal(err)
				}
				if resp.StatusCode != 200 {
					t.Fatalf("status=%d body=%#v", resp.StatusCode, body)
				}
				return body
			}

			first := request()
			switch tc.first {
			case "503":
				if first["chart_freshness"] != "unavailable" || first["chart_stale_reason"] != "index cache HTTP 503" || len(asArray(first["output"])) != 0 {
					t.Fatalf("first 503 response: %#v", first)
				}
				if _, ok := loadFreshMarketCache(key); ok {
					t.Fatal("503 failure response must not be cached")
				}
			case "stale":
				if first["chart_freshness"] != "stale" || len(asArray(first["output"])) != 0 || len(asArray(first["display_bars"])) != 1 {
					t.Fatalf("first stale response: %#v", first)
				}
				if _, ok := loadFreshMarketCache(key); ok {
					t.Fatal("stale response must not be cached")
				}
			default:
				if first["chart_freshness"] != "fresh" || len(asArray(first["output"])) != 1 {
					t.Fatalf("first fresh response: %#v", first)
				}
			}

			second := request()
			rows := asArray(second["output"])
			if second["chart_freshness"] != "fresh" || len(rows) != 1 ||
				parseFloat64Loose(asMap(rows[0])["bstp_nmix_prpr"]) != 105 ||
				len(asArray(second["display_bars"])) != 0 {
				t.Fatalf("second response should be fresh with normal bars: %#v", second)
			}
			if quoteCalls.Load() != tc.wantCalls || cacheCalls.Load() != tc.wantCalls {
				t.Fatalf("quote calls=%d cache calls=%d, want %d each", quoteCalls.Load(), cacheCalls.Load(), tc.wantCalls)
			}
		})
	}
}
