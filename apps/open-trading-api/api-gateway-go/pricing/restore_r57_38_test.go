package pricing

import (
	"testing"
	"time"
)

// R57-38: 미검증(unverified) NXT 행의 공시 요율은 금액으로 정확히 반영되어야 하고,
// 검증된 KRX 요율과 구분되어(source) 합산 비용이 더 큰 쪽(보수 최댓값)으로 계산된다.
func TestRestoreR57Row38UnverifiedNXTRateAmountAndSource(t *testing.T) {
	at := time.Date(2026, 9, 5, 1, 0, 0, 0, time.UTC)
	for _, tc := range []struct{ name, nxtRate, venue, amount string }{
		{"nxt_higher", "0.002", "NXT", "2000"},
		{"krx_higher", "0.0001", "KRX", "500"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := loadFixtureContract(t)
			krx := brokerRow(t, c, "kis.kr.stock.krx")
			krxRate := "0.0005"
			krx.NotionalRate, krx.Rules, krx.Fixed, krx.PerShare = &krxRate, nil, nil, nil
			krx.Resolution, krx.ResolverEligible = "user_asserted", true
			replaceBrokerRow(c, krx)
			nxt := brokerRow(t, c, "kis.kr.stock.nxt")
			rate := tc.nxtRate
			nxt.NotionalRate, nxt.Rules, nxt.Fixed, nxt.PerShare = &rate, nil, nil, nil
			nxt.Resolution, nxt.ResolverEligible = "unverified", false
			replaceBrokerRow(c, nxt)
			out, err := c.Resolve(ResolveInput{Broker: "kis", Market: "KR", ListingBoard: "KOSPI", InstrumentType: "stock", AccountType: "bankis_direct",
				VenueAxis: "UN", Side: "sell", Currency: "KRW", Price: "100000", Quantity: "10", PurchaseAmount: "900000", CalculatedAt: at, ProjectionAsOf: at})
			if err != nil {
				t.Fatal(err)
			}
			if out.Status != "available" || out.AppliedVenue != tc.venue || out.AssumptionKind != "conservative_max" || out.MissingVenue != "" {
				t.Fatalf("result=%#v", out)
			}
			if got := amountFor(out.Components, "broker_commission"); got != tc.amount {
				t.Fatalf("broker_commission=%q want %q components=%#v", got, tc.amount, out.Components)
			}
			if !out.ConservativeVenueAssumption {
				t.Fatalf("conservative venue assumption not surfaced: %#v", out)
			}
		})
	}
}
