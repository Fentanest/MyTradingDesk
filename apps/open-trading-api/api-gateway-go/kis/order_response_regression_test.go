package kis

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
)

func TestOrderPostNeverReplaysEvenWhenCallerRequestsMultipleAttempts(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
		outcome    string
	}{
		{"quota", `{"rt_cd":"1","msg_cd":"EGW00201"}`, 500, orderguard.ResponseRejected},
		// EGW00215 is not in the order-response contract (the KIS ledger-limit
		// notice covers balance reads only), so a POST response stays
		// fail-closed Unknown. The guarantee here is one physical dispatch.
		{"ledger-quota", `{"rt_cd":"1","msg_cd":"EGW00215"}`, 500, orderguard.ResponseUnknown},
		{"token-invalid", `{"rt_cd":"1","msg_cd":"EGW00123"}`, 200, orderguard.ResponseRejected},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var posts atomic.Int64
			expiry := time.Now().In(time.FixedZone("KST", 9*3600)).Add(time.Hour).Format("2006-01-02 15:04:05")
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/oauth2/tokenP" {
					fmt.Fprintf(w, `{"access_token":"fixture","access_token_token_expired":%q}`, expiry)
					return
				}
				if r.URL.Path != "/uapi/domestic-stock/v1/trading/order-cash" {
					t.Error(r.URL.Path)
				}
				posts.Add(1)
				w.WriteHeader(tc.status)
				w.Write([]byte(tc.body))
			}))
			defer server.Close()
			c := NewClient(auth.NewManager(&config.Config{MyApp: "fixture", MySec: "fixture", ProdUrl: server.URL}))
			_, _, err := c.CallWithHeadersLimit(auth.WithKISOrigin(context.Background(), "manual"), "fixture", "prod", http.MethodPost, "/uapi/domestic-stock/v1/trading/order-cash", "TTTC0802U", nil, map[string]any{"ORD_QTY": "1"}, nil, 3)
			var result *orderguard.ResponseError
			if posts.Load() != 1 || !errors.As(err, &result) || result.Decision.Outcome != tc.outcome {
				t.Fatalf("post=%d result=%+v err=%v", posts.Load(), result, err)
			}
			if tc.outcome == orderguard.ResponseRejected && result.Decision.ErrorPayload()["sent"] != true {
				t.Fatalf("post=%d rejected response not marked sent: %v", posts.Load(), result.Decision.ErrorPayload())
			}
		})
	}
}
