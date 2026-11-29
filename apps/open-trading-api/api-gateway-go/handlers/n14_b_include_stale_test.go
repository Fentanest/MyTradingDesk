package handlers

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/ussession"
)

func n14BRequest(t *testing.T, deps *Deps, path string) map[string]any {
	t.Helper()
	app := fiber.New()
	RegisterMarketRedis(app.Group("/api/markets/realtime"), deps)
	response, err := app.Test(httptest.NewRequest(http.MethodGet, path, nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var body map[string]any
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status=%d body=%v", response.StatusCode, body)
	}
	return body
}

func n14BQuote(t *testing.T, body map[string]any) map[string]any {
	t.Helper()
	quotes, ok := body["quotes"].([]any)
	if !ok || len(quotes) != 1 {
		t.Fatalf("quotes=%#v", body["quotes"])
	}
	quote, ok := quotes[0].(map[string]any)
	if !ok {
		t.Fatalf("quote=%#v", quotes[0])
	}
	return quote
}

func n14BWriteRecords(t *testing.T, records ...marketdata.LastKnownRecord) *marketdata.LastKnownReader {
	t.Helper()
	root := t.TempDir()
	var lines []byte
	for _, record := range records {
		raw, err := json.Marshal(record)
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, raw...)
		lines = append(lines, '\n')
	}
	if err := os.WriteFile(filepath.Join(root, "journal.jsonl"), lines, 0o640); err != nil {
		t.Fatal(err)
	}
	return marketdata.NewLastKnownReader(root)
}

func n14BRecord(market, symbol, axis, date, quoted string, price float64) marketdata.LastKnownRecord {
	return marketdata.LastKnownRecord{
		SchemaVersion: marketdata.LastKnownSchema, AssetKind: "equity", Market: market,
		Symbol: symbol, QuoteAxis: axis, RecordKind: "trade", OriginalMarket: market,
		PriceDate: date, QuotedAt: &quoted, ObservedAt: quoted, DurableAt: quoted,
		Payload: map[string]string{
			"shcode": symbol,
			"kind":   "trade",
			"price":  strconv.FormatFloat(price, 'f', -1, 64),
		},
	}
}

