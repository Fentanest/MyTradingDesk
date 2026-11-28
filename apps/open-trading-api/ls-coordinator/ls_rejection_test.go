package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestLSQuotaKnownRejectionAndUnknownTerminalReplay(t *testing.T) {
	for _, tc := range []struct {
		name, raw string
		status    int
		known     bool
	}{
		{"exact-code", `{"rsp_cd":"IGW00201","rsp_msg":"quota"}`, 200, true},
		{"exact-code-http429", `{"rsp_cd":"IGW00201"}`, 429, true},
		{"business-rejection", `{"rsp_cd":"01234","rsp_msg":"잔고 부족"}`, 200, true},
		{"message-only-with-business-code", `{"rsp_cd":"OTHER_CODE","rsp_msg":"IGW00201 거래건수를 초과"}`, 200, true},
		{"message-only-missing-code", `{"rsp_msg":"IGW00201 거래건수를 초과"}`, 200, false},
		{"missing-code", `{"rsp_msg":"quota"}`, 429, false},
		{"malformed", `{`, 200, false},
		{"contradictory-order-id", `{"rsp_cd":"01234","CSPAT00601OutBlock2":{"OrdNo":17}}`, 200, false},
		{"http400", `{"rsp_cd":"01234"}`, 400, true},
		{"http401", `{"rsp_cd":"IGW00121"}`, 401, true},
		{"http403-empty", "", 403, true},
		{"http403-opaque", `{"rsp_cd":"AUTH","CSPAT00601OutBlock2":"fixture-private"}`, 403, true},
		{"status-mismatch", `{"rsp_cd":"IGW00201"}`, 500, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var posts atomic.Int64
			e, _ := testEgress(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/oauth2/token" {
					w.Write([]byte(`{"access_token":"fixture","expires_in":3600}`))
					return
				}
				posts.Add(1)
				w.WriteHeader(tc.status)
				w.Write([]byte(tc.raw))
			})
			req := executeFixture("CSPAT00601", "execution/account-critical", map[string]any{"CSPAT00601InBlock1": map[string]any{"IsuNo": "A005930", "OrdQty": 1}})
			out, err := e.Execute(context.Background(), req)
			if err != nil || posts.Load() != 1 || out.Retryable || out.OutcomeUnknown == tc.known {
				t.Fatalf("out=%+v posts%d err%v", out, posts.Load(), err)
			}
			wantCode := orderguard.LSResponseCode([]byte(tc.raw))

			if tc.known && (out.Result != "broker_rejected" || out.Code != wantCode || out.Sent == nil || !*out.Sent) {
				t.Fatalf("known evidence missing %+v", out)
			}
			if tc.name == "contradictory-order-id" {
				if out.Decision == nil || out.Decision.ReceivedOrderID != "17" || len(out.Payload) != 0 {
					t.Fatal("private/raw or reconciliation outcome lost", out)
				}
				dir := filepath.Join(filepath.Dir(e.orderJournal.path), "ls-private-order-responses")
				files, _ := os.ReadDir(dir)
				if len(files) != 1 {
					t.Fatal("private response missing")
				}
				info, _ := files[0].Info()
				original, readErr := os.ReadFile(filepath.Join(dir, files[0].Name()))
				if readErr != nil || info.Mode().Perm() != 0600 || string(original) != tc.raw {
					t.Fatal("original response proof changed", readErr)
				}
			}
			ledger := e.coordinator.ledger
			e.coordinator.Close()
			c := NewCoordinator(ledger, map[string]time.Duration{"oauth2-token": time.Millisecond, "CSPAT00601": time.Millisecond})
			defer c.Close()
			restored, err := NewEgress(c, filepath.Dir(filepath.Dir(e.orderJournal.path)))
			if err != nil {
				t.Fatal(err)
			}
			replay, err := restored.Execute(context.Background(), req)
			if err != nil || posts.Load() != 1 {
				t.Fatal("replayed broker request", err)
			}
			a, _ := json.Marshal(out)
			b, _ := json.Marshal(replay)
			if string(a) != string(b) {
				t.Fatalf("terminal changed after restart %s / %s", a, b)
			}
			if tc.known {
				data, _ := os.ReadFile(e.orderJournal.path)
				if len(data) == 0 {
					t.Fatal("terminal journal missing")
				}
			}
		})
	}
}
func TestLSReadProseDoesNotRetryAndExactQuotaDoes(t *testing.T) {
	for _, code := range []string{"IGW00201", "OTHER_CODE"} {
		t.Run(code, func(t *testing.T) {
			var reads atomic.Int64
			e, _ := testEgress(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/oauth2/token" {
					w.Write([]byte(`{"access_token":"fixture","expires_in":3600}`))
					return
				}
				n := reads.Add(1)
				if n == 1 {
					json.NewEncoder(w).Encode(map[string]string{"rsp_cd": code, "rsp_msg": "IGW00201 거래건수를 초과"})
				} else {
					w.Write([]byte(`{"rsp_cd":"00000","t8451OutBlock":{"hname":"fixture"}}`))
				}
			})
			req := executeFixture("t8451", "interactive-market-data", map[string]any{"t8451InBlock": map[string]any{"shcode": "005930", "exchgubun": "K"}})
			_, err := e.Execute(context.Background(), req)
			want := int64(1)
			if code == "IGW00201" {
				want = 2
			}
			if err != nil || reads.Load() != want {
				t.Fatalf("reads%d want%d err%v", reads.Load(), want, err)
			}
		})
	}
}

