package pricing

import (
	"testing"
	"time"
)

// Expected amounts are independent examples from COST-FIX/verify/rows.md.
// KR rows use KRW 10,000,000; US commissions use USD 1,000.
func TestCostFixOfficialRowsAndUnknowns(t *testing.T) {
	c := loadFixtureContract(t)
	want := map[string]string{
		"kis.kr.etf.branch_managed.krx": "14700", "kis.kr.etn.branch_managed.krx": "14700",
		"kis.kr.stock.branch_managed.krx": "14700", "kis.kr.stock.branch_managed.nxt": "14600",
		"kis.kr.stock.krx": "1405", "kis.kr.stock.nxt": "1305", "kis.kr.etf.krx": "1465", "kis.kr.etn.krx": "1465", "kis.us.stock": "2.50",
		"kiwoom.kr.stock.krx": "1500", "kiwoom.kr.stock.nxt": "1450", "kiwoom.kr.etf.krx": "1500", "kiwoom.kr.etn.krx": "1500", "kiwoom.us.stock": "2.50",
		"ls.kr.stock.krx": "1500", "ls.kr.stock.nxt": "1400", "ls.us.stock": "2.50",
		"toss.kr.stock.krx": "1500", "toss.kr.stock.nxt": "1400", "toss.us.stock": "1.00",
		// Decision 12 (2026-10-22, user_provided): ETF/ETN = the broker's stock rate.
		"ls.kr.etf.krx": "1500", "ls.kr.etn.krx": "1500", "toss.kr.etf.krx": "1500", "toss.kr.etn.krx": "1500",
		"kis.us.etf": "2.50", "kis.us.etn": "2.50", "kiwoom.us.etf": "2.50", "kiwoom.us.etn": "2.50",
		"ls.us.etf": "2.50", "ls.us.etn": "2.50", "toss.us.etf": "1.00", "toss.us.etn": "1.00",
	}
	for _, row := range c.BrokerPricing {
		expected, known := want[row.RowID]
		if !known {
			if row.ResolverEligible || row.Resolution != "unverified" || row.NotionalRate != nil {
				t.Fatal(row)
			}
			t.Logf("%s: 미확정 — 공식 ETF/ETN 요율 미게시", row.RowID)
			continue
		}
		verifiedAt, evidence := "2026-10-19", "official"
		if row.AccountType == "branch_managed" {
			verifiedAt = "2026-10-21"
		}
		if (row.Broker == "ls" || row.Broker == "toss") && row.Market == "KR" && row.InstrumentType != "stock" || row.Market == "US" && row.InstrumentType != "stock" {
			verifiedAt, evidence = "2026-10-22", "user_provided"
		}
		if !row.ResolverEligible || row.Resolution != "verified" || row.EvidenceKind != evidence || stringValue(row.SourceURL) == "" || stringValue(row.VerifiedAt) != verifiedAt {
			t.Fatal(row)
		}
		notional := "10000000"
		if row.Currency == "USD" {
			notional = "1000"
		}
		amount, err := calculateCharge(row.ChargeFields, mustRat(t, notional), mustRat(t, "10"))
		if err != nil || formatCurrency(amount, row.Currency) != expected {
			t.Fatalf("%s: %v %v want %s", row.RowID, amount, err, expected)
		}
		t.Logf("%s: %s %s", row.RowID, expected, row.Currency)
	}
	marketExamples := map[string]string{
		"kr.kospi.transaction_tax": "5000", "kr.kospi.rural_special_tax": "15000",
		"kr.kosdaq.transaction_tax": "20000", "kr.konex.transaction_tax": "10000", "kr.kotc.transaction_tax": "20000",
		"kr.etf.transaction_tax": "0", "kr.etn.transaction_tax": "0",
		"us.sec.section31": "0.03", "us.finra.taf": "0.02", "us.finra.taf.pause-2026": "0.00", "us.finra.taf.resume-2027": "0.02",
		"us.sec.section31.etf": "0.03", "us.sec.section31.etn": "0.03",
	}
	for _, row := range c.MarketCharges {
		if row.RowID == "us.sec.section31.etn" {
			// Decision 12: customer billing unconfirmed -> an estimate, never verified.
			if row.ResolverEligible || row.Resolution != "unverified" || row.Applicability != "charge" || row.NotionalRate == nil {
				t.Fatal(row)
			}
			continue
		}
		notional := "10000000"
		if row.Currency == "USD" {
			notional = "1000"
		}
		v, err := calculateCharge(row.ChargeFields, mustRat(t, notional), mustRat(t, "100"))
		if err != nil || formatCurrency(v, row.Currency) != marketExamples[row.RowID] || !row.ResolverEligible || row.Resolution != "verified" || stringValue(row.SourceURL) == "" {
			t.Fatal(row, v, err)
		}
		t.Logf("%s: %s %s (market schedule only)", row.RowID, marketExamples[row.RowID], row.Currency)
	}
	for _, row := range c.FXPricing {
		if row.ResolverEligible || row.Resolution != "unverified" || row.NotionalRate != nil {
			t.Fatal(row)
		}
		t.Logf("%s: 미확정 — 고정 적용 요율 미확인/시간대별 환전율", row.RowID)
	}
}

