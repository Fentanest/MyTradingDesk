package pricing

import (
	"testing"
	"time"
)

func TestSWP22F2KISDefaultProfilesAndOverrides(t *testing.T) {
	at := time.Date(2026, 10, 21, 1, 0, 0, 0, time.UTC)
	for _, profile := range []string{"", "unknown", "bankis_direct", "branch_managed"} {
		t.Run("profile="+profile, func(t *testing.T) {
			store := newFixtureStore(t, loadFixtureContract(t), bytesOf('f'))
			store.SetKnownAccounts(map[string]string{fixtureAccountRef: "kis"})
			if profile != "" {
				if _, err := store.SaveProfile(fixtureAccountRef, "kis", PricingProfile{AccountType: profile, Source: "user_asserted"}); err != nil {
					t.Fatal(err)
				}
			}
			overlay, _, err := store.Read(fixtureAccountRef)
			if err != nil {
				t.Fatal(err)
			}
			input := ResolveInput{Broker: "kis", Market: "KR", ListingBoard: "KOSPI", InstrumentType: "stock", Side: "sell", Currency: "KRW", Price: "100000", Quantity: "100", PurchaseAmount: "9000000", CalculatedAt: at, ProjectionAsOf: at}
			if overlay.PricingProfile != nil {
				input.AccountType = overlay.PricingProfile.AccountType
			}
			resolved, warnings, err := store.ResolvedContract(fixtureAccountRef)
			if err != nil || len(warnings) != 0 {
				t.Fatal(warnings, err)
			}
			for _, venue := range []string{"KRX", "NXT", "UN"} {
				input.VenueAxis = venue
				want, total := "1405", "21405"
				if venue == "NXT" {
					want, total = "1305", "21305"
				}
				if profile == "branch_managed" {
					want, total = "14700", "34700"
					if venue == "NXT" {
						want, total = "14600", "34600"
					}
				}
				r, err := resolved.Resolve(input)
				if err != nil || r.Status != "available" || amountFor(r.Components, "broker_commission") != want || stringValue(r.TotalCost) != total {
					t.Fatalf("venue=%s result=%+v err=%v want commission=%s total=%s", venue, r, err, want, total)
				}
				if venue == "UN" && (r.AppliedVenue != "KRX" || !r.ConservativeVenueAssumption) {
					t.Fatal(r)
				}
				t.Logf("profile=%q venue=%s commission=%s total=%s", profile, venue, want, total)
			}
			rowID := "kis.kr.stock.krx"
			if profile == "branch_managed" {
				rowID = "kis.kr.stock.branch_managed.krx"
			}
			if _, err := store.SavePatch(fixtureAccountRef, "kis", rowID, map[string]string{"/notional_rate": "0.0001"}); err != nil {
				t.Fatal(err)
			}
			resolved, _, err = store.ResolvedContract(fixtureAccountRef)
			if err != nil {
				t.Fatal(err)
			}
			input.VenueAxis = "KRX"
			r, err := resolved.Resolve(input)
			if err != nil || r.Status != "available" || amountFor(r.Components, "broker_commission") != "1000" || stringValue(r.TotalCost) != "21000" {
				t.Fatalf("override did not win: %+v %v", r, err)
			}
		})
	}
}

func TestSWP22F2SECMinimumAndSellOnly(t *testing.T) {
	c := loadFixtureContract(t)
	at := time.Date(2026, 10, 21, 14, 0, 0, 0, time.UTC)
	input := ResolveInput{Broker: "kis", Market: "US", ListingBoard: "any", InstrumentType: "stock", Currency: "USD", VenueAxis: "any", Quantity: "1", PurchaseAmount: "1", CalculatedAt: at, ProjectionAsOf: at}
	for _, tc := range []struct{ side, price, sec string }{{"sell", "1", "0.01"}, {"sell", "1000", "0.03"}, {"buy", "1000", ""}} {
		input.Side, input.Price = tc.side, tc.price
		r, err := c.Resolve(input)
		if err != nil || r.Status != "available" || amountFor(r.Components, "us_sec_section31") != tc.sec {
			t.Fatal(tc, r, err)
		}
		if tc.side == "sell" && amountFor(r.Components, "us_finra_taf") != "0.00" {
			t.Fatal(r)
		}
		t.Logf("side=%s notional=%s SEC=%s TAF=%s", tc.side, tc.price, tc.sec, amountFor(r.Components, "us_finra_taf"))
	}
}
