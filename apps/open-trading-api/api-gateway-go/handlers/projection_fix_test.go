package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/fentanest/mytradingdesk/pkg/svckit/testkit"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	portfoliomodel "github.com/koreainvestment/open-trading-api/api-gateway-go/portfolio"
)

func TestProjectionFixCloseCacheCoordinatesAndMarketMidnight(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		call := calls.Add(1)
		var input struct {
			Key  chartCacheKey `json:"key"`
			AsOf string        `json:"as_of"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Error(err)
			return
		}
		day := time.Date(2026, 10, 16, 0, 0, 0, 0, time.UTC)
		bar := chartCacheBar{State: "Closed", Settlement: day.Unix()}
		bar.Candle.Ts, bar.Candle.Close = day.Unix(), float64(call)
		source := "KIS"
		if input.Key.Market == "us" {
			source = "LS"
		}
		_ = json.NewEncoder(w).Encode(chartCacheResponse{Key: input.Key, Source: source, AsOf: input.AsOf, Verified: true, Health: "healthy", Bars: []chartCacheBar{bar}})
	}))
	defer server.Close()
	deps := &Deps{RustEngine: server.URL, projectionCloses: &projectionCloseCache{}}
	at := time.Date(2026, 10, 19, 14, 59, 59, 0, time.UTC)
	lookup := func(market, symbol, exchange, axis, date string, now time.Time, want string, count int32) {
		t.Helper()
		value, _, reason := projectionPreviousClose(context.Background(), deps,
			portfoliomodel.Holding{Market: market, Symbol: symbol, Exchange: exchange}, axis,
			validatedProjectionPrice{Price: "100", PriceDate: date, Axis: axis}, now)
		if value == nil || *value != want || reason != "" || calls.Load() != count {
			t.Fatalf("value=%v reason=%s calls=%d want=%s/%d", value, reason, calls.Load(), want, count)
		}
	}
	lookup("kr", "005930", "", "J", "2026-10-19", at, "1", 1)
	lookup("kr", "005930", "", "J", "2026-10-19", at, "1", 1)
	lookup("kr", "005930", "", "NX", "2026-10-19", at, "2", 2)
	lookup("kr", "000660", "", "J", "2026-10-19", at, "3", 3)
	lookup("us", "AAPL", "NAS", "regular", "2026-10-19", at, "4", 4)
	lookup("us", "AAPL", "NYS", "regular", "2026-10-19", at, "5", 5)
	// KST midnight expires KR, but not the US entry (still Oct 19 in New York).
	lookup("kr", "005930", "", "J", "2026-10-19", at.Add(2*time.Second), "6", 6)
	lookup("us", "AAPL", "NAS", "regular", "2026-10-19", at.Add(2*time.Second), "4", 6)
	// A changed price date is distinct even during the same market day.
	lookup("us", "AAPL", "NAS", "regular", "2026-10-18", at.Add(2*time.Second), "7", 7)
	lookup("us", "AAPL", "NAS", "regular", "2026-10-19", time.Date(2026, 10, 20, 4, 0, 0, 0, time.UTC), "8", 8)
}

func TestProjectionFixRequestCancellationStopsCoreAndRemainingHoldings(t *testing.T) {
	deps, _, ref := pricingFixtureDeps(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var calls atomic.Int32
	stopped := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		cancel() // Same cancellation signal as a cancellation-aware HTTP ingress.
		select {
		case <-r.Context().Done():
			close(stopped)
		case <-time.After(testWaitLimit(t)):
			t.Error("core HTTP request did not cancel")
		}
	}))
	defer server.Close()
	deps.RustEngine = server.URL
	calendar := n14ICalendar{}
	n14IAddCalendarDays(calendar, "kr", "krx", map[string]string{"20260921": calendarConfirmedOpen})
	deps.OrderAuthority = &OrderAuthority{Calendar: calendar}
	app := fiber.New()
	app.Post("/projection", func(c *fiber.Ctx) error {
		c.SetUserContext(ctx)
		return projectPortfolioCostsAt(c, deps, time.Date(2026, 9, 21, 1, 0, 0, 0, time.UTC))
	})
	body, _ := json.Marshal(n14IProjectionRequest(ref, "KRX", "kr", "J", "open"))
	response, err := app.Test(httptest.NewRequest(http.MethodPost, "/projection", bytes.NewReader(body)), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK || calls.Load() != 1 {
		t.Fatalf("status=%d core calls=%d", response.StatusCode, calls.Load())
	}
	select {
	case <-stopped:
	case <-time.After(testWaitLimit(t)):
		t.Fatal("core cancellation missing")
	}
	if len(deps.projectionCloses.entries) != 0 {
		t.Fatal("cancelled lookup was cached")
	}
}

func TestProjectionFixOverviewChangesDuringFlightThenNewGenerationSucceeds(t *testing.T) {
	deps, _, ref := pricingFixtureDeps(t)
	cache, _ := deps.PortfolioRefresh.Latest()
	oldGeneration := portfolioOverviewGeneration(cache.Overview)
	calendar := n14ICalendar{}
	n14IAddCalendarDays(calendar, "kr", "krx", map[string]string{"20260921": calendarConfirmedOpen})
	deps.OrderAuthority = &OrderAuthority{Calendar: calendar}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			// Publish a new overview while the projection is waiting for core.
			cache.Overview.AsOf = cache.Overview.AsOf.Add(time.Second)
			cache.CompletedAt = cache.CompletedAt.Add(time.Second)
			deps.PortfolioRefresh.SeedCachePinned(cache)
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()
	deps.RustEngine = server.URL
	request := n14IProjectionRequest(ref, "J", "kr", "J", "open")
	request.HoldingGeneration = oldGeneration
	at := time.Date(2026, 9, 21, 1, 0, 0, 0, time.UTC)
	current, _ := deps.PortfolioRefresh.Latest()
	// FIRST-LOAD-PF-F1: refused without rows; the latest generation is announced.
	if stale, status, rows := firstLoadPFStale(t, deps, request, at); status != http.StatusOK || rows || stale.Stale != "holding_generation" || stale.HoldingGeneration == oldGeneration {
		t.Fatalf("stale in-flight batch must be rejected: %d rows=%v %+v", status, rows, stale)
	}
	current, _ = deps.PortfolioRefresh.Latest()
	request.HoldingGeneration = portfolioOverviewGeneration(current.Overview)
	result, status := n14IProjectionAt(t, deps, request, at)
	if request.HoldingGeneration == oldGeneration || status != http.StatusOK || result.HoldingGeneration != request.HoldingGeneration {
		t.Fatalf("new generation recovery: status=%d", status)
	}
	if len(deps.projectionCloses.entries) != 0 {
		t.Fatal("failed history response must not be cached")
	}
}

func TestProjectionFixF1DeadlineReturnsCompletedRowsAndUnconfirmedRemainder(t *testing.T) {
	deps, _, ref := pricingFixtureDeps(t)
	n14IEnableFixturePricing(t, deps, ref)
	cache, _ := deps.PortfolioRefresh.Latest()
	extra := cache.Overview.Accounts[0].Holdings[1]
	extra.Symbol = "035420"
	cache.Overview.Accounts[0].Holdings = append(cache.Overview.Accounts[0].Holdings, extra)
	deps.PortfolioRefresh.SeedCachePinned(cache)
	firstSymbol := cache.Overview.Accounts[0].Holdings[0].Symbol
	deps.OrderAuthority = &OrderAuthority{Calendar: n6Calendar{state: map[string]string{"krx": "KnownOpen", "nxt": "KnownOpen"}}}
	at := time.Date(2026, 9, 21, 10, 0, 0, 0, time.UTC)
	var calls atomic.Int32
	// The shared request budget runs out while the second holding's lookup is
	// in flight: the deadline is expired when that lookup arrives, after the
	// first holding completed, instead of after a fixed 1s that a loaded host
	// could spend before core is ever called.
	ctx := testkit.NewManualDeadline(context.Background())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var input struct {
			Key  chartCacheKey `json:"key"`
			AsOf string        `json:"as_of"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Error(err)
			return
		}
		if input.Key.Symbol != firstSymbol {
			ctx.Expire()
			select {
			case <-r.Context().Done():
			case <-time.After(testWaitLimit(t)):
				t.Error("deadline did not cancel core lookup")
			}
			return
		}
		out := chartCacheResponse{Key: input.Key, Source: "KIS", AsOf: input.AsOf, Verified: true, Health: "healthy"}
		for _, date := range []string{"2026-09-18", "2026-09-21"} {
			day, _ := time.Parse("2006-01-02", date)
			bar := chartCacheBar{State: "Closed", Settlement: day.Unix()}
			bar.Candle.Ts, bar.Candle.Close = day.Unix(), 100000
			if input.Key.Timeframe == "30m" {
				if date != "2026-09-21" {
					continue
				}
				bar = f1Bar(time.Date(2026, 9, 21, 15, 30, 0, 0, kstZone), 100000)
			}
			out.Bars = append(out.Bars, bar)
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	defer server.Close()
	deps.RustEngine = server.URL
	// An expiring parent deadline exercises the same shared request budget without a 30s test.
	defer ctx.Expire()
	app := fiber.New()
	app.Post("/projection", func(c *fiber.Ctx) error { c.SetUserContext(ctx); return projectPortfolioCostsAt(c, deps, at) })
	request := n14IProjectionRequest(ref, "J", "kr", "J", "closed")
	request.AccountRef = ""
	request.Accounts = []projectionAccountRequest{{AccountRef: ref}}
	request.HoldingGeneration = portfolioOverviewGeneration(cache.Overview)
	raw, _ := json.Marshal(request)
	response, err := app.Test(httptest.NewRequest(http.MethodPost, "/projection", bytes.NewReader(raw)), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var envelope struct {
		Data projectionResponse `json:"data"`
	}
	if err := json.NewDecoder(response.Body).Decode(&envelope); err != nil {
		t.Fatal(err)
	}
	result := envelope.Data
	if response.StatusCode != http.StatusOK || ctx.Err() != context.DeadlineExceeded || len(result.Projections) != 3 || calls.Load() != 4 {
		t.Fatalf("status=%d deadline=%v rows=%d calls=%d", response.StatusCode, ctx.Err(), len(result.Projections), calls.Load())
	}
	first := result.Projections[0]
	if first.Status != "available" || first.ProjectionPrice == nil || *first.ProjectionPrice != "100000" || first.ProjectedAfterCostReturnPct == nil || first.Native.EvaluationAmount.Amount == nil {
		t.Fatalf("completed row lost: %+v", first)
	}
	for _, row := range result.Projections[1:] {
		if row.Status != "unavailable" || row.Reason != "time_budget_exhausted" || row.Native.EvaluationAmount.Amount != nil || row.ProjectedAfterCostReturnPct != nil {
			t.Fatalf("unconfirmed row: %+v", row)
		}
	}
	for _, total := range []portfoliomodel.NativeTotal{result.NativeTotals[0], result.AccountValuations[0].NativeTotals[0]} {
		if total.EvaluationAmount.Status != "partial" || total.EvaluationAmount.Amount == nil || *total.EvaluationAmount.Amount != "1000000" || total.EvaluationAmount.MissingCount != 2 || total.ProjectedLiquidationCost.Status != "partial" {
			t.Fatalf("completed holding subtotal must survive the deadline: %+v", total)
		}
	}
}

func TestProjectionFixF1ClosedPriceCacheKeepsDatePolicySeparate(t *testing.T) {
	var calls atomic.Int32
	delegate := n14ICandleServer(t, []storeCandleRow{{Date: "2026-09-18", Close: 90}, {Date: "2026-09-21", Close: 100}})
	defer delegate.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		delegate.Config.Handler.ServeHTTP(w, r)
	}))
	defer server.Close()
	deps := &Deps{RustEngine: server.URL, projectionCloses: &projectionCloseCache{}}
	deps.OrderAuthority = &OrderAuthority{Calendar: n6Calendar{state: map[string]string{"krx": "KnownOpen", "nxt": "KnownOpen"}}}
	holding := portfoliomodel.Holding{Market: "kr", Symbol: "005930"}
	axis := projectionAxisStateRequest{Market: "kr", Axis: "J", State: "closed"}
	at := time.Date(2026, 9, 21, 10, 0, 0, 0, time.UTC)
	for i := 0; i < 2; i++ {
		price, state, reason := projectionDisplayPrice(context.Background(), deps, portfoliomodel.Account{}, holding, "J", axis, at.Add(time.Duration(i)*time.Minute))
		if reason != "" || state != "closed" || price.Price != "100" || price.PriceDate != "2026-09-21" {
			t.Fatalf("price=%+v state=%s reason=%s", price, state, reason)
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("closed price was not cached: %d", calls.Load())
	}
	// Prior-close semantics must not reuse the current close from the same date/axis.
	previous, _, reason := projectionPreviousClose(context.Background(), deps, holding, "J", validatedProjectionPrice{Price: "100", PriceDate: "2026-09-21", Axis: "J"}, at)
	if reason != "" || previous == nil || *previous != "90" || calls.Load() != 3 {
		t.Fatal("current and previous closes collided")
	}
	// A pre-open permissive lookup and an after-close exact-date lookup are distinct.
	_, _, _, _, _ = deps.projectionCloses.confirmed(context.Background(), deps, holding, "J", "2026-09-21", "2026-09-21", false, at)
	if calls.Load() != 4 {
		t.Fatal("required date policy collided")
	}
	_, _, _ = projectionDisplayPrice(context.Background(), deps, portfoliomodel.Account{}, holding, "J", axis, at.Add(6*time.Hour))
	if calls.Load() != 6 {
		t.Fatal("KST midnight did not expire display close")
	}
}

