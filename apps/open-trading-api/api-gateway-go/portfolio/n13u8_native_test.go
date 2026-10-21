package portfolio

// Real normalized inputs establish decimal/coverage boundaries. Broker totals
// are references; they cannot substitute for the common quantity-average basis.
import (
	"math"
	"math/big"
	"testing"
	"time"
)

func n13NativeAccount(holdings ...Holding) Account {
	return Account{Broker: "fixture", AccountRef: "acct_abcdefghijklmnopqrstuvwx", AsOf: time.Date(2026, 9, 2, 20, 11, 0, 0, time.UTC), Holdings: holdings, Cash: []CashBalance{{Currency: "KRW", Amount: 0}, {Currency: "USD", Amount: 0}}, NativeCoverage: []NativeSourceCoverage{{Currency: "KRW", HoldingsStatus: "complete", CashStatus: "complete", CashBasis: "source_d2"}, {Currency: "USD", HoldingsStatus: "complete", CashStatus: "complete", CashBasis: "source_d0"}}}
}
func TestN13U8NativeDecimalWeightedAndBrokerReference(t *testing.T) {
	a := n13NativeAccount(Holding{Market: "us", Symbol: "A", Currency: "USD", Quantity: 1, AveragePrice: 100, CurrentPrice: 110, PurchaseAmount: 555}, Holding{Market: "us", Symbol: "B", Currency: "USD", Quantity: 1, AveragePrice: 900, CurrentPrice: 900, PurchaseAmount: 999})
	totals := NativeTotals([]Account{a}, false, a.AsOf)
	usd := totals[1]
	if *usd.PurchaseAmount.Amount != "1000" || *usd.EvaluationAmount.Amount != "1010" || *usd.GrossReturnPct.ValuePct != "1.000000000000" {
		t.Fatal(usd)
	}
	ref := "100.01"
	h := Holding{Currency: "USD", Quantity: 3, AveragePrice: 33.33, BrokerPurchaseAmount: &ref, PurchaseAmount: 100.01}
	v := NativeHoldingValue(h, big.NewRat(35, 1), a.AsOf, "fixture")
	if *v.PurchaseAmount.Amount != "99.99" || *v.EvaluationAmount.Amount != "105" || *v.GrossProfitLoss.Amount != "5.01" {
		t.Fatal(v)
	}
}
func TestN13U8NativePartialUnknownCashAndEmpty(t *testing.T) {
	a := n13NativeAccount()
	zero := NativeTotals([]Account{a}, false, a.AsOf)
	for _, v := range zero {
		if v.PurchaseAmount.Amount == nil || *v.PurchaseAmount.Amount != "0" || v.GrossReturnPct.ValuePct != nil {
			t.Fatal(v)
		}
	}
	a.NativeCoverage[1].CashStatus = "unavailable"
	a.Cash = a.Cash[:1]
	v := NativeTotals([]Account{a}, false, a.AsOf)[1]
	if v.CashAmount.Amount != nil || v.PurchaseAmount.Amount == nil || *v.PurchaseAmount.Amount != "0" {
		t.Fatal(v)
	}
	for _, h := range []Holding{{Currency: "", Quantity: 1, AveragePrice: 10, CurrentPrice: 11}, {Currency: "USD", Quantity: -1, AveragePrice: 10, CurrentPrice: 11}, {Currency: "USD", Quantity: 1, AveragePrice: math.NaN(), CurrentPrice: 11}} {
		a.Holdings = []Holding{h}
		v = NativeTotals([]Account{a}, false, a.AsOf)[1]
		if v.PurchaseAmount.Amount != nil || v.PurchaseAmount.Status != "partial" {
			t.Fatal(v)
		}
	}
	a = n13NativeAccount()
	a.NativeCoverage = nil
	if NativeTotals([]Account{a}, false, a.AsOf)[0].PurchaseAmount.Amount != nil {
		t.Fatal("old cache promoted to empty")
	}
	a = n13NativeAccount()
	if v := NativeTotals([]Account{a}, true, a.AsOf)[0]; v.PurchaseAmount.Status != "partial" || v.PurchaseAmount.Amount == nil || *v.PurchaseAmount.Amount != "0" {
		t.Fatal("verified empty account must remain partial zero beside a failed source")
	}
}

// SW-P15-F3: currency totals are sums of verified account metrics, including
// confirmed zero holdings. Unknown accounts contribute neither amounts nor zeros.
func TestSWP15F3NativePartialTotals(t *testing.T) {
	known := n13NativeAccount(
		Holding{Market: "kr", Symbol: "KR", Currency: "KRW", Quantity: 2, AveragePrice: 100, CurrentPrice: 110},
		Holding{Market: "us", Symbol: "US", Currency: "USD", Quantity: 3, AveragePrice: 10, CurrentPrice: 12},
	)
	known.Cash[0].Amount, known.Cash[1].Amount = 50, 5
	empty := n13NativeAccount()
	missing := n13NativeAccount()
	missing.NativeCoverage, missing.Cash = nil, nil
	for _, tc := range []struct {
		name     string
		accounts []Account
		unknown  bool
		status   string
		want     bool
	}{
		{"normal_zero_holding_peer", []Account{known, empty}, false, "available", true},
		{"failed_account", []Account{known}, true, "partial", true},
		{"unqueried_account", []Account{known, missing}, false, "partial", true},
		{"all_failed", nil, true, "partial", false},
		{"all_unqueried", []Account{missing}, false, "partial", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for i, total := range NativeTotals(tc.accounts, tc.unknown, known.AsOf) {
				values := [][]string{{"200", "220", "50", "20", "10.000000000000"}, {"30", "36", "5", "6", "20.000000000000"}}[i]
				for j, metric := range []DecimalMetric{total.PurchaseAmount, total.EvaluationAmount, total.CashAmount, total.GrossProfitLoss} {
					if metric.Status != tc.status && !(tc.name == "all_failed" && j == 2 && metric.Status == "unavailable") {
						t.Fatalf("%s metric %d status=%s", total.Currency, j, metric.Status)
					}
					if !tc.want && metric.Amount != nil || tc.want && (metric.Amount == nil || *metric.Amount != values[j]) {
						t.Fatalf("%s metric %d: %+v", total.Currency, j, metric)
					}
				}
				if total.GrossReturnPct.Status != tc.status || !tc.want && total.GrossReturnPct.ValuePct != nil || tc.want && (total.GrossReturnPct.ValuePct == nil || *total.GrossReturnPct.ValuePct != values[4]) {
					t.Fatalf("%s return: %+v", total.Currency, total.GrossReturnPct)
				}
			}
		})
	}
	t.Run("mismatched_purchase_and_evaluation_scopes", func(t *testing.T) {
		bad := n13NativeAccount(Holding{Market: "us", Symbol: "BAD", Currency: "USD", Quantity: 1, AveragePrice: 0, CurrentPrice: 15})
		usd := NativeTotals([]Account{known, bad}, false, known.AsOf)[1]
		if usd.PurchaseAmount.Amount == nil || *usd.PurchaseAmount.Amount != "30" || usd.EvaluationAmount.Amount == nil || *usd.EvaluationAmount.Amount != "51" || usd.GrossProfitLoss.Amount != nil || usd.GrossReturnPct.ValuePct != nil {
			t.Fatalf("different account scopes cannot be subtracted: %+v", usd)
		}
	})
}