func TestCostFixLiquidationExamples(t *testing.T) {
	c := loadFixtureContract(t)
	at := time.Date(2026, 10, 19, 14, 0, 0, 0, time.UTC)
	input := ResolveInput{Broker: "kis", Market: "KR", ListingBoard: "KOSPI", InstrumentType: "stock", AccountType: "bankis_direct", VenueAxis: "KRX", Side: "sell", Currency: "KRW", Price: "100000", Quantity: "100", PurchaseAmount: "9000000", CalculatedAt: at, ProjectionAsOf: at}
	for _, tc := range []struct{ board, venue, commission, tax, rural, total string }{
		{"KOSPI", "KRX", "1405", "5000", "15000", "21405"},
		{"KOSDAQ", "KRX", "1405", "20000", "", "21405"},
		{"KOSPI", "NXT", "1305", "5000", "15000", "21305"},
		{"KOSDAQ", "NXT", "1305", "20000", "", "21305"},
	} {
		input.ListingBoard, input.VenueAxis = tc.board, tc.venue
		r, err := c.Resolve(input)
		if err != nil || r.Status != "available" || stringValue(r.TotalCost) != tc.total || amountFor(r.Components, "broker_commission") != tc.commission || amountFor(r.Components, "kr_securities_transaction_tax") != tc.tax || amountFor(r.Components, "kr_rural_special_tax") != tc.rural {
			t.Fatalf("%+v: %+v %v", tc, r, err)
		}
		t.Logf("KR %s %s 10000000: commission=%s transaction=%s rural=%s total=%s", tc.board, tc.venue, tc.commission, tc.tax, tc.rural, tc.total)
	}
	input.Market, input.ListingBoard, input.Currency, input.VenueAxis = "US", "any", "USD", "any"
	input.Price, input.Quantity, input.PurchaseAmount = "100", "10", "900"
	for _, broker := range []string{"kis", "kiwoom", "ls", "toss"} {
		input.Broker = broker
		r, err := c.Resolve(input)
		want := "2.53"
		if broker == "toss" {
			want = "1.03"
		}
		if err != nil || r.Status != "available" || stringValue(r.TotalCost) != want || amountFor(r.Components, "us_sec_section31") != "0.03" || amountFor(r.Components, "us_finra_taf") != "0.00" {
			t.Fatalf("%s: %+v %v", broker, r, err)
		}
		t.Logf("US %s $1000: total=%s SEC=0.03 TAF=0.00", broker, want)
	}
	for _, tc := range []struct{ price, commission string }{{"9.99", "0.00"}, {"10", "0.01"}, {"19.99", "0.01"}} {
		input.Price, input.Quantity = tc.price, "1"
		r, err := c.Resolve(input)
		if err != nil || amountFor(r.Components, "broker_commission") != tc.commission {
			t.Fatal(tc, r, err)
		}
	}
	for _, instrument := range []string{"ETF", "ETN"} {
		input = n4ETFInput()
		input.InstrumentType = instrument
		assertN4ETFBlocked(t, c, input) // Domestic-equity classification is absent, regardless of name.
		amount := "100"
		input.Observed = &ObservedCost{Mode: "opaque_total", OpaqueAmount: &amount, CalculationUnit: "holding_liquidation", Currency: input.Currency, Price: input.Price, Quantity: input.Quantity, ObservedAt: input.CalculatedAt}
		assertN4ETFBlocked(t, c, input)
	}
	input = n4ETFInput()
	input.InstrumentType = "stock"
	input.FXCurrencyPair, input.FXDirection, input.FXNotional = "USD/KRW", "sell_base", "1000"
	r, err := c.Resolve(input)
	if err != nil || r.Status != "unavailable" || r.Reason != "fx_unavailable" {
		t.Fatal(r, err)
	}
}

