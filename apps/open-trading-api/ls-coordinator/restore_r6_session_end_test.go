package main

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
)

// 요구 6(복원): LS 조정기 대기(원장 기록) 중 허용 세션이 끝나면 물리 주문을 내지 않는다.
// 원문: a37195de^ n18_test.go. 폐지된 16시 대신 실제 허용 세션 끝 20:00 KST 를 경계로 쓴다.
func TestRestoreR6LSSessionEndDuringLedgerWaitSendsNothing(t *testing.T) {
	kst := time.FixedZone("KST", 9*3600)
	open := time.Date(2026, 9, 14, 19, 59, 59, 0, kst).UTC()
	closed := time.Date(2026, 9, 14, 20, 0, 1, 0, kst).UTC()
	clock := &n18Clock{wall: open}
	var posts atomic.Int64
	e, _ := testEgressWithLedgerFailure(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/token" {
			w.Write([]byte(`{"access_token":"fixture-token","expires_in":3600}`))
			return
		}
		posts.Add(1)
		w.Write([]byte(`{"rsp_cd":"00000","CSPAT00601OutBlock2":{"OrdNo":123}}`))
	}, func(event map[string]any) error {
		if event["kind"] == "send_started" {
			clock.mu.Lock()
			clock.wall = closed
			clock.mu.Unlock()
		}
		return nil
	})
	e.orderGuard = &orderguard.Gate{Policy: orderguard.DefaultPolicy(), Clock: clock}
	req := executeFixture("CSPAT00601", "execution/account-critical", map[string]any{"CSPAT00601InBlock1": map[string]any{"IsuNo": "A005930", "OrdQty": 1}})
	req.RequestID = "r6-ls"
	req.ExecutionWindow = &ExecutionWindow{StartUTC: open.Add(-time.Hour).Unix(), EndUTC: closed.Add(-time.Second).Unix()}
	result, err := e.Execute(context.Background(), req)
	if posts.Load() != 0 || (err == nil && result.Result != "blocked") {
		t.Fatalf("session ended during wait but LS order was sent: posts=%d err=%v result=%+v", posts.Load(), err, result)
	}
}

func TestOrderWindowLSTransportControls(t *testing.T) {
	for _, tc := range []struct {
		name, at, end           string
		delta                   int64
		permit, cancel, foreign bool
	}{
		{"inside-before", "2026-09-14T19:59:58+09:00", "2026-09-14T20:00:00+09:00", 1, true, false, false},
		{"input-expired", "2026-09-14T19:00:00+09:00", "2026-09-14T20:00:00+09:00", 3, true, false, false},
		{"late-response-accepted", "2026-09-14T19:59:58+09:00", "2026-09-14T20:00:00+09:00", 1, true, false, false},
		{"boundary-after", "2026-09-14T19:59:58+09:00", "2026-09-14T20:00:00+09:00", 3, true, false, false},
		{"early-close", "2026-11-27T12:59:58-05:00", "2026-11-27T13:00:00-05:00", 3, true, false, true},
		{"us-boundary", "2026-09-14T15:59:58-04:00", "2026-09-14T16:00:00-04:00", 3, true, false, true},
		{"unavailable", "2026-09-14T19:59:58+09:00", "2026-09-14T20:00:00+09:00", 3, false, false, false},
		{"cancel-after", "2026-09-14T19:59:58+09:00", "2026-09-14T20:00:00+09:00", 3, false, true, false},
		{"us-cancel-weekend", "2026-09-19T12:00:00-04:00", "2026-09-18T20:00:00-04:00", 0, false, true, true},
		{"us-cancel-after-close", "2026-09-14T20:30:00-04:00", "2026-09-14T20:00:00-04:00", 0, false, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			open, _ := time.Parse(time.RFC3339, tc.at)
			end, _ := time.Parse(time.RFC3339, tc.end)
			clock := &n18Clock{wall: open}
			var posts atomic.Int64
			ctx := context.Background()
			if tc.permit {
				w := orderguard.ExecutionWindow{StartUTC: open.Add(-time.Hour).Unix(), EndUTC: end.Unix()}
				if tc.name == "input-expired" {
					w = w.WithInputValidity(open.Add(2 * time.Second).Unix())
				}
				ctx = orderguard.WithExecutionWindow(ctx, w)
			}
			want := int64(0)
			if tc.cancel || tc.permit && open.Unix()+tc.delta < end.Unix() {
				want = 1
			}

			if tc.name == "input-expired" {
				want = 0
			}

			tr := "CSPAT00601"
			if tc.cancel {
				tr = "CSPAT00801"
			}
			if tc.foreign {
				tr = "COSAT00301"
			}
			e, _ := testEgressWithLedgerFailure(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/oauth2/token" {
					w.Write([]byte(`{"access_token":"fixture","expires_in":3600}`))
					return
				}
				posts.Add(1)
				if tc.name == "late-response-accepted" {
					clock.mu.Lock()
					clock.wall = end.Add(time.Second)
					clock.mu.Unlock()
				}
				w.Write([]byte(`{"rsp_cd":"00000","` + tr + `OutBlock2":{"OrdNo":123}}`))
			}, func(event map[string]any) error {
				if event["kind"] == "send_started" && event["tr"] == tr {
					clock.mu.Lock()
					clock.wall = open.Add(time.Duration(tc.delta) * time.Second)
					clock.mu.Unlock()
				}
				return nil
			})
			e.orderGuard = &orderguard.Gate{Policy: orderguard.DefaultPolicy(), Clock: clock}
			fields := map[string]any{"IsuNo": "A005930", "OrdQty": 1}
			if tc.foreign && tc.cancel {
				fields["OrdPtnCode"] = "08"
			}
			req := executeFixture(tr, "execution/account-critical", map[string]any{tr + "InBlock1": fields})
			req.ExecutionWindow = orderguard.WindowFromContext(ctx)
			result, err := e.Execute(ctx, req)
			if !tc.permit && !tc.cancel {
				d, ok := err.(*orderguard.Denial)
				if !ok || d.Sent || posts.Load() != 0 {
					t.Fatalf("missing window: posts=%d err=%v", posts.Load(), err)
				}
				return
			}
			if posts.Load() != want || err != nil || (result.Result == "success") != (want == 1) {
				t.Fatalf("posts=%d want=%d err=%v result=%+v", posts.Load(), want, err, result)
			}
			if tc.name == "late-response-accepted" && (result.Session == nil || !result.Session.AfterSessionEnd || result.Result != "success") {
				t.Fatalf("late acceptance lost: %+v", result)
			}
			if tc.name == "input-expired" && result.Code != "order_input_expired" {
				t.Fatalf("wrong input expiry reason: %+v", result)
			}
			if want == 0 && (result.Sent == nil || *result.Sent || result.OutcomeUnknown || result.Result != "blocked") {
				t.Fatalf("no-send proof lost: %+v", result)
			}
		})
	}
}
