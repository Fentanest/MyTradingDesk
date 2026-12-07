package handlers

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/ussession"
	"github.com/redis/go-redis/v9"
)

const rt3Code = "005930"

var rt3Now = time.Date(2026, 12, 1, 10, 10, 10, 0, kstZone)

func rt3Map(t *testing.T, app *fiber.App, path string) map[string]any {
	t.Helper()
	resp, err := app.Test(httptest.NewRequest("GET", path, nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var doc map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil || resp.StatusCode != 200 {
		t.Fatalf("%s: status=%d response=%v error=%v", path, resp.StatusCode, doc, err)
	}
	return doc
}

func rt3Coord(axis string) marketdata.RealtimeCoordinate {
	// Deliberately seed KOSDAQ in this synthetic catalog so a hardcoded
	// KOSPI route cannot accidentally pass with the common example code.
	return marketdata.RealtimeCoordinate{Market: "kr", ListingExchange: "kosdaq", Symbol: rt3Code, FeedAxis: axis}
}

func rt3Fixture(t *testing.T) (*redis.Client, *Deps, *fiber.App) {
	t.Helper()
	raw := f2RedisURL(t)
	opts, _ := redis.ParseURL(raw)
	rdb := redis.NewClient(opts)
	bus, err := marketdata.New(raw)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	keys := []string{"md:feed:status", "md:writer-authority:incarnation", "md:vi:active", "md:market-status",
		"md:last:005930", "md:orderbook:005930", "md:last:us:us-nyse:TEST:us-nyse"}
	for _, axis := range []string{"krx", "nxt", "unified"} {
		coord := rt3Coord(axis)
		trade, _ := coord.LastKey()
		book, _ := coord.OrderbookKey()
		candle, _ := coord.CandleKey()
		keys = append(keys, trade, book, candle)
	}
	if err := rdb.Del(ctx, keys...).Err(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = rdb.Del(ctx, keys...).Err()
		_ = rdb.Close()
		_ = bus.Close()
	})
	d := &Deps{DataRoot: writeUSMaster(t, []map[string]any{{"symbol": "TEST", "exchange": "NYS"}}),
		MarketData: bus, OrderAuthority: &OrderAuthority{Now: func() time.Time { return rt3Now }}}
	path := filepath.Join(d.DataRoot, "shared", "catalog", "kr", "symbols.json")
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`[{"code":"005930","market":"KOSDAQ"}]`), 0644); err != nil {
		t.Fatal(err)
	}
	observed := fmt.Sprint(rt3Now.UnixMilli())
	pipe := rdb.TxPipeline()
	pipe.Set(ctx, "md:writer-authority:incarnation", "6b2-fixture", 0)
	pipe.HSet(ctx, "md:feed:status", "bus_contract_version", "2", "feed_mode", "unified",
		"bus_contract_v2_incarnation", "6b2-fixture", "observed_at_unix_ms", observed,
		"bus_contract_v2_observed_at_unix_ms", observed, "startup_state", "streaming", "subscribed", "1",
		"connected_shards", "1", "shards", "1")
	if _, err := pipe.Exec(ctx); err != nil {
		t.Fatal(err)
	}
	app := fiber.New(fiber.Config{DisableStartupMessage: true})
	policy := n14EPolicy()
	d.CandleBatchReader, d.CandleBatchPolicy = bus, &policy
	RegisterMarketRedis(app.Group(""), d)
	app.Get("/batch", marketBatchPrices(d))
	app.Get("/quote/:code", marketQuotePriceLSFirst(d))
	app.Get("/book/:code", marketQuoteOrderbookLSFirst(d))
	return rdb, d, app
}

