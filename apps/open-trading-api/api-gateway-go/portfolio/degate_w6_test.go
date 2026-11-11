package portfolio

import (
	"testing"
	"time"
)

func TestDegateW6NativeMissingPriceIsNotZero(t *testing.T) {
	at := time.Now().UTC()
	a := Account{Holdings: []Holding{
		{Market: "kr", Symbol: "ONE", Currency: "KRW", Quantity: 2, AveragePrice: 100, CurrentPrice: 110},
		{Market: "kr", Symbol: "TWO", Currency: "KRW", Quantity: 3, AveragePrice: 10, CurrentPrice: 12},
		{Market: "kr", Symbol: "MISSING", Currency: "KRW", Quantity: 1, AveragePrice: 50},
	}}
	// Actual values survive missing legacy coverage metadata; missing is not zero.
	total := NativeTotals([]Account{a}, false, at)[0]
	if total.EvaluationAmount.Amount == nil || *total.EvaluationAmount.Amount != "256" || total.EvaluationAmount.Status != "partial" || total.EvaluationAmount.MissingCount != 1 {
		t.Fatal(total)
	}
	a.Holdings = a.Holdings[2:]
	total = NativeTotals([]Account{a}, false, at)[0]
	if total.EvaluationAmount.Amount != nil || total.EvaluationAmount.MissingCount != 1 {
		t.Fatal("unknown became zero", total)
	}
	store := NewOverviewStore(t.TempDir())
	cache := OverviewCache{SchemaVersion: 1, Mode: RefreshFastBalance, StartedAt: at, CompletedAt: at, NextRefreshAt: at, Overview: Overview{SchemaVersion: 1, AsOf: at, Accounts: []Account{a}}}
	if err := store.Write(cache); err != nil {
		t.Fatal(err)
	}
	got, err := store.Latest()
	if err != nil || len(got.Overview.Accounts) != 1 {
		t.Fatal(got, err)
	}
}

func TestDegateW6ManualRecordUsesExistingDecimalArithmetic(t *testing.T) {
	rows, errs := BuildSnapshots(Overview{Accounts: []Account{{Holdings: []Holding{{Market: "kr", Currency: "KRW", Quantity: 0.1, AveragePrice: 0.1, CurrentPrice: 0.1}}}}}, EvaluationPlan{LogicalDate: "2026-11-11", Status: "manual"}, ExchangeRate{})
	if len(errs) != 0 || len(rows) != 3 || rows[0].Holdings[0].EvaluationAmount == nil || *rows[0].Holdings[0].EvaluationAmount != "0.01" {
		t.Fatal(rows, errs)
	}
}