func TestN14BIncludeStaleKeepsActualAxisAndColdComplete(t *testing.T) {
	root := t.TempDir()
	record := marketdata.LastKnownRecord{SchemaVersion: marketdata.LastKnownSchema, AssetKind: "equity", Market: "kr", Symbol: "005930", QuoteAxis: "nxt", RecordKind: "trade", OriginalMarket: "kospi", PriceDate: "2026-09-19", ObservedAt: "2026-09-19T01:00:00Z", DurableAt: "2026-09-19T01:00:01Z", Payload: map[string]string{"shcode": "005930", "kind": "trade", "price": "81200"}}
	raw, _ := json.Marshal(record)
	if err := os.WriteFile(filepath.Join(root, "journal.jsonl"), append(raw, '\n'), 0o640); err != nil {
		t.Fatal(err)
	}
	app := fiber.New()
	RegisterMarketRedis(app.Group("/api/markets/realtime"), &Deps{LastKnownQuotes: marketdata.NewLastKnownReader(root)})
	response, err := app.Test(httptest.NewRequest("GET", "/api/markets/realtime/prices?codes=005930,000660&market=kr&venue=nxt&include_stale=true", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(response.Body)
	response.Body.Close()
	text := string(body)
	if response.StatusCode != 200 || !strings.Contains(text, `"kind":"snapshot"`) || !strings.Contains(text, `"price":81200`) || !strings.Contains(text, `"symbol":"000660"`) || !strings.Contains(text, `"price":null`) {
		t.Fatalf("status=%d body=%s", response.StatusCode, text)
	}
	wrong, _ := app.Test(httptest.NewRequest("GET", "/api/markets/realtime/prices?codes=005930&market=kr&venue=krx&include_stale=true", nil), testWaitLimitMS(t))
	wrongBody, _ := io.ReadAll(wrong.Body)
	wrong.Body.Close()
	var actual struct {
		Quotes []lastKnownPriceDTO `json:"quotes"`
	}
	if err := json.Unmarshal(wrongBody, &actual); err != nil || len(actual.Quotes) != 1 {
		t.Fatalf("invalid display reply: %s", wrongBody)
	}
	if got := actual.Quotes[0]; got.Price == nil || *got.Price != 81200 || got.QuoteAxis != "nxt" || !got.DisplayOnly {
		t.Fatalf("last display must preserve its actual axis: %+v", got)
	}
}

func TestN14BAbsentOptionPreservesLegacyUnavailableBranch(t *testing.T) {
	app := fiber.New()
	RegisterMarketRedis(app.Group("/api/markets/realtime"), &Deps{})
	response, err := app.Test(httptest.NewRequest("GET", "/api/markets/realtime/prices?codes=005930&market=NX", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != 503 || !strings.Contains(string(body), "조회 실패") {
		t.Fatalf("legacy status=%d body=%s", response.StatusCode, body)
	}
	falseResponse, _ := app.Test(httptest.NewRequest("GET", "/api/markets/realtime/prices?codes=005930&market=NX&include_stale=false", nil), testWaitLimitMS(t))
	falseBody, _ := io.ReadAll(falseResponse.Body)
	falseResponse.Body.Close()
	if falseResponse.StatusCode != response.StatusCode || string(falseBody) != string(body) {
		t.Fatalf("include_stale=false changed legacy response: %d %s", falseResponse.StatusCode, falseBody)
	}
	invalid, _ := app.Test(httptest.NewRequest("GET", "/api/markets/realtime/prices?codes=005930&market=NX&include_stale=maybe", nil), testWaitLimitMS(t))
	invalid.Body.Close()
	if invalid.StatusCode != 400 {
		t.Fatalf("invalid include_stale status=%d", invalid.StatusCode)
	}
}

func TestN14BSnapshotAndLiveMergeIsOrderIndependentAndIgnoresObservedAt(t *testing.T) {
	early, late := "2026-09-19T01:00:00Z", "2026-09-19T01:01:00Z"
	observed := "2026-09-19T09:00:00Z"
	snapshot := lastKnownPriceDTO{Kind: "snapshot", Market: "kr", Symbol: "005930", QuoteAxis: "krx", PriceDate: "2026-09-19", QuotedAt: &late, ObservedAt: &observed}
	live := lastKnownPriceDTO{Kind: "live_tick", Market: "kr", Symbol: "005930", QuoteAxis: "krx", PriceDate: "2026-09-19", QuotedAt: &early}
	if lastKnownDTOAfter(live, snapshot) {
		t.Fatal("older SSE frame replaced newer snapshot")
	}
	if !lastKnownDTOAfter(snapshot, live) {
		t.Fatal("newer snapshot did not replace older SSE frame")
	}
	live.QuotedAt = &late
	if !lastKnownDTOAfter(live, snapshot) {
		t.Fatal("equal-time live tick did not win")
	}
	dateOnly := snapshot
	dateOnly.QuotedAt = nil
	dateOnly.ObservedAt = &observed
	if lastKnownDTOAfter(dateOnly, live) {
		t.Fatal("restore/observed time advanced a date-only snapshot")
	}
}

func TestN14BClosedDomesticAxesPreferTheirConfirmedDailyClose(t *testing.T) {
	prices := map[string]float64{"krx": 71_100, "nxt": 71_200, "unified": 71_300}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Key  chartCacheKey `json:"key"`
			AsOf string        `json:"as_of"`
		}
		_ = json.NewDecoder(r.Body).Decode(&input)
		venue := map[string]string{"J": "krx", "NX": "nxt", "UN": "unified"}[input.Key.Axis]
		price, ok := prices[venue]
		if r.Method != http.MethodPost || r.URL.Path != "/api/history-cache" || !ok || (input.Key.Timeframe != "D" && !(input.Key.Axis == "J" && input.Key.Timeframe == "30m")) {
			t.Errorf("unexpected core request %s %+v", r.URL.RequestURI(), input)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		day, _ := time.Parse("2006-01-02", "2026-09-18")
		bar := chartCacheBar{State: "Closed", Settlement: day.Unix()}
		bar.Candle.Ts, bar.Candle.Close, bar.Candle.Volume = day.Unix(), price, 1
		if input.Key.Timeframe == "30m" {
			closeAt := time.Date(2026, 9, 18, 15, 30, 0, 0, kstZone).Unix()
			bar = p3cBar(closeAt, 100, "Closed")
			bar.Candle.Open, bar.Candle.High, bar.Candle.Low, bar.Candle.Close = price, price, price, price
		}
		_ = json.NewEncoder(w).Encode(chartCacheResponse{Key: input.Key, Source: "KIS", AsOf: input.AsOf, Health: "healthy", Verified: true, Bars: []chartCacheBar{bar}})
	}))
	defer server.Close()
	now := time.Date(2026, 9, 18, 20, 30, 0, 0, kstZone)
	deps := &Deps{RustEngine: server.URL, OrderAuthority: &OrderAuthority{
		Calendar: n6Calendar{state: map[string]string{"krx": "KnownOpen", "nxt": "KnownOpen"}},
		Now:      func() time.Time { return now },
	}}
	for _, tc := range []struct{ market, venue string }{{"J", "krx"}, {"NX", "nxt"}, {"UN", "unified"}} {
		quote := n14BQuote(t, n14BRequest(t, deps, "/api/markets/realtime/prices?codes=005930&market=kr&venue="+tc.venue+"&include_stale=true"))
		if tc.venue == "krx" {
			if quote["price"] != nil || quote["source"] != "unavailable" || quote["daily_close_reason"] != "regular_close_unavailable" {
				t.Fatalf("untimed KRX daily row promoted to the regular close: %#v", quote)
			}
			continue
		}
		if quote["kind"] != "snapshot" || quote["source"] != "daily_close" || quote["quote_axis"] != tc.venue || quote["price_date"] != "2026-09-18" || quote["quoted_at"] != nil || quote["price"] != prices[tc.venue] {
			t.Fatalf("%s daily close mismatch: %#v", tc.market, quote)
		}
	}
}

func TestN14BUnconfirmedDailyCloseFallsBackToFeedLastKnown(t *testing.T) {
	server := n14ICandleServer(t, []storeCandleRow{{Date: "2026-09-17", Close: 70500}})
	defer server.Close()
	quoted := "2026-09-18T06:29:59Z"
	now := time.Date(2026, 9, 18, 15, 31, 0, 0, kstZone)
	deps := &Deps{
		RustEngine:      server.URL,
		LastKnownQuotes: n14BWriteRecords(t, n14BRecord("kr", "005930", "krx", "2026-09-18", quoted, 70_900)),
		OrderAuthority:  &OrderAuthority{Calendar: n6Calendar{state: map[string]string{"krx": "KnownOpen", "nxt": "KnownOpen"}}, Now: func() time.Time { return now }},
	}
	quote := n14BQuote(t, n14BRequest(t, deps, "/api/markets/realtime/prices?codes=005930&market=kr&venue=krx&include_stale=true"))
	if quote["source"] != "feed_snapshot" || quote["price"] != float64(70_900) || quote["quoted_at"] != quoted {
		t.Fatalf("unconfirmed close did not fall back to feed: %#v", quote)
	}
}

func TestN14BDisplayHistoryProbeKeepsFeedValue(t *testing.T) {
	var coreHits atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		coreHits.Add(1)
		_, _ = w.Write([]byte(`{"candles":[]}`))
	}))
	defer server.Close()
	quoted := "2026-09-18T01:00:00Z"
	now := time.Date(2026, 9, 18, 10, 0, 0, 0, kstZone)
	deps := &Deps{
		RustEngine:      server.URL,
		LastKnownQuotes: n14BWriteRecords(t, n14BRecord("kr", "005930", "krx", "2026-09-18", quoted, 70_500)),
		OrderAuthority:  &OrderAuthority{Calendar: n6Calendar{state: map[string]string{"krx": "KnownOpen", "nxt": "KnownOpen"}}, Now: func() time.Time { return now }},
	}
	quote := n14BQuote(t, n14BRequest(t, deps, "/api/markets/realtime/prices?codes=005930&market=kr&venue=krx&include_stale=true"))
	if coreHits.Load() != 1 || quote["source"] != "feed_snapshot" || quote["price"] != float64(70_500) {
		t.Fatalf("common display probe changed the retained value: hits=%d quote=%#v", coreHits.Load(), quote)
	}
}

