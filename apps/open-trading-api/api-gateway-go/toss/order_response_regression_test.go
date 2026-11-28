package toss

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
)

func TestMutationTransportFailureRetainsCommonUnknown(t *testing.T) {
	var posts atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth2/token":
			w.Write([]byte(`{"access_token":"fixture","expires_in":3600}`))
		case "/api/v1/accounts":
			w.Write([]byte(`{"result":[{"accountNo":"fixture","accountSeq":77,"accountType":"BROKERAGE"}]}`))
		case "/api/v1/orders":
			posts.Add(1)
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			conn.Close()
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	c := testClient(server.URL)
	_, _, err := c.Call(fixtureOrderContext(), "prod", http.MethodPost, "/api/v1/orders", map[string]any{"symbol": "005930", "side": "BUY", "orderType": "LIMIT", "quantity": "1", "price": "100"}, true)
	var result *orderguard.ResponseError
	if posts.Load() != 1 || !errors.As(err, &result) || result.Decision.Outcome != orderguard.ResponseUnknown || result.Decision.ErrorPayload()["sent"] != nil {
		t.Fatalf("post=%d result=%+v error=%v", posts.Load(), result, err)
	}
}

func TestMutationRateLimitResponseIsTerminalPhysicalPostOnce(t *testing.T) {
	var posts atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth2/token":
			w.Write([]byte(`{"access_token":"fixture","expires_in":3600}`))
		case "/api/v1/accounts":
			w.Write([]byte(`{"result":[{"accountNo":"fixture","accountSeq":77,"accountType":"BROKERAGE"}]}`))
		case "/api/v1/orders":
			posts.Add(1)
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(429)
			w.Write([]byte(`{"error":{"code":"rate-limit"}}`))
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	_, _, err := testClient(server.URL).Call(fixtureOrderContext(), "prod", http.MethodPost, "/api/v1/orders", map[string]any{"symbol": "005930", "side": "BUY", "orderType": "LIMIT", "quantity": "1", "price": "100"}, true)
	var result *orderguard.ResponseError
	if posts.Load() != 1 || !errors.As(err, &result) || result.Decision.Outcome != orderguard.ResponseRejected || result.Decision.Category != "quota" || result.Decision.ErrorPayload()["sent"] != true {
		t.Fatalf("post=%d result=%+v error=%v", posts.Load(), result, err)
	}
}
