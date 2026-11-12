package orderguard

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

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
			} else if result.Outcome != "outcome_unknown" || book.Available() {
				t.Fatalf("unproven reject accepted: %+v", result)
			}
			restarted, err := NewEvidenceStore(book.store.root, clock)
			if err != nil || restarted.Available() != tc.rejected {
				t.Fatalf("restart available%v err%v", restarted.Available(), err)
			}
			if tc.rejected {
				// Legacy complete observations remain readable without erasing HALT files.
				path := filepath.Join(book.store.root, submission.Command.ID, "result.json")
				data, _ := os.ReadFile(path)
				var legacy Result
				json.Unmarshal(data, &legacy)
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