func rt3Trade(axis string, price int, at time.Time) map[string]string {
	return map[string]string{
		"market": "kosdaq", "feed_mode": axis, "verified_axis": axis, "date": at.Format("20060102"),
		"business_date": at.Format("20060102"), "market_cls_code": "2", "tz": "Asia/Seoul", "trade_time": at.Format("150405"),
		"recv_ts": fmt.Sprint(at.UnixMilli()), "price": fmt.Sprint(price), "open": fmt.Sprint(price),
		"high": fmt.Sprint(price), "low": fmt.Sprint(price), "acc_volume": "25",
	}
}

func rt3Book(axis string, price int) map[string]string {
	return map[string]string{
		"market": "kosdaq", "source": "kis", "verified_axis": axis, "axis": axis, "axes": axis,
		"date": rt3Now.Format("20060102"), "tz": "Asia/Seoul", "hotime": "101010", "recv_ts": fmt.Sprint(rt3Now.UnixMilli()),
		"ask_prices": fmt.Sprintf("[%d]", price), "bid_prices": fmt.Sprintf("[%d]", price-1),
		axis + "_ask_volumes": "[20]", axis + "_bid_volumes": "[21]",
		"unrelated_ask_volumes": "[700]",
	}
}

func rt3JSON(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(raw)
}

func rt3First(t *testing.T, doc map[string]any, list string) map[string]any {
	t.Helper()
	rows, ok := doc[list].([]any)
	if !ok || len(rows) != 1 {
		t.Fatalf("expected one %s row: %v", list, doc)
	}
	return rows[0].(map[string]any)
}

