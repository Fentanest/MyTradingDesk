package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kis"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
)

func closedDisplayCalendar() n14ICalendar {
	calendar := n14ICalendar{}
	for _, venue := range []string{"krx", "nxt"} {
		n14IAddCalendarDays(calendar, "kr", venue, map[string]string{
			"20261127": calendarRuleOpen, "20261128": calendarRuleClosed,
			"20261129": calendarRuleClosed, "20261130": calendarRuleOpen,
		})
	}
	return calendar
}

func closedDisplaySources() preopenSources {
	base := chartCacheKey{Market: "kr", Axis: "J", Session: "J"}
	base.Timeframe = "3m"
	minute := preopenKey(base)
	base.Timeframe = "D"
	return preopenSources{rows: map[string][]chartCacheBar{
		minute:           {preopenBar("2026-11-27T06:27:00Z", 1109000, 120), preopenBar("2026-11-27T06:30:00Z", 1110000, 300)},
		preopenKey(base): {preopenBar("2026-11-27T00:00:00Z", 1111000, 3000)},
	}}
}

func TestClosedKRXCardUsesClosingAuctionAcrossCacheOrderAndRestart(t *testing.T) {
	data := closedDisplaySources()
	core := httptest.NewServer(http.HandlerFunc(data.serve))
	defer core.Close()
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, kstZone)
	record := n14BRecord("kr", "000660", "krx", "2026-11-27", "2026-11-27T10:59:59Z", 1111000)
	records := map[string]marketdata.LastKnownRecord{"krx": record}
	for _, order := range [][]string{{"D", "3m"}, {"3m", "D"}, {}} {
		d := preopenDeps(t, "kr", core.URL)
		d.OrderAuthority.Calendar = closedDisplayCalendar()
		for _, period := range order {
			if response, ok := lastKnownTradedSnapshot(context.Background(), d, "kr", "krx", "000660", period, "", now); !ok || len(response.Bars) == 0 {
				t.Fatalf("fixture warmup failed for %s", period)
			}
		}
		q := selectLastKnownPriceFromRecords(context.Background(), d, "kr", "krx", "000660", marketdata.Quote{}, now, records, nil, true)
		if q.Price == nil || *q.Price != 1110000 || q.Source != "daily_close" || q.PriceDate != "2026-11-27" ||
			q.QuotedAt == nil || *q.QuotedAt != "2026-11-27T06:30:00Z" {
			t.Fatalf("order %v changed the regular closing price: %+v", order, q)
		}
	}
}

func TestClosedKRXCardWithoutClosingEvidenceDoesNotUseDailyPrice(t *testing.T) {
	data := closedDisplaySources()
	delete(data.rows, preopenKey(chartCacheKey{Market: "kr", Axis: "J", Session: "J", Timeframe: "3m"}))
	data.rows[preopenKey(chartCacheKey{Market: "kr", Axis: "J", Session: "J", Timeframe: "30m"})] =
		[]chartCacheBar{preopenBar("2026-11-27T06:00:00Z", 1109000, 120)}
	core := httptest.NewServer(http.HandlerFunc(data.serve))
	defer core.Close()
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, kstZone)
	d := preopenDeps(t, "kr", core.URL)
	d.OrderAuthority.Calendar = closedDisplayCalendar()
	q := selectLastKnownPriceFromRecords(context.Background(), d, "kr", "krx", "000660", marketdata.Quote{}, now, nil, nil, true)
	if q.Price != nil || q.Source != "unavailable" || q.DailyCloseReason != "regular_close_unavailable" || q.QueryFailed {
		t.Fatalf("a daily row without closing-print evidence produced a card price: %+v", q)
	}
}

