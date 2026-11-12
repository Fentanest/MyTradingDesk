package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
	portfoliomodel "github.com/koreainvestment/open-trading-api/api-gateway-go/portfolio"
	pricingmodel "github.com/koreainvestment/open-trading-api/api-gateway-go/pricing"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/ussession"
)

func n14IProjectionAt(t *testing.T, deps *Deps, request projectionRequest, at time.Time) (projectionResponse, int) {
	t.Helper()
	app := fiber.New()
	app.Post("/projection", func(c *fiber.Ctx) error { return projectPortfolioCostsAt(c, deps, at) })
	raw, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	response, err := app.Test(httptest.NewRequest(http.MethodPost, "/projection", bytes.NewReader(raw)), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var envelope struct {
		Data projectionResponse `json:"data"`
	}
	_ = json.NewDecoder(response.Body).Decode(&envelope)
	return envelope.Data, response.StatusCode
}

func n14IEnableFixturePricing(t *testing.T, deps *Deps, accountRef string) {
	t.Helper()
	deps.PricingSettings.SetKnownAccounts(map[string]string{accountRef: "kiwoom"})
	for _, rowID := range []string{"kiwoom.kr.stock.krx", "kiwoom.kr.stock.nxt"} {
		if _, err := deps.PricingSettings.SavePatch(accountRef, "kiwoom", rowID, map[string]string{"/notional_rate": "0.0002"}); err != nil {
			t.Fatal(err)
		}
	}
}

type n14ICalendar map[string]marketCalendarLedgerEntry

func (calendar n14ICalendar) MarketLiveEntry(market, venue, date string) (marketCalendarLedgerEntry, error) {
	entry, ok := calendar[market+":"+venue+":"+date]
	if !ok {
		return marketCalendarLedgerEntry{}, fmt.Errorf("calendar_unverified")
	}
	return entry, nil
}

func n14ICalendarEntry(market, venue, date, state string) marketCalendarLedgerEntry {
	return marketCalendarLedgerEntry{
		Market: market, Venue: venue, Date: date, State: state, Basis: "confirmed",
		Proof: marketCalendarProof{ProofID: market + "-" + venue + "-" + date},
	}
}

func n14IAddCalendarDays(calendar n14ICalendar, market, venue string, states map[string]string) {
	for date, state := range states {
		calendar[market+":"+venue+":"+date] = n14ICalendarEntry(market, venue, date, state)
	}
}

func n14IProjectionRequest(accountRef, venue, market, axis, state string) projectionRequest {
	return projectionRequest{
		AccountRef: accountRef, VenueAxis: venue, ValuationBasis: "display",
		AxisStates: []projectionAxisStateRequest{{Market: market, Axis: axis, State: state}},
	}
}

func n14ICandleServer(t *testing.T, candles []storeCandleRow) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost && r.URL.Path == "/api/history-cache" {
			var input struct {
				Key  chartCacheKey `json:"key"`
				From string        `json:"from"`
				To   string        `json:"to"`
				AsOf string        `json:"as_of"`
			}
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			out := chartCacheResponse{Key: input.Key, Source: "KIS", AsOf: input.AsOf, Health: "healthy", Verified: true, Bars: []chartCacheBar{}}
			for _, candle := range candles {
				day, err := time.Parse("2006-01-02", candle.Date)
				if err != nil {
					t.Error(err)
					continue
				}
				bar := chartCacheBar{State: "Closed", Settlement: day.Unix()}
				bar.Candle.Ts, bar.Candle.Close, bar.Candle.Volume = day.Unix(), candle.Close, candle.Volume
				if input.Key.Timeframe == "30m" {
					if candle.Date < input.From || candle.Date > input.To {
						continue
					}
					closeAt := time.Date(day.Year(), day.Month(), day.Day(), 15, 30, 0, 0, kstZone)
					bar = f1Bar(closeAt, candle.Close)
				}
				out.Bars = append(out.Bars, bar)
			}
			_ = json.NewEncoder(w).Encode(out)
			return
		}
		t.Errorf("unexpected store hop: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}))
}

func n14IWriteLastKnown(t *testing.T, root, price, priceDate, quotedAt string) *marketdata.LastKnownReader {
	t.Helper()
	if err := os.MkdirAll(root, 0o750); err != nil {
		t.Fatal(err)
	}
	record := marketdata.LastKnownRecord{
		SchemaVersion: marketdata.LastKnownSchema, AssetKind: "equity", Market: "kr", Symbol: "005930",
		QuoteAxis: "krx", RecordKind: "trade", OriginalMarket: "kospi", PriceDate: priceDate,
		QuotedAt: &quotedAt, ObservedAt: quotedAt, DurableAt: quotedAt,
		Payload: map[string]string{"shcode": "005930", "kind": "trade", "price": price},
	}
	raw, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "journal.jsonl"), append(raw, '\n'), 0o640); err != nil {
		t.Fatal(err)
	}
	return marketdata.NewLastKnownReader(root)
}

