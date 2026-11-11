package pricing

import (
	"testing"
	"time"
)

func TestDegateW6RatePriorityWithoutAccountProof(t *testing.T) {
	at := time.Date(2026, 10, 21, 1, 0, 0, 0, time.UTC)
	for _, tc := range []struct{ name, overlay, observed, amount, source string }{
		{"user", "0.003", "0.002", "3000", "overlay"},
		{"observed", "", "0.002", "2000", "broker"},
		{"official", "", "", "140", "default"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := loadFixtureContract(t)
			row := brokerRow(t, c, "kis.kr.stock.krx")
			row.ResolverEligible, row.Resolution = false, "unverified"
			if tc.overlay != "" {
				row.NotionalRate = &tc.overlay
				row.Resolution = "user_asserted"
			}
			replaceBrokerRow(c, row)
			input := ResolveInput{Broker: "kis", Market: "KR", ListingBoard: "KOSPI", InstrumentType: "stock", VenueAxis: "KRX", Currency: "KRW", Price: "100000", Quantity: "10", PurchaseAmount: "900000", CalculatedAt: at, ProjectionAsOf: at}
			if tc.observed != "" {
				input.ObservedCommission = &ObservedCommissionRate{Market: "kr", Rate: tc.observed, ObservedAt: at}
			}
			out, err := c.Resolve(input)
			if err != nil || len(out.Components) == 0 || out.Components[0].Amount == nil || *out.Components[0].Amount != tc.amount || out.Components[0].Source == nil || *out.Components[0].Source != tc.source {
				t.Fatal(out, err)
			}
		})
	}
}
