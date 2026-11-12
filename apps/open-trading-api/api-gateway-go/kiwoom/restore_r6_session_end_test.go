package kiwoom

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
)

// 요구 6(복원): 대기(토큰 발급) 중 허용 세션이 끝나면 물리 주문을 내지 않는다.
// 원문 단언: c1aadd1a^ n18_test.go (대기 전후 시각 경계). 16시 고정 금지는 폐지됐으므로
// 실제 허용 세션 끝(20:00 KST)을 경계로 쓴다.
func TestRestoreR6KiwoomSessionEndDuringTokenWaitSendsNothing(t *testing.T) {
	open := time.Date(2026, 9, 14, 19, 59, 59, 0, time.FixedZone("KST", 9*3600)).UTC()
	closed := time.Date(2026, 9, 14, 20, 0, 1, 0, time.FixedZone("KST", 9*3600)).UTC()
	clock := &n18Clock{wall: open}
	var oauth, posts atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/token" {
			oauth.Add(1)
			clock.mu.Lock()
			clock.wall = closed // 토큰 대기 중 세션 종료를 넘김
			clock.mu.Unlock()
			w.Write([]byte(`{"token":"fixture-token","expires_dt":"20260915100000","return_code":0}`))
			return
		}
		posts.Add(1)
		w.Write([]byte(`{"return_code":0,"ord_no":"fixture-order"}`))
	}))
	defer server.Close()
	client := NewClient(&config.Config{KiwoomProdApp: "fixture", KiwoomProdSec: "fixture", KiwoomProdURL: server.URL})
	client.OrderGuard = &orderguard.Gate{Policy: orderguard.DefaultPolicy(), Clock: clock}
	body := map[string]any{"stk_cd": "005930", "ord_qty": "1", "dmst_stex_tp": "NXT", "trde_tp": "0"}
	_, _, err := client.Call(orderguard.WithExecutionWindow(context.Background(), orderguard.ExecutionWindow{StartUTC: open.Add(-time.Hour).Unix(), EndUTC: closed.Add(-time.Second).Unix()}), "prod", "/api/dostk/ordr", "kt10000", body)
	if oauth.Load() != 1 {
		t.Fatalf("token wait did not run (oauth=%d)", oauth.Load())
	}
	if posts.Load() != 0 || err == nil {
		t.Fatalf("session ended during token wait but order was sent: posts=%d err=%v", posts.Load(), err)
	}
}

func TestOrderWindowKiwoomTransportControls(t *testing.T) {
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

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/oauth2/token" {
					clock.mu.Lock()
					clock.wall = open.Add(time.Duration(tc.delta) * time.Second)
					clock.mu.Unlock()
					w.Write([]byte(`{"return_code":0,"token":"fixture-token","expires_in":3600}`))
					return
				}
				posts.Add(1)
				if tc.name == "late-response-accepted" {
					clock.mu.Lock()
					clock.wall = end.Add(time.Second)
					clock.mu.Unlock()
				}
				w.Write([]byte(`{"return_code":0,"ord_no":"fixture"}`))
			}))
			defer server.Close()
			c := NewClient(&config.Config{KiwoomProdApp: "fixture", KiwoomProdSec: "fixture", KiwoomProdURL: server.URL})
			c.OrderGuard = &orderguard.Gate{Policy: orderguard.DefaultPolicy(), Clock: clock}
			path, tr := "/api/dostk/ordr", "kt10000"
			if tc.foreign {
				path, tr = "/api/us/ordr", "ust20000"
			}
			if tc.cancel {
				tr = "kt10003"
			}
			_, raw, err := c.Call(ctx, "prod", path, tr, map[string]any{"stk_cd": "005930", "ord_qty": "1", "dmst_stex_tp": "NXT", "trde_tp": "0"})
			if posts.Load() != want || (err == nil) != (want == 1) {
				t.Fatalf("posts=%d want=%d err=%v", posts.Load(), want, err)
			}
			if tc.name == "late-response-accepted" {
				timing, ok := raw["_order_session"].(*orderguard.ResponseTiming)
				if !ok || !timing.AfterSessionEnd || timing.BrokerOutcome != "accepted" {
					t.Fatalf("late acceptance lost: %+v", raw)
				}
			}
			if tc.name == "input-expired" {
				d, ok := err.(*orderguard.Denial)
				if !ok || d.Code != "order_input_expired" {
					t.Fatalf("wrong input expiry reason: %v", err)
				}
			}
			if want == 0 {
				d, ok := err.(*orderguard.Denial)
				if !ok || d.Sent {
					t.Fatalf("no-send proof lost: %T %v", err, err)
				}
			}
		})
	}
}
