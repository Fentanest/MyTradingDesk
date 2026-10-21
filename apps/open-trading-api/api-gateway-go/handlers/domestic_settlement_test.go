package handlers

import (
	"encoding/json"
	"testing"

	"github.com/gofiber/fiber/v2"
)

func TestSWP2F8SettlementDeposit(t *testing.T) {
	for _, tc := range []struct {
		name  string
		raw   any
		want  any
		state string
	}{
		{"unsettled_buy", "25", float64(25), "actual"},
		{"missing", nil, nil, "missing"},
		{"zero", "0", float64(0), "actual"},
		{"invalid", "bad", nil, "invalid"},
		{"negative", "-1", nil, "negative"},
		{"fractional", 1.5, nil, "invalid"},
		{"overflow", "18446744073709551616", nil, "invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			kisRow := map[string]any{"dnca_tot_amt": "125", "tot_evlu_amt": "125"}
			lsRow := map[string]any{"tappamt": 100}
			if tc.raw != nil {
				kisRow["prvs_rcdl_excc_amt"] = tc.raw
				lsRow["sunamt1"] = tc.raw
			}
			raw, _ := json.Marshal(map[string]any{"output2": []any{kisRow}})
			_, kisSummary, err := balanceParts(raw)
			if err != nil {
				t.Fatal(err)
			}
			_, lsSummary, _ := lsNormalizeBalance(map[string]any{"t0424OutBlock": lsRow})
			for provider, summary := range map[string]fiber.Map{"kis": kisSummary, "ls": lsSummary} {
				wire, err := json.Marshal(summary)
				if err != nil {
					t.Fatal(err)
				}
				var decoded map[string]any
				if err := json.Unmarshal(wire, &decoded); err != nil {
					t.Fatal(err)
				}
				value, exists := decoded["settlement_deposit"]
				if !exists || value != tc.want || decoded["settlement_deposit_state"] != tc.state {
					t.Fatalf("%s settlement=%v exists=%v state=%v", provider, value, exists, decoded["settlement_deposit_state"])
				}
				if provider == "kis" && (decoded["deposit"] != float64(125) || decoded["total_eval"] != float64(125)) {
					t.Fatal("D0 or total valuation changed")
				}
				if provider == "ls" && tc.name == "unsettled_buy" && (decoded["deposit"] != float64(25) || decoded["total_eval"] != float64(125)) {
					t.Fatal("LS existing cash or total valuation changed")
				}
			}
		})
	}
	// SW-INT2 G1: a response without the summary row is a read failure, not 0 cash.
	if _, _, err := balanceParts([]byte(`{"output2":[]}`)); err == nil {
		t.Fatal("empty KIS summary invented cash")
	}
	cash := 125
	_, tossSummary, _ := tossNormalizeHoldings(map[string]any{"result": map[string]any{}}, &cash, nil)
	if value, exists := tossSummary["settlement_deposit"]; !exists || value != nil {
		t.Fatal("Toss buying power became settlement cash")
	}
	// Stale response mutation must not alter nested maps in the stored success.
	cached := successEnvelope("fixture", fiber.Map{"deposit": fiber.Map{"settlement_deposit": uint64(25)}})
	stale := cloneMarketPayload(cached)
	clearStaleSettlementDeposit(stale)
	if asMap(asMap(cached["data"])["deposit"])["settlement_deposit"] != uint64(25) {
		t.Fatal("stale response mutated cache")
	}
}
