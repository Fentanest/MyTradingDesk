package handlers

import "testing"

func TestSWP27ProjectionPriceSource(t *testing.T) {
	for _, tc := range []struct {
		name   string
		source string
		want   string
	}{
		{"full_daily_close", "daily_close_full", "daily_close_full"},
		{"unknown_source", "unknown_provider", "feed_snapshot"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			value := 105.0
			price, ok := projectionDTOPrice(lastKnownPriceDTO{
				Price: &value, PriceDate: "2026-10-20", Source: tc.source,
				DailyCloseReason: "regular_close_unavailable",
			}, "kr", "J")
			if !ok || price.Source != tc.want || price.Price != "105" || price.PriceDate != "2026-10-20" || price.DailyCloseReason != "regular_close_unavailable" {
				t.Fatalf("valid=%v price=%+v, want source=%s with original date and reason", ok, price, tc.want)
			}
		})
	}
}