func TestClosedKRXCardsIsolateSlowCloseAndRetryFailedSymbol(t *testing.T) {
	fastStarted := make(chan struct{})
	var slowAttempts atomic.Int32
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in chartSeriesRequest
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		out := chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: "KIS", Health: "healthy", Verified: true, Bars: []chartCacheBar{}}
		if in.Key.Timeframe != "30m" {
			out.Reason, out.Verified = "retained_traded_observations", false
		} else {
			switch in.Key.Symbol {
			case "000660":
				if slowAttempts.Add(1) == 1 {
					// The first cold lookup stays outstanding until the other
					// symbol reaches the core, or the request budget expires.
					select {
					case <-fastStarted:
					case <-r.Context().Done():
						return
					}
					out.Health, out.Verified = "query_failed", false
				} else {
					out.Bars = append(out.Bars, preopenBar("2026-11-27T06:30:00Z", 1110000, 265592))
				}
			case "005930":
				close(fastStarted)
				out.Bars = append(out.Bars, preopenBar("2026-11-27T06:30:00Z", 179100, 1569764))
			case "000662":
				w.WriteHeader(http.StatusBadGateway)
				return
			}
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	defer core.Close()
	d := preopenDeps(t, "kr", core.URL)
	d.OrderAuthority.Calendar = closedDisplayCalendar()
	d.OrderAuthority.Now = func() time.Time { return time.Date(2026, 11, 29, 12, 0, 0, 0, kstZone) }
	app := fiber.New()
	app.Get("/prices", marketRedisPrices(d))
	read := func(codes string) (int, []lastKnownPriceDTO) {
		t.Helper()
		resp, err := app.Test(httptest.NewRequest("GET", "/prices?market=kr&venue=krx&include_stale=true&codes="+codes, nil), testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out struct{ Quotes []lastKnownPriceDTO }
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		t.Logf("codes=%s status=%d close attempts for 000660=%d", codes, resp.StatusCode, slowAttempts.Load())
		return resp.StatusCode, out.Quotes
	}
	status, quotes := read("000660,005930,000661")
	if status != http.StatusOK || len(quotes) != 3 ||
		quotes[0].Symbol != "000660" || quotes[0].Price != nil || !quotes[0].QueryFailed || quotes[0].DailyCloseReason != "regular_close_query_failed" ||
		quotes[1].Symbol != "005930" || quotes[1].Price == nil || *quotes[1].Price != 179100 || quotes[1].Source != "daily_close" || quotes[1].QueryFailed ||
		quotes[2].Symbol != "000661" || quotes[2].Price != nil || quotes[2].QueryFailed || quotes[2].DailyCloseReason != "regular_close_unavailable" {
		t.Fatalf("cold batch lost per-symbol results: status=%d quotes=%+v", status, quotes)
	}
	status, quotes = read("000660")
	if status != http.StatusOK || len(quotes) != 1 || quotes[0].Price == nil || *quotes[0].Price != 1110000 ||
		quotes[0].QueryFailed || slowAttempts.Load() != 2 {
		t.Fatalf("immediate retry did not recover: status=%d quotes=%+v", status, quotes)
	}
	status, quotes = read("000662")
	if status != http.StatusOK || len(quotes) != 1 || quotes[0].Price != nil || !quotes[0].QueryFailed ||
		quotes[0].DailyCloseReason != "regular_close_query_failed" {
		t.Fatalf("an isolated core failure lost the card result: status=%d quotes=%+v", status, quotes)
	}
}

func TestClosedKRXCardContinuesAfterRequestDeadline(t *testing.T) {
	var calls atomic.Int32
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in chartSeriesRequest
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		out := chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: "KIS", Health: "healthy", Verified: true, Bars: []chartCacheBar{}}
		if in.Key.Timeframe == "30m" {
			calls.Add(1)
			timer := time.NewTimer(10 * time.Second)
			defer timer.Stop()
			select {
			case <-timer.C:
				out.Bars = append(out.Bars, preopenBar("2026-11-27T06:30:00Z", 1110000, 265592))
			case <-r.Context().Done():
				return
			}
		} else {
			out.Reason, out.Verified = "retained_traded_observations", false
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	defer core.Close()
	d := preopenDeps(t, "kr", core.URL)
	d.OrderAuthority.Calendar = closedDisplayCalendar()
	d.OrderAuthority.Now = func() time.Time { return time.Date(2026, 11, 29, 12, 0, 0, 0, kstZone) }
	app := fiber.New()
	app.Get("/prices", marketRedisPrices(d))
	read := func(extra string) lastKnownPriceDTO {
		t.Helper()
		res, err := app.Test(httptest.NewRequest("GET", "/prices?market=kr&venue=krx&include_stale=true&codes=000660"+extra, nil), testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var body struct{ Quotes []lastKnownPriceDTO }
		if err := json.NewDecoder(res.Body).Decode(&body); err != nil || res.StatusCode != 200 || len(body.Quotes) != 1 {
			t.Fatalf("status %d body %+v error %v", res.StatusCode, body, err)
		}
		return body.Quotes[0]
	}
	first := read("")
	if first.Price != nil || first.QueryFailed || first.DailyCloseReason != "regular_close_pending" || calls.Load() != 1 {
		t.Fatalf("first request should leave one pending close: card=%+v calls=%d", first, calls.Load())
	}
	for _, args := range []string{"", "&stored_only=true"} {
		card := read(args)
		if card.Price == nil || *card.Price != 1110000 || card.QueryFailed || card.Source != "daily_close" ||
			card.QuotedAt == nil || *card.QuotedAt != "2026-11-27T06:30:00Z" || calls.Load() != 1 {
			t.Fatalf("request %q did not reuse the completed close: card=%+v calls=%d", args, card, calls.Load())
		}
	}
}

func TestKRXTickWindowFollowsDatedOverride(t *testing.T) {
	calendar := closedDisplayCalendar()
	key := "kr:krx:20261127"
	entry := calendar[key]
	entry.BoundaryOverrides = &boundaryOverrides{Windows: []boundaryWindow{
		{WindowCode: "regular", Start: "10:00:00", End: "16:20:00"},
		{WindowCode: "closing_auction", Start: "16:20:00", End: "16:30:00"},
	}}
	calendar[key] = entry
	d := &Deps{OrderAuthority: &OrderAuthority{Calendar: calendar}}
	var session krxQuoteSession
	for _, tc := range []struct {
		clock string
		want  bool
	}{{"083559", false}, {"095959", false}, {"154500", true}, {"163000", true}, {"163001", false}} {
		q := marketdata.Quote{FeedMode: "krx", Date: "20261127", TradeTime: tc.clock, TZ: "Asia/Seoul"}
		got := session.regularWindow(d, q)
		if got == nil || *got != tc.want {
			t.Fatalf("%s: KRX classification %v, want %t", tc.clock, got, tc.want)
		}
	}
}

func TestClosedBookValidatesKISPriceAndClockAndAttemptsOncePerDay(t *testing.T) {
	for _, tc := range []struct {
		name, providerPrice, clock, expected, axis string
		fail                                       bool
		afterEvidence                              bool
	}{
		{"verified", "1110000", "152959", closedBookVerified, "krx", false, false},
		{"different price", "1111000", "152959", closedBookUnverified, "krx", false, false},
		{"between sessions", "1110000", "153001", closedBookUnverified, "krx", false, false},
		{"verified aftermarket", "1111000", "195959", closedBookVerified, "krx", false, true},
		{"aftermarket wrong basis", "1110000", "195959", closedBookUnverified, "krx", false, true},
		{"aftermarket missing evidence", "1110000", "195959", closedBookUnverified, "krx", false, false},
		{"provider failure", "1110000", "152959", closedBookFailed, "krx", true, false},
		{"NXT last session", "1112000", "195959", closedBookVerified, "nxt", false, false},
		{"unified last session", "1113000", "195959", closedBookVerified, "unified", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := closedDisplaySources()
			marketCode := map[string]string{"krx": "J", "nxt": "NX", "unified": "UN"}[tc.axis]
			if tc.axis != "krx" {
				price, err := strconv.ParseFloat(tc.providerPrice, 64)
				if err != nil {
					t.Fatal(err)
				}
				data.rows[preopenKey(chartCacheKey{Market: "kr", Axis: marketCode, Session: marketCode, Timeframe: "D"})] =
					[]chartCacheBar{preopenBar("2026-11-27T00:00:00Z", price, 300)}
			}
			core := httptest.NewServer(http.HandlerFunc(data.serve))
			defer core.Close()
			var calls atomic.Int32
			kisServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/oauth2/tokenP" {
					fmt.Fprintf(w, `{"access_token":"fixture-token","access_token_token_expired":%q}`, time.Now().In(kstZone).Add(2*time.Hour).Format("2006-01-02 15:04:05"))
					return
				}
				calls.Add(1)
				if r.Method != "GET" || r.URL.Path != "/uapi/domestic-stock/v1/quotations/inquire-asking-price-exp-ccn" ||
					r.Header.Get("tr_id") != "FHKST01010200" || r.URL.Query().Get("FID_COND_MRKT_DIV_CODE") != marketCode ||
					r.URL.Query().Get("FID_INPUT_ISCD") != "000660" {
					t.Errorf("wrong KIS tuple: %s %s %s", r.Method, r.URL, r.Header.Get("tr_id"))
				}
				if tc.fail {
					http.Error(w, "synthetic upstream failure", http.StatusBadGateway)
					return
				}
				book := map[string]string{"aspr_acpt_hour": tc.clock, "total_bidp_rsqn": "11", "total_askp_rsqn": "17"}
				for i := 1; i <= 10; i++ {
					suffix := strconv.Itoa(i)
					book["askp"+suffix], book["bidp"+suffix] = "1111000", "1110000"
					book["askp_rsqn"+suffix], book["bidp_rsqn"+suffix] = "17", "11"
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"rt_cd": "0", "output1": book,
					"output2": map[string]string{"stck_prpr": tc.providerPrice, "stck_shrn_iscd": "000660"}})
			}))
			defer kisServer.Close()
			cfg := &config.Config{MyApp: "closed-book-" + tc.name, MySec: "synthetic", ProdUrl: kisServer.URL}
			d := preopenDeps(t, "kr", core.URL)
			d.KIS = kis.NewClient(auth.NewManager(cfg))
			d.OrderAuthority.Calendar = closedDisplayCalendar()
			now := time.Date(2026, 11, 27, 14, 0, 0, 0, kstZone)
			d.OrderAuthority.Now = func() time.Time { return now }
			stored := swp12BookRecord()
			stamp := "2026-11-16T06:56:53Z"
			stored.Symbol, stored.PriceDate, stored.QuotedAt = "000660", "2026-11-16", &stamp
			stored.QuoteAxis = tc.axis
			stored.ObservedAt, stored.DurableAt = stamp, stamp
			stored.Payload["shcode"], stored.Payload["date"], stored.Payload["hotime"] = "000660", "20261116", "155653"
			stored.Payload[tc.axis+"_ask_volumes"], stored.Payload[tc.axis+"_bid_volumes"] = "[3]", "[2]"
			other := stored
			other.QuoteAxis, other.Symbol = "nxt", "000661"
			other.Payload = maps.Clone(stored.Payload)
			other.Payload["shcode"] = "000661"
			records := []marketdata.LastKnownRecord{stored, other}
			if tc.afterEvidence {
				records = append(records, n14BRecord("kr", "000660", "krx", "2026-11-27", "2026-11-27T10:59:59Z", 1111000))
			}
			d.LastKnownQuotes = n14BWriteRecords(t, records...)
			app := fiber.New()
			app.Get("/book", marketRedisOrderbook(d))
			read := func(code string) lastKnownOrderbookDTO {
				t.Helper()
				resp, err := app.Test(httptest.NewRequest("GET", "/book?market=kr&venue="+tc.axis+"&include_stale=true&codes="+code, nil), testWaitLimitMS(t))
				if err != nil {
					t.Fatal(err)
				}
				defer resp.Body.Close()
				var out struct {
					Orderbooks []lastKnownOrderbookDTO `json:"orderbooks"`
				}
				if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || len(out.Orderbooks) != 1 {
					t.Fatalf("unexpected response status %d: %+v %v", resp.StatusCode, out, err)
				}
				return out.Orderbooks[0]
			}
			if q := read("000660"); q.StaleReason != "last_known_snapshot" || calls.Load() != 0 {
				t.Fatalf("open request entered close lookup: %+v calls=%d", q, calls.Load())
			}
			now = now.Add(4 * time.Hour)
			if q := read("000660"); q.StaleReason != "last_known_snapshot" || calls.Load() != 0 {
				t.Fatalf("live aftermarket entered close lookup: %+v calls=%d", q, calls.Load())
			}
			now = time.Date(2026, 11, 28, 23, 59, 59, 0, kstZone)
			for i := 0; i < 2; i++ {
				got := read("000660")
				if got.StaleReason != tc.expected || got.QuotedAt == nil || calls.Load() != 1 ||
					got.QueryFailed != tc.fail {
					t.Fatalf("attempt %d: %+v calls=%d", i, got, calls.Load())
				}
				if tc.expected == closedBookVerified {
					wantStamp, wantSession := "2026-11-27T06:29:59Z", "regular"
					if tc.clock == "195959" {
						wantStamp, wantSession = "2026-11-27T10:59:59Z", "after"
					}
					if got.PriceDate != "2026-11-27" || *got.QuotedAt != wantStamp ||
						got.AskPrices[0] != 1111000 || got.QuoteAxis != tc.axis || got.ClosingSession != wantSession || !got.DisplayOnly {
						t.Fatalf("wrong close book: %+v", got)
					}
				} else if *got.QuotedAt != stamp || got.PriceDate != "2026-11-16" {
					t.Fatalf("failed or unverified result lost the actual stored clock: %+v", got)
				}
				now = now.Add(2 * time.Second)
			}
			if tc.fail {
				d.RetainedHistory = nil // no trusted closing price for this lookup
				if got := read("000661"); got.Present || got.QuoteAxis != "krx" {
					t.Fatalf("another axis's stored book was returned: %+v", got)
				}
			}
		})
	}
}

