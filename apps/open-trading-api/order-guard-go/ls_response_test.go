package orderguard

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestLSOrderTimeoutAndUnverifiedStockResponseCodes(t *testing.T) {
	raw, err := os.ReadFile("../contracts/order-response-contract.json")
	if err != nil {
		t.Fatal(err)
	}
	contract, err := ParseResponseContract(raw)
	if err != nil {
		t.Fatal(err)
	}
	const path, tr = "/stock/order", "CSPAT00701"
	t.Run("HTTP-408", func(t *testing.T) {
		input := contract.Adapt("ls", path, tr, http.StatusRequestTimeout, []byte("{}"), true)
		got := DecideOrderResponse(input)
		if input.Failure || input.RejectionConfirmed || got.Outcome != ResponseUnknown || got.Reason != "response_timeout_unproven" {
			t.Fatalf("timeout classified as a confirmed failure: input=%+v decision=%+v", input, got)
		}
	})
	for _, code := range []string{"00131", "00132"} {
		t.Run(code, func(t *testing.T) {
			body := fmt.Appendf(nil, `{"rsp_cd":%q,"CSPAT00701OutBlock2":{"OrdNo":17}}`, code)
			got := DecideOrderResponse(contract.Adapt("ls", path, tr, http.StatusOK, body, true))
			if got.Outcome != ResponseUnknown || got.Reason != "response_contradiction" || got.OrderID != "" || got.ReceivedOrderID != "17" {
				t.Fatalf("unverified stock result or reconciliation identifier changed: %+v", got)
			}
		})
	}
}

func TestLSConfirmedRejectionAndUnknownEvidenceSurviveRestart(t *testing.T) {
	for _, tc := range []struct {
		name, raw string
		status    int
		rejected  bool
	}{
		{"quota-200", `{"rsp_cd":"IGW00201","rsp_msg":"quota"}`, 200, true},
		{"quota-429", `{"rsp_cd":"IGW00201"}`, 429, true},
		{"business-rejection", `{"rsp_cd":"01234","rsp_msg":"잔고 부족"}`, 200, true},
		{"message-only-with-business-code", `{"rsp_cd":"OTHER_CODE","rsp_msg":"IGW00201 거래건수를 초과"}`, 200, true},
		{"message-only-missing-code", `{"rsp_msg":"IGW00201 거래건수를 초과"}`, 200, false},
		{"code-missing", `{"rsp_msg":"quota"}`, 429, false},
		{"malformed", `{`, 200, false},
		{"contradictory-order-id", `{"rsp_cd":"01234","CSPAT00601OutBlock2":{"OrdNo":17}}`, 200, false},
		{"http400", `{"rsp_cd":"01234"}`, 400, true},
		{"http401", `{"rsp_cd":"IGW00121"}`, 401, true},
		{"http403-empty", "", 403, true},
		{"status-mismatch", `{"rsp_cd":"IGW00201"}`, 500, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var posts atomic.Int64
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				posts.Add(1)
				w.WriteHeader(tc.status)
				w.Write([]byte(tc.raw))
			}))
			defer server.Close()
			book, issuer, submission, clock := preparedFixture(t, server.URL)
			attempt, request, claimErr := book.Claim(context.Background(), submission)
			if claimErr != nil {
				t.Fatal(claimErr)
			}
			result, err := attempt.Send(server.Client(), request, issuer.Consume)
			if err != nil || posts.Load() != 1 || !result.Sent {
				t.Fatalf("result=%+v posts%d err%v", result, posts.Load(), err)
			}
			if tc.rejected {
				if result.Outcome != "rejected" || result.Code != LSResponseCode([]byte(tc.raw)) || !book.Available() {
					t.Fatalf("known reject halted/lost: %+v", result)
				}
			} else if result.Outcome != "outcome_unknown" || !book.Available() || !book.store.SymbolLocked(submission.Command) {
				t.Fatalf("unproven reject accepted: %+v", result)
			}
			if tc.name == "contradictory-order-id" && (result.Decision == nil || result.Decision.ReceivedOrderID != "17") {
				t.Fatal("contradictory identifier lost", result)
			}
			restarted, err := NewEvidenceStore(book.store.root, clock)
			if err != nil || !restarted.Available() {
				t.Fatalf("complete evidence halted on restart: available=%v err=%v", restarted != nil && restarted.Available(), err)
			}
			if !tc.rejected && !restarted.SymbolLocked(submission.Command) {
				t.Fatal("outcome_unknown symbol lock was not restored")
			}
			if tc.rejected {
				// Legacy complete observations remain readable without erasing HALT files.
				path := filepath.Join(book.store.root, submission.Command.ID, "result.json")
				data, _ := os.ReadFile(path)
				var legacy Result
				json.Unmarshal(data, &legacy)
				legacy.Decision = nil // e1 legacy schema had no order_response DTO.
				legacy.Outcome = "observed"
				legacy.Code = ""
				raw, _ := json.Marshal(legacy)
				if e := os.WriteFile(path, raw, 0600); e != nil {
					t.Fatal(e)
				}
				old, e := NewEvidenceStore(book.store.root, clock)
				if e != nil || !old.Available() {
					t.Fatal("old observed receipt no longer readable", e)
				}
			}
		})
	}
}