func TestN14IDisplayServerReselectsClosedDailyCloseAndDerivesDirection(t *testing.T) {
	deps, _, accountRef := pricingFixtureDeps(t)
	n14IEnableFixturePricing(t, deps, accountRef)
	calendar := n14ICalendar{}
	for _, venue := range []string{"krx", "nxt"} {
		for date, state := range map[string]string{
			"20260918": calendarRuleOpen,
			"20260919": calendarRuleClosed,
			"20260920": calendarRuleClosed,
			"20260921": calendarRuleOpen,
		} {
			entry := n14ICalendarEntry("kr", venue, date, state)
			entry.Basis = "rule_projected"
			calendar["kr:"+venue+":"+date] = entry
		}
	}
	deps.OrderAuthority = &OrderAuthority{Calendar: calendar}
	server := n14ICandleServer(t, []storeCandleRow{
		{Date: "2026-09-17", Open: 110000, High: 110000, Low: 110000, Close: 110000, Volume: 1},
		{Date: "2026-09-18", Open: 90000, High: 90000, Low: 90000, Close: 90000, Volume: 1},
	})
	defer server.Close()
	deps.RustEngine = server.URL
	quotedAt := "2026-09-18T04:59:00Z"
	deps.LastKnownQuotes = n14IWriteLastKnown(t, t.TempDir(), "100000", "2026-09-18", quotedAt)

	openAt := time.Date(2026, 9, 18, 5, 0, 0, 0, time.UTC)
	openResult, status := n14IProjectionAt(t, deps, n14IProjectionRequest(accountRef, "J", "kr", "J", "closed"), openAt)
	if status != http.StatusOK || len(openResult.Projections) != 2 {
		t.Fatal(status, openResult)
	}
	openRow := openResult.Projections[0]
	if openRow.Source != "feed_snapshot" || openRow.AxisState != "open" || openRow.ProjectionPrice == nil || *openRow.ProjectionPrice != "100000" {
		t.Fatalf("open source=%+v", openRow)
	}

	closedAt := time.Date(2026, 9, 18, 7, 0, 0, 0, time.UTC)
	closedResult, status := n14IProjectionAt(t, deps, n14IProjectionRequest(accountRef, "J", "kr", "J", "open"), closedAt)
	if status != http.StatusOK || closedResult.NextRevaluationState != "scheduled" || closedResult.NextRevaluationAt == nil {
		t.Fatal(status, closedResult)
	}
	row := closedResult.Projections[0]
	if row.Source != "daily_close" || row.AxisState != "closed" || row.PriceDate != "2026-09-18" || row.PrevClose == nil || *row.PrevClose != "110000" || row.DayChangeDirection != "down" {
		t.Fatalf("closed source/direction=%+v", row)
	}
	want := time.Date(2026, 9, 21, 0, 0, 0, 0, time.UTC).Format(time.RFC3339Nano)
	if *closedResult.NextRevaluationAt != want {
		t.Fatalf("next=%s want=%s", *closedResult.NextRevaluationAt, want)
	}
}

