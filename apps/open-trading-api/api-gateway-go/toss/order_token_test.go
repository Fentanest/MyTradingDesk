package toss

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
)

func TestTossOrderResponsesSendOnceAndInvalidateOnlyConfirmedRevocation(t *testing.T) {
	for _, tc := range []struct {
		name, payload, outcome string
		status                 int
		wantIssues             int64
	}{
		{"rate", `{"error":{"code":"rate-limit"}}`, orderguard.ResponseRejected, 429, 1},
		{"revoked", `{"error":{"code":"token-revoked"}}`, orderguard.ResponseRejected, 401, 2},
		{"unknown", `{"error":{"code":"token-revoked"}}`, orderguard.ResponseUnknown, 504, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var issues, sends atomic.Int64
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/oauth2/token":
					fmt.Fprintf(w, `{"access_token":"fixture-%d","expires_in":3600}`, issues.Add(1))
				case "/api/v1/orders/fixture/cancel":
					sends.Add(1)
					w.WriteHeader(tc.status)
					fmt.Fprint(w, tc.payload)
				case "/api/v1/holdings":
					if r.Header.Get("Authorization") != fmt.Sprintf("Bearer fixture-%d", tc.wantIssues) {
						t.Error("follow-up read used the wrong token")
					}
					fmt.Fprint(w, `{"result":[]}`)
				default:
					t.Errorf("unexpected fixture path: %s", r.URL.Path)
				}
			}))
			defer server.Close()
			client := testClient(server.URL)
			ctx := fixtureOrderContext()
			_, _, err := client.Call(ctx, "prod", http.MethodPost, "/api/v1/orders/fixture/cancel", map[string]any{}, false)
			var response *orderguard.ResponseError
			if !errors.As(err, &response) || response.Decision.Outcome != tc.outcome || sends.Load() != 1 || issues.Load() != 1 {
				t.Fatalf("unexpected order result: err=%v sends=%d issues=%d", err, sends.Load(), issues.Load())
			}
			if _, _, err := client.Call(ctx, "prod", http.MethodGet, "/api/v1/holdings", nil, false); err != nil {
				t.Fatal(err)
			}
			if sends.Load() != 1 || issues.Load() != tc.wantIssues {
				t.Fatalf("next read: sends=%d issues=%d, want 1/%d", sends.Load(), issues.Load(), tc.wantIssues)
			}
		})
	}
}