func TestLSOrderNumberSurvivesCoordinatorReplayWithoutResponseCode(t *testing.T) {
	for _, tr := range []string{"CSPAT00601", "COSAT00301", "COSAT00311"} {
		for _, status := range []int{200, 500} {
			t.Run(tr+fmt.Sprint(status), func(t *testing.T) {
				var posts atomic.Int64
				e, _ := testEgress(t, func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/oauth2/token" {
						w.Write([]byte(`{"access_token":"fixture","expires_in":3600}`))
						return
					}
					posts.Add(1)
					w.WriteHeader(status)
					json.NewEncoder(w).Encode(map[string]any{tr + "OutBlock2": map[string]any{"OrdNo": 17}})
				})
				req := executeFixture(tr, "execution/account-critical", map[string]any{tr + "InBlock1": map[string]any{"OrdQty": 1}})
				out, err := e.Execute(context.Background(), req)
				if err != nil || posts.Load() != 1 || out.Result != "success" || out.OutcomeUnknown || orderguard.LSOrderNumber(out.Payload, tr) != "17" {
					t.Fatalf("%+v posts%d err%v", out, posts.Load(), err)
				}
				ledger := e.coordinator.ledger
				e.coordinator.Close()
				c := NewCoordinator(ledger, map[string]time.Duration{"oauth2-token": time.Millisecond, tr: time.Millisecond})
				defer c.Close()
				restored, err := NewEgress(c, filepath.Dir(filepath.Dir(e.orderJournal.path)))
				if err != nil {
					t.Fatal(err)
				}
				again, err := restored.Execute(context.Background(), req)
				if err != nil || posts.Load() != 1 || again.OutcomeUnknown || orderguard.LSOrderNumber(again.Payload, tr) != "17" {
					t.Fatalf("replay %+v posts%d err%v", again, posts.Load(), err)
				}
			})
		}
	}
}

func TestLSUnknownPreservesUncertaintyWhenPrivateOriginalCannotBeSaved(t *testing.T) {
	var posts atomic.Int64
	e, _ := testEgress(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/token" {
			fmt.Fprint(w, `{"access_token":"fixture","expires_in":3600}`)
			return
		}
		posts.Add(1)
		fmt.Fprint(w, `{"rsp_cd":"00000"}`)
	})
	dir := filepath.Join(filepath.Dir(e.orderJournal.path), "ls-private-order-responses")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0000); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0700)
	req := executeFixture("CSPAT00601", "execution/account-critical", map[string]any{"CSPAT00601InBlock1": map[string]any{"IsuNo": "A005930", "OrdQty": 1}})
	out, err := e.Execute(context.Background(), req)
	if err != nil || posts.Load() != 1 || !out.OutcomeUnknown || out.Result != "outcome_unknown" || out.Retryable || out.Sent == nil || !*out.Sent {
		t.Fatalf("save failure resolved a sent unknown: %+v posts=%d err=%v", out, posts.Load(), err)
	}
	if out.Decision == nil || out.Decision.Outcome != orderguard.ResponseUnknown || !out.Decision.EvidenceUnavailable || out.Decision.EvidenceRef != "" || out.privateResponseSHA != "" || len(out.Payload) != 0 {
		t.Fatalf("fabricated private proof: %+v", out)
	}
	if out.Error != "original response evidence could not be preserved; reconcile before further orders" {
		t.Fatalf("preservation failure was not reached: %q", out.Error)
	}
	raw, err := os.ReadFile(e.orderJournal.path)
	if err != nil {
		t.Fatal(err)
	}
	var terminal *orderJournalResponse
	for _, line := range bytes.Split(raw, []byte("\n")) {
		var event orderJournalEvent
		if json.Unmarshal(line, &event) == nil && event.Kind == "send_terminal" {
			terminal = event.Response
		}
	}
	if terminal == nil || !terminal.OutcomeUnknown || terminal.Result != "outcome_unknown" || terminal.Decision == nil || terminal.Decision.Outcome != orderguard.ResponseUnknown {
		t.Fatalf("persisted private-save failure lost unknown: %+v", terminal)
	}
	t.Log("physical POST=1; private preservation fails; returned and persisted U=true/Decision unknown; no fake evidence ref")
}
