package toss

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestKRREADOrderHistoryRetryAfterAndBudget(t *testing.T) {
	// Both markets use these exact list/detail resources. Mutation methods must
	// remain outside this read-only pacing group.
	for _, path := range []string{"/api/v1/orders?status=CLOSED&limit=100", "/api/v1/orders/fixture"} {
		if tossRateGroup(http.MethodGet, path) != "ORDER_HISTORY" || tossRateGroup(http.MethodPost, path) != "" {
			t.Fatal("order read group mismatch")
		}
	}
	if tossRateInterval("ORDER_HISTORY", time.Now()) != 200*time.Millisecond {
		t.Fatal("official 5 TPS pace missing")
	}
	for _, permanent := range []bool{false, true} {
		t.Run(fmt.Sprint(permanent), func(t *testing.T) {
			starts := []time.Time{}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/oauth2/token" {
					fmt.Fprint(w, `{"access_token":"fixture","expires_in":3600}`)
					return
				}
				if r.Method != http.MethodGet || r.URL.Path != "/api/v1/orders" {
					t.Error("unexpected call")
					http.NotFound(w, r)
					return
				}
				starts = append(starts, time.Now())
				if permanent || len(starts) == 1 {
					w.Header().Set("Retry-After", "1")
					w.WriteHeader(429)
					fmt.Fprint(w, `{"error":{"code":"rate-limit-exceeded"}}`)
					return
				}
				fmt.Fprint(w, `{"result":{"orders":[],"hasNext":false}}`)
			}))
			defer server.Close()
			client := testClient(server.URL)
			_, _, err := client.Call(context.Background(), "prod", http.MethodGet, "/api/v1/orders?status=CLOSED", nil, false)
			want := 2
			if permanent {
				want = 3
			}
			if (err != nil) != permanent || len(starts) != want {
				t.Fatalf("retry result: err=%v calls=%d", err, len(starts))
			}
			for i := 1; i < len(starts); i++ {
				if gap := starts[i].Sub(starts[i-1]); gap < 950*time.Millisecond {
					t.Fatalf("Retry-After bypassed: %s", gap)
				}
			}
		})
	}
}
