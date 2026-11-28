package main

import (
	"encoding/json"
	"net/http"
	"os"
	"testing"

	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
)

func TestLSLegacyJournalWithoutDecisionKeepsUnprovenResponseUnknown(t *testing.T) {
	// Old journals have neither a Decision nor an explicit unknown flag. A
	// complete HTTP 500 with no broker fields provides no acceptance evidence.
	// Keep valid JSON so a bad success mapping reaches the value assertion,
	// rather than failing only because the payload cannot be projected.
	legacy := ExecuteResponse{
		TR: "CSPAT00601", Status: http.StatusInternalServerError,
		Payload: json.RawMessage(`{}`), Result: "http_5xx",
	}
	out, err := normalizeOrderTerminalResponse(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if out.Result != "outcome_unknown" || !out.OutcomeUnknown {
		t.Fatalf("legacy response lost uncertainty: Result=%q OutcomeUnknown=%v", out.Result, out.OutcomeUnknown)
	}
}

func TestLSProjectionPreservesSharedResponseTableDecisions(t *testing.T) {
	raw, err := os.ReadFile("../contracts/fixtures/order-response-outcomes.json")
	if err != nil {
		t.Fatal(err)
	}
	var table struct {
		Cases []struct {
			ID, Provider, Path, TR, Body, Expected string
			Status                                 int
			Complete                               bool
		}
	}
	if err = json.Unmarshal(raw, &table); err != nil {
		t.Fatal(err)
	}
	selected := 0
	for _, tc := range table.Cases {
		if tc.Provider != "ls" {
			continue
		}
		selected++
		t.Run(tc.ID, func(t *testing.T) {
			decision := orderguard.ClassifyOrderResponse(tc.Provider, tc.Path, tc.TR, tc.Status, []byte(tc.Body), tc.Complete)
			if decision.Outcome != tc.Expected {
				t.Fatalf("shared input result=%+v want=%s", decision, tc.Expected)
			}
			result := map[string]string{orderguard.ResponseAccepted: "success", orderguard.ResponseRejected: "broker_rejected", orderguard.ResponseUnknown: "outcome_unknown"}[decision.Outcome]
			sent := true
			out, err := normalizeOrderTerminalResponse(ExecuteResponse{TR: tc.TR, Status: tc.Status, Payload: []byte(tc.Body), Result: result, OutcomeUnknown: decision.Outcome == orderguard.ResponseUnknown, Decision: &decision, Sent: &sent})
			if err != nil || out.Decision == nil || out.Decision.Outcome != tc.Expected || out.OutcomeUnknown != (tc.Expected == orderguard.ResponseUnknown) || out.Result != result {
				t.Fatalf("projection changed shared result: %+v err=%v", out, err)
			}
			if tc.Expected == orderguard.ResponseAccepted {
				projected := orderguard.ClassifyOrderResponse(tc.Provider, tc.Path, tc.TR, tc.Status, out.Payload, true)
				if projected.Outcome != orderguard.ResponseAccepted || projected.OrderID != decision.OrderID {
					t.Fatalf("accepted identifier was not projected: %+v vs %+v", projected, decision)
				}
			}
		})
	}
	if selected == 0 {
		t.Fatal("LS common-table rows were not selected")
	}
	t.Logf("common LS input rows=%d: projection preserves outcome/unknown/result/accepted identifier", selected)
}
