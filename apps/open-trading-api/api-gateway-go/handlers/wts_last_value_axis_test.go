package handlers

import (
	"context"
	"encoding/json"
	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
	portfoliomodel "github.com/koreainvestment/open-trading-api/api-gateway-go/portfolio"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestLastValuePrefersRequestedAxisAndLatestReceivedDaily(t *testing.T) {
	now := time.Date(2026, 11, 12, 0, 55, 0, 0, kstZone)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Key  chartCacheKey
			AsOf string `json:"as_of"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Fatal(err)
		}
		day, _ := time.Parse("2006-01-02", "2026-11-11")
		price := map[string]float64{"J": 1291000, "NX": 1288000, "UN": 1290000, "NAS": 350}[in.Key.Axis]
		previous := chartCacheBar{State: "Closed", Settlement: day.Add(-24 * time.Hour).Unix()}
		previous.Candle.Ts = day.Add(-24 * time.Hour).Unix()
		previous.Candle.Close = 1212000
		previous.Candle.Volume = 3419722
		latest := chartCacheBar{State: "Forming", CurrentBar: true, Settlement: now.Add(time.Hour).Unix()}
		latest.Candle.Ts = day.Unix()
		latest.Candle.Close = price
		latest.Candle.Volume = 1
		json.NewEncoder(w).Encode(chartCacheResponse{Key: in.Key, Source: "KIS", AsOf: in.AsOf, Health: "healthy", Verified: true, Bars: []chartCacheBar{previous, latest}})
	}))
	defer server.Close()
	un := n14BRecord("kr", "000660", "unified", "2026-11-11", "2026-11-11T10:59:59Z", 1290000)
	nx := n14BRecord("kr", "000660", "nxt", "2026-11-11", "2026-11-11T10:50:00Z", 1287000)
	d := &Deps{RustEngine: server.URL, LastKnownQuotes: n14BWriteRecords(t, un, nx)}
	got := selectLastKnownPrice(context.Background(), d, "kr", "krx", "000660", marketdata.Quote{}, now)
	if got.Price == nil || *got.Price != 1291000 || got.PriceDate != "2026-11-11" || got.QuoteAxis != "krx" || got.Source != "daily_observation" || !got.DisplayOnly {
		t.Fatalf("KRX selected another axis/older close: %+v", got)
	}
	for _, market := range []string{"kr", "us"} {
		axes := map[string][]string{"kr": {"krx", "nxt", "unified"}, "us": {"daytime", "premarket", "regular", "after"}}[market]
		records := []marketdata.LastKnownRecord{}
		for i, axis := range axes {
			rec := n14BRecord(market, "ONE", axis, "2026-11-10", time.Date(2026, 11, 10, 1+i, 0, 0, 0, time.UTC).Format(time.RFC3339), float64(100+i))
			records = append(records, rec)
		}
		deps := &Deps{LastKnownQuotes: n14BWriteRecords(t, records...)}
		for i, axis := range axes {
			q := selectLastKnownPrice(context.Background(), deps, market, axis, "ONE", marketdata.Quote{}, now)
			if q.Price == nil || *q.Price != float64(100+i) || q.QuoteAxis != axis {
				t.Fatalf("%s/%s mismatched: %+v", market, axis, q)
			}
		}
	}
}

func TestStoredDisplayRestoresBeforeOptionalHistory(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++; http.Error(w, "slow optional history", 503) }))
	defer server.Close()
	record := n14BRecord("kr", "005930", "unified", "2026-11-11", "2026-11-11T10:59:59Z", 1290000)
	record.Payload["strength"] = "114.7"
	deps := &Deps{RustEngine: server.URL, LastKnownQuotes: n14BWriteRecords(t, record)}
	app := fiber.New()
	RegisterMarketRedis(app.Group("/api/markets/realtime"), deps)
	response, err := app.Test(httptest.NewRequest("GET", "/api/markets/realtime/prices?codes=005930&market=kr&venue=unified&include_stale=true&stored_only=true", nil), 300)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var body struct {
		Quotes []lastKnownPriceDTO `json:"quotes"`
	}
	if err = json.NewDecoder(response.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if calls != 0 || len(body.Quotes) != 1 || body.Quotes[0].Price == nil || *body.Quotes[0].Price != 1290000 || !body.Quotes[0].DisplayOnly || body.Quotes[0].Strength == nil || *body.Quotes[0].Strength != 114.7 {
		t.Fatal("restore waited for optional reads", calls, body)
	}
}

func TestSinglePointDayKeepsTheRequestedAxisPriorCurve(t *testing.T) {
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, kstZone)
	for _, market := range []string{"domestic", "overseas"} {
		session, other, symbol, exchange := "regular", "integrated", "A005930", ""
		cfg := marketTrendWatchlistConfig{Domestic: []DomesticTrendWatchlistEntry{{Code: "005930"}}}
		if market == "overseas" {
			session, other, symbol, exchange = "daytime", "after", "AAPL", "NAS"
			cfg = marketTrendWatchlistConfig{Overseas: []OverseasTrendWatchlistEntry{{Symbol: symbol, Exchange: exchange}}}
		}
		r := &MarketTrendRecorder{deps: &Deps{OrderAuthority: &OrderAuthority{Now: func() time.Time { return now }}}, root: t.TempDir(), config: map[string]marketTrendWatchlistConfig{trendConfigKey("u", "prod"): cfg}, cache: map[string]marketTrendSeriesFile{}}
		old := time.Date(2026, 11, 11, 3, 0, 0, 0, time.UTC).UnixMilli()
		for _, file := range []marketTrendSeriesFile{{Market: market, Session: session, Symbol: symbol, Exchange: exchange, Date: "2026-11-12", Points: []MarketTrendPoint{{Timestamp: now.UnixMilli(), Price: 131}}}, {Market: market, Session: session, Symbol: symbol, Exchange: exchange, Date: "2026-11-11", Points: []MarketTrendPoint{{Timestamp: old, Price: 120}, {Timestamp: old + 30000, Price: 121}}}, {Market: market, Session: other, Symbol: symbol, Exchange: exchange, Date: "2026-11-11", Points: []MarketTrendPoint{{Timestamp: old + 60000, Price: 998}, {Timestamp: old + 90000, Price: 999}}}} {
			if err := r.storeSeriesFile("u", "prod", file); err != nil {
				t.Fatal(err)
			}
		}
		got, err := r.TodaySnapshot("u", "prod", market, session, nil)
		if err != nil || len(got.Series) != 1 || got.Series[0].Session != session || got.Series[0].Date != "2026-11-11" || len(got.Series[0].Points) != 2 || got.Series[0].Points[1].Price != 121 {
			t.Fatalf("%s: %+v %v", market, got, err)
		}
	}
}

func TestLastValueObservationCacheRefreshesWithoutReplacingConfirmedPolicy(t *testing.T) {
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, kstZone)
	price, calls := 1291000.0, 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var in struct {
			Key  chartCacheKey
			AsOf string `json:"as_of"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Error(err)
		}
		// KR daily rows settle at the next day's 06:00 KST (date 21:00Z): at 11/12
		// 10:00 KST the 11/11 row is final and the 11/12 row is still forming.
		prior := f1Bar(time.Date(2026, 11, 11, 0, 0, 0, 0, time.UTC), 1200000)
		current := f1Bar(time.Date(2026, 11, 12, 0, 0, 0, 0, time.UTC), price)
		prior.Settlement += int64((21 * time.Hour) / time.Second)
		current.Settlement += int64((21 * time.Hour) / time.Second)
		current.CurrentBar, current.State = true, "Forming"
		json.NewEncoder(w).Encode(chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: "KIS", Health: "healthy", Verified: true, Bars: []chartCacheBar{prior, current}})
	}))
	defer server.Close()
	d := &Deps{RustEngine: server.URL, projectionCloses: &projectionCloseCache{}}
	read := func(at time.Time, want float64) {
		t.Helper()
		q, ok, reason := lastKnownDailyCloseDTOContext(context.Background(), d, "kr", "krx", "005930", "", "", at)
		if !ok || reason != "" || q.Price == nil || *q.Price != want || q.Source != "daily_observation" {
			t.Fatalf("%+v %v %s", q, ok, reason)
		}
	}
	read(now, 1291000)
	price = 1292000
	read(now.Add(4*time.Second), 1291000)
	if calls != 1 {
		t.Fatalf("repeat display query bypassed cache: %d", calls)
	}
	read(now.Add(6*time.Second), 1292000)
	if calls != 2 {
		t.Fatalf("updated observation hidden: %d", calls)
	}
	_, confirmed, _, reason, _ := d.projectionCloses.confirmed(context.Background(), d, portfoliomodel.Holding{Market: "kr", Symbol: "005930"}, "J", "2026-11-12", "", false, now.Add(6*time.Second))
	if reason != "" || confirmed != 1200000 || calls != 3 {
		t.Fatalf("display cache leaked into confirmed close: %v %s %d", confirmed, reason, calls)
	}
}