// #113: a next-trading-day real-time book (opening call auction) is not the
// previous close and must survive the closed-book verification step.
func TestClosedBookKeepsLaterTradingDayRealtimeBook(t *testing.T) {
	const code = "005930"
	auction := "2026-12-07T23:53:10Z"
	scope := lastKnownClosedSession{
		start: time.Date(2026, 12, 7, 9, 0, 0, 0, kstZone),
		end:   time.Date(2026, 12, 7, 15, 30, 0, 0, kstZone),
	}
	book := func(kind, priceDate string, present bool) lastKnownOrderbookDTO {
		return lastKnownOrderbookDTO{
			Orderbook: marketdata.Orderbook{Code: code, Market: "kr", Axis: "krx", Present: present,
				Hotime: "085310", Date: "20261208", TZ: "Asia/Seoul"},
			Kind: kind, QuoteAxis: "krx", Source: "ls-redis", PriceDate: priceDate,
			QuotedAt: &auction, DisplayOnly: true,
		}
	}
	auctionAt := time.Date(2026, 12, 8, 8, 53, 10, 0, kstZone)
	for _, tc := range []struct {
		name   string
		now    time.Time
		stored lastKnownOrderbookDTO
		kept   bool
	}{
		{"next trading day auction tick", auctionAt, book("live_tick", "2026-12-08", true), true},
		{"previous close snapshot", auctionAt, book("snapshot", "2026-12-07", true), false},
		{"absent previous book", auctionAt, book("snapshot", "2026-12-07", false), false},
		{"malformed price date", auctionAt, book("live_tick", "20261208", true), false},
		{"same trading day live tick", time.Date(2026, 12, 7, 18, 0, 5, 0, kstZone), book("live_tick", "2026-12-07", true), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			core := httptest.NewServer(http.HandlerFunc(closedDisplaySources().serve))
			t.Cleanup(core.Close)
			var calls atomic.Int32
			kisServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/oauth2/tokenP" {
					fmt.Fprintf(w, `{"access_token":"fixture-token","access_token_token_expired":%q}`, tc.now.In(kstZone).Add(time.Hour).Format("2006-01-02 15:04:05"))
					return
				}
				calls.Add(1)
				http.Error(w, "unexpected closed book lookup", http.StatusBadGateway)
			}))
			t.Cleanup(kisServer.Close)
			d := preopenDeps(t, "kr", core.URL)
			d.OrderAuthority.Calendar = closedDisplayCalendar()
			d.OrderAuthority.Now = func() time.Time { return tc.now }
			d.LastKnownQuotes = nil
			d.KIS = kis.NewClient(auth.NewManager(&config.Config{MyApp: "113-" + tc.name, MySec: "synthetic", ProdUrl: kisServer.URL}))
			cache := &closedBookLookups{}
			got := lastKnownClosedBook(context.Background(), d, cache, "krx", code, tc.stored, scope, tc.now)
			if tc.kept {
				if got.StaleReason != "" || got.Kind != "live_tick" || got.Source != "ls-redis" ||
					got.PriceDate != "2026-12-08" || got.QueryFailed || len(cache.latest) != 0 || calls.Load() != 0 {
					t.Fatalf("auction tick was replaced: %+v calls=%d cache=%d", got, calls.Load(), len(cache.latest))
				}
				return
			}
			if got.StaleReason != closedBookUnverified || got.QueryFailed {
				t.Fatalf("existing close verification was skipped: %+v", got)
			}
		})
	}
}