func TestCostFixTAFPeriodsAndNoCustomerPassThrough(t *testing.T) {
	c := loadFixtureContract(t)
	for _, tc := range []struct{ at, amount string }{
		{"2026-10-01T03:59:59Z", "0.02"}, {"2026-10-01T04:00:00Z", "0.00"},
		{"2027-01-01T04:59:59Z", "0.00"}, {"2027-01-01T05:00:00Z", "0.02"},
	} {
		at, _ := time.Parse(time.RFC3339, tc.at)
		input := ResolveInput{Market: "US", ListingBoard: "any", InstrumentType: "stock", Side: "sell", Currency: "USD", VenueAxis: "any", Price: "100", Quantity: "100", PurchaseAmount: "9000", CalculatedAt: at, ProjectionAsOf: at, AccountType: "bankis_direct"}
		count := 0
		for _, row := range c.matchMarketRows(input, true) {
			if row.ComponentID != "us_finra_taf" {
				continue
			}
			count++
			v, err := calculateCharge(row.ChargeFields, mustRat(t, "10000"), mustRat(t, "100"))
			if err != nil || formatCurrency(v, "USD") != tc.amount {
				t.Fatal(tc, row, v, err)
			}
			if tc.at == "2027-01-01T05:00:00Z" {
				if row.RowID != "us.finra.taf.resume-2027" || stringValue(row.PerShare) != "0.000195" || stringValue(row.Cap) != "9.79" {
					t.Fatalf("2027 TAF resumption row: %+v", row)
				}
				capped, err := calculateCharge(row.ChargeFields, mustRat(t, "10000000"), mustRat(t, "100000"))
				if err != nil || formatCurrency(capped, "USD") != "9.79" {
					t.Fatalf("2027 TAF cap: %v, %v", capped, err)
				}
			}
		}
		if count != 1 {
			t.Fatalf("%s active TAF rows=%d", tc.at, count)
		}
		for _, broker := range []string{"kis", "kiwoom", "ls", "toss"} {
			input.Broker = broker
			r, err := c.Resolve(input)
			if err != nil || r.Status != "available" || amountFor(r.Components, "us_finra_taf") != "0.00" {
				t.Fatal(broker, tc, r, err)
			}
		}
		t.Logf("%s: market TAF=%s; four supported brokers=0.00", tc.at, tc.amount)
	}
}

func TestCostFixKISProfile(t *testing.T) {
	c := loadFixtureContract(t)
	at := time.Date(2026, 10, 19, 14, 0, 0, 0, time.UTC)
	input := ResolveInput{Broker: "kis", Market: "US", ListingBoard: "any", InstrumentType: "stock", AccountType: "any", VenueAxis: "any", Side: "sell", Currency: "USD", Price: "100", Quantity: "10", PurchaseAmount: "900", CalculatedAt: at, ProjectionAsOf: at}
	r, err := c.Resolve(input)
	if err != nil || r.Status != "available" || stringValue(r.TotalCost) != "2.53" {
		t.Fatal(r, err)
	}
	input.Market, input.ListingBoard, input.VenueAxis, input.Currency = "KR", "KOSPI", "KRX", "KRW"
	r, err = c.Resolve(input)
	if err != nil || r.Status != "available" || amountFor(r.Components, "broker_commission") != "0" {
		t.Fatal(r, err)
	}
	input.AccountType = "bankis_direct"
	r, err = c.Resolve(input)
	if err != nil || r.Status != "available" {
		t.Fatal(r, err)
	}
}