func TestUSLastQuoteDisplayKeepsActualAxisAcrossRequests(t *testing.T) {
	// Distinct actual sessions need clocks inside their own documented windows.
	records := []marketdata.LastKnownRecord{
		n14BRecord("us", "AAPL", "daytime", "2026-09-18", "2026-09-18T07:59:59Z", 248),
		n14BRecord("us", "AAPL", "premarket", "2026-09-18", "2026-09-18T13:29:59Z", 249),
		n14BRecord("us", "AAPL", "after", "2026-09-18", "2026-09-18T21:00:00Z", 250),
	}
	now := time.Date(2026, 9, 18, 17, 0, 0, 0, ussession.Location())
	deps := &Deps{
		LastKnownQuotes: n14BWriteRecords(t, records...),
		OrderAuthority:  &OrderAuthority{Calendar: n6Calendar{state: map[string]string{"regular": "KnownOpen"}}, Now: func() time.Time { return now }},
	}
	for _, session := range []string{"daytime", "premarket", "after"} {
		quote := n14BQuote(t, n14BRequest(t, deps, "/api/markets/realtime/prices?codes=AAPL&market=us&session="+session+"&include_stale=true"))
		price := map[string]float64{"daytime": 248, "premarket": 249, "after": 250}[session]
		if quote["source"] != "feed_snapshot" || quote["quote_axis"] != session || quote["price"] != price || quote["display_only"] != true {
			t.Fatalf("last observation lost its actual axis in %s: %#v", session, quote)
		}
	}
}

