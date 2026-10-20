package handlers

import (
	"math/big"
	"testing"
	"time"

	p "github.com/koreainvestment/open-trading-api/api-gateway-go/portfolio"
)

func TestSWP15F3ProjectionPartialTotals(t *testing.T) {
	at := time.Date(2026, 10, 21, 0, 0, 0, 0, time.UTC)
	known := p.Account{AccountRef: "known", NativeCoverage: n13SourceCoverage(), Holdings: []p.Holding{
		{Market: "kr", Symbol: "KR", Currency: "KRW", Quantity: 2, AveragePrice: 100},
		{Market: "us", Symbol: "US", Currency: "USD", Quantity: 3, AveragePrice: 10},
	}}
	rows := []projectionHoldingDTO{}
	for i, h := range known.Holdings {
		rows = append(rows, projectionHoldingDTO{AccountRef: known.AccountRef, Market: h.Market, Symbol: h.Symbol,
			Native: p.NativeHoldingValue(h, big.NewRat([]int64{110, 12}[i], 1), at, "fixture"), exactCost: big.NewRat([]int64{2, 3}[i], 1)})
	}
	empty := p.Account{AccountRef: "empty", NativeCoverage: n13SourceCoverage()}
	missing := p.Account{AccountRef: "unqueried"}
	for _, tc := range []struct {
		name     string
		accounts []p.Account
		unknown  bool
		status   string
		want     bool
	}{
		{"normal_zero_holding_peer", []p.Account{known, empty}, false, "available", true},
		{"failed_account", []p.Account{known}, true, "partial", true},
		{"unqueried_account", []p.Account{known, missing}, false, "partial", true},
		{"all_failed", nil, true, "partial", false},
		{"all_unqueried", []p.Account{missing}, false, "partial", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			totals := projectionNativeTotals(tc.accounts, tc.unknown, rows, at)
			for i, total := range totals {
				want := [][]string{{"200", "220", "20", "2", "10.000000000000", "9.000000000000"}, {"30", "36", "6", "3", "20.000000000000", "10.000000000000"}}[i]
				for j, metric := range []p.DecimalMetric{total.PurchaseAmount, total.EvaluationAmount, total.GrossProfitLoss, total.ProjectedLiquidationCost} {
					if metric.Status != tc.status || tc.want && (metric.Amount == nil || *metric.Amount != want[j]) || !tc.want && metric.Amount != nil {
						t.Fatalf("%s metric %d: %+v", total.Currency, j, metric)
					}
				}
				for j, metric := range []p.PercentMetric{total.GrossReturnPct, total.ProjectedAfterCostReturnPct} {
					if metric.Status != tc.status || tc.want && (metric.ValuePct == nil || *metric.ValuePct != want[4+j]) || !tc.want && metric.ValuePct != nil {
						t.Fatalf("%s return %d: %+v", total.Currency, j, metric)
					}
				}
				// The existing per-account response fields identify each subtotal's
				// contributors; aggregate status does not downgrade confirmed accounts.
				for _, account := range tc.accounts {
					v := projectionNativeTotals([]p.Account{account}, false, rows, at)[i]
					if account.AccountRef == "known" && (v.EvaluationAmount.Amount == nil || *v.EvaluationAmount.Amount != want[1] || v.EvaluationAmount.Status != "available") {
						t.Fatal("confirmed account scope lost", v)
					}
					if account.AccountRef == "unqueried" && v.EvaluationAmount.Amount != nil {
						t.Fatal("unqueried account included", v)
					}
				}
			}
		})
	}
	for _, missingMetric := range []string{"purchase", "evaluation", "cost"} {
		t.Run("different_scope_"+missingMetric, func(t *testing.T) {
			other := p.Account{AccountRef: "other", NativeCoverage: n13SourceCoverage(), Holdings: []p.Holding{
				{Market: "us", Symbol: "OTHER", Currency: "USD", Quantity: 1, AveragePrice: 5},
			}}
			if missingMetric == "purchase" {
				other.Holdings[0].AveragePrice = 0
			}
			row := projectionHoldingDTO{AccountRef: other.AccountRef, Market: "us", Symbol: "OTHER",
				Native: p.NativeHoldingValue(other.Holdings[0], big.NewRat(8, 1), at, "fixture"), exactCost: big.NewRat(1, 1)}
			if missingMetric == "evaluation" {
				row.Native.EvaluationAmount = p.AmountMetric(nil, "unavailable", "fixture", at)
			}
			if missingMetric == "cost" {
				row.exactCost = nil
			}
			v := projectionNativeTotals([]p.Account{known, other}, false, append(append([]projectionHoldingDTO{}, rows...), row), at)[1]
			want := map[string][3]string{"purchase": {"30", "44", "4"}, "evaluation": {"35", "36", "4"}, "cost": {"35", "44", "3"}}[missingMetric]
			for i, metric := range []p.DecimalMetric{v.PurchaseAmount, v.EvaluationAmount, v.ProjectedLiquidationCost} {
				if metric.Amount == nil || *metric.Amount != want[i] {
					t.Fatalf("confirmed metric %d lost: %+v", i, metric)
				}
			}
			if v.ProjectedAfterCostReturnPct.ValuePct != nil || v.ProjectedAfterCostReturnPct.Status != "partial" {
				t.Fatal("different cost/purchase/evaluation scopes must not produce a return", v)
			}
			if missingMetric != "cost" && (v.GrossProfitLoss.Amount != nil || v.GrossReturnPct.ValuePct != nil || v.GrossProfitLoss.Status != "partial") {
				t.Fatal("different purchase/evaluation scopes must not be subtracted", v)
			}
			if missingMetric == "cost" && (v.GrossProfitLoss.Amount == nil || *v.GrossProfitLoss.Amount != "9" || v.GrossReturnPct.ValuePct == nil) {
				t.Fatal("cost failure erased independently confirmed gross profit", v)
			}
		})
	}
}
