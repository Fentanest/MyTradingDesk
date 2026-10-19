package handlers

import (
	"bytes"
	"context"
	"encoding/json"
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
	deps := &Deps{RustEngine: server.URL}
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
		case <-time.After(time.Second):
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
	response, err := app.Test(httptest.NewRequest(http.MethodPost, "/projection", bytes.NewReader(body)), 2000)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusGatewayTimeout || calls.Load() != 1 {
		t.Fatalf("status=%d core calls=%d", response.StatusCode, calls.Load())
	}
	select {
	case <-stopped:
	case <-time.After(time.Second):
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
	if _, status := n14IProjectionAt(t, deps, request, at); status != http.StatusConflict {
		t.Fatalf("stale in-flight batch must be rejected: %d", status)
	}
	current, _ := deps.PortfolioRefresh.Latest()
	request.HoldingGeneration = portfolioOverviewGeneration(current.Overview)
	result, status := n14IProjectionAt(t, deps, request, at)
	if request.HoldingGeneration == oldGeneration || status != http.StatusOK || result.HoldingGeneration != request.HoldingGeneration {
		t.Fatalf("new generation recovery: status=%d", status)
	}
	if len(deps.projectionCloses.entries) != 0 {
		t.Fatal("failed history response must not be cached")
	}
}