func TestN14BClosedUSRegularAxisUsesConfirmedDailyClose(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var input struct {
			Key  chartCacheKey `json:"key"`
			AsOf string        `json:"as_of"`
		}
		_ = json.NewDecoder(r.Body).Decode(&input)
		if r.Method != http.MethodPost || r.URL.Path != "/api/history-cache" || input.Key != (chartCacheKey{"us", "NAS", "AAPL", "D", true, "regular"}) {
			t.Errorf("unexpected core request %s %+v", r.URL.RequestURI(), input)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		day, _ := time.Parse("2006-01-02", "2026-09-18")
		bar := chartCacheBar{State: "Closed", Settlement: day.Unix()}
		bar.Candle.Ts, bar.Candle.Close, bar.Candle.Volume = day.Unix(), 251, 1
		previous := bar
		previous.Candle.Ts -= 86400
		previous.Settlement -= 86400
		previous.Candle.Close = 250
		unsettled := previous
		unsettled.State = "Open"
		unsettled.Candle.Close = 999
		_ = json.NewEncoder(w).Encode(chartCacheResponse{Key: input.Key, Source: "LS", AsOf: input.AsOf, Health: "healthy", Verified: true, Bars: []chartCacheBar{previous, unsettled, bar}})
	}))
	defer server.Close()
	now := time.Date(2026, 9, 18, 17, 0, 0, 0, ussession.Location())
	deps := &Deps{
		RustEngine: server.URL,
		DataRoot:   writeUSMaster(t, []map[string]any{{"symbol": "AAPL", "exchange": "NAS"}}),
		OrderAuthority: &OrderAuthority{
			Calendar: n6Calendar{state: map[string]string{"regular": "KnownOpen"}},
			Now:      func() time.Time { return now },
		},
	}
	quote := n14BQuote(t, n14BRequest(t, deps, "/api/markets/realtime/prices?codes=AAPL&market=us&session=after&include_stale=true"))
	if quote["source"] != "daily_close" || quote["quote_axis"] != "regular" || quote["price_date"] != "2026-09-18" || quote["price"] != float64(251) {
		t.Fatalf("US regular daily close mismatch: %#v", quote)
	}
	if quote["change"] != float64(1) || quote["change_pct"] != float64(0.4) {
		t.Fatalf("D4 must compare only confirmed regular closes: %#v", quote)
	}
	if calls.Load() != 1 {
		t.Fatalf("daily close and change must share one history response: calls=%d", calls.Load())
	}
}

