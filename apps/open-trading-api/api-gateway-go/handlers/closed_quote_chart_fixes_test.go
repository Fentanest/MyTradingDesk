package handlers

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
)

func closedFixesCalendar(dates map[string]string) n14ICalendar {
	calendar := n14ICalendar{}
	for _, venue := range []string{"krx", "nxt"} {
		n14IAddCalendarDays(calendar, "kr", venue, dates)
	}
	us := map[string]string{}
	for date, state := range dates {
		us[date] = state
	}
	n14IAddCalendarDays(calendar, "us", "regular", us)
	return calendar
}

func coreChartTestServer(t *testing.T, handle func(w http.ResponseWriter, r *http.Request, body map[string]json.RawMessage)) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]json.RawMessage
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Errorf("core body: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		handle(w, r, body)
	}))
}

func keyFromBody(body map[string]json.RawMessage) chartCacheKey {
	var key chartCacheKey
	_ = json.Unmarshal(body["key"], &key)
	return key
}

func asOfFromBody(body map[string]json.RawMessage) string {
	var asOf string
	_ = json.Unmarshal(body["as_of"], &asOf)
	return asOf
}

func isRetainedBody(body map[string]json.RawMessage) bool {
	raw := strings.TrimSpace(string(body["retained_snapshot"]))
	return raw != "" && raw != "null"
}

func writeDailyBars(w http.ResponseWriter, key chartCacheKey, asOf string, bars []chartCacheBar) {
	source := "KIS"
	if key.Market == "us" {
		source = "LS"
	}
	_ = json.NewEncoder(w).Encode(chartCacheResponse{Key: key, Source: source, AsOf: asOf, Health: "healthy", Verified: true, Bars: bars})
}

func TestRegularCloseUsesSingleWindowLightweightRequest(t *testing.T) {
	now := time.Date(2026, 12, 19, 22, 15, 0, 0, kstZone)
	var got atomic.Int32
	core := coreChartTestServer(t, func(w http.ResponseWriter, r *http.Request, body map[string]json.RawMessage) {
		if r.URL.Path != "/api/history-cache" {
			t.Errorf("path=%s", r.URL.Path)
		}
		if r.Header.Get("X-MTD-Window-Purpose") != "regular-close" || r.Header.Get("X-MTD-Window-Max-Pages") != "3" || r.Header.Get("X-MTD-Window-Budget-Ms") != "1500" {
			t.Errorf("headers=%v", r.Header)
		}
		key := keyFromBody(body)
		if key != (chartCacheKey{"kr", "J", "000250", "30m", false, "J"}) {
			t.Errorf("key=%+v", key)
		}
		if string(body["from"]) != `"2026-12-18"` || string(body["to"]) != `"2026-12-18"` {
			t.Errorf("range=%s..%s", body["from"], body["to"])
		}
		got.Add(1)
		bar := f1Bar(time.Date(2026, 12, 18, 15, 30, 0, 0, kstZone), 200000)
		_ = json.NewEncoder(w).Encode(chartCacheResponse{Key: key, Source: "KIS", AsOf: asOfFromBody(body), Health: "healthy", Verified: true, Bars: []chartCacheBar{bar}})
	})
	defer core.Close()
	deps := &Deps{RustEngine: core.URL, OrderAuthority: &OrderAuthority{Calendar: closedFixesCalendar(map[string]string{
		"20261217": calendarRuleOpen, "20261218": calendarRuleOpen, "20261219": calendarRuleClosed,
	}), Now: func() time.Time { return now }}}
	price, quoted, reason := lastKnownRegularClose(context.Background(), deps, &projectionCloseCache{}, "000250", "2026-12-18", now)
	if got.Load() != 1 || reason != "" || price == nil || *price != 200000 || quoted == nil || *quoted != "2026-12-18T06:30:00Z" {
		t.Fatalf("calls=%d price=%v quoted=%v reason=%q", got.Load(), price, quoted, reason)
	}
}

