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
	if ls := contract.OrderSchedule(ScheduleInput{Broker: "ls", Market: "KR", ListingBoard: "KOSPI", InstrumentType: "ETF", CalculatedAt: at}); rate(ls.Commission["KRX"]) != "0.00015" || ls.SellStatus != "partial" {
		t.Fatalf("LS KR ETF schedule=%#v", ls)
	}
	// AU-W-COST-F4: a confirmed exempt ETF has no pending fund tax: complete.
	if exempt := contract.OrderSchedule(ScheduleInput{Broker: "ls", Market: "KR", ListingBoard: "KOSPI", InstrumentType: "ETF", CalculatedAt: at, FundTaxExempt: true}); exempt.SellStatus != "available" || len(exempt.SellCharges) == 0 || exempt.SellCharges[len(exempt.SellCharges)-1].ComponentID == "kr_fund_tax" {
		t.Fatalf("exempt KR ETF schedule=%#v", exempt)
	}
	if exempt, err := contract.Resolve(ResolveInput{Broker: "ls", Market: "KR", ListingBoard: "KOSPI", InstrumentType: "ETF", VenueAxis: "KRX", Side: "sell", Currency: "KRW", Price: "10000", Quantity: "1", PurchaseAmount: "9000", CalculatedAt: at, ProjectionAsOf: at, FundTaxExempt: true}); err != nil || exempt.Status != "available" || exempt.TotalCost == nil {
		t.Fatalf("exempt KR ETF sell=%#v err=%v", exempt, err)
	}
	// Decision 12: US ETF = stock commission + verified SEC; ETN SEC is an
	// estimate (customer billing unconfirmed), never exempt, never a block.
	spy := contract.OrderSchedule(ScheduleInput{Broker: "kiwoom", Market: "US", InstrumentType: "ETF", CalculatedAt: at})
	if rate(spy.Commission["any"]) != "0.0025" || spy.SellStatus != "available" || len(spy.SellCharges) != 1 || spy.SellCharges[0].Status != "resolved" {
		t.Fatalf("US ETF schedule=%#v", spy)
	}
	etn := contract.OrderSchedule(ScheduleInput{Broker: "toss", Market: "US", InstrumentType: "ETN", CalculatedAt: at})
	if rate(etn.Commission["any"]) != "0.001" || etn.SellStatus != "available" || len(etn.SellCharges) != 1 || etn.SellCharges[0].Status != "estimated" || rate(etn.SellCharges[0]) != "0.0000206" {
		t.Fatalf("US ETN schedule=%#v", etn)
	}
	sold, err := contract.Resolve(ResolveInput{Broker: "toss", Market: "US", InstrumentType: "ETN", Side: "sell", Currency: "USD", Price: "100", Quantity: "10", PurchaseAmount: "900", CalculatedAt: at, ProjectionAsOf: at})
	if err != nil || sold.Status != "available" || amountForStatus(sold.Components, "us_sec_section31") != "0.03/estimated" {
		t.Fatalf("US ETN resolve=%#v err=%v", sold, err)
	}
}

func amountForStatus(components []ComponentResult, id string) string {
	for _, c := range components {
		if c.ComponentID == id && c.Amount != nil {
			return *c.Amount + "/" + c.Status
		}
	}
	return ""
}