func TestRT3GatewayThreeAxisConsumers(t *testing.T) {
	rdb, d, app := rt3Fixture(t)
	ctx := context.Background()
	backed := rt3Server(t, app)
	recorder := NewMarketTrendRecorder(d)
	trendCache := map[string]trendBatchResult{}
	for _, tc := range []struct {
		axis, market string
		price        int
	}{{"krx", "J", 100}, {"nxt", "NX", 200}, {"unified", "UN", 300}} {
		t.Run(tc.axis, func(t *testing.T) {
			coord := rt3Coord(tc.axis)
			trade, _ := coord.LastKey()
			book, _ := coord.OrderbookKey()
			bar, _ := coord.CandleKey()
			bookTopic, _ := coord.OrderbookTickChannel()
			topic, _ := coord.TickChannel()
			pipe := rdb.TxPipeline()
			pipe.HSet(ctx, trade, rt3Trade(tc.axis, tc.price, rt3Now))
			pipe.HSet(ctx, book, rt3Book(tc.axis, tc.price+1))
			pipe.RPush(ctx, bar, rt3JSON(marketdata.MinuteBar{Ts: rt3Now.Truncate(time.Minute).Unix(), Open: float64(tc.price), High: float64(tc.price), Low: float64(tc.price), Cls: float64(tc.price), Session: "regular"}))
			if _, err := pipe.Exec(ctx); err != nil {
				t.Fatal(err)
			}
			query := "?codes=" + rt3Code + "&market=" + tc.market
			want := float64(tc.price)
			assert := func(got any, want any, source string) {
				t.Helper()
				if got != want {
					t.Fatalf("%s: got %v want %v", source, got, want)
				}
			}
			assert(rt3First(t, rt3Map(t, app, "/prices"+query), "quotes")["price"], want, "/prices")
			assert(rt3First(t, rt3Map(t, app, "/orderbook"+query), "orderbooks")["ask_prices"].([]any)[0], want+1, "/orderbook")
			assert(rt3First(t, rt3Map(t, app, "/prices"+query+"&include_stale=true"), "quotes")["price"], want, "last-known price")
			assert(rt3First(t, rt3Map(t, app, "/orderbook"+query+"&include_stale=true"), "orderbooks")["ask_prices"].([]any)[0], want+1, "last-known book")
			assert(rt3First(t, rt3Map(t, app, "/batch"+query)["data"].(map[string]any), "prices")["price"], want, "/batch")
			assert(rt3Map(t, app, "/quote/"+rt3Code+query)["data"].(map[string]any)["price"], want, "/quote")
			assert(rt3Map(t, app, "/book/"+rt3Code+query)["data"].(map[string]any)["current_price"], want, "/book")
			assert(rt3First(t, rt3Map(t, app, "/candles"+query)["candles"].(map[string]any), rt3Code)["c"], want, "/candles")
			body := fmt.Sprintf(`{"codes":["%s"],"listings":{"%s":"kosdaq"},"market_session":"%s","venue":"%s","trading_date":"2026-12-01","as_of":"%s","max_bars":10}`,
				rt3Code, rt3Code, strings.ToLower(tc.market), tc.axis, rt3Now.Format(time.RFC3339))
			req := httptest.NewRequest("POST", "/candles/batch", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			resp, err := app.Test(req, testWaitLimitMS(t))
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			var got struct {
				Results []candleBatchResultDTO `json:"results"`
			}
			if err := json.NewDecoder(resp.Body).Decode(&got); err != nil || resp.StatusCode != 200 ||
				len(got.Results) != 1 || len(got.Results[0].Bars) != 1 || got.Results[0].Bars[0].Cls != want {
				t.Fatalf("/candles/batch: status=%d response=%#v err=%v", resp.StatusCode, got, err)
			}
			value, ok := projectionFeedSnapshot(ctx, d, "kr", tc.axis, rt3Code)
			if !ok || value.Price == nil || *value.Price != want {
				t.Fatalf("projection: %+v", value)
			}
			facts := engineSeriesFacts{CurrentBarState: "missing_retryable", LiveLegOutcome: "no_row",
				TradingDate: "2026-12-01", ExpectedSourceAxis: expectedDomesticAxis(tc.axis)}
			daily, source, _ := maybeSeedDomesticDaily(ctx, d, rt3Code, tc.axis, "D", 3, nil, facts, rt3Now)
			if source != "md_last_seed" || len(daily) != 1 || daily[0].C != want {
				t.Fatalf("daily: %s %+v", source, daily)
			}
			session := map[string]string{"krx": "regular", "nxt": "nxt", "unified": "integrated"}[tc.axis]
			if err := recorder.recordDomesticBatch(rt3Now, "desk", "prod", session, tc.market,
				[]DomesticTrendWatchlistEntry{{Code: rt3Code, Exchange: "KOSDAQ"}}, trendCache); err != nil {
				t.Fatal(err)
			}
			points, ok := recorder.loadSeriesFile("desk", "prod", "domestic", session, "", "A"+rt3Code, "2026-12-01")
			if !ok || len(points.Points) != 1 || points.Points[0].Price != want || points.Points[0].SourceVenue != tc.axis {
				t.Fatalf("trend axis %s: %+v", tc.axis, points)
			}
			sse := rt3Open(t, backed+"/orderbook-stream"+query)
			defer sse.response.Body.Close()
			event, meta, err := sse.next()
			if err != nil || event != "axis" || meta["bus_venue"] != tc.axis {
				t.Fatalf("book stream axis: %s %v %v", event, meta, err)
			}
			event, snap, err := sse.next()
			if err != nil || event != "snapshot" {
				t.Fatalf("book snapshot: %s %v %v", event, snap, err)
			}
			assert(snap["orderbook"].(map[string]any)["ask_prices"].([]any)[0], want+1, "book snapshot")
			// FEED_AUCTION_INDICATION defaults on, so the orderbook stream
			// emits its initial auction snapshot right after the quote snapshot.
			event, auction, err := sse.next()
			if err != nil || event != "auction" {
				t.Fatalf("book auction snapshot: %s %v %v", event, auction, err)
			}
			if auction["symbol"] != rt3Code || auction["venue"] != tc.axis {
				t.Fatalf("book auction snapshot: %v", auction)
			}
			pipe = rdb.TxPipeline()
			pipe.Publish(ctx, bookTopic, rt3JSON(rt3Book(tc.axis, tc.price+3)))
			pipe.Publish(ctx, topic, rt3JSON(rt3Trade(tc.axis, tc.price+2, rt3Now)))
			if _, err := pipe.Exec(ctx); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				event, doc, err := sse.next()
				if err != nil {
					t.Fatal(err)
				}
				switch event {
				case "orderbook":
					assert(doc["ask_prices"].([]any)[0], want+3, event)
				case "tick":
					assert(doc["price"], want+2, event)
				default:
					t.Fatalf("unexpected event: %s", event)
				}
			}
		})
	}
	defaultPrices := rt3Map(t, app, "/prices?codes="+rt3Code)
	if price := rt3First(t, defaultPrices, "quotes")["price"]; price != 300.0 {
		t.Fatalf("default quote %v", price)
	}
}

