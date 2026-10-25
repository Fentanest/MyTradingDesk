package handlers

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	portfoliomodel "github.com/koreainvestment/open-trading-api/api-gateway-go/portfolio"
)

// FIRST-LOAD-PF ②: a tick received while the request runs (quoted_at after the
// fixed calculated_at, as observed in production) is not a future quote.
func TestFirstLoadPFQuoteReceivedDuringRequestIsNotFuture(t *testing.T) {
	deps, _, accountRef := pricingFixtureDeps(t)
	n14IEnableFixturePricing(t, deps, accountRef)
	calendar := n14ICalendar{}
	n14IAddCalendarDays(calendar, "kr", "krx", map[string]string{"20260918": calendarConfirmedOpen})
	deps.OrderAuthority = &OrderAuthority{Calendar: calendar}
	server := n14ICandleServer(t, nil)
	defer server.Close()
	deps.RustEngine = server.URL
	at := time.Date(2026, 9, 18, 5, 0, 0, 0, time.UTC)
	quotedAt := at.Add(5 * time.Second).Format(time.RFC3339Nano)
	deps.LastKnownQuotes = n14IWriteLastKnown(t, t.TempDir(), "100000", "2026-09-18", quotedAt)
	result, status := n14IProjectionAt(t, deps, n14IProjectionRequest(accountRef, "J", "kr", "J", "open"), at)
	if status != http.StatusOK || result.Projections[0].Reason == "quote_future" || result.Projections[0].ProjectionPrice == nil {
		t.Fatal(status, result.Projections[0])
	}
}

// Counterexamples keep the true future defense: a stamp later than the read
// itself, and a later market date than calculated_at even if read meanwhile.
func TestFirstLoadPFTrueFutureQuoteStaysRejected(t *testing.T) {
	calculatedAt := time.Date(2026, 9, 18, 14, 59, 55, 0, time.UTC) // KST 09-18 23:59:55
	readAt := calculatedAt.Add(10 * time.Second)                    // KST 09-19 00:00:05
	future := func(quoted time.Time) bool {
		return priceFutureOfMarketDate(validatedProjectionPrice{QuotedAt: quoted}, "kr", calculatedAt, readAt)
	}
	if !future(readAt.Add(time.Second)) {
		t.Fatal("quote stamped after the read was accepted")
	}
	if !future(time.Date(2026, 9, 18, 15, 0, 1, 0, time.UTC)) {
		t.Fatal("next KR market date quote read during the request was accepted")
	}
	if future(calculatedAt.Add(4 * time.Second)) {
		t.Fatal("same market date quote read during the request was rejected")
	}
}

// firstLoadPFStale posts a projection and decodes the FIRST-LOAD-PF-F1 stale
// signal. rows reports whether any projection rows/totals were returned.
func firstLoadPFStale(t *testing.T, deps *Deps, request projectionRequest, at time.Time) (projectionStaleResponse, int, bool) {
	t.Helper()
	app := fiber.New()
	app.Post("/projection", func(c *fiber.Ctx) error { return projectPortfolioCostsAt(c, deps, at) })
	raw, _ := json.Marshal(request)
	response, err := app.Test(httptest.NewRequest(http.MethodPost, "/projection", bytes.NewReader(raw)), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	var envelope struct {
		Data map[string]json.RawMessage `json:"data"`
	}
	var stale struct {
		Data projectionStaleResponse `json:"data"`
	}
	if json.Unmarshal(body, &envelope) != nil || json.Unmarshal(body, &stale) != nil {
		t.Fatalf("body=%s", body)
	}
	_, rows := envelope.Data["projections"]
	_, totals := envelope.Data["native_currency_totals"]
	return stale.Data, response.StatusCode, rows || totals
}

// F1 sibling (2) counterexample: an actually changed holding quantity is still
// refused for the old generation — no rows, latest generation announced.
func TestFirstLoadPFF1ChangedHoldingStillRefused(t *testing.T) {
	deps, _, ref := pricingFixtureDeps(t)
	cache, _ := deps.PortfolioRefresh.Latest()
	old := portfolioOverviewGeneration(cache.Overview)
	cache.Overview.Accounts[0].Holdings[0].Quantity++
	cache.CompletedAt = cache.CompletedAt.Add(time.Second)
	deps.PortfolioRefresh.SeedCachePinned(cache)
	request := projectionRequest{HoldingGeneration: old, VenueAxis: "UN", Accounts: []projectionAccountRequest{{ref, nil}}}
	stale, status, rows := firstLoadPFStale(t, deps, request, time.Now().UTC())
	if status != http.StatusOK || rows || stale.Stale != "holding_generation" || stale.HoldingGeneration != portfolioOverviewGeneration(cache.Overview) || stale.HoldingGeneration == old {
		t.Fatalf("status=%d rows=%v stale=%+v", status, rows, stale)
	}
}

// Same form, pricing side: a pricing revision saved while the projection runs
// returns no rows and asks the caller to recalculate.
func TestFirstLoadPFF1PricingRevisionChangedDuringFlight(t *testing.T) {
	deps, _, ref := pricingFixtureDeps(t)
	calendar := n14ICalendar{}
	n14IAddCalendarDays(calendar, "kr", "krx", map[string]string{"20260921": calendarConfirmedOpen})
	deps.OrderAuthority = &OrderAuthority{Calendar: calendar}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = deps.PricingSettings.SavePatch(ref, "kiwoom", "kiwoom.kr.stock.krx", map[string]string{"/notional_rate": "0.0003"})
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()
	deps.RustEngine = server.URL
	stale, status, rows := firstLoadPFStale(t, deps, n14IProjectionRequest(ref, "J", "kr", "J", "open"), time.Date(2026, 9, 21, 1, 0, 0, 0, time.UTC))
	if status != http.StatusOK || rows || stale.Stale != "pricing_revision" {
		t.Fatalf("status=%d rows=%v stale=%+v", status, rows, stale)
	}
}

// F1 sibling (3): during the fast cooldown, /overview must not return an older
// fast cache than a daily_full published afterwards.
func TestFirstLoadPFF1OverviewReturnsNewerDailyFull(t *testing.T) {
	deps, _, _ := pricingFixtureDeps(t)
	cache, _ := deps.PortfolioRefresh.Latest() // fast_balance, cooldown active
	cache.Mode = portfoliomodel.RefreshDailyFull
	cache.Overview.AsOf = cache.Overview.AsOf.Add(time.Second)
	cache.CompletedAt = cache.CompletedAt.Add(time.Second)
	deps.PortfolioRefresh.SeedCachePinned(cache)
	app := fiber.New()
	RegisterPortfolioPublic(app.Group("/api/portfolio"), deps)
	response, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/portfolio/overview", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var envelope struct {
		Data portfolioPageDTO `json:"data"`
	}
	if err = json.NewDecoder(response.Body).Decode(&envelope); err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK || envelope.Data.HoldingGeneration != portfolioOverviewGeneration(cache.Overview) {
		t.Fatalf("status=%d overview served an older generation", response.StatusCode)
	}
}
