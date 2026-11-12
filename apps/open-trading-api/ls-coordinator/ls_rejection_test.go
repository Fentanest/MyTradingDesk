package main

import (
	"context"
	"encoding/json"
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
			if tc.known && (out.Result != "broker_rejected" || out.Code != orderguard.LSResponseCode([]byte(tc.raw)) || out.Sent == nil || !*out.Sent) {
				t.Fatalf("known evidence missing %+v", out)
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
