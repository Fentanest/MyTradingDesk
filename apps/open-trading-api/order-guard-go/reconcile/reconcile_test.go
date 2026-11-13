package reconcile

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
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

// These literals are policy assertions, independent of cases.expected and of
// operator_assertions. Changing both JSON locations cannot authorize release.
func TestClosurePolicyLiterals(t *testing.T) {
	c, _ := contractFixture(t)
	in := Input{Version: 1, Operation: "new", OperationID: "literal-guard", ExpectedScope: "fixture-scope",
		Resolution: &Resolution{Actor: "admin_session", Explicit: true, Verified: true,
			OperationID: "literal-guard", Scope: "fixture-scope", EvidenceRef: "fixture-record",
			EvidenceSHA: strings.Repeat("a", 64), Reason: "source reviewed", At: "2026-11-13T03:00:00Z", Assertion: "no_such_order_confirmed"}}
	got := Decide(c, in)
	if got.Status != "operator_closed" || got.LedgerEffect != "close_keep_reservation" {
		t.Fatalf("closure policy changed: %+v", got)
	}
	if c.Vocabulary["effect_close_keep_reservation"] != "close_keep_reservation" {
		t.Fatal("critical vocabulary changed")
	}
	a := c.Assertions["no_such_order_confirmed"]
	a.Effect = "release_reservation"
	c.Assertions["no_such_order_confirmed"] = a
	if bad := Decide(c, in); bad.Status != "unresolved" || bad.Reason != "contract_effect_mismatch" || bad.LedgerEffect != "none" {
		t.Fatalf("tampered closure effect accepted: %+v", bad)
	}
}

func TestMissingVocabularyFailsClosed(t *testing.T) {
	if got := Decide(Contract{Version: 1}, Input{Version: 1}); got.Status != "unresolved" || got.Reason != "contract_vocabulary" {
		t.Fatalf("missing vocabulary: %+v", got)
	}
}

func TestUnverifiedSourceRowKeysAreNotChosen(t *testing.T) {
	c, _ := contractFixture(t)
	for _, raw := range []string{`{"result_list":[]}`, `{"result_lsit":[]}`, `{"result_list":[],"result_lsit":[]}`} {
		if _, err := PreservePage(c, "kiwoom_us_history", []byte(raw)); err == nil || err.Error() != "reconcile_row_key_unverified" {
			t.Fatalf("unverified key accepted: %s %v", raw, err)
		}
	}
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
