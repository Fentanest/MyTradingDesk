package handlers

import (
	"context"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
	"testing"
	"time"
)

func TestKRLastRecordedTrendAfterMidnightAndWeekend(t *testing.T) {
	now := time.Date(2026, 11, 12, 0, 42, 0, 0, kstZone)
	r := &MarketTrendRecorder{deps: &Deps{OrderAuthority: &OrderAuthority{Now: func() time.Time { return now }}}, root: t.TempDir(), config: map[string]marketTrendWatchlistConfig{}, cache: map[string]marketTrendSeriesFile{}}
	r.config[trendConfigKey("u", "prod")] = marketTrendWatchlistConfig{Domestic: []DomesticTrendWatchlistEntry{{Code: "000660"}, {Code: "005930"}, {Code: "NEW"}}}
	last := time.Date(2026, 11, 11, 19, 59, 0, 0, kstZone).UnixMilli()
	for _, code := range []string{"000660", "005930"} {
		for _, date := range []string{"2026-11-10", "2026-11-11"} {
			if err := r.storeSeriesFile("u", "prod", marketTrendSeriesFile{Market: "domestic", Session: "integrated", Symbol: "A" + code, Date: date, Points: []MarketTrendPoint{{Timestamp: last - 30000, Price: 120}, {Timestamp: last, Price: 129}}}); err != nil {
				t.Fatal(err)
			}
		}
	}
	// A record outside the configured list must not invent list membership.
	if err := r.storeSeriesFile("u", "prod", marketTrendSeriesFile{Market: "domestic", Session: "regular", Symbol: "AOUTSIDE", Date: "2026-11-11", Points: []MarketTrendPoint{{Timestamp: last, Price: 9}}}); err != nil {
		t.Fatal(err)
	}
	for _, clock := range []time.Time{now, time.Date(2026, 11, 14, 10, 0, 0, 0, kstZone)} {
		now = clock
		got, err := r.TodaySnapshot("u", "prod", "domestic", "integrated", nil)
		if err != nil || len(got.Series) != 2 || got.Date != "2026-11-11" || got.Session != "integrated" {
			t.Fatalf("%s: %+v err=%v", clock, got, err)
		}
		for _, s := range got.Series {
			if s.Date != "2026-11-11" || s.Points[1].Price != 129 {
				t.Fatalf("wrong recorded series: %+v", s)
			}
		}
	}
	now = time.Date(2026, 11, 12, 9, 1, 0, 0, kstZone)
	if err := r.storeSeriesFile("u", "prod", marketTrendSeriesFile{Market: "domestic", Session: "integrated", Symbol: "A000660", Date: "2026-11-12", Points: []MarketTrendPoint{{Timestamp: now.UnixMilli(), Price: 130}, {Timestamp: now.Add(time.Second).UnixMilli(), Price: 131}}}); err != nil {
		t.Fatal(err)
	}
	got, err := r.TodaySnapshot("u", "prod", "domestic", "integrated", nil)
	if err != nil || len(got.Series) != 2 || got.Date != "" {
		t.Fatalf("mixed actual dates must remain explicit: %+v %v", got, err)
	}
	for _, s := range got.Series {
		if s.Symbol == "A000660" && (s.Date != "2026-11-12" || s.Points[1].Price != 131) {
			t.Fatalf("new day did not replace history: %+v", s)
		}
	}
}

func TestLastRecordedSummaryUsesProviderFieldsInBothMarkets(t *testing.T) {
	for _, market := range []string{"kr", "us"} {
		record := n14BRecord(market, "005930", "unified", "2026-11-11", "2026-11-11T10:59:59Z", 129)
		record.Payload["change"], record.Payload["change_pct"] = "7.8", "6.44"
		record.Payload["open"], record.Payload["high"], record.Payload["low"], record.Payload["acc_volume"] = "118", "130", "117", "0"
		got, ok := lastKnownRecordDTO(record)
		if !ok || got.Open == nil || *got.Open != 118 || got.High == nil || *got.High != 130 || got.Low == nil || *got.Low != 117 || got.Volume == nil || *got.Volume != 0 || got.ChangePct == nil || *got.ChangePct != 6.44 {
			t.Fatalf("%s: %+v", market, got)
		}
		delete(record.Payload, "open")
		delete(record.Payload, "acc_volume")
		got, _ = lastKnownRecordDTO(record)
		if got.Open != nil || got.Volume != nil {
			t.Fatal("invented missing summary fields")
		}
	}
}

func TestLastQuoteDisplayPrefersRequestedAxisForEitherMarket(t *testing.T) {
	for _, market := range []string{"kr", "us"} {
		axes := map[string][]string{"kr": {"krx", "nxt", "unified"}, "us": {"regular", "after", "premarket"}}[market]
		early := n14BRecord(market, "005930", axes[0], "2026-11-11", "2026-11-11T06:30:00Z", 121)
		late := n14BRecord(market, "005930", axes[1], "2026-11-11", "2026-11-11T10:59:59Z", 129)
		late.Payload["change"], late.Payload["change_pct"] = "7.8", "6.44"
		d := &Deps{LastKnownQuotes: n14BWriteRecords(t, early, late)}
		for _, axis := range axes {
			got := selectLastKnownPrice(context.Background(), d, market, axis, "005930", marketdata.Quote{}, time.Date(2026, 11, 14, 0, 0, 0, 0, kstZone))
			price, selectedAxis := 129.0, axes[1]
			if axis == axes[0] {
				price, selectedAxis = 121, axes[0]
			}
			if got.Price == nil || *got.Price != price || got.QuoteAxis != selectedAxis || got.PriceDate != "2026-11-11" || !got.DisplayOnly {
				t.Fatalf("%s/%s: %+v", market, axis, got)
			}
		}
	}
}