func TestClosedUnsubscribedDomesticUsesOwnAxisDailyClose(t *testing.T) {
	now := time.Date(2026, 12, 19, 22, 15, 0, 0, kstZone)
	core := coreChartTestServer(t, func(w http.ResponseWriter, r *http.Request, body map[string]json.RawMessage) {
		key := keyFromBody(body)
		asOf := asOfFromBody(body)
		if isRetainedBody(body) {
			_ = json.NewEncoder(w).Encode(chartCacheResponse{Key: key, Source: "KIS", AsOf: asOf, Reason: "retained_traded_observations"})
			return
		}
		if key.Symbol == "000250" && key.Timeframe == "D" {
			prices := map[string]float64{"UN": 201500, "NX": 198000}
			price, ok := prices[key.Axis]
			if !ok {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			writeDailyBars(w, key, asOf, []chartCacheBar{f1Bar(time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC), price)})
			return
		}
		if key.Symbol == "000250" {
			writeDailyBars(w, key, asOf, []chartCacheBar{})
			return
		}
		w.WriteHeader(http.StatusBadRequest)
	})
	defer core.Close()
	deps := &Deps{
		RustEngine:       core.URL,
		DataRoot:         t.TempDir(),
		LastKnownQuotes:  n14BWriteRecords(t),
		RetainedHistory:  newRetainedHistoryReader(core.URL, []byte("synthetic-retained-secret-32-bytes")),
		projectionCloses: &projectionCloseCache{},
		OrderAuthority: &OrderAuthority{Now: func() time.Time { return now }, Calendar: closedFixesCalendar(map[string]string{
			"20261217": calendarRuleOpen, "20261218": calendarRuleOpen, "20261219": calendarRuleClosed,
		})},
	}
	app := fiber.New()
	RegisterMarketRedis(app.Group("/api/markets/realtime"), deps)
	for _, tc := range []struct {
		venue, axis string
		price       float64
	}{{"unified", "UN", 201500}, {"nxt", "NX", 198000}} {
		resp, err := app.Test(httptest.NewRequest("GET", "/api/markets/realtime/prices?codes=000250&market=kr&venue="+tc.venue+"&include_stale=true", nil), testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		var body struct{ Quotes []lastKnownPriceDTO }
		_ = json.NewDecoder(resp.Body).Decode(&body)
		resp.Body.Close()
		if resp.StatusCode != 200 || len(body.Quotes) != 1 {
			t.Fatalf("%s status=%d body=%+v", tc.venue, resp.StatusCode, body)
		}
		q := body.Quotes[0]
		if q.Price == nil || *q.Price != tc.price || q.Source != "daily_close" || q.QuoteAxis != tc.venue || q.PriceDate != "2026-12-18" || q.StaleReason != "official_daily_close" || !q.DisplayOnly {
			t.Fatalf("%s quote=%+v", tc.venue, q)
		}
	}
}

func TestClosedUnsubscribedDomesticNoTradeStaysAbsent(t *testing.T) {
	now := time.Date(2026, 12, 19, 22, 15, 0, 0, kstZone)
	core := coreChartTestServer(t, func(w http.ResponseWriter, r *http.Request, body map[string]json.RawMessage) {
		key := keyFromBody(body)
		asOf := asOfFromBody(body)
		if isRetainedBody(body) {
			_ = json.NewEncoder(w).Encode(chartCacheResponse{Key: key, Source: "KIS", AsOf: asOf, Reason: "retained_traded_observations"})
			return
		}
		if key.Symbol == "000250" && key.Timeframe == "D" {
			writeDailyBars(w, key, asOf, []chartCacheBar{})
			return
		}
		writeDailyBars(w, key, asOf, []chartCacheBar{})
	})
	defer core.Close()
	deps := &Deps{
		RustEngine: core.URL, DataRoot: t.TempDir(),
		LastKnownQuotes:  n14BWriteRecords(t),
		RetainedHistory:  newRetainedHistoryReader(core.URL, []byte("synthetic-retained-secret-32-bytes")),
		projectionCloses: &projectionCloseCache{},
		OrderAuthority: &OrderAuthority{Now: func() time.Time { return now }, Calendar: closedFixesCalendar(map[string]string{
			"20261217": calendarRuleOpen, "20261218": calendarRuleOpen, "20261219": calendarRuleClosed,
		})},
	}
	app := fiber.New()
	RegisterMarketRedis(app.Group("/api/markets/realtime"), deps)
	resp, err := app.Test(httptest.NewRequest("GET", "/api/markets/realtime/prices?codes=000250&market=kr&venue=nxt&include_stale=true", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	var out struct{ Quotes []lastKnownPriceDTO }
	_ = json.NewDecoder(resp.Body).Decode(&out)
	resp.Body.Close()
	if len(out.Quotes) != 1 {
		t.Fatalf("body=%+v", out)
	}
	q := out.Quotes[0]
	if q.Price != nil || q.StaleReason != "last_known_absent" || q.QuoteAxis != "nxt" || q.Source != "unavailable" {
		t.Fatalf("NX no-trade quote=%+v", q)
	}
}

func TestClosedUnsubscribedUSUsesRegularDailyClose(t *testing.T) {
	now := time.Date(2026, 12, 19, 22, 15, 0, 0, kstZone)
	core := coreChartTestServer(t, func(w http.ResponseWriter, r *http.Request, body map[string]json.RawMessage) {
		key := keyFromBody(body)
		asOf := asOfFromBody(body)
		if isRetainedBody(body) {
			_ = json.NewEncoder(w).Encode(chartCacheResponse{Key: key, Source: "LS", AsOf: asOf, Reason: "retained_traded_observations"})
			return
		}
		if key.Symbol == "WMT" && key.Timeframe == "D" && key.Axis == "NAS" && key.Session == "regular" {
			writeDailyBars(w, key, asOf, []chartCacheBar{f1Bar(time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC), 121.78)})
			return
		}
		w.WriteHeader(http.StatusBadRequest)
	})
	defer core.Close()
	root := writeUSMaster(t, []map[string]any{{"symbol": "WMT", "exchange": "NAS"}})
	deps := &Deps{
		RustEngine:       core.URL,
		DataRoot:         root,
		LastKnownQuotes:  n14BWriteRecords(t),
		RetainedHistory:  newRetainedHistoryReader(core.URL, []byte("synthetic-retained-secret-32-bytes")),
		projectionCloses: &projectionCloseCache{},
		OrderAuthority: &OrderAuthority{Now: func() time.Time { return now }, Calendar: closedFixesCalendar(map[string]string{
			"20261217": calendarRuleOpen, "20261218": calendarRuleOpen, "20261219": calendarRuleClosed,
		})},
	}
	app := fiber.New()
	RegisterMarketRedis(app.Group("/api/markets/realtime"), deps)
	resp, err := app.Test(httptest.NewRequest("GET", "/api/markets/realtime/prices?codes=WMT&market=us&session=regular&include_stale=true", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	var body struct{ Quotes []lastKnownPriceDTO }
	_ = json.NewDecoder(resp.Body).Decode(&body)
	resp.Body.Close()
	if resp.StatusCode != 200 || len(body.Quotes) != 1 {
		t.Fatalf("status=%d body=%+v", resp.StatusCode, body)
	}
	q := body.Quotes[0]
	if q.Price == nil || *q.Price != 121.78 || q.Source != "daily_close" || q.QuoteAxis != "regular" || q.StaleReason != "official_daily_close" || !q.DisplayOnly {
		t.Fatalf("WMT quote=%+v", q)
	}
}

func TestDomesticQuoteRouteValidatesVenueAndUsesIt(t *testing.T) {
	now := time.Date(2026, 12, 19, 22, 15, 0, 0, kstZone)
	core := coreChartTestServer(t, func(w http.ResponseWriter, r *http.Request, body map[string]json.RawMessage) {
		key := keyFromBody(body)
		asOf := asOfFromBody(body)
		if isRetainedBody(body) {
			_ = json.NewEncoder(w).Encode(chartCacheResponse{Key: key, Source: "KIS", AsOf: asOf, Reason: "retained_traded_observations"})
			return
		}
		if key.Timeframe == "30m" && r.Header.Get("X-MTD-Window-Purpose") == "regular-close" && key.Symbol == "005930" {
			_ = json.NewEncoder(w).Encode(chartCacheResponse{Key: key, Source: "KIS", AsOf: asOf, Health: "healthy", Verified: true, Bars: []chartCacheBar{f1Bar(time.Date(2026, 12, 18, 15, 30, 0, 0, kstZone), 80100)}})
			return
		}
		if key.Timeframe == "D" && key.Symbol == "005930" {
			price := 0.0
			switch key.Axis {
			case "UN":
				price = 81300
			case "NX":
				price = 81200
			case "J":
				price = 80100
			default:
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			writeDailyBars(w, key, asOf, []chartCacheBar{f1Bar(time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC), price)})
			return
		}
		writeDailyBars(w, key, asOf, []chartCacheBar{})
	})
	defer core.Close()
	deps := &Deps{
		RustEngine:       core.URL,
		LastKnownQuotes:  n14BWriteRecords(t),
		RetainedHistory:  newRetainedHistoryReader(core.URL, []byte("synthetic-retained-secret-32-bytes")),
		projectionCloses: &projectionCloseCache{},
		OrderAuthority: &OrderAuthority{Now: func() time.Time { return now }, Calendar: closedFixesCalendar(map[string]string{
			"20261218": calendarRuleOpen, "20261219": calendarRuleClosed,
		})},
	}
	app := fiber.New()
	app.Get("/price/:code", marketQuotePriceLSFirst(deps))
	app.Get("/prices", marketBatchPrices(deps))
	resp, err := app.Test(httptest.NewRequest("GET", "/price/005930?market=kr&venue=nxt&include_stale=true", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Data lastKnownPriceDTO `json:"data"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	resp.Body.Close()
	if resp.StatusCode != 200 || out.Data.Price == nil || *out.Data.Price != 81200 || out.Data.QuoteAxis != "nxt" {
		t.Fatalf("status=%d data=%+v", resp.StatusCode, out.Data)
	}
	for _, path := range []string{"/price/005930?market=J&venue=NX&include_stale=true", "/price/005930?market=bad&include_stale=true", "/price/005930?venue=bad&include_stale=true"} {
		resp, err := app.Test(httptest.NewRequest("GET", path, nil), testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 400 {
			t.Fatalf("%s status=%d", path, resp.StatusCode)
		}
	}
	// Batch include_stale=true shares the same reader and returns display_close.
	resp, err = app.Test(httptest.NewRequest("GET", "/prices?codes=005930&market=kr&venue=nxt&include_stale=true", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	var batch struct {
		Data struct {
			Prices []map[string]any `json:"prices"`
		} `json:"data"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&batch)
	resp.Body.Close()
	if resp.StatusCode != 200 || len(batch.Data.Prices) != 1 || batch.Data.Prices[0]["price"] != float64(81200) || batch.Data.Prices[0]["source"] != "daily_close" || batch.Data.Prices[0]["display_only"] != true {
		t.Fatalf("batch status=%d body=%+v", resp.StatusCode, batch)
	}
	for _, tc := range []struct {
		query string
		price float64
	}{
		{"venue=nxt", 81200},
		{"market=J&venue=krx", 80100},
		{"venue=J", 80100},
		{"market=NX", 81200},
		{"market=UN&venue=unified", 81300},
	} {
		resp, err := app.Test(httptest.NewRequest("GET", "/prices?codes=005930&include_stale=true&"+tc.query, nil), testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		var body struct {
			Data struct {
				Prices []map[string]any `json:"prices"`
			} `json:"data"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&body)
		resp.Body.Close()
		if resp.StatusCode != 200 || len(body.Data.Prices) != 1 {
			t.Fatalf("%s status=%d body=%+v", tc.query, resp.StatusCode, body)
		}
		if body.Data.Prices[0]["price"] != tc.price {
			t.Fatalf("%s price=%v body=%+v", tc.query, body.Data.Prices[0]["price"], body)
		}
	}
	for _, query := range []string{"market=J&venue=nxt", "market=NX&venue=krx", "venue=bad", "market=bad"} {
		resp, err := app.Test(httptest.NewRequest("GET", "/prices?codes=005930&include_stale=true&"+query, nil), testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 400 {
			t.Fatalf("%s status=%d", query, resp.StatusCode)
		}
	}
}

func TestHolidayTodayMinuteUsesPreviousConfirmedTradingDay(t *testing.T) {
	now := time.Date(2026, 12, 19, 22, 15, 0, 0, kstZone)
	var calls atomic.Int32
	core := coreChartTestServer(t, func(w http.ResponseWriter, r *http.Request, body map[string]json.RawMessage) {
		calls.Add(1)
		key := keyFromBody(body)
		asOf := asOfFromBody(body)
		if key.Timeframe != "3m" || key.Symbol != "000250" {
			t.Errorf("key=%+v", key)
		}
		if string(body["from"]) != `"2026-12-18"` || string(body["to"]) != `"2026-12-18"` {
			t.Errorf("range=%s..%s", body["from"], body["to"])
		}
		bar := p3cBar(time.Date(2026, 12, 18, 9, 0, 0, 0, kstZone).Unix(), 5, "Closed")
		bar.Settlement = time.Date(2026, 12, 18, 9, 3, 0, 0, kstZone).Unix()
		_ = json.NewEncoder(w).Encode(chartCacheResponse{Key: key, Source: "KIS", AsOf: asOf, Health: "healthy", Verified: true, Bars: []chartCacheBar{bar}})
	})
	defer core.Close()
	deps := &Deps{
		RustEngine: core.URL,
		OrderAuthority: &OrderAuthority{Now: func() time.Time { return now }, Calendar: closedFixesCalendar(map[string]string{
			"20261218": calendarRuleOpen, "20261219": calendarRuleClosed,
		})},
	}
	app := fiber.New()
	RegisterMarketRedis(app.Group("/api/markets/realtime"), deps)
	resp, err := app.Test(httptest.NewRequest("GET", "/api/markets/realtime/minute-candles/000250?market=UN&period=3m&window=today", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	resp.Body.Close()
	if resp.StatusCode != 200 || calls.Load() != 1 || out["trading_date"] != "2026-12-18" || len(asArray(out["candles"])) != 1 {
		t.Fatalf("status=%d calls=%d body=%+v", resp.StatusCode, calls.Load(), out)
	}
	window := asMap(out["window"])
	want := time.Date(2026, 12, 18, 8, 0, 0, 0, kstZone).Unix()
	if parseFloat64Loose(window["start_ts"]) != float64(want) {
		t.Fatalf("window=%+v", window)
	}
}

func TestPreviousCloseIgnoresStaleRetainedDateAndKeepsBrokerBasis(t *testing.T) {
	now := time.Date(2026, 12, 19, 22, 15, 0, 0, kstZone)
	core := coreChartTestServer(t, func(w http.ResponseWriter, r *http.Request, body map[string]json.RawMessage) {
		key := keyFromBody(body)
		asOf := asOfFromBody(body)
		if isRetainedBody(body) {
			if key.Timeframe == "D" && key.Symbol == "AMD" {
				_ = json.NewEncoder(w).Encode(chartCacheResponse{Key: key, Source: "LS", AsOf: asOf, Reason: "retained_traded_observations", Bars: []chartCacheBar{f1Bar(time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC), 420.28)}})
				return
			}
			_ = json.NewEncoder(w).Encode(chartCacheResponse{Key: key, Source: "LS", AsOf: asOf, Reason: "retained_traded_observations"})
			return
		}
		if key.Timeframe == "D" {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		writeDailyBars(w, key, asOf, []chartCacheBar{})
	})
	defer core.Close()
	record := n14BRecord("us", "AMD", "regular", "2026-12-18", "2026-12-18T20:59:59Z", 512.88)
	record.Payload["change"], record.Payload["change_pct"] = "5.70", "1.12"
	root := writeUSMaster(t, []map[string]any{{"symbol": "AMD", "exchange": "NAS"}})
	deps := &Deps{
		RustEngine: core.URL, DataRoot: root,
		LastKnownQuotes:  n14BWriteRecords(t, record),
		RetainedHistory:  newRetainedHistoryReader(core.URL, []byte("synthetic-retained-secret-32-bytes")),
		projectionCloses: &projectionCloseCache{},
		OrderAuthority: &OrderAuthority{Now: func() time.Time { return now }, Calendar: closedFixesCalendar(map[string]string{
			"20261217": calendarRuleOpen, "20261218": calendarRuleOpen, "20261219": calendarRuleClosed,
		})},
	}
	app := fiber.New()
	RegisterMarketRedis(app.Group("/api/markets/realtime"), deps)
	resp, err := app.Test(httptest.NewRequest("GET", "/api/markets/realtime/prices?codes=AMD&market=us&session=regular&include_stale=true&stored_only=true", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	var out struct{ Quotes []lastKnownPriceDTO }
	_ = json.NewDecoder(resp.Body).Decode(&out)
	resp.Body.Close()
	if len(out.Quotes) != 1 {
		t.Fatalf("body=%+v", out)
	}
	q := out.Quotes[0]
	if q.Price == nil || *q.Price != 512.88 || q.PreviousClose == nil || *q.PreviousClose != 507.18 || q.PreviousCloseDate != "" && q.PreviousCloseDate != "2026-12-17" || q.Change == nil || *q.Change < 5.69 || *q.Change > 5.71 || q.ChangePct == nil || *q.ChangePct < 1.12 || *q.ChangePct > 1.13 {
		price, prev, chg, pct := 0.0, 0.0, 0.0, 0.0
		if q.Price != nil {
			price = *q.Price
		}
		if q.PreviousClose != nil {
			prev = *q.PreviousClose
		}
		if q.Change != nil {
			chg = *q.Change
		}
		if q.ChangePct != nil {
			pct = *q.ChangePct
		}
		t.Fatalf("AMD price=%v prev=%v date=%q change=%v pct=%v", price, prev, q.PreviousCloseDate, chg, pct)
	}
}

func TestUnifiedPreviousCloseUsesUnifiedDailyAxis(t *testing.T) {
	now := time.Date(2026, 12, 19, 22, 15, 0, 0, kstZone)
	core := coreChartTestServer(t, func(w http.ResponseWriter, r *http.Request, body map[string]json.RawMessage) {
		key := keyFromBody(body)
		asOf := asOfFromBody(body)
		if isRetainedBody(body) {
			if key.Timeframe == "D" && key.Symbol == "000660" {
				price := 0.0
				switch key.Axis {
				case "UN":
					price = 1244000
				case "J":
					price = 1224000
				default:
					_ = json.NewEncoder(w).Encode(chartCacheResponse{Key: key, Source: "KIS", AsOf: asOf, Reason: "retained_traded_observations"})
					return
				}
				bar := f1Bar(time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC), price)
				bar.Settlement = time.Date(2026, 12, 18, 6, 0, 0, 0, kstZone).Unix()
				_ = json.NewEncoder(w).Encode(chartCacheResponse{Key: key, Source: "KIS", AsOf: asOf, Reason: "retained_traded_observations", Bars: []chartCacheBar{bar}})
				return
			}
			_ = json.NewEncoder(w).Encode(chartCacheResponse{Key: key, Source: "KIS", AsOf: asOf, Reason: "retained_traded_observations"})
			return
		}
		writeDailyBars(w, key, asOf, []chartCacheBar{})
	})
	defer core.Close()
	record := n14BRecord("kr", "000660", "unified", "2026-12-18", "2026-12-18T06:29:59Z", 1224000)
	deps := &Deps{
		RustEngine: core.URL, DataRoot: t.TempDir(),
		LastKnownQuotes:  n14BWriteRecords(t, record),
		RetainedHistory:  newRetainedHistoryReader(core.URL, []byte("synthetic-retained-secret-32-bytes")),
		projectionCloses: &projectionCloseCache{},
		OrderAuthority: &OrderAuthority{Now: func() time.Time { return now }, Calendar: closedFixesCalendar(map[string]string{
			"20261217": calendarRuleOpen, "20261218": calendarRuleOpen, "20261219": calendarRuleClosed,
		})},
	}
	app := fiber.New()
	RegisterMarketRedis(app.Group("/api/markets/realtime"), deps)
	resp, err := app.Test(httptest.NewRequest("GET", "/api/markets/realtime/prices?codes=000660&market=kr&venue=unified&include_stale=true&stored_only=true", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	var out struct{ Quotes []lastKnownPriceDTO }
	_ = json.NewDecoder(resp.Body).Decode(&out)
	resp.Body.Close()
	if len(out.Quotes) != 1 {
		t.Fatalf("body=%+v", out)
	}
	q := out.Quotes[0]
	if q.Price == nil || *q.Price != 1224000 || q.PreviousClose == nil || *q.PreviousClose != 1244000 || q.PreviousCloseDate != "2026-12-17" || q.Change == nil || *q.Change != -20000 || q.ChangePct == nil || *q.ChangePct < -1.61 || *q.ChangePct > -1.60 {
		price, prev, chg, pct := 0.0, 0.0, 0.0, 0.0
		if q.Price != nil {
			price = *q.Price
		}
		if q.PreviousClose != nil {
			prev = *q.PreviousClose
		}
		if q.Change != nil {
			chg = *q.Change
		}
		if q.ChangePct != nil {
			pct = *q.ChangePct
		}
		t.Fatalf("000660 price=%v prev=%v date=%q change=%v pct=%v", price, prev, q.PreviousCloseDate, chg, pct)
	}
}

func TestKRXRegularCardFillsPreviousCloseFromDailySummary(t *testing.T) {
	now := time.Date(2026, 12, 19, 22, 15, 0, 0, kstZone)
	core := coreChartTestServer(t, func(w http.ResponseWriter, r *http.Request, body map[string]json.RawMessage) {
		key := keyFromBody(body)
		asOf := asOfFromBody(body)
		if isRetainedBody(body) {
			_ = json.NewEncoder(w).Encode(chartCacheResponse{Key: key, Source: "KIS", AsOf: asOf, Reason: "retained_traded_observations"})
			return
		}
		if key.Timeframe == "30m" && r.Header.Get("X-MTD-Window-Purpose") == "regular-close" {
			bar := f1Bar(time.Date(2026, 12, 18, 15, 30, 0, 0, kstZone), 200000)
			_ = json.NewEncoder(w).Encode(chartCacheResponse{Key: key, Source: "KIS", AsOf: asOf, Health: "healthy", Verified: true, Bars: []chartCacheBar{bar}})
			return
		}
		if key.Timeframe == "D" && key.Symbol == "000250" {
			prev := f1Bar(time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC), 195000)
			prev.Settlement = time.Date(2026, 12, 18, 6, 0, 0, 0, kstZone).Unix()
			cur := f1Bar(time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC), 201000)
			cur.Settlement = time.Date(2026, 12, 19, 6, 0, 0, 0, kstZone).Unix()
			writeDailyBars(w, key, asOf, []chartCacheBar{prev, cur})
			return
		}
		writeDailyBars(w, key, asOf, []chartCacheBar{})
	})
	defer core.Close()
	deps := &Deps{
		RustEngine: core.URL, DataRoot: t.TempDir(),
		LastKnownQuotes:  n14BWriteRecords(t),
		RetainedHistory:  newRetainedHistoryReader(core.URL, []byte("synthetic-retained-secret-32-bytes")),
		projectionCloses: &projectionCloseCache{},
		OrderAuthority: &OrderAuthority{Now: func() time.Time { return now }, Calendar: closedFixesCalendar(map[string]string{
			"20261217": calendarRuleOpen, "20261218": calendarRuleOpen, "20261219": calendarRuleClosed,
		})},
	}
	app := fiber.New()
	RegisterMarketRedis(app.Group("/api/markets/realtime"), deps)
	resp, err := app.Test(httptest.NewRequest("GET", "/api/markets/realtime/prices?codes=000250&market=kr&venue=krx&include_stale=true", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	var out struct{ Quotes []lastKnownPriceDTO }
	_ = json.NewDecoder(resp.Body).Decode(&out)
	resp.Body.Close()
	if len(out.Quotes) != 1 {
		t.Fatalf("body=%+v", out)
	}
	q := out.Quotes[0]
	if q.Price == nil || *q.Price != 200000 || q.Source != "daily_close" || q.PreviousClose == nil || *q.PreviousClose != 195000 || q.PreviousCloseDate != "2026-12-17" || q.Change == nil || *q.Change != 5000 || q.ChangePct == nil {
		t.Fatalf("000250 quote=%+v", q)
	}
}

func TestStaleUSOrderbookIsRejectedByTradingDate(t *testing.T) {
	now := time.Date(2026, 12, 19, 22, 15, 0, 0, kstZone)
	record := func(symbol, date string) marketdata.LastKnownRecord {
		return marketdata.LastKnownRecord{
			SchemaVersion: marketdata.LastKnownSchema, AssetKind: "equity", Market: "us",
			Symbol: symbol, QuoteAxis: "regular", RecordKind: "orderbook", OriginalMarket: "us",
			PriceDate: date, QuotedAt: strp("2026-12-18T20:59:59Z"), ObservedAt: date + "T20:59:59Z", DurableAt: date + "T21:00:00Z",
			Payload: map[string]string{
				"shcode": symbol, "kind": "orderbook", "market": "us", "session_code": "regular",
				"ask_prices": "[355.38]", "ask_volumes": "[3]", "bid_prices": "[355.32]", "bid_volumes": "[2]",
			},
		}
	}
	deps := &Deps{
		LastKnownQuotes: n14BWriteRecords(t, record("AAPL", "2026-11-12"), record("MSFT", "2026-12-18")),
		OrderAuthority: &OrderAuthority{Now: func() time.Time { return now }, Calendar: closedFixesCalendar(map[string]string{
			"20261217": calendarRuleOpen, "20261218": calendarRuleOpen, "20261219": calendarRuleClosed,
		})},
	}
	stale := selectLastKnownBook(deps, "us", "regular", "AAPL", marketdata.Orderbook{})
	if stale.Present || stale.StaleReason != "last_known_stale_orderbook" {
		t.Fatalf("stale=%+v", stale)
	}
	fresh := selectLastKnownBook(deps, "us", "regular", "MSFT", marketdata.Orderbook{})
	if !fresh.Present || fresh.PriceDate != "2026-12-18" {
		t.Fatalf("fresh=%+v", fresh)
	}
}

func TestHolidayTodayMinuteRejectsOutsideAndMixedDates(t *testing.T) {
	now := time.Date(2026, 12, 19, 22, 15, 0, 0, kstZone)
	bar := func(at time.Time) chartCacheBar {
		return f1Bar(at, 70500)
	}
	for _, tc := range []struct {
		name string
		bars []chartCacheBar
	}{
		{"outside", []chartCacheBar{bar(time.Date(2026, 12, 10, 9, 0, 0, 0, kstZone))}},
		{"mixed", []chartCacheBar{bar(time.Date(2026, 12, 18, 9, 0, 0, 0, kstZone)), bar(time.Date(2026, 12, 19, 9, 0, 0, 0, kstZone))}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			core := coreChartTestServer(t, func(w http.ResponseWriter, r *http.Request, body map[string]json.RawMessage) {
				calls.Add(1)
				key := keyFromBody(body)
				_ = json.NewEncoder(w).Encode(chartCacheResponse{Key: key, Source: "KIS", AsOf: asOfFromBody(body), Health: "healthy", Verified: true, Bars: tc.bars})
			})
			defer core.Close()
			deps := &Deps{
				RustEngine: core.URL,
				OrderAuthority: &OrderAuthority{Now: func() time.Time { return now }, Calendar: closedFixesCalendar(map[string]string{
					"20261218": calendarRuleOpen, "20261219": calendarRuleClosed,
				})},
			}
			app := fiber.New()
			RegisterMarketRedis(app.Group("/api/markets/realtime"), deps)
			resp, err := app.Test(httptest.NewRequest("GET", "/api/markets/realtime/minute-candles/000250?market=UN&period=3m&window=today", nil), testWaitLimitMS(t))
			if err != nil {
				t.Fatal(err)
			}
			var out map[string]any
			_ = json.NewDecoder(resp.Body).Decode(&out)
			resp.Body.Close()
			if resp.StatusCode != http.StatusBadGateway || calls.Load() != 2 || len(asArray(out["candles"])) != 0 {
				t.Fatalf("status=%d calls=%d body=%+v", resp.StatusCode, calls.Load(), out)
			}
		})
	}
}

func TestUnifiedPreviousCloseIgnoresKRXRetainedAndQueriesOwnDaily(t *testing.T) {
	now := time.Date(2026, 12, 19, 22, 15, 0, 0, kstZone)
	var unQueries atomic.Int32
	core := coreChartTestServer(t, func(w http.ResponseWriter, r *http.Request, body map[string]json.RawMessage) {
		key := keyFromBody(body)
		asOf := asOfFromBody(body)
		if isRetainedBody(body) {
			if key.Timeframe == "D" && key.Symbol == "000660" && key.Axis == "J" {
				bar := f1Bar(time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC), 1224000)
				bar.Settlement = time.Date(2026, 12, 18, 6, 0, 0, 0, kstZone).Unix()
				_ = json.NewEncoder(w).Encode(chartCacheResponse{Key: key, Source: "KIS", AsOf: asOf, Reason: "retained_traded_observations", Bars: []chartCacheBar{bar}})
				return
			}
			_ = json.NewEncoder(w).Encode(chartCacheResponse{Key: key, Source: "KIS", AsOf: asOf, Reason: "retained_traded_observations"})
			return
		}
		if key.Timeframe == "D" && key.Symbol == "000660" && key.Axis == "UN" && key.Adjusted {
			unQueries.Add(1)
			prev := f1Bar(time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC), 1244000)
			prev.Settlement = time.Date(2026, 12, 18, 6, 0, 0, 0, kstZone).Unix()
			writeDailyBars(w, key, asOf, []chartCacheBar{prev})
			return
		}
		writeDailyBars(w, key, asOf, []chartCacheBar{})
	})
	defer core.Close()
	record := n14BRecord("kr", "000660", "unified", "2026-12-18", "2026-12-18T06:29:59Z", 1224000)
	deps := &Deps{
		RustEngine: core.URL, DataRoot: t.TempDir(),
		LastKnownQuotes:  n14BWriteRecords(t, record),
		RetainedHistory:  newRetainedHistoryReader(core.URL, []byte("synthetic-retained-secret-32-bytes")),
		projectionCloses: &projectionCloseCache{},
		OrderAuthority: &OrderAuthority{Now: func() time.Time { return now }, Calendar: closedFixesCalendar(map[string]string{
			"20261217": calendarRuleOpen, "20261218": calendarRuleOpen, "20261219": calendarRuleClosed,
		})},
	}
	app := fiber.New()
	RegisterMarketRedis(app.Group("/api/markets/realtime"), deps)
	resp, err := app.Test(httptest.NewRequest("GET", "/api/markets/realtime/prices?codes=000660&market=kr&venue=unified&include_stale=true", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	var out struct{ Quotes []lastKnownPriceDTO }
	_ = json.NewDecoder(resp.Body).Decode(&out)
	resp.Body.Close()
	if len(out.Quotes) != 1 || unQueries.Load() == 0 {
		t.Fatalf("queries=%d body=%+v", unQueries.Load(), out)
	}
	q := out.Quotes[0]
	if q.Price == nil || *q.Price != 1224000 || q.PreviousClose == nil || *q.PreviousClose != 1244000 || q.PreviousCloseDate != "2026-12-17" || q.Change == nil || *q.Change != -20000 {
		t.Fatalf("000660 quote=%+v", q)
	}
}

func TestStaleUSRedisOrderbookRejectedAndFreshRecordAdopted(t *testing.T) {
	now := time.Date(2026, 12, 19, 22, 15, 0, 0, kstZone)
	deps := &Deps{OrderAuthority: &OrderAuthority{Now: func() time.Time { return now }, Calendar: closedFixesCalendar(map[string]string{
		"20261217": calendarRuleOpen, "20261218": calendarRuleOpen, "20261219": calendarRuleClosed,
	})}}
	live := marketdata.Orderbook{
		Code: "AAPL", Market: "us", Axis: "regular", SessionCode: "regular", Present: true,
		AskPrices: []float64{355.38}, AskVolumes: []int64{3}, BidPrices: []float64{355.32}, BidVolumes: []int64{2},
		Date: "20261112", Hotime: "100000", TZ: "America/New_York", RecvTs: now.Add(-time.Hour).UnixMilli(),
	}
	stale := selectLastKnownBook(deps, "us", "regular", "AAPL", live)
	if stale.Present || stale.StaleReason != "last_known_stale_orderbook" {
		t.Fatalf("stale live=%+v", stale)
	}
	freshRecord := marketdata.LastKnownRecord{
		SchemaVersion: marketdata.LastKnownSchema, AssetKind: "equity", Market: "us",
		Symbol: "AAPL", QuoteAxis: "regular", RecordKind: "orderbook", OriginalMarket: "us",
		PriceDate: "2026-12-18", QuotedAt: strp("2026-12-18T20:59:59Z"), ObservedAt: "2026-12-18T20:59:59Z", DurableAt: "2026-12-18T21:00:00Z",
		Payload: map[string]string{
			"shcode": "AAPL", "kind": "orderbook", "market": "us", "session_code": "regular",
			"ask_prices": "[355.38]", "ask_volumes": "[3]", "bid_prices": "[355.32]", "bid_volumes": "[2]",
		},
	}
	deps.LastKnownQuotes = n14BWriteRecords(t, freshRecord)
	fresh := selectLastKnownBook(deps, "us", "regular", "AAPL", live)
	if !fresh.Present || fresh.PriceDate != "2026-12-18" || fresh.Source != "feed_snapshot" || fresh.StaleReason != "last_known_snapshot" {
		t.Fatalf("fresh record after stale live=%+v", fresh)
	}
}

func TestCachedDailyCloseCarriesPreviousCloseDate(t *testing.T) {
	now := time.Date(2026, 12, 19, 22, 15, 0, 0, kstZone)
	core := coreChartTestServer(t, func(w http.ResponseWriter, r *http.Request, body map[string]json.RawMessage) {
		key := keyFromBody(body)
		asOf := asOfFromBody(body)
		if isRetainedBody(body) {
			_ = json.NewEncoder(w).Encode(chartCacheResponse{Key: key, Source: "LS", AsOf: asOf, Reason: "retained_traded_observations"})
			return
		}
		if key.Symbol == "WMT" && key.Timeframe == "D" && key.Axis == "NAS" {
			prev := f1Bar(time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC), 120)
			cur := f1Bar(time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC), 121.78)
			writeDailyBars(w, key, asOf, []chartCacheBar{prev, cur})
			return
		}
		writeDailyBars(w, key, asOf, []chartCacheBar{})
	})
	defer core.Close()
	root := writeUSMaster(t, []map[string]any{{"symbol": "WMT", "exchange": "NAS"}})
	deps := &Deps{
		RustEngine: core.URL, DataRoot: root,
		projectionCloses: &projectionCloseCache{},
		OrderAuthority: &OrderAuthority{Now: func() time.Time { return now }, Calendar: closedFixesCalendar(map[string]string{
			"20261217": calendarRuleOpen, "20261218": calendarRuleOpen, "20261219": calendarRuleClosed,
		})},
	}
	quote, ok, reason := cachedLastKnownDailyCloseDTO(context.Background(), deps, deps.projectionCloses, "us", "regular", "WMT", "NAS", "", now)
	if !ok || reason != "" || quote.Price == nil || *quote.Price != 121.78 || quote.PreviousClose == nil || *quote.PreviousClose != 120 || quote.PreviousCloseDate != "2026-12-17" || quote.Change == nil || *quote.Change < 1.779 || *quote.Change > 1.781 || !quote.previousBasisResolved {
		t.Fatalf("cached close=%+v ok=%t reason=%q", quote, ok, reason)
	}
	again, ok, reason := cachedLastKnownDailyCloseDTO(context.Background(), deps, deps.projectionCloses, "us", "regular", "WMT", "NAS", "", now.Add(time.Second))
	if !ok || reason != "" || again.PreviousClose == nil || *again.PreviousClose != 120 || again.PreviousCloseDate != "2026-12-17" {
		t.Fatalf("cached close reuse=%+v ok=%t reason=%q", again, ok, reason)
	}
}

func TestKRXRegularCloseDatePreventsBrokerBasisOverride(t *testing.T) {
	now := time.Date(2026, 12, 19, 22, 15, 0, 0, kstZone)
	core := coreChartTestServer(t, func(w http.ResponseWriter, r *http.Request, body map[string]json.RawMessage) {
		key := keyFromBody(body)
		asOf := asOfFromBody(body)
		if key.Timeframe == "30m" && r.Header.Get("X-MTD-Window-Purpose") == "regular-close" {
			_ = json.NewEncoder(w).Encode(chartCacheResponse{Key: key, Source: "KIS", AsOf: asOf, Health: "healthy", Verified: true, Bars: []chartCacheBar{f1Bar(time.Date(2026, 12, 18, 15, 30, 0, 0, kstZone), 200000)}})
			return
		}
		if key.Timeframe == "D" && key.Axis == "J" && key.Adjusted {
			prev := f1Bar(time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC), 195000)
			prev.Settlement = time.Date(2026, 12, 18, 6, 0, 0, 0, kstZone).Unix()
			cur := f1Bar(time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC), 201000)
			cur.Settlement = time.Date(2026, 12, 19, 6, 0, 0, 0, kstZone).Unix()
			writeDailyBars(w, key, asOf, []chartCacheBar{prev, cur})
			return
		}
		writeDailyBars(w, key, asOf, []chartCacheBar{})
	})
	defer core.Close()
	deps := &Deps{
		RustEngine: core.URL, DataRoot: t.TempDir(),
		LastKnownQuotes:  n14BWriteRecords(t),
		projectionCloses: &projectionCloseCache{},
		OrderAuthority: &OrderAuthority{Now: func() time.Time { return now }, Calendar: closedFixesCalendar(map[string]string{
			"20261217": calendarRuleOpen, "20261218": calendarRuleOpen, "20261219": calendarRuleClosed,
		})},
	}
	record := n14BRecord("kr", "000250", "unified", "2026-12-18", "2026-12-18T06:29:59Z", 100)
	record.Payload["change"], record.Payload["change_pct"] = "10", "11.11"
	records := map[string]marketdata.LastKnownRecord{"unified": record}
	q := selectLastKnownPriceFromRecords(context.Background(), deps, "kr", "krx", "000250", marketdata.Quote{}, now, records, nil, true)
	if q.Price == nil || *q.Price != 200000 || q.Source != "daily_close" || q.PreviousClose == nil || *q.PreviousClose != 195000 || q.PreviousCloseDate != "2026-12-17" || q.Change == nil || *q.Change != 5000 {
		t.Fatalf("krx close=%+v", q)
	}
}

func strp(value string) *string { return &value }