func TestW6LastObservationUsesCommonTimedOrdering(t *testing.T) {
	now := time.Date(2026, 10, 20, 23, 0, 0, 0, kstZone)
	actual := "2026-10-20T01:00:00Z"
	var officialTime *string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Key  chartCacheKey
			AsOf string `json:"as_of"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		if in.Key.Timeframe != "D" {
			t.Error("bootstrap requested minute evidence")
		}
		bar := f1Bar(time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC), 100)
		bar.QuotedAt = officialTime
		_ = json.NewEncoder(w).Encode(chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: "KIS", Health: "healthy", Verified: true, Bars: []chartCacheBar{bar}})
	}))
	defer server.Close()
	deps := &Deps{RustEngine: server.URL, OrderAuthority: &OrderAuthority{Calendar: n6Calendar{state: map[string]string{"krx": "KnownClosed", "nxt": "KnownClosed"}}}}
	live := marketdata.Quote{Code: "005930", Market: "kospi", FeedMode: "krx", Present: true, Price: 120, Date: "20261020", TZ: "Asia/Seoul", TradeTime: "150000", RecvTs: now.UnixMilli()}
	record := n14BRecord("kr", "005930", "krx", "2026-10-20", "2026-10-20T06:30:00Z", 121)
	record.ObservedAt, record.DurableAt = now.UTC().Format(time.RFC3339), now.UTC().Format(time.RFC3339)
	deps.LastKnownQuotes = n14BWriteRecords(t, record)
	for _, at := range []*string{nil, &actual} {
		officialTime = at
		got := selectLastKnownPrice(context.Background(), deps, "kr", "krx", "005930", live, now)
		if got.Price == nil || *got.Price != 121 || got.Source != "feed_snapshot" || got.PriceDate != "2026-10-20" || got.Change != nil || got.ChangePct != nil || got.PreviousClose != nil {
			t.Fatal("older/date-only daily close displaced a timed observation", got)
		}
	}
	now = now.Add(24 * time.Hour)
	live.Date = "20261021"
	live.RecvTs = now.UnixMilli()
	deps.LastKnownQuotes = n14BWriteRecords(t, n14BRecord("kr", "005930", "krx", "2026-10-21", "2026-10-21T06:30:00Z", 121))
	got := selectLastKnownPrice(context.Background(), deps, "kr", "krx", "005930", live, now)
	if got.Price == nil || *got.Price != 121 || got.Source != "feed_snapshot" || got.PriceDate != "2026-10-21" {
		t.Fatal("older D replaced the newer trade date", got)
	}
	if _, ok, reason := lastKnownDailyCloseDTOContext(context.Background(), deps, "kr", "krx", "005930", "", "2026-10-21", now); ok || reason != "required_daily_close_unavailable" {
		t.Fatal("required date was relaxed", ok, reason)
	}
	// The shared comparator retains its timed-first policy for excluded consumers.
	late := lastKnownPriceDTO{Source: "feed_snapshot", PriceDate: "2026-10-20", QuotedAt: &actual}
	early := "2026-10-20T00:00:00Z"
	d := lastKnownPriceDTO{Source: "daily_close", PriceDate: "2026-10-20", QuotedAt: &early}
	if !lastKnownDTOAfter(late, d) || bootstrapDailyCloseAfter(late, d) {
		t.Fatal("bootstrap policy leaked to the common comparator")
	}
}
