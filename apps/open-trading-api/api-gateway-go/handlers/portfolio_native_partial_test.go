package handlers

import (
	"testing"

	p "github.com/koreainvestment/open-trading-api/api-gateway-go/portfolio"
)

func TestSWP15F3PagePartialTotals(t *testing.T) {
	deps, cache, at := n13GoldenCache(t)
	normal := portfolioPageFromCache(deps.PortfolioSnapshots, cache, true, nil, at)
	cache.Overview.Errors = []p.AccountError{{Broker: "missing", ErrorClass: "unavailable"}}
	partial := portfolioPageFromCache(deps.PortfolioSnapshots, cache, true, nil, at)
	if len(partial.Valuations) != 1 || len(partial.BrokerErrors) != 1 || len(partial.Holdings) != 1 {
		t.Fatal("source identities and errors must remain visible", partial)
	}
	for i, total := range partial.NativeTotals {
		before := normal.NativeTotals[i]
		for j, got := range []p.DecimalMetric{total.PurchaseAmount, total.EvaluationAmount, total.CashAmount, total.GrossProfitLoss} {
			want := []p.DecimalMetric{before.PurchaseAmount, before.EvaluationAmount, before.CashAmount, before.GrossProfitLoss}[j]
			if got.Status != "partial" || got.Amount == nil || want.Amount == nil || *got.Amount != *want.Amount {
				t.Fatalf("currency %s metric %d: before=%+v after=%+v", total.Currency, j, want, got)
			}
		}
		if total.Currency == "USD" && (total.GrossReturnPct.Status != "partial" || total.GrossReturnPct.ValuePct == nil || *total.GrossReturnPct.ValuePct != *before.GrossReturnPct.ValuePct) {
			t.Fatal("same-scope USD return lost", total.GrossReturnPct)
		}
	}
	if partial.Valuations[0].NativeTotals[1].EvaluationAmount.Status != "available" {
		t.Fatal("unrelated account valuation downgraded")
	}
}