func TestLSOrderIdentifierIsAcceptanceEvidence(t *testing.T) {
	for _, tr := range []string{"CSPAT00601", "CSPAT00701", "CSPAT00801", "COSAT00301", "COSAT00311"} {
		for _, status := range []int{200, 400, 500} {
			raw, _ := json.Marshal(map[string]any{tr + "OutBlock2": map[string]any{"OrdNo": "00017"}})
			state, _ := LSOrderResponse(status, raw, tr)
			want := ResponseAccepted
			if status == 400 {
				want = ResponseUnknown
			} // valid identifier conflicts with an explicit HTTP refusal.
			if state != want || LSOrderNumber(raw, tr) != "00017" {
				t.Fatalf("%s/%d: %s", tr, status, state)
			}
		}
		for _, id := range []any{nil, 0, "0000", "not-an-order", true} {
			raw, _ := json.Marshal(map[string]any{tr + "OutBlock2": map[string]any{"OrdNo": id}})
			state, _ := LSOrderResponse(200, raw, tr)
			if state != "outcome_unknown" {
				t.Fatalf("%s invalid id %v: %s", tr, id, state)
			}
		}
	}
	// No receipt in an unrelated block or an ambiguous duplicate-key body.
	for _, raw := range []string{`{"OTHEROutBlock2":{"OrdNo":17}}`, `{"CSPAT00601OutBlock2":{"OrdNo":17,"OrdNo":0}}`, `{"rsp_cd":"00040"}`} {
		state, _ := LSOrderResponse(200, []byte(raw), "CSPAT00601")
		if state != "outcome_unknown" {
			t.Fatal(state, raw)
		}
	}
	for _, status := range []int{200, 500} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			var posts atomic.Int64
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				posts.Add(1)
				w.WriteHeader(status)
				w.Write([]byte(`{"CSPAT00601OutBlock2":{"OrdNo":17}}`))
			}))
			defer server.Close()
			book, issuer, submission, clock := preparedFixture(t, server.URL)
			attempt, request, err := book.Claim(context.Background(), submission)
			if err != nil {
				t.Fatal(err)
			}
			result, err := attempt.Send(server.Client(), request, issuer.Consume)
			if err != nil || posts.Load() != 1 || !result.Sent || result.Outcome != "observed" || !book.Available() {
				t.Fatalf("%+v posts%d err%v", result, posts.Load(), err)
			}
			restarted, err := NewEvidenceStore(book.store.root, clock)
			if err != nil || !restarted.Available() {
				t.Fatal("accepted receipt lost on restart", err)
			}
		})
	}
}
