package pricing

import (
	"testing"
	"time"
)

func TestSWP22FundCommissionAndUnknownTax(t *testing.T) {
	c := loadFixtureContract(t)
	for _, tc := range []struct{ broker, instrument, commission string }{
		{"kis", "ETF", "1465"}, {"kis", "ETN", "1465"},
		{"kiwoom", "ETF", "1500"}, {"kiwoom", "ETN", "1500"},
	} {
		t.Run(tc.broker+"/"+tc.instrument, func(t *testing.T) {
			input := n4ETFInput()
			input.Broker, input.InstrumentType, input.AccountType = tc.broker, tc.instrument, "bankis_direct"
			input.Price, input.Quantity = "100000", "100"
			// After the 23:00 close and after midnight: tax evidence does not
			// change with the date or a last display price's observation time.
			for _, stamp := range []string{"2026-10-20T14:30:00Z", "2026-10-20T15:30:00Z"} {
				input.CalculatedAt, _ = time.Parse(time.RFC3339, stamp)
				input.ProjectionAsOf = input.CalculatedAt.Add(-2 * time.Hour)
				input.ValuationBasis = "display"
				opaque := "1"
				input.Observed = &ObservedCost{Mode: "opaque_total", OpaqueAmount: &opaque, Currency: input.Currency, Price: input.Price, Quantity: input.Quantity, ObservedAt: input.CalculatedAt}
				r, err := c.Resolve(input)
				if err != nil || r.Status != "partial" || r.Reason != "fund_tax_type_unavailable" || amountFor(r.Components, "broker_commission") != tc.commission || r.TotalCost != nil || r.ProjectedAfterCostReturnPct != nil {
					t.Fatalf("%s: %+v %v", stamp, r, err)
				}
				if len(r.Components) != 2 || r.Components[1].ComponentID != "kr_fund_tax" || r.Components[1].Amount != nil || r.Components[1].Status != "unavailable" {
					t.Fatalf("unknown tax became zero: %+v", r.Components)
				}
				if _, _, _, available := r.ExactAmounts(); available {
					t.Fatal("partial cost became a complete aggregate input")
				}
			}
			// Normal control: equity still has a complete commission + tax.
			input.InstrumentType, input.Observed = "stock", nil
			r, err := c.Resolve(input)
			if err != nil || r.Status != "available" || r.TotalCost == nil {
				t.Fatalf("equity control: %+v %v", r, err)
			}
		})
	}
}

func TestSWP22KISFundRequiresExplicitAccountType(t *testing.T) {
	c := loadFixtureContract(t)
	input := n4ETFInput()
	input.Broker = "kis"
	for _, account := range []string{"unknown", "bankis_direct"} {
		input.AccountType = account
		r, err := c.Resolve(input)
		if err != nil {
			t.Fatal(err)
		}
		if account == "unknown" {
			if r.Reason != "kis_account_type_required" || amountFor(r.Components, "broker_commission") != "" {
				t.Fatal(r)
			}
		} else if r.Status != "partial" || amountFor(r.Components, "broker_commission") != "16" {
			t.Fatal(r)
		}
	}
}
