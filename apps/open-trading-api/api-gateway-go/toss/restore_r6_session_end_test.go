package toss

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
)

// 요구 6(복원): 토스 계좌 조회 대기 중 허용 세션이 끝나면 물리 주문을 내지 않는다.
// 원문: c1aadd1a^ n18_test.go 「account wait crossing 16:00」. 경계는 실제 허용 세션 끝 20:00 KST.
func TestRestoreR6TossSessionEndDuringAccountWaitSendsNothing(t *testing.T) {
	kst := time.FixedZone("KST", 9*3600)
	open := time.Date(2026, 9, 14, 19, 59, 59, 0, kst).UTC()
	closed := time.Date(2026, 9, 14, 20, 0, 1, 0, kst).UTC()
	clock := &n18Clock{wall: open}
	var posts, accounts atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth2/token":
			w.Write([]byte(`{"access_token":"fixture-token","expires_in":3600}`))
		case "/api/v1/accounts":
			accounts.Add(1)
			clock.set(closed)
			w.Write([]byte(`{"result":[{"accountNo":"fixture-only","accountSeq":77,"accountType":"BROKERAGE"}]}`))
		case "/api/v1/orders":
			posts.Add(1)
			w.Write([]byte(`{"result":{"orderId":"fixture-order"}}`))
		default:
			t.Errorf("unexpected %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	c := testClient(server.URL)
	c.OrderGuard = &orderguard.Gate{Policy: orderguard.DefaultPolicy(), Clock: clock}
	body := map[string]any{"symbol": "005930", "side": "BUY", "orderType": "LIMIT", "timeInForce": "DAY", "quantity": "1", "price": "100"}
	_, _, err := c.Call(orderguard.WithExecutionWindow(context.Background(), orderguard.ExecutionWindow{StartUTC: open.Add(-time.Hour).Unix(), EndUTC: closed.Add(-time.Second).Unix()}), "prod", "POST", "/api/v1/orders", body, true)
	if accounts.Load() != 1 {
		t.Fatalf("account wait did not run (accounts=%d err=%v)", accounts.Load(), err)
	}
	if posts.Load() != 0 || err == nil {
		t.Fatalf("session ended during account wait but order was sent: posts=%d err=%v", posts.Load(), err)
	}
}

func TestOrderWindowTossTransportControls(t *testing.T) {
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
				switch r.URL.Path {
				case "/oauth2/token":
					w.Write([]byte(`{"access_token":"fixture","expires_in":3600}`))
				case "/api/v1/accounts":
					clock.set(open.Add(time.Duration(tc.delta) * time.Second))
					w.Write([]byte(`{"result":[{"accountNo":"fixture","accountSeq":77,"accountType":"BROKERAGE"}]}`))
				default:
					posts.Add(1)
					if tc.name == "late-response-accepted" {
						clock.set(end.Add(time.Second))
					}
					w.Write([]byte(`{"result":{"orderId":"fixture"}}`))
				}
			}))
			defer server.Close()
			c := testClient(server.URL)
			c.OrderGuard = &orderguard.Gate{Policy: orderguard.DefaultPolicy(), Clock: clock}
			path := "/api/v1/orders"
			if tc.cancel {
				path = "/api/v1/orders/fixture/cancel"
			}
			_, raw, err := c.Call(ctx, "prod", http.MethodPost, path, map[string]any{"symbol": "005930", "side": "BUY", "orderType": "LIMIT", "quantity": "1", "price": "100"}, true)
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