func TestN14IClosedProjectionRequiresCurrentTradingDateDailyClose(t *testing.T) {
	for _, tc := range []struct {
		name       string
		storeDate  string
		wantSource string
		wantPrice  string
	}{
		{name: "stale daily close falls back to feed", storeDate: "2026-09-17", wantSource: "feed_snapshot", wantPrice: "70900"},
		{name: "current daily close wins", storeDate: "2026-09-18", wantSource: "daily_close", wantPrice: "70500"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			deps, _, accountRef := pricingFixtureDeps(t)
			n14IEnableFixturePricing(t, deps, accountRef)
			deps.OrderAuthority = &OrderAuthority{Calendar: n6Calendar{state: map[string]string{
				"krx": "KnownOpen", "nxt": "KnownOpen",
			}}}
			server := n14ICandleServer(t, []storeCandleRow{{Date: tc.storeDate, Open: 70500, High: 70500, Low: 70500, Close: 70500, Volume: 1}})
			defer server.Close()
			deps.RustEngine = server.URL
			quotedAt := "2026-09-18T06:30:00Z"
			deps.LastKnownQuotes = n14IWriteLastKnown(t, t.TempDir(), "70900", "2026-09-18", quotedAt)

			at := time.Date(2026, 9, 18, 6, 31, 0, 0, time.UTC)
			result, status := n14IProjectionAt(t, deps, n14IProjectionRequest(accountRef, "J", "kr", "J", "closed"), at)
			if status != http.StatusOK || len(result.Projections) == 0 {
				t.Fatal(status, result)
			}
			row := result.Projections[0]
			if row.Source != tc.wantSource || row.ProjectionPrice == nil || *row.ProjectionPrice != tc.wantPrice {
				t.Fatalf("source/price=%+v", row)
			}
		})
	}
}

// With no candle, feed, or dated holding snapshot, the display path must
// expose the missing price evidence instead of manufacturing a daily close.
func TestN14IDisplayCompletelyUnpricedAxis(t *testing.T) {
	calendar := n14ICalendar{}
	n14IAddCalendarDays(calendar, "kr", "krx", map[string]string{"20260918": calendarConfirmedOpen})
	deps := &Deps{OrderAuthority: &OrderAuthority{Calendar: calendar}}
	at := time.Date(2026, 9, 18, 7, 0, 0, 0, time.UTC)
	price, state, reason := projectionDisplayPrice(context.Background(), deps,
		portfoliomodel.Account{}, portfoliomodel.Holding{Market: "kr", Symbol: "005930"},
		"J", projectionAxisStateRequest{Market: "kr", Axis: "J", State: "closed"}, at)
	if state != "closed" || reason != "price_missing" || price.TimeKnown || price.Price != "" {
		t.Fatalf("state=%q reason=%q price=%+v", state, reason, price)
	}
}

func TestN14INextTransitionSkipsKRAndUSHolidays(t *testing.T) {
	kr := n14ICalendar{}
	states := map[string]string{
		"20260918": calendarConfirmedOpen,
		"20260919": calendarConfirmedClosed,
		"20260920": calendarConfirmedClosed,
		"20260921": calendarConfirmedOpen,
	}
	n14IAddCalendarDays(kr, "kr", "krx", states)
	n14IAddCalendarDays(kr, "kr", "nxt", states)
	krAt := time.Date(2026, 9, 18, 20, 30, 0, 0, kstZone)
	for _, tc := range []struct {
		axis string
		want time.Time
	}{{"J", time.Date(2026, 9, 21, 9, 0, 0, 0, kstZone)}, {"NX", time.Date(2026, 9, 21, 8, 0, 0, 0, kstZone)}, {"UN", time.Date(2026, 9, 21, 8, 0, 0, 0, kstZone)}} {
		got, reason := nextProjectionAxisTransition(kr, "kr", tc.axis, krAt)
		if reason != "" || got == nil || !got.Equal(tc.want) {
			t.Fatalf("KR %s got=%v reason=%s want=%v", tc.axis, got, reason, tc.want)
		}
	}

	us := n14ICalendar{}
	n14IAddCalendarDays(us, "us", "regular", map[string]string{
		"20260904": calendarConfirmedOpen,
		"20260905": calendarConfirmedClosed,
		"20260906": calendarConfirmedClosed,
		"20260907": calendarConfirmedClosed,
		"20260908": calendarConfirmedOpen,
	})
	usAt := time.Date(2026, 9, 4, 16, 30, 0, 0, ussession.Location())
	got, reason := nextProjectionAxisTransition(us, "us", "regular", usAt)
	want := time.Date(2026, 9, 8, 9, 30, 0, 0, ussession.Location())
	if reason != "" || got == nil || !got.Equal(want) {
		t.Fatalf("US got=%v reason=%s want=%v", got, reason, want)
	}
}

