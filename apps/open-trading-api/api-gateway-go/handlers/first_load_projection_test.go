package handlers

import (
	"net/http"
	"testing"
	"time"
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