func rt3Server(t *testing.T, app *fiber.App) string {
	t.Helper()
	done := make(chan struct{})
	now := time.Now()
	session := &webStreamSession{
		session: &WebSession{Done: done, createdAt: now, lastUsed: now},
		store:   NewWebSessions(nil, ""),
	}
	// Prepend a fixture session to the routes so cleanup can close their
	// transports immediately, without waiting for an idle heartbeat.
	server := fiber.New(fiber.Config{DisableStartupMessage: true})
	server.Use(func(c *fiber.Ctx) error {
		c.Locals(webStreamSessionKey, session)
		return c.Next()
	})
	server.Mount("/", app)
	base := webStreamServer(t, server)
	t.Cleanup(func() { close(done) })
	return base
}

type rt3SSE struct {
	response *http.Response
	scan     *bufio.Scanner
}

func rt3Open(t *testing.T, url string, headers ...string) *rt3SSE {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 13*time.Second)
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	if resp.StatusCode != 200 {
		t.Fatalf("SSE status %d", resp.StatusCode)
	}
	return &rt3SSE{response: resp, scan: bufio.NewScanner(resp.Body)}
}

func (s *rt3SSE) next() (string, map[string]any, error) {
	var event string
	for s.scan.Scan() {
		line := s.scan.Text()
		switch {
		case strings.HasPrefix(line, "event: "):
			event = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			var doc map[string]any
			err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &doc)
			return event, doc, err
		}
	}
	return "", nil, s.scan.Err()
}

func TestRT3GatewaySSETradeOrderAndOverflow(t *testing.T) {
	rdb, _, app := rt3Fixture(t)
	ctx := context.Background()
	tradeKey, _ := rt3Coord("krx").LastKey()
	topic, _ := rt3Coord("krx").TickChannel()
	overflow := `[{"market":"kr","confirmed_listing":"kosdaq","symbol":"005930","feed_axis":"krx","channel":"trade"}]`
	if err := rdb.HSet(ctx, "md:feed:status", "demand_overflow_tuples", overflow).Err(); err != nil {
		t.Fatal(err)
	}
	prices := rt3Map(t, app, "/prices?codes=005930&market=J")
	if prices["subscription_state"] != "demand_overflow" || prices["data_state"] != "last_known_absent" {
		t.Fatalf("independent states: %v", prices)
	}
	book := rt3Map(t, app, "/orderbook?codes=005930&market=J")
	if book["subscription_state"] != "axis_pending" {
		t.Fatalf("trade overflow leaked into book: %v", book)
	}
	base := rt3Server(t, app)
	for _, snapshot := range []string{"empty", "yesterday", "hash_already_b"} {
		t.Run(snapshot, func(t *testing.T) {
			if err := rdb.Del(ctx, tradeKey).Err(); err != nil {
				t.Fatal(err)
			}
			if snapshot != "empty" {
				at, price := rt3Now, 102
				if snapshot == "yesterday" {
					at, price = at.AddDate(0, 0, -1), 99
				}
				if err := rdb.HSet(ctx, tradeKey, rt3Trade("krx", price, at)).Err(); err != nil {
					t.Fatal(err)
				}
			}
			sse := rt3Open(t, base+"/stream?codes=005930&market=J")
			defer sse.response.Body.Close()
			event, axis, err := sse.next()
			if err != nil || event != "axis" || axis["bus_venue"] != "krx" {
				t.Fatalf("axis %s %v %v", event, axis, err)
			}
			if snapshot == "empty" && (axis["subscription_state"] != "demand_overflow" || axis["data_state"] != "last_known_absent") {
				t.Fatalf("SSE independent states %v", axis)
			}
			pipe := rdb.TxPipeline()
			for _, price := range []int{101, 102} {
				frame := rt3Trade("krx", price, rt3Now)
				pipe.HSet(ctx, tradeKey, frame)
				pipe.Publish(ctx, topic, rt3JSON(frame))
			}
			if _, err := pipe.Exec(ctx); err != nil {
				t.Fatal(err)
			}
			if snapshot != "empty" {
				event, doc, err := sse.next()
				if err != nil || event != "snapshot" || doc["quote"] == nil {
					t.Fatalf("initial snapshot was not named: %s %v %v", event, doc, err)
				}
			}
			for i, price := range []float64{101, 102} {
				event, doc, err := sse.next()
				if err != nil || event != "" || doc["seq"] != float64(i+1) || doc["price"] != price ||
					doc["recv_ts"] != float64(rt3Now.UnixMilli()) || doc["business_date"] != "20261201" || doc["market_cls_code"] != "2" {
					t.Fatalf("trade %d: %s %v %v", i+1, event, doc, err)
				}
			}
		})
	}
}