func TestN14ICalendarAbsenceKeepsActualValuation(t *testing.T) {
	deps, _, accountRef := pricingFixtureDeps(t)
	at := time.Date(2026, 9, 21, 1, 0, 0, 0, time.UTC)
	deps.LastKnownQuotes = n14IWriteLastKnown(t, t.TempDir(), "100000", "2026-09-21", at.Format(time.RFC3339))
	result, status := n14IProjectionAt(t, deps, n14IProjectionRequest(accountRef, "J", "kr", "J", "unknown"), at)
	if status != http.StatusOK || result.NextRevaluationAt != nil || result.NextRevaluationState != "unknown" || result.NextRevaluationReason != "calendar_unavailable" {
		t.Fatal(status, result)
	}
	row := result.Projections[0]
	if row.AxisState != "unknown" || row.ProjectionPrice == nil || *row.ProjectionPrice != "100000" || row.Native.EvaluationAmount.Amount == nil || *row.Native.EvaluationAmount.Amount != "1000000" {
		t.Fatal(row)
	}
}

func TestN14IPreviousCloseWithoutPriorCandleStaysUnknown(t *testing.T) {
	deps, _, accountRef := pricingFixtureDeps(t)
	n14IEnableFixturePricing(t, deps, accountRef)
	calendar := n14ICalendar{}
	n14IAddCalendarDays(calendar, "kr", "krx", map[string]string{"20260918": calendarConfirmedOpen})
	deps.OrderAuthority = &OrderAuthority{Calendar: calendar}
	server := n14ICandleServer(t, []storeCandleRow{{Date: "2026-09-18", Open: 90000, High: 90000, Low: 90000, Close: 90000, Volume: 1}})
	defer server.Close()
	deps.RustEngine = server.URL
	at := time.Date(2026, 9, 18, 5, 0, 0, 0, time.UTC)
	quotedAt := at.Add(-time.Minute).Format(time.RFC3339Nano)
	deps.LastKnownQuotes = n14IWriteLastKnown(t, t.TempDir(), "100000", "2026-09-18", quotedAt)
	result, status := n14IProjectionAt(t, deps, n14IProjectionRequest(accountRef, "J", "kr", "J", "open"), at)
	if status != http.StatusOK || result.Projections[0].PrevClose != nil || result.Projections[0].DayChangeDirection != "unknown" {
		t.Fatal(status, result.Projections[0])
	}
}

