package kiwoom

import (
	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type n18Clock struct {
	mu   sync.Mutex
	wall time.Time
}

func (c *n18Clock) Wall() time.Time     { c.mu.Lock(); defer c.mu.Unlock(); return c.wall }
func (c *n18Clock) Mono() time.Duration { return 0 }
func TestN18KiwoomPreAuthAndPostTokenBoundary(t *testing.T) {
	blocked, _ := time.Parse(time.RFC3339, "2026-09-14T07:00:00Z")
	clock := &n18Clock{wall: blocked}
	var oauth, posts atomic.Int64
	var jump atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/token" {
			oauth.Add(1)
			if jump.Load() {
				clock.mu.Lock()
				clock.wall = blocked
				clock.mu.Unlock()
			}
			w.Write([]byte(`{"token":"fixture-token","expires_in":3600,"return_code":0}`))
			return
		}
		posts.Add(1)
		w.Write(acceptedOrderReply(r))
	}))
	defer server.Close()
	client := NewClient(&config.Config{KiwoomProdApp: "fixture", KiwoomProdSec: "fixture", KiwoomProdURL: server.URL})
	client.OrderGuard = &orderguard.Gate{Policy: orderguard.Policy{}, Clock: clock} // unsupported policy must stop before OAuth
	ctx := fixtureOrderContext()
	body := map[string]any{"stk_cd": "005930", "ord_qty": "1"}
	for _, tr := range []string{"kt10000", "kt10001", "kt10002"} {
		if _, _, e := client.Call(ctx, "prod", "/api/dostk/ordr", tr, body); e == nil {
			t.Fatal(tr)
		}
	}
	if oauth.Load() != 0 || posts.Load() != 0 {
		t.Fatal("blocked high level called OAuth")
	}
	if _, _, e := client.Call(ctx, "prod", "/api/dostk/ordr", "kt10003", body); e != nil {
		t.Fatal(e)
	}
	if _, _, e := client.Call(ctx, "prod", "/api/us/ordr", "ust20000", body); e != nil {
		t.Fatal(e)
	}
	if posts.Load() != 2 {
		t.Fatal("cancel/foreign missing")
	}
	if err := client.invalidateTokenIf("prod", "fixture-token"); err != nil {
		t.Fatal(err)
	}
	clock.mu.Lock()
	clock.wall = time.Date(2026, 9, 13, 14, 59, 59, 0, time.UTC)
	clock.mu.Unlock()
	client.OrderGuard.Policy = orderguard.DefaultPolicy()
	body["trde_tp"] = "62" // abolished code: allowed before the effective date, rejected after token wait
	jump.Store(true)
	if _, _, e := client.Call(ctx, "prod", "/api/dostk/ordr", "kt10000", body); e == nil {
		t.Fatal("abolished order code crossed its effective date during token wait")
	}
	if posts.Load() != 2 {
		t.Fatal("late mutation sent")
	}
	t.Logf("oauth=%d physical_mutations=%d; late request hash/token completed but mutation=0", oauth.Load(), posts.Load())
}

// Positive order mocks use the documented fixed widths (KR 7, US 9).
func acceptedOrderReply(r *http.Request) []byte {
	if r.URL.Path == "/api/us/ordr" {
		return []byte(`{"return_code":0,"ord_no":"000000017"}`)
	}
	return []byte(`{"return_code":0,"ord_no":"0000017"}`)
}
