package kis

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
)

func TestKISOrderResponsesSendOnceAndInvalidateOnlyConfirmedRevocation(t *testing.T) {
	for _, tc := range []struct {
		name, code, outcome string
		status              int
		wantIssues          int64
	}{
		{"quota", "EGW00201", orderguard.ResponseRejected, 504, 0},
		{"revoked", "EGW00123", orderguard.ResponseRejected, 401, 1},
		{"unknown", "EGW00123", orderguard.ResponseUnknown, 504, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const orderPath = "/uapi/overseas-stock/v1/trading/order"
			dir := filepath.Join(t.TempDir(), "tokens")
			mk4bSeed(t, dir, "prod")
			var issues, sends atomic.Int64
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/oauth2/tokenP":
					issues.Add(1)
					expiry := time.Now().In(time.FixedZone("KST", 9*3600)).Add(2 * time.Hour).Format("2006-01-02 15:04:05")
					fmt.Fprintf(w, `{"access_token":"fixture-new","access_token_token_expired":%q}`, expiry)
				case orderPath:
					sends.Add(1)
					w.WriteHeader(tc.status)
					fmt.Fprintf(w, `{"rt_cd":"1","msg_cd":%q}`, tc.code)
				case "/uapi/domestic-stock/v1/quotations/inquire-price":
					want := "Bearer old-prod"
					if tc.wantIssues != 0 {
						want = "Bearer fixture-new"
					}
					if r.Header.Get("Authorization") != want {
						t.Error("follow-up read used the wrong token")
					}
					fmt.Fprint(w, `{"rt_cd":"0","output":{}}`)
				default:
					t.Errorf("unexpected fixture path: %s", r.URL.Path)
				}
			}))
			defer server.Close()
			client := NewClient(auth.NewManagerWithTokenCache(&config.Config{MyApp: "prod", MySec: "fixture", ProdUrl: server.URL}, dir))
			ctx := auth.WithKISOrigin(context.Background(), "manual")
			_, _, err := client.CallWithHeaders(ctx, "alice", "prod", http.MethodPost, orderPath, "TTTT1002U", nil, map[string]any{}, nil)
			var response *orderguard.ResponseError
			if !errors.As(err, &response) || response.Decision.Outcome != tc.outcome || sends.Load() != 1 || issues.Load() != 0 {
				t.Fatalf("unexpected order result: err=%v sends=%d issues=%d", err, sends.Load(), issues.Load())
			}
			if _, _, err := client.CallWithHeaders(ctx, "alice", "prod", http.MethodGet, "/uapi/domestic-stock/v1/quotations/inquire-price", "FHKST01010100", nil, nil, nil); err != nil {
				t.Fatal(err)
			}
			if sends.Load() != 1 || issues.Load() != tc.wantIssues {
				t.Fatalf("next read: sends=%d issues=%d, want 1/%d", sends.Load(), issues.Load(), tc.wantIssues)
			}
		})
	}
}
