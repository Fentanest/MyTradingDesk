package handlers

import (
	"context"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
	"testing"
	"time"
)

func TestUSLastQuoteDisplayPrefersSelectedSession(t *testing.T) {
	early := n14BRecord("us", "AAPL", "regular", "2026-11-09", "2026-11-09T21:00:00Z", 347)
	late := n14BRecord("us", "AAPL", "after", "2026-11-09", "2026-11-10T00:30:00Z", 350.84)
	late.Payload["change"] = "3.84"
	late.Payload["change_pct"] = "1.11"
	d := &Deps{LastKnownQuotes: n14BWriteRecords(t, late, early)}
	now := time.Date(2026, 11, 11, 0, 0, 0, 0, time.UTC)
	for _, axis := range []string{"regular", "after", "premarket"} {
		got := selectLastKnownPrice(context.Background(), d, "us", axis, "AAPL", marketdata.Quote{}, now)
		price, sourceAxis := 350.84, "after"
		if axis == "regular" {
			price, sourceAxis = 347, "regular"
		}
		if got.Price == nil || *got.Price != price || got.QuoteAxis != sourceAxis || got.PriceDate != "2026-11-09" || !got.DisplayOnly {
			t.Fatalf("%s: %+v", axis, got)
		}
	}
	missing := selectLastKnownPrice(context.Background(), d, "us", "regular", "NEW", marketdata.Quote{}, now)
	if missing.Price != nil {
		t.Fatalf("invented observation: %+v", missing)
	}
}

func TestUSTrendLastRecordedSessionAndActualDate(t *testing.T) {
	r := &MarketTrendRecorder{root: t.TempDir(), config: map[string]marketTrendWatchlistConfig{}, cache: map[string]marketTrendSeriesFile{}}
	r.config[trendConfigKey("u", "prod")] = marketTrendWatchlistConfig{Overseas: []OverseasTrendWatchlistEntry{{Symbol: "AAPL", Exchange: "NAS"}}}
	for i, session := range []string{"regular", "after"} {
		err := r.storeSeriesFile("u", "prod", marketTrendSeriesFile{Market: "overseas", Session: session, Symbol: "AAPL", Exchange: "NAS", Date: "2026-11-09", Points: []MarketTrendPoint{{Timestamp: int64(100 + i*100), Price: 350}, {Timestamp: int64(110 + i*100), Price: 350.84}}})
		if err != nil {
			t.Fatal(err)
		}
	}
	got, err := r.TodaySnapshot("u", "prod", "overseas", "premarket", nil)
	if err != nil || len(got.Series) != 1 || got.Date != "2026-11-09" || got.Session != "after" || got.Series[0].Session != "after" || got.Series[0].Points[1].Timestamp != 210 {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestUSLastQuoteTimedAfterTradeWinsDateOnlyClose(t *testing.T) {
	price := 347.0
	close := lastKnownPriceDTO{Market: "us", Source: "daily_close", PriceDate: "2026-11-09", Price: &price}
	quoted := "2026-11-10T00:30:00Z"
	after := lastKnownPriceDTO{Market: "us", Source: "feed_snapshot", PriceDate: "2026-11-09", QuotedAt: &quoted}
	if !lastKnownDTOAfter(after, close) || lastKnownDTOAfter(close, after) {
		t.Fatal("date-only close displaced timed after-hours observation")
	}
	close.PriceDate = "2026-11-10"
	if !lastKnownDTOAfter(close, after) {
		t.Fatal("a later trading day's close must still win")
	}
}
