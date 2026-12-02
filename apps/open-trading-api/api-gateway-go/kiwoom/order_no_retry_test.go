package kiwoom

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestOrderResponseIsTerminalAndReadRetryUsesExactCodes(t *testing.T) {
	for _, tc := range []struct {
		name, path, tr string
		code           int
		continuation   bool
		posts, tokens  int64
	}{
		{"kr-token", "/api/dostk/ordr", "kt10000", 8005, false, 1, 2},
		{"us-token", "/api/us/ordr", "ust20000", 8005, false, 1, 2},
		{"kr-rate", "/api/dostk/ordr", "kt10000", 1700, false, 1, 1},
		{"kr-unproved-token", "/api/dostk/ordr", "kt10000", 8005, false, 1, 1},
		{"us-rate", "/api/us/ordr", "ust20000", 1700, false, 1, 1},
		{"order-prose", "/api/dostk/ordr", "kt10000", 1902, false, 1, 1},
		{"continuation-order", "/api/dostk/ordr", "kt10000", 8005, true, 1, 2},
		{"read-token", "/api/us/acnt", "ust21070", 8005, false, 2, 2},
		{"read-token-page", "/api/us/acnt", "ust21070", 8005, true, 2, 2},
		{"read-rate", "/api/us/acnt", "ust21070", 1700, false, 2, 1},
		{"read-prose", "/api/us/acnt", "ust21070", 1902, false, 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			open := time.Date(2026, 9, 14, 19, 59, 59, 0, time.FixedZone("KST", 9*3600))
			clock := &n18Clock{wall: open}
			var tokens, posts atomic.Int64
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/oauth2/token" {
					n := tokens.Add(1)
					fmt.Fprintf(w, `{"return_code":0,"token":"fixture-%d","expires_in":3600}`, n)
					return
				}
				n := posts.Add(1)
				if n == 1 {
					if n18OrderCandidate(tc.path, tc.tr) {
						clock.mu.Lock()
						clock.wall = open.Add(2 * time.Second)
						clock.mu.Unlock()
					}
					msg := "fixture response"
					if tc.code == 1902 {
						msg = "유효하지 않은 종목 · 8005와 1700은 문구 안에만 있음"
					}
					if tc.name == "kr-unproved-token" {
						w.WriteHeader(http.StatusGatewayTimeout)
					}
					fmt.Fprintf(w, `{"return_code":%d,"return_msg":%q}`, tc.code, msg)
					return
				}
				fmt.Fprint(w, `{"return_code":0,"ord_no":"fixture"}`)
			}))
			defer server.Close()
			client := NewClient(&config.Config{KiwoomProdApp: "fixture", KiwoomProdSec: "fixture", KiwoomProdURL: server.URL})
			client.OrderGuard.Clock = clock
			state := &orderguard.SubmissionState{}
			ctx := orderguard.WithSubmissionState(context.Background(), state)
			ctx = orderguard.WithExecutionWindow(ctx, orderguard.ExecutionWindow{StartUTC: open.Add(-time.Hour).Unix(), EndUTC: open.Add(time.Second).Unix()})
			body := map[string]any{"stk_cd": "005930", "ord_qty": "1", "ord_uv": "100", "trde_tp": "0", "dmst_stex_tp": "NXT"}
			var parsed map[string]any
			var err error
			if tc.continuation {
				_, parsed, _, err = client.CallWithContinuation(ctx, "prod", tc.path, tc.tr, body, "page")
			} else {
				_, parsed, err = client.Call(ctx, "prod", tc.path, tc.tr, body)
			}
			if posts.Load() != tc.posts || tokens.Load() != tc.tokens {
				t.Fatalf("business=%d want%d tokens=%d want%d err=%v", posts.Load(), tc.posts, tokens.Load(), tc.tokens, err)
			}
			if tc.posts == 1 {
				var denial *orderguard.Denial
				if err == nil || errors.As(err, &denial) {
					t.Fatalf("broker rejection replaced by no-send/success: %v", err)
				}
				if code, e := parseKiwoomReturnCode(parsed); e != nil || code != tc.code {
					t.Fatalf("original response lost: %v", parsed)
				}
				if n18OrderCandidate(tc.path, tc.tr) && !state.Dispatched.Load() {
					t.Fatal("execute entry proof lost")
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if tc.name == "kr-unproved-token" {
				var response *orderguard.ResponseError
				if !errors.As(err, &response) || response.Decision.Outcome != orderguard.ResponseUnknown {
					t.Fatalf("unproved token rejection was promoted: %v", err)
				}
			}
			if tc.code == 8005 {
				token, e := client.token(ctx, "prod")
				if e != nil || token != fmt.Sprintf("fixture-%d", tc.tokens) || tokens.Load() != tc.tokens {
					t.Fatalf("next request used wrong token: issues=%d err=%v", tokens.Load(), e)
				}
			}
		})
	}
}

func TestInvalidTokenCodeDoesNotUseProse(t *testing.T) {
	for _, code := range []any{8005, "8005", float64(8005)} {
		if !kiwoomTokenInvalid(map[string]any{"return_code": code, "return_msg": "fixture"}) {
			t.Fatal(code)
		}
	}
	for _, raw := range []string{`{"return_code":1902,"return_msg":"유효하지 않은 종목 [8005]"}`, `{"return_code":8003,"return_msg":"Access Token 조회 실패"}`, `{"return_code":0,"return_msg":"8005"}`} {
		var parsed map[string]any
		json.Unmarshal([]byte(raw), &parsed)
		if kiwoomTokenInvalid(parsed) {
			t.Fatal(raw)
		}
	}
}
