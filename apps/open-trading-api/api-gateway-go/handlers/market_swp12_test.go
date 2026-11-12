package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
)

func TestSWP12PriceAfterCloseAndColdNextDay(t *testing.T) {
	quoted := "2026-10-20T10:59:00Z"
	record := n14BRecord("kr", "009150", "krx", "2026-10-20", quoted, 1125000)
	record.Payload["change"], record.Payload["change_pct"] = "-45000", "-3.85"
	deps := &Deps{LastKnownQuotes: n14BWriteRecords(t, record)}
	live := marketdata.Quote{Code: "009150", Market: "kospi", FeedMode: "krx", Price: 1125000, Present: true,
		Date: "20261020", TradeTime: "195900", TZ: "Asia/Seoul", RecvTs: time.Date(2026, 10, 20, 19, 59, 0, 0, kstZone).UnixMilli()}
	for _, hour := range []int{23, 25} {
		now := time.Date(2026, 10, 20, hour, 0, 0, 0, kstZone)
		got := selectLastKnownPrice(context.Background(), deps, "kr", "krx", "009150", live, now)
		if got.Price == nil || *got.Price != 1125000 || got.Kind != "snapshot" || !got.DisplayOnly || got.PriceDate != "2026-10-20" || got.QuotedAt == nil || *got.QuotedAt != quoted {
			t.Fatalf("hour=%d value=%+v", hour, got)
		}
		live = marketdata.Quote{} // new connection after the volatile snapshot is gone
	}
	now := time.Date(2026, 10, 20, 19, 59, 0, 0, kstZone)
	fresh := marketdata.ParseSnapshot("009150", map[string]string{"market": "kospi", "feed_mode": "krx", "price": "1125000", "date": "20261020", "trade_time": "195900", "tz": "Asia/Seoul"})
	fresh.RecvTs = now.UnixMilli()
	got := selectLastKnownPrice(context.Background(), &Deps{}, "kr", "krx", "009150", fresh, now)
	if got.Kind != "live_tick" || got.Price == nil {
		t.Fatal(got)
	}
	// If the requested axis has no record, retain the actual fallback axis; reject other symbols.
	got = selectLastKnownPrice(context.Background(), deps, "kr", "nxt", "009150", fresh, now)
	if got.Price == nil || *got.Price != 1125000 || got.QuoteAxis != "krx" || !got.DisplayOnly || got.PriceDate != "2026-10-20" || got.QuotedAt == nil || *got.QuotedAt != quoted {
		t.Fatal("fallback changed its actual KRX value or basis", got)
	}
	fresh.Code, fresh.Price = "000660", 1190000
	got = selectLastKnownPrice(context.Background(), &Deps{}, "kr", "krx", "009150", fresh, now)
	if got.Price != nil {
		t.Fatal("119만원 from another symbol", got)
	}
}

func swp12BookRecord() marketdata.LastKnownRecord {
	r := n14BRecord("kr", "009150", "krx", "2026-10-20", "2026-10-20T10:59:00Z", 0)
	r.RecordKind = "orderbook"
	r.Payload = map[string]string{
		"shcode": "009150", "kind": "orderbook", "market": "kospi", "date": "20261020", "tz": "Asia/Seoul", "hotime": "195900",
		"ask_prices": "[1126000]", "bid_prices": "[1125000]", "ask_volumes": "[9]", "bid_volumes": "[8]",
		"krx_ask_volumes": "[3]", "krx_bid_volumes": "[2]", "krx_total_ask_volume": "3", "krx_total_bid_volume": "2",
	}
	return r
}

