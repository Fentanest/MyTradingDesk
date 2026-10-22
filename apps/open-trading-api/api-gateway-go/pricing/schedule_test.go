package pricing

import (
	"testing"
	"time"
)

// AU-W-COST-F1 counterexamples: account type, observed rate precedence, and a
// sell of a product with no published sell row (US ETF) staying unknown.
func TestOrderScheduleAccountTypeObservedAndUnpublishedSell(t *testing.T) {
	contract, err := LoadFile(fixtureContractPath)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 10, 22, 1, 0, 0, 0, time.UTC)
	rate := func(charge ScheduledCharge) string {
		if charge.Charge == nil || charge.Charge.NotionalRate == nil {
			return charge.Status
		}
		return *charge.Charge.NotionalRate
	}
	branch := contract.OrderSchedule(ScheduleInput{Broker: "kis", Market: "KR", ListingBoard: "KOSDAQ", InstrumentType: "stock", AccountType: "branch_managed", CalculatedAt: at})
	if rate(branch.Commission["KRX"]) != "0.00147" || rate(branch.Commission["NXT"]) != "0.00146" {
		t.Fatalf("branch-managed KIS=%#v", branch.Commission)
	}
	observed := &ObservedCommissionRate{Market: "KR", Rate: "0.00005", ObservedAt: at}
	kiwoom := contract.OrderSchedule(ScheduleInput{Broker: "kiwoom", Market: "KR", ListingBoard: "KOSPI", InstrumentType: "stock", CalculatedAt: at, ObservedCommission: observed})
	if rate(kiwoom.Commission["KRX"]) != "0.00005" || kiwoom.Commission["KRX"].Source != "broker" {
		t.Fatalf("observed rate=%#v", kiwoom.Commission["KRX"])
	}
	// Commission is known here, but no sell row covers the board: unknown, not 0.
	result, err := contract.Resolve(ResolveInput{Broker: "kiwoom", Market: "KR", InstrumentType: "stock", VenueAxis: "KRX", Side: "sell", Currency: "KRW", Price: "10000", Quantity: "1", PurchaseAmount: "9000", CalculatedAt: at, ProjectionAsOf: at})
	if err != nil || result.Status != "unavailable" || result.TotalCost != nil {
		t.Fatalf("sell without a published sell row must be unknown: %#v err=%v", result, err)
	}
	if ls := contract.OrderSchedule(ScheduleInput{Broker: "ls", Market: "KR", ListingBoard: "KOSPI", InstrumentType: "ETF", CalculatedAt: at}); ls.Commission["KRX"].Status != "unavailable" || ls.SellStatus != "partial" {
		t.Fatalf("LS KR ETF schedule=%#v", ls)
	}
	if spy := contract.OrderSchedule(ScheduleInput{Broker: "kiwoom", Market: "US", InstrumentType: "ETF", CalculatedAt: at}); spy.SellStatus != "unavailable" || spy.Commission["any"].Status != "unavailable" {
		t.Fatalf("US ETF schedule=%#v", spy)
	}
}
