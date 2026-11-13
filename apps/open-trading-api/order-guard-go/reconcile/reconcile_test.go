package reconcile

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

func contractFixture(t *testing.T) (Contract, []byte) {
	t.Helper()
	raw, err := os.ReadFile("../../contracts/order-reconcile-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	c, err := DecodeContract(raw)
	if err != nil {
		t.Fatal(err)
	}
	return c, raw
}

func TestSharedDecisionTable(t *testing.T) {
	c, raw := contractFixture(t)
	var table struct {
		Cases []struct {
			ID       string   `json:"id"`
			Input    Input    `json:"input"`
			Expected Decision `json:"expected"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(raw, &table); err != nil {
		t.Fatal(err)
	}
	if len(table.Cases) == 0 {
		t.Fatal("empty shared table")
	}
	for _, row := range table.Cases {
		t.Run(row.ID, func(t *testing.T) {
			if got := Decide(c, row.Input); got != row.Expected {
				t.Fatalf("got %+v, want %+v", got, row.Expected)
			}
		})
	}
}

func TestSourceEvidencePreservation(t *testing.T) {
	c, raw := contractFixture(t)
	var table struct {
		Cases []struct {
			ID       string                     `json:"id"`
			Profile  string                     `json:"profile"`
			Raw      json.RawMessage            `json:"raw"`
			Expected map[string]json.RawMessage `json:"expected"`
			Absent   []string                   `json:"absent"`
		} `json:"preservation_cases"`
	}
	if err := json.Unmarshal(raw, &table); err != nil {
		t.Fatal(err)
	}
	if len(table.Cases) == 0 {
		t.Fatal("empty preservation table")
	}
	for _, row := range table.Cases {
		t.Run(row.ID, func(t *testing.T) {
			page, err := PreservePage(c, row.Profile, row.Raw)
			if err != nil {
				t.Fatal(err)
			}
			if len(page.Rows) != 1 || !reflect.DeepEqual(page.Rows[0], row.Expected) {
				t.Fatalf("source fields changed: %+v", page.Rows)
			}
			for _, key := range row.Absent {
				if _, ok := page.Rows[0][key]; ok {
					t.Fatalf("invented %s", key)
				}
			}
			if page.Scope == "" {
				t.Fatal("lost profile coverage restriction")
			}
			if row.Profile == "kiwoom_kr_cancel_ack" && (page.Kind != "ack_only" || page.QuantityEvidence != "ack") {
				t.Fatal("cancellation ACK mislabeled as a query or ledger quantity")
			}
			if row.Profile == "toss_orders" && string(page.Continuation["next_cursor"]) != `"cursor"` {
				t.Fatal("lost pagination")
			}
		})
	}
}

func TestMalformedPageIsNotEmptySuccess(t *testing.T) {
	c, _ := contractFixture(t)
	for _, raw := range []string{`{}`, `{"oso":null}`, `{"oso":{}}`, `{"oso":[null]}`, `{"oso":[1]}`} {
		if _, err := PreservePage(c, "kiwoom_kr_pending", []byte(raw)); err == nil {
			t.Fatalf("accepted malformed source %s", raw)
		}
	}
	page, err := PreservePage(c, "kiwoom_kr_pending", []byte(`{"oso":[]}`))
	if err != nil || len(page.Rows) != 0 {
		t.Fatalf("valid empty page: %+v %v", page, err)
	}
	// An empty page has no authority to declare not-sent; the decision table's
	// T2 keeps a complete empty query unresolved even after arbitrarily many reads.
}