func TestSWP12DurableOrderbookExactAxisAndLateResponse(t *testing.T) {
	record := swp12BookRecord()
	deps := &Deps{LastKnownQuotes: n14BWriteRecords(t, record)}
	old := marketdata.ParseOrderbook("009150", record.Payload)
	old.Hotime, old.RecvTs = "153000", time.Date(2026, 10, 20, 15, 30, 0, 0, kstZone).UnixMilli()
	for _, live := range []marketdata.Orderbook{old, {}} {
		got := selectLastKnownBook(deps, "kr", "krx", "009150", live)
		if !got.Present || got.AskVolumes[0] != 3 || got.QuotedAt == nil || *got.QuotedAt != *record.QuotedAt || !got.DisplayOnly {
			t.Fatal(got)
		}
	}
	latest := old
	latest.Hotime, latest.RecvTs = "200000", old.RecvTs+5*60*60*1000
	if got := selectLastKnownBook(deps, "kr", "krx", "009150", latest); got.Hotime != "200000" {
		t.Fatal(got)
	}
	if got := selectLastKnownBook(deps, "kr", "nxt", "009150", old); got.Present {
		t.Fatal("wrong axis", got)
	}
	app := fiber.New()
	app.Get("/book/:code", marketQuoteOrderbookLSFirst(deps))
	resp, err := app.Test(httptest.NewRequest("GET", "/book/009150?market=J&include_stale=true", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var envelope struct {
		Data lastKnownOrderbookDTO `json:"data"`
	}
	if json.NewDecoder(resp.Body).Decode(&envelope) != nil || resp.StatusCode != 200 || !envelope.Data.Present {
		t.Fatal(envelope)
	}
	// A session-labelled US durable record can be consumed; absence stays absent.
	us := record
	us.Market, us.Symbol, us.QuoteAxis = "us", "AAPL", "regular"
	us.Payload = map[string]string{"shcode": "AAPL", "kind": "orderbook", "market": "us", "session_code": "regular", "ask_prices": "[201]", "ask_volumes": "[3]", "bid_prices": "[200]", "bid_volumes": "[2]"}
	deps.LastKnownQuotes = n14BWriteRecords(t, us)
	if got := selectLastKnownBook(deps, "us", "regular", "AAPL", marketdata.Orderbook{}); !got.Present {
		t.Fatal(got)
	}
	if got := selectLastKnownBook(deps, "us", "after", "AAPL", marketdata.Orderbook{}); got.Present {
		t.Fatal(got)
	}
}

func TestSWP12ReadFailureRetainsAvailableResource(t *testing.T) {
	bus, err := marketdata.New("redis://127.0.0.1:6416/0")
	if err != nil {
		t.Fatal(err)
	}
	bus.Close() // a closed client deterministically exercises failure without Redis I/O
	deps := &Deps{MarketData: bus, LastKnownQuotes: n14BWriteRecords(t, swp12BookRecord(),
		n14BRecord("kr", "009150", "krx", "2026-10-20", "2026-10-20T10:59:00Z", 1125000))}
	app := fiber.New()
	app.Get("/prices", marketRedisPrices(deps))
	app.Get("/books", marketRedisOrderbook(deps))
	for _, path := range []string{"/prices", "/books"} {
		resp, err := app.Test(httptest.NewRequest("GET", path+"?codes=009150&market=J&include_stale=true", nil), testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		var body map[string]any
		json.NewDecoder(resp.Body).Decode(&body)
		resp.Body.Close()
		if resp.StatusCode != 200 || body["query_failed"] != true {
			t.Fatal(resp.StatusCode, body)
		}
		if path == "/prices" {
			if n14BQuote(t, body)["price"] != float64(1125000) {
				t.Fatal(body)
			}
		} else if !body["orderbooks"].([]any)[0].(map[string]any)["present"].(bool) {
			t.Fatal(body)
		}
	}
	root := t.TempDir()
	file := filepath.Join(root, "journal.jsonl")
	raw, _ := json.Marshal(swp12BookRecord())
	raw = append(raw, '\n')
	deps.MarketData, deps.LastKnownQuotes = nil, marketdata.NewLastKnownReader(root)
	for _, step := range []struct {
		data   []byte
		status int
	}{{raw, 200}, {[]byte("broken\n"), 200}, {raw, 200}} {
		if err := os.WriteFile(file, step.data, 0600); err != nil {
			t.Fatal(err)
		}
		resp, err := app.Test(httptest.NewRequest("GET", "/books?codes=009150&market=J&include_stale=true", nil), testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		var body struct {
			Books []lastKnownOrderbookDTO `json:"orderbooks"`
		}
		json.NewDecoder(resp.Body).Decode(&body)
		resp.Body.Close()
		if resp.StatusCode != step.status || len(body.Books) != 1 || !body.Books[0].Present {
			t.Fatal(resp.StatusCode, body)
		}
	}
}

func TestSWP12ChangeBelongsToChosenObservation(t *testing.T) {
	server := n14ICandleServer(t, []storeCandleRow{{Date: "2026-10-19", Close: 1170000, Volume: 1}, {Date: "2026-10-20", Close: 1125000, Volume: 1}})
	defer server.Close()
	at := time.Date(2026, 10, 20, 23, 0, 0, 0, kstZone)
	got, ok, reason := lastKnownDailyCloseDTO(&Deps{RustEngine: server.URL}, "kr", "nxt", "009150", "", "", at)
	if !ok || reason != "" || got.PreviousClose == nil || *got.PreviousClose != 1170000 || got.Change == nil || *got.Change != -45000 || got.ChangePct == nil {
		t.Fatalf("%+v %s", got, reason)
	}
	if *got.ChangePct != *got.Change / *got.PreviousClose * 100 {
		t.Fatal(got)
	}
	record := n14BRecord("kr", "009150", "krx", "2026-10-20", "2026-10-20T10:59:00Z", 1125000)
	missing, _ := lastKnownRecordDTO(record)
	if missing.Change != nil || missing.ChangePct != nil {
		t.Fatal("missing became zero", missing)
	}
	record.Payload["change"], record.Payload["change_pct"] = "45000", "-3.85"
	present, _ := lastKnownRecordDTO(record)
	if present.Change == nil || *present.Change != -45000 || *present.ChangePct != -3.85 {
		t.Fatal(present)
	}
}

func TestSWP12U9NoAfterIsNotRegularCloseAndRecovery(t *testing.T) {
	day := time.Date(2026, 10, 20, 0, 0, 0, 0, kstZone)
	official := dailyLiveCandle{Date: "20261020", O: 1168000, H: 1206000, L: 1123000, C: 1130000, V: 720965}
	r := chartCacheResponse{Health: "healthy", Verified: true, AsOf: day.Add(23 * time.Hour).UTC().Format(time.RFC3339), Bars: []chartCacheBar{}}
	official.DailyDisplay = dailyU9FromMinutes(official, r, "")
	if official.DailyDisplay.AfterClose != nil || domesticAftermarketDisplaySupport([]dailyLiveCandle{official}).State == "available" {
		t.Fatal("regular close relabelled as aftermarket", official.DailyDisplay)
	}
	b := p3cBar(day.Add(19*time.Hour+30*time.Minute).Unix(), 1049, "Closed")
	b.Candle.Open, b.Candle.High, b.Candle.Low, b.Candle.Close = 1130000, 1131000, 1124000, 1125000
	r.Bars = []chartCacheBar{b}
	for _, health := range []string{"query_failed", "healthy"} {
		r.Health = health
		official.DailyDisplay = dailyU9FromMinutes(official, r, "")
		support := domesticAftermarketDisplaySupport([]dailyLiveCandle{official})
		if health == "healthy" {
			if support.State != "available" || *official.DailyDisplay.AfterClose != 1125000 || official.DailyDisplay.RegularClose != nil || official.DailyDisplay.QuotedAt != nil {
				t.Fatal(support, official.DailyDisplay)
			}
		} else if support.State == "available" || official.DailyDisplay.AfterClose != nil {
			t.Fatal(support)
		}
		if official.C != 1130000 || official.V != 720965 {
			t.Fatal("official bar mutated", official)
		}
	}
}

func TestSWP12ChartIdentityAndHTTPFailure(t *testing.T) {
	at := time.Date(2026, 10, 21, 0, 30, 0, 0, kstZone)
	mode := "healthy"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Key  chartCacheKey
			AsOf string `json:"as_of"`
		}
		json.NewDecoder(r.Body).Decode(&in)
		b := p3cBar(time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC).Unix(), 720965, "Closed")
		b.Candle.Open, b.Candle.High, b.Candle.Low, b.Candle.Close = 1168000, 1206000, 1123000, 1125000
		if mode == "wrong_symbol" {
			in.Key.Symbol = "000660"
			b.Candle.Close = 1190000
		}
		json.NewEncoder(w).Encode(chartCacheResponse{Key: in.Key, Source: "KIS", AsOf: in.AsOf, Verified: mode != "query_failed", Health: mode, Bars: []chartCacheBar{b}})
	}))
	defer server.Close()
	deps := &Deps{RustEngine: server.URL, OrderAuthority: &OrderAuthority{Now: func() time.Time { return at }}}
	app := fiber.New()
	app.Get("/daily/:code", marketDailyLiveCandles(deps))
	for _, next := range []string{"wrong_symbol", "query_failed", "healthy"} {
		mode = next
		resp, err := app.Test(httptest.NewRequest("GET", "/daily/009150?market=NX&from=20261020&to=20261021", nil), testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		var out struct {
			StockCode string `json:"stock_code"`
			Candles   []dailyLiveCandle
			EmptyKind string `json:"empty_kind"`
		}
		json.NewDecoder(resp.Body).Decode(&out)
		resp.Body.Close()
		if mode == "healthy" {
			if resp.StatusCode != 200 || out.StockCode != "009150" || len(out.Candles) != 1 || out.Candles[0].C != 1125000 || out.Candles[0].Date != "20261020" {
				t.Fatal(out, resp.StatusCode)
			}
		} else if mode == "query_failed" {
			if resp.StatusCode != 200 || out.EmptyKind != "query_failed" || out.StockCode != "009150" || len(out.Candles) != 1 || out.Candles[0].C != 1125000 || out.Candles[0].V != 720965 || out.Candles[0].Date != "20261020" {
				t.Fatal("received rows lost on failure", out, resp.StatusCode)
			}
		} else if resp.StatusCode != 502 || len(out.Candles) != 0 {
			t.Fatal("failure hidden", out, resp.StatusCode)
		}
	}
}