func TestProjectionProviderFailureCarriesDailyRowsAndPreviousCloseReason(t *testing.T) {
	now := time.Date(2026, 11, 12, 17, 30, 0, 0, lastKnownMarketLocation("us"))
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Key  chartCacheKey
			AsOf string `json:"as_of"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		_ = json.NewEncoder(w).Encode(chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: "LS", Health: "query_failed", ProviderCalls: 1,
			Bars: []chartCacheBar{preopenBar("2026-11-11T00:00:00Z", 100, 10), preopenBar("2026-11-12T00:00:00Z", 110, 12)}})
	}))
	defer core.Close()
	d := preopenDeps(t, "us", core.URL)
	d.OrderAuthority.Calendar = n6Calendar{state: map[string]string{"regular": "KnownOpen"}}
	want := "history_provider_query_failed"
	quote, ok, reason := cachedLastKnownDailyCloseDTO(context.Background(), d, d.projectionCloses, "us", "regular", "AAPL", "NAS", "", now)
	if !ok || quote.Price == nil || *quote.Price != 110 || !quote.QueryFailed || reason != want || quote.DailyCloseReason != want {
		t.Fatalf("confirmed close lost the value or provider status: %+v ok=%t reason=%q", quote, ok, reason)
	}
	holding := portfoliomodel.Holding{Market: "us", Symbol: "AAPL", Exchange: "NAS"}
	prior, direction, reason := projectionPreviousClose(context.Background(), d, holding, "regular",
		validatedProjectionPrice{Axis: "regular", PriceDate: "2026-11-12", Price: "110"}, now)
	if prior != nil || direction != "unknown" || reason != want {
		t.Fatalf("previous close disguised a provider failure: previous=%v direction=%q reason=%q", prior, direction, reason)
	}
}