func TestRT3GatewayRollbackMarker(t *testing.T) {
	rdb, d, app := rt3Fixture(t)
	// The rollback closes the open stream on the next heartbeat; shorten the
	// injected period (production stays 5s) and ignore hb frames while reading.
	d.SSEHeartbeat = 100 * time.Millisecond
	next := func(sse *rt3SSE) (string, map[string]any, error) {
		for {
			event, doc, err := sse.next()
			if err == nil && event == "hb" {
				continue
			}
			return event, doc, err
		}
	}
	ctx := context.Background()
	key, _ := rt3Coord("unified").LastKey()
	topic, _ := rt3Coord("unified").TickChannel()
	pipe := rdb.TxPipeline()
	pipe.HSet(ctx, key, rt3Trade("unified", 400, rt3Now))
	pipe.Expire(ctx, key, 26*time.Hour)
	pipe.HSet(ctx, "md:last:005930", rt3Trade("unified", 300, rt3Now))
	if _, err := pipe.Exec(ctx); err != nil {
		t.Fatal(err)
	}
	base := rt3Server(t, app)
	open := rt3Open(t, base+"/stream?codes=005930")
	if event, _, _ := next(open); event != "axis" {
		t.Fatalf("stream preparation event %s", event)
	}
	if event, doc, _ := next(open); event != "snapshot" || doc["quote"].(map[string]any)["price"] != 400.0 {
		t.Fatalf("expected v2 before rollback: %s %v", event, doc)
	}
	// This is the old SetStatus surface: HSET advances the observation
	// but leaves unknown fields in the hash.
	if err := rdb.HSet(ctx, "md:feed:status", "observed_at_unix_ms", rt3Now.Add(time.Millisecond).UnixMilli(), "feed_mode", "unified").Err(); err != nil {
		t.Fatal(err)
	}
	if price := rt3First(t, rt3Map(t, app, "/prices?codes=005930"), "quotes")["price"]; price != 300.0 {
		t.Fatalf("rollback REST used retained coordinate: %v", price)
	}
	if p := rt3First(t, rt3Map(t, app, "/prices?codes=005930&market=NX"), "quotes")["present"]; p != false {
		t.Fatalf("legacy bus served an explicit other axis: %v", p)
	}
	if event, doc, err := next(open); doc != nil || err != nil {
		t.Fatalf("open v2 stream did not close on heartbeat: %q %v %v", event, doc, err)
	}
	reconnected := rt3Open(t, base+"/stream?codes=005930")
	if event, _, _ := next(reconnected); event != "axis" {
		t.Fatalf("reconnect event %s", event)
	}
	if event, doc, _ := next(reconnected); event != "snapshot" || doc["quote"].(map[string]any)["price"] != 300.0 {
		t.Fatalf("legacy snapshot after reconnect: %s %v", event, doc)
	}
	pipe = rdb.TxPipeline()
	pipe.Publish(ctx, topic, rt3JSON(rt3Trade("unified", 499, rt3Now)))
	pipe.Publish(ctx, "md:tick:005930", rt3JSON(rt3Trade("unified", 301, rt3Now)))
	if _, err := pipe.Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if event, doc, err := next(reconnected); err != nil || event != "" || doc["price"] != 301.0 {
		t.Fatalf("rollback SSE used retained channel: %s %v %v", event, doc, err)
	}
	if err := rdb.HSet(ctx, "md:feed:status", "observed_at_unix_ms", rt3Now.UnixMilli()).Err(); err != nil {
		t.Fatal(err)
	}
	if err := rdb.Set(ctx, "md:writer-authority:incarnation", "different", 0).Err(); err != nil {
		t.Fatal(err)
	}
	if price := rt3First(t, rt3Map(t, app, "/prices?codes=005930"), "quotes")["price"]; price != 300.0 {
		t.Fatalf("invalid incarnation was accepted: %v", price)
	}
}