// Only the core cache endpoint is served: any store hop fails the test.
func TestN14IPreviousCloseCacheIdentityAndReceivedValues(t *testing.T) {
	at := time.Date(2026, 9, 20, 20, 0, 0, 0, time.UTC)
	price := validatedProjectionPrice{Price: "33", PriceDate: "2026-09-20", Axis: "regular"}
	holding := portfoliomodel.Holding{Market: "us", Symbol: "AAPL", Exchange: "NASD"}
	verified, wrongAdjustment := true, false
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodPost || r.URL.Path != "/api/history-cache" {
			t.Errorf("unexpected store hop: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var input struct {
			Key     chartCacheKey `json:"key"`
			From    string        `json:"from"`
			To      string        `json:"to"`
			AsOf    string        `json:"as_of"`
			MinBars int           `json:"min_bars"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Error(err)
			return
		}
		want := chartCacheKey{"us", "NAS", "AAPL", "D", true, "regular"}
		source := "LS"
		if holding.Market == "kr" {
			want = chartCacheKey{"kr", "NX", "005930", "D", true, "NX"}
			source = "KIS"
		}
		if input.Key != want || input.To != price.PriceDate || input.AsOf != at.Format(time.RFC3339) || input.MinBars != 1 {
			t.Errorf("cache coordinate: %+v", input)
		}
		out := chartCacheResponse{Key: input.Key, Source: source, AsOf: input.AsOf, Health: "healthy", Verified: verified}
		for _, row := range []struct {
			date, state string
			close       float64
		}{
			{"2026-09-17", "Closed", 34},
			{"2026-09-18", "Forming", 35},
			{"2026-09-19", "Closed", 36},
			{"2026-09-20", "Closed", 37},
		} {
			day, _ := time.Parse("2006-01-02", row.date)
			bar := chartCacheBar{State: row.state, Settlement: day.Unix()}
			bar.Candle.Ts, bar.Candle.Close = day.Unix(), row.close
			if row.date == "2026-09-19" {
				bar.Settlement = at.Unix() + 1
			}
			out.Bars = append(out.Bars, bar)
		}
		if wrongAdjustment {
			out.Key.Adjusted = false
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	defer server.Close()
	deps := &Deps{RustEngine: server.URL}
	previous, direction, _ := projectionPreviousClose(context.Background(), deps, holding, price.Axis, price, at)
	if previous == nil || *previous != "36" || direction != "down" {
		t.Fatalf("previous=%v direction=%s", previous, direction)
	}
	deps.projectionCloses = &projectionCloseCache{} // Fresh cache to test changed provider evidence.
	verified = false
	previous, direction, _ = projectionPreviousClose(context.Background(), deps, holding, price.Axis, price, at)
	if previous == nil || *previous != "36" || direction != "down" {
		t.Fatal(previous, direction)
	}
	verified = true
	holding = portfoliomodel.Holding{Market: "kr", Symbol: "005930"}
	price.Axis = "NX"
	previous, direction, _ = projectionPreviousClose(context.Background(), deps, holding, price.Axis, price, at)
	if previous == nil || *previous != "36" || direction != "down" {
		t.Fatal(previous, direction)
	}
	deps.projectionCloses = &projectionCloseCache{} // Fresh cache to test changed provider evidence.
	wrongAdjustment = true
	previous, direction, _ = projectionPreviousClose(context.Background(), deps, holding, price.Axis, price, at)
	if previous != nil || direction != "unknown" {
		t.Fatal(previous, direction)
	}
	holding = portfoliomodel.Holding{Market: "us", Symbol: "AAPL"}
	price.Axis = "regular"
	before := calls
	previous, direction, _ = projectionPreviousClose(context.Background(), deps, holding, price.Axis, price, at)
	if previous != nil || direction != "unknown" || calls != before {
		t.Fatal(previous, direction, calls)
	}
}

func TestN14IPriceTimeUnknownIsTypedUnavailable(t *testing.T) {
	deps, _, accountRef := pricingFixtureDeps(t)
	calendar := n14ICalendar{}
	n14IAddCalendarDays(calendar, "kr", "krx", map[string]string{"20260921": calendarConfirmedOpen})
	deps.OrderAuthority = &OrderAuthority{Calendar: calendar}
	cache, _ := deps.PortfolioRefresh.Latest()
	cache.Overview.Accounts[0].AsOf = time.Time{}
	if err := deps.PortfolioOverview.Write(cache); err != nil {
		t.Fatal(err)
	}
	deps.PortfolioRefresh = portfoliomodel.NewRefreshCoordinator(nil, deps.PortfolioOverview, nil)
	at := time.Date(2026, 9, 21, 1, 0, 0, 0, time.UTC)
	result, status := n14IProjectionAt(t, deps, n14IProjectionRequest(accountRef, "J", "kr", "J", "open"), at)
	if status != http.StatusOK || result.Projections[0].Reason != "price_time_unknown" || result.Projections[0].Status != "unavailable" {
		t.Fatal(status, result.Projections)
	}
}

func TestN14IStrictBasisStillRequiresActualQuoteTime(t *testing.T) {
	contract, err := pricingmodel.LoadFile("../../contracts/cost-pricing-defaults.json")
	if err != nil {
		t.Fatal(err)
	}
	_, err = contract.Resolve(pricingmodel.ResolveInput{Broker: "kiwoom", Market: "KR", ListingBoard: "KOSPI", InstrumentType: "stock", AccountType: "any", VenueAxis: "KRX", Side: "sell", Currency: "KRW", Price: "100", Quantity: "1", PurchaseAmount: "90", CalculatedAt: time.Now().UTC(), ValuationBasis: "strict"})
	if err == nil {
		t.Fatal("strict valuation accepted a missing projection_as_of")
	}
}

func TestN14IObservedCostExpiryUsesFirstInvalidNanosecond(t *testing.T) {
	contract, err := pricingmodel.LoadFile("../../contracts/cost-pricing-defaults.json")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 9, 21, 1, 0, 0, 0, time.UTC)
	observedAt := at.Add(-10 * time.Second)
	input := pricingmodel.ResolveInput{Market: "KR", CalculatedAt: at, Observed: &pricingmodel.ObservedCost{ObservedAt: observedAt}}
	next := contract.NextRevaluationAt(input)
	want := observedAt.Add(time.Duration(contract.RuntimePolicy.BrokerProjectionTTLSeconds)*time.Second + time.Nanosecond)
	if next == nil || !next.Equal(want) {
		t.Fatal(next, want)
	}
}

func TestN14IObservedCostUpdateChangesValuationGeneration(t *testing.T) {
	deps, _, accountRef := pricingFixtureDeps(t)
	n14IEnableFixturePricing(t, deps, accountRef)
	at := time.Date(2026, 9, 21, 1, 0, 0, 0, time.UTC)
	quoted := at.Format(time.RFC3339Nano)
	request := projectionRequest{AccountRef: accountRef, VenueAxis: "J", ValuationBasis: "strict", Prices: []projectionPriceRequest{{Market: "kr", Symbol: "005930", Price: "100000", QuotedAt: &quoted, Axis: "J"}}}
	first, status := n14IProjectionAt(t, deps, request, at)
	if status != http.StatusOK {
		t.Fatal(status)
	}
	cache, _ := deps.PortfolioRefresh.Latest()
	holding := &cache.Overview.Accounts[0].Holdings[0]
	holding.BrokerProjectedCost = "2.34"
	holding.BrokerProjectionPrice = "100000"
	holding.BrokerProjectionQuantity = "10"
	holding.BrokerProjectionObservedAt = at
	holding.BrokerProjectionMode = "opaque_total"
	if err := deps.PortfolioOverview.Write(cache); err != nil {
		t.Fatal(err)
	}
	deps.PortfolioRefresh = portfoliomodel.NewRefreshCoordinator(nil, deps.PortfolioOverview, nil)
	second, status := n14IProjectionAt(t, deps, request, at)
	if status != http.StatusOK || first.ValuationGeneration == second.ValuationGeneration || first.RecalcIdentity == second.RecalcIdentity {
		t.Fatal(status, first.ValuationGeneration, second.ValuationGeneration)
	}
}

// Closed valuation and include-stale share the same dated, confirmed cache close.
func TestSplitP3M1F1CurrentCloseFromCacheOnly(t *testing.T) {
	at := time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC)
	holding := portfoliomodel.Holding{Market: "us", Symbol: "AAPL", Exchange: "NASD"}
	available := true
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodPost || r.URL.Path != "/api/history-cache" {
			t.Errorf("unexpected store hop: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var input struct {
			Key  chartCacheKey `json:"key"`
			AsOf string        `json:"as_of"`
			To   string        `json:"to"`
		}
		_ = json.NewDecoder(r.Body).Decode(&input)
		if input.Key != (chartCacheKey{"us", "NAS", "AAPL", "D", true, "regular"}) || input.AsOf != at.Format(time.RFC3339) || input.To != "2026-09-20" {
			t.Errorf("wrong current-close coordinate: %+v", input)
		}
		out := chartCacheResponse{Key: input.Key, Source: "LS", AsOf: input.AsOf, Health: "gap", Verified: true}
		for _, row := range []struct {
			date, state string
			close       float64
		}{
			{"2026-09-18", "Forming", 35},
			{"2026-09-17", "Closed", 34},
			{"2026-09-19", "Closed", 36},
			{"2026-09-21", "Closed", 37},
			{"2026-09-16", "Closed", 33},
		} {
			day, _ := time.Parse("2006-01-02", row.date)
			bar := chartCacheBar{State: row.state, Settlement: day.Unix()}
			bar.Candle.Ts, bar.Candle.Close = day.Unix(), row.close
			if row.date == "2026-09-19" {
				bar.Settlement = at.Unix() + 1
			}
			if !available {
				continue
			}
			out.Bars = append(out.Bars, bar)
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	defer server.Close()
	deps := &Deps{RustEngine: server.URL, DataRoot: t.TempDir(), OrderAuthority: &OrderAuthority{Calendar: n6Calendar{state: map[string]string{"regular": "KnownClosed"}}}}
	axis := projectionAxisStateRequest{Market: "us", Axis: "regular", State: "closed"}
	price, state, reason := projectionDisplayPrice(context.Background(), deps, portfoliomodel.Account{}, holding, "J", axis, at)
	if price.Source != "daily_close" || price.Price != "36" || price.PriceDate != "2026-09-19" || state != "closed" || reason != "" {
		t.Fatalf("latest confirmed current close: %+v %s %s", price, state, reason)
	}
	available = false
	price, _, reason = projectionDisplayPrice(context.Background(), deps, portfoliomodel.Account{}, holding, "J", axis, at)
	if price.TimeKnown || reason != "price_missing" {
		t.Fatalf("invented price: %+v %s", price, reason)
	}
	before := calls
	if _, ok, _ := lastKnownDailyCloseDTO(deps, "us", "regular", "NOEXCHANGE", "", "", at); ok || calls != before {
		t.Fatal("unknown exchange guessed or queried")
	}
}

// B1: a cold-cache latest close must not request 20 years before returning.
func TestSplitP3M1F2LatestCloseCallVolume(t *testing.T) {
	at := time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC)
	calls, pages, minuteCalls := 0, 0, 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodPost || r.URL.Path != "/api/history-cache" {
			t.Errorf("unexpected store hop: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var input struct {
			Key  chartCacheKey `json:"key"`
			From string        `json:"from"`
			To   string        `json:"to"`
			AsOf string        `json:"as_of"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Error(err)
			return
		}
		if input.Key.Timeframe == "30m" {
			minuteCalls++
			if input.Key != (chartCacheKey{"kr", "J", "005930", "30m", false, "J"}) || input.From != "2026-09-18" || input.To != input.From {
				t.Errorf("unexpected minute evidence request %+v", input)
			}
			bar := f1Bar(time.Date(2026, 9, 18, 15, 30, 0, 0, kstZone), 34)
			json.NewEncoder(w).Encode(chartCacheResponse{Key: input.Key, Source: "KIS", AsOf: input.AsOf, Health: "healthy", Verified: true, Bars: []chartCacheBar{bar}})
			return
		}
		from, _ := time.Parse("2006-01-02", input.From)
		to, _ := time.Parse("2006-01-02", input.To)
		days := int(to.Sub(from).Hours()/24) + 1
		pages += (days + 89) / 90
		if input.Key != (chartCacheKey{"kr", "J", "005930", "D", true, "J"}) || input.To != "2026-09-20" || days < 3 || days > 90 {
			t.Errorf("latest close requested excessive/wrong range: %+v (%d days)", input, days)
		}
		out := chartCacheResponse{Key: input.Key, Source: "KIS", AsOf: input.AsOf, Health: "healthy", Verified: true, ProviderCalls: 1}
		for _, date := range []string{"2026-09-17", "2026-09-18"} {
			day, _ := time.Parse("2006-01-02", date)
			bar := chartCacheBar{State: "Closed", Settlement: day.Unix()}
			bar.Candle.Ts, bar.Candle.Close, bar.Candle.Volume = day.Unix(), 34, 1
			out.Bars = append(out.Bars, bar)
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	defer server.Close()
	dto, ok, reason := lastKnownDailyCloseDTO(&Deps{RustEngine: server.URL}, "kr", "krx", "005930", "", "", at)
	if !ok || reason != "" || dto.Price == nil || *dto.Price != 34 || dto.PriceDate != "2026-09-18" || calls != 1 || pages != 1 || minuteCalls != 0 {
		t.Fatalf("latest close=%+v ok=%v reason=%s requests=%d KIS pages=%d", dto, ok, reason, calls, pages)
	}
	t.Logf("latest close: cache requests=%d, cold KIS 90-date pages=%d (baseline 82)", calls, pages)
}

// B2: the previous confirmed close survives a halt longer than 60 days.
func TestSplitP3M1F2PreviousCloseAfterLongHalt(t *testing.T) {
	at := time.Date(2026, 9, 21, 1, 0, 0, 0, time.UTC)
	available := true
	calls, pages := 0, 0
	lastFrom := ""
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodPost || r.URL.Path != "/api/history-cache" {
			t.Errorf("unexpected store hop: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var input struct {
			Key     chartCacheKey `json:"key"`
			From    string        `json:"from"`
			To      string        `json:"to"`
			AsOf    string        `json:"as_of"`
			MinBars int           `json:"min_bars"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Error(err)
			return
		}
		if input.Key != (chartCacheKey{"kr", "J", "005930", "D", true, "J"}) || input.To != "2026-09-21" || input.AsOf != at.Format(time.RFC3339) || input.MinBars != 1 || lastFrom != "" && input.From >= lastFrom {
			t.Errorf("range did not expand on the same coordinate: %+v (previous from %s)", input, lastFrom)
		}
		lastFrom = input.From
		from, _ := time.Parse("2006-01-02", input.From)
		to, _ := time.Parse("2006-01-02", input.To)
		requestPages := (int(to.Sub(from).Hours()/24) + 90) / 90
		pages += requestPages
		out := chartCacheResponse{Key: input.Key, Source: "KIS", AsOf: input.AsOf, Health: "no_trade", Verified: true, ProviderCalls: requestPages}
		if available && input.From <= "2026-06-01" {
			day, _ := time.Parse("2006-01-02", "2026-06-01")
			bar := chartCacheBar{State: "Closed", Settlement: day.Unix()}
			bar.Candle.Ts, bar.Candle.Close, bar.Candle.Volume = day.Unix(), 34, 1
			out.Bars = append(out.Bars, bar)
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	defer server.Close()
	deps := &Deps{RustEngine: server.URL}
	price := validatedProjectionPrice{Price: "33", PriceDate: "2026-09-21", Axis: "J"}
	holding := portfoliomodel.Holding{Market: "kr", Symbol: "005930"}
	previous, direction, reason := projectionPreviousClose(context.Background(), deps, holding, "J", price, at)
	if previous == nil || *previous != "34" || direction != "down" || reason != "" || calls != 3 {
		t.Fatalf("confirmed prior close 2026-06-01 must survive a long halt; previous=%v direction=%s reason=%s calls=%d", previous, direction, reason, calls)
	}
	t.Logf("long halt: prior=34 direction=down cache requests=%d cold KIS pages=%d", calls, pages)
	// An even longer unresolved halt must stop on the call budget and explain
	// the missing close, rather than silently imposing another date cutoff.
	deps.projectionCloses = &projectionCloseCache{} // Fresh cache to test changed provider evidence.
	available, lastFrom, calls, pages = false, "", 0, 0
	previous, direction, reason = projectionPreviousClose(context.Background(), deps, holding, "J", price, at)
	if previous != nil || direction != "unknown" || reason != "history_search_call_budget_exhausted" || pages > 24 {
		t.Fatalf("unresolved halt previous=%v direction=%s reason=%s requests=%d pages=%d", previous, direction, reason, calls, pages)
	}
	t.Logf("unresolved halt: cache requests=%d cold KIS pages=%d reason=%s", calls, pages, reason)
}
