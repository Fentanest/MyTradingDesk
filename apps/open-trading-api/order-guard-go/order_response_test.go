package orderguard

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestOrderResponseSharedContractVectors(t *testing.T) {
	raw, err := os.ReadFile("../contracts/order-response-contract.json")
	if err != nil {
		t.Fatal(err)
	}
	contract, err := ParseResponseContract(raw)
	if err != nil {
		t.Fatal(err)
	}
	raw, err = os.ReadFile("../contracts/fixtures/order-response-outcomes.json")
	if err != nil {
		t.Fatal(err)
	}
	var table struct {
		Cases []struct {
			ID, Provider, Path, TR, Body, Expected string
			Status                                 int
			Complete                               bool
			PreserveID                             string `json:"preserve_id"`
		}
	}
	if err = json.Unmarshal(raw, &table); err != nil {
		t.Fatal(err)
	}
	if len(table.Cases) != 146 {
		t.Fatal("response table incomplete")
	}
	for _, c := range table.Cases {
		t.Run(c.ID, func(t *testing.T) {
			result := DecideOrderResponse(contract.Adapt(c.Provider, c.Path, c.TR, c.Status, []byte(c.Body), c.Complete))
			if result.Outcome != c.Expected {
				t.Fatalf("got %+v expected %s", result, c.Expected)
			}
			if c.PreserveID != "" && result.ReceivedOrderID != c.PreserveID {
				t.Fatalf("reconciliation identifier lost: %+v", result)
			}
		})
	}
}

func TestResponsePublicProjectionDoesNotChangeEvidenceMeaning(t *testing.T) {
	d := DecideOrderResponse(ResponseInput{Available: true, Complete: true, IdentifierProvided: true, IdentifierValid: true, Identifier: strings.Repeat("X", 16<<10)})
	p := d.PublicProjection()
	if d.Outcome != ResponseAccepted || p.Outcome != d.Outcome || p.OrderID != "" || p.ReceivedOrderID != "" || !p.IdentifierRedacted {
		t.Fatalf("projection changed semantic evidence: %+v", p)
	}
	u := d.Unproven()
	if u.Outcome != ResponseUnknown || !u.IdentifierValid || u.ReceivedOrderID != d.ReceivedOrderID || u.OrderID != "" {
		t.Fatal("storage failure lost candidate or promoted acceptance")
	}
}

func TestKISOrderTokenCategoryPreservesOutcomes(t *testing.T) {
	raw, err := os.ReadFile("../contracts/order-response-contract.json")
	if err != nil {
		t.Fatal(err)
	}
	contract, err := ParseResponseContract(raw)
	if err != nil {
		t.Fatal(err)
	}
	body := []byte(`{"rt_cd":"1","msg_cd":"EGW00123"}`)
	for _, tc := range []struct{ name, path, tr string }{
		{"asian-reservation", "/uapi/overseas-stock/v1/trading/order-resv", "TTTS3013U"},
		{"standard", "/uapi/overseas-stock/v1/trading/order-rvsecncl", "TTTT1004U"},
		{"overseas-future", "/uapi/overseas-futureoption/v1/trading/order", "OTFM3001U"},
		{"domestic-reservation-revise-cancel", "/uapi/domestic-stock/v1/trading/order-resv-rvsecncl", "CTSC0009U"},
		{"domestic-reservation", "/uapi/domestic-stock/v1/trading/order-resv", "CTSC0008U"},
		{"us-reservation-cancel", "/uapi/overseas-stock/v1/trading/order-resv-ccnl", "TTTT3017U"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rejected := DecideOrderResponse(contract.Adapt("kis", tc.path, tc.tr, 200, body, true))
			timeout := DecideOrderResponse(contract.Adapt("kis", tc.path, tc.tr, 504, body, true))
			if rejected.Category != "token_invalid" || rejected.Outcome != ResponseRejected ||
				timeout.Category != "token_invalid" || timeout.Outcome != ResponseUnknown || timeout.Reason != "response_timeout_unproven" {
				t.Fatalf("KIS token response changed semantics: HTTP 200=%+v HTTP 504=%+v", rejected, timeout)
			}
		})
	}
}