func TestRT3GatewayPreciseSafetyDTO(t *testing.T) {
	rdb, _, app := rt3Fixture(t)
	ctx := context.Background()
	today := marketdata.TodayKST(time.Now())
	vi := func(code, axis, date, exchange string) string {
		return rt3JSON(map[string]string{"source": "kis", "shcode": code, "market": "kospi", "axis": axis,
			"business_date": date, "kis_exch_cls_code": exchange, "active": "true"})
	}
	if err := rdb.HSet(ctx, "md:vi:active",
		"unified:005930:1", vi("005930", "unified", today, "1"),
		"unified:005930:2", vi("005930", "unified", today, "2"),
		"nxt:005930", vi("005930", "nxt", today, ""),
		"krx:005930", vi("005930", "krx", "", "")).Err(); err != nil {
		t.Fatal(err)
	}
	status := rt3JSON(map[string]string{"source": "kis", "axis": "krx", "market": "kospi", "business_date": today})
	missing := `{"source":"kis","axis":"krx","market":"kosdaq"}`
	if err := rdb.HSet(ctx, "md:market-status", "krx:kospi", status, "krx:kosdaq", missing).Err(); err != nil {
		t.Fatal(err)
	}
	safety := fmt.Sprintf(`{"provider":"kis","connected":true,"business_date":%q,"socket_generation":18,
		"vi":{"nxt:005930":{"registration_revision":71,"state":"confirmed","measured":true},
		"unified:005930":{"registration_revision":72,"state":"unknown"}},
		"markets":{"krx:kospi":{"registration_revision":73,"state":"confirmed","measured":true}}}`, today)
	if err := rdb.HSet(ctx, "md:feed:status", "entry_safety", safety).Err(); err != nil {
		t.Fatal(err)
	}
	viDoc := rt3Map(t, app, "/vi")
	rows := viDoc["active"].([]any)
	if len(rows) != 3 {
		t.Fatalf("wrong VI row count: %v", rows)
	}
	exchanges := map[string]bool{}
	for _, v := range rows {
		row := v.(map[string]any)
		if row["business_date"] != today || row["code"] != "005930" || row["active"] != true {
			t.Fatalf("VI facts lost: %v", row)
		}
		switch row["axis"] {
		case "unified":
			exchange := row["kis_exch_cls_code"].(string)
			exchanges[exchange] = true
		case "nxt":
			if _, present := row["kis_exch_cls_code"]; present {
				t.Fatalf("exchange synthesized: %v", row)
			}
		default:
			t.Fatalf("unexpected VI row: %v", row)
		}
	}
	if !exchanges["1"] || !exchanges["2"] {
		t.Fatalf("one exchange was lost: %v", rows)
	}
	marketDoc := rt3Map(t, app, "/market-status")
	if row := rt3First(t, marketDoc, "markets"); row["business_date"] != today || row["axis"] != "krx" || row["market"] != "kospi" {
		t.Fatalf("market facts lost: %v", row)
	}
	for _, doc := range []map[string]any{viDoc, marketDoc} {
		got := doc["entry_safety"].(map[string]any)
		confirmations := got["vi"].(map[string]any)
		if got["socket_generation"] != 18.0 ||
			confirmations["nxt:005930"].(map[string]any)["registration_revision"] != 71.0 ||
			confirmations["unified:005930"].(map[string]any)["registration_revision"] != 72.0 ||
			got["markets"].(map[string]any)["krx:kospi"].(map[string]any)["registration_revision"] != 73.0 {
			t.Fatalf("lost entry safety scope: %v", got)
		}
	}
}

