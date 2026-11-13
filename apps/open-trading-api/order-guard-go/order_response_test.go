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