func TestRT3GatewayV1DeskDemandAndLeaseHandoff(t *testing.T) {
	d := &Deps{DataRoot: t.TempDir()}
	now := time.Now().UTC().Truncate(time.Second)
	old := deskDemandLease{TabID: "tab", StreamID: "old", Seq: 1, Market: "kr", Axis: "krx", Selected: rt3Code, Orderbook: true}
	current := deskDemandLease{TabID: "tab", StreamID: "new", Seq: 2, Market: "kr", Axis: "nxt",
		Selected: rt3Code, Orderbook: true, Sidebar: []string{"000660"}}
	old.update(d, now, false)
	current.update(d, now, false)
	old.update(d, now.Add(time.Second), true)
	old.update(d, now.Add(2*time.Second), false)
	path := realtimeDeskDemandPath(d)
	read := func() deskDemandLease {
		t.Helper()
		file := readDeskDemand(t, d)
		if len(file.Leases) != 1 || file.Leases[0].StreamID != "new" || file.Leases[0].Seq != 2 ||
			file.Leases[0].Axis != "nxt" || len(file.Leases[0].Sidebar) != 1 {
			t.Fatalf("new lease lost: %+v", file)
		}
		return file.Leases[0]
	}
	if got := read().ExpiresAt; !got.Equal(now.Add(90 * time.Second)) {
		t.Fatalf("initial expiry: %s", got)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0755); err != nil {
		t.Fatal(err)
	}
	current.update(d, now.Add(45*time.Second), false)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	current.update(d, now.Add(50*time.Second), false)
	if got := read().ExpiresAt; !got.Equal(now.Add(135 * time.Second)) {
		t.Fatalf("expiry update not retained across write failure: %s", got)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var legacy struct {
		SchemaVersion int               `json:"schema_version"`
		Symbols       map[string]string `json:"symbols"`
	}
	if err := json.Unmarshal(raw, &legacy); err != nil || legacy.SchemaVersion != 1 ||
		legacy.Symbols["kr:005930"] != now.Add(135*time.Second).Format(time.RFC3339) {
		t.Fatalf("v1 reader lost active book: %s %v", raw, err)
	}
	t.Logf("v1_fixture_now=%s v1_wire=%s", now.Format(time.RFC3339), rt3JSON(json.RawMessage(raw)))
	current.update(d, now.Add(51*time.Second), true)
	old.update(d, now.Add(52*time.Second), false)
	if file := readDeskDemand(t, d); len(file.Leases) != 0 || len(file.Symbols) != 0 {
		t.Fatalf("old lease revived after release: %+v", file)
	}
}

func TestRT3GatewayInternalCallsDoNotWriteDeskDemand(t *testing.T) {
	rdb, d, app := rt3Fixture(t)
	ctx := context.Background()
	key, _ := rt3Coord("krx").LastKey()
	if err := rdb.HSet(ctx, key, rt3Trade("krx", 100, rt3Now)).Err(); err != nil {
		t.Fatal(err)
	}
	rt3Map(t, app, "/orderbook?market=J&codes=005930")
	base := rt3Server(t, app)
	sse := rt3Open(t, base+"/stream?market=krx&codes=005930&tab_id=should-not-write",
		"X-User-Id", "fixture", "X-Trade-Mode", "real")
	defer sse.response.Body.Close()
	event, meta, err := sse.next()
	if err != nil || event != "axis" || meta["bus_venue"] != "krx" || meta["serving"] != true {
		t.Fatalf("legacy parser axis contract: %s %v %v", event, meta, err)
	}
	topic, _ := rt3Coord("krx").TickChannel()
	if err := rdb.Publish(ctx, topic, rt3JSON(rt3Trade("krx", 101, rt3Now))).Err(); err != nil {
		t.Fatal(err)
	}
	if event, doc, err := sse.next(); err != nil || event != "" || doc["price"] != 101.0 {
		t.Fatalf("legacy parser received another event: %s %v %v", event, doc, err)
	}
	if _, err := os.Stat(realtimeDeskDemandPath(d)); !os.IsNotExist(err) {
		t.Fatalf("internal calls wrote desk demand: %v", err)
	}
}

func TestRT3GatewayUSListingAndSession(t *testing.T) {
	rdb, d, app := rt3Fixture(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 1, 10, 10, 10, 0, ussession.Location())
	d.OrderAuthority.Now = func() time.Time { return now }
	row := map[string]string{"market": "us-nyse", "verified_axis": "us-nyse", "price": "201",
		"session_code": "regular", "date": now.Format("20060102"), "trade_time": "101010",
		"tz": ussession.ZoneName, "recv_ts": fmt.Sprint(now.UnixMilli())}
	if err := rdb.HSet(ctx, "md:last:us:us-nyse:TEST:us-nyse", row).Err(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		session string
		present bool
	}{{"regular", true}, {"premarket", false}} {
		got := rt3First(t, rt3Map(t, app, "/prices?codes=TEST&market=us&session="+tc.session), "quotes")
		if got["present"] != tc.present || tc.present && got["price"] != 201.0 {
			t.Fatalf("US %s: %v", tc.session, got)
		}
	}
}

func TestRT3GatewayManualWatchlistsExcludeGlobalBotDemand(t *testing.T) {
	d := &Deps{DataRoot: t.TempDir()}
	d.Trends = NewMarketTrendRecorder(d)
	if err := d.Trends.SyncDomestic("default", "prod", []DomesticTrendWatchlistEntry{{Code: "005930", Name: "Manual KR"}}); err != nil {
		t.Fatal(err)
	}
	if err := d.Trends.SyncOverseas("default", "prod", []OverseasTrendWatchlistEntry{{Symbol: "IBM", Exchange: "NYS"}}); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(d.DataRoot, "shared", "market-feed", "bot-demand.json")
	if err := os.MkdirAll(filepath.Dir(manifest), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifest, []byte(`{"schema_version":2,"symbols":[
		{"market":"kr","code":"000660","confirmed_listing":"kospi","market_session":"j","tier":"live_required","live":true},
		{"market":"us","symbol":"NVDA","exchange":"NAS","confirmed_listing":"us-nasdaq","market_session":"regular","tier":"dry_required"}]}`), 0644); err != nil {
		t.Fatal(err)
	}
	app := fiber.New()
	RegisterMarketTrends(app.Group(""), d)
	kr := rt3First(t, rt3Map(t, app, "/watchlists/domestic")["data"].(map[string]any), "entries")
	us := rt3First(t, rt3Map(t, app, "/watchlists/overseas")["data"].(map[string]any), "entries")
	if kr["code"] != "A005930" || us["symbol"] != "IBM" {
		t.Fatalf("manual watchlists changed: KR=%v US=%v", kr, us)
	}
}
