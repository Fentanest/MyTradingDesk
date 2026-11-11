package main

import (
	"context"
	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type n18Clock struct {
	mu   sync.Mutex
	wall time.Time
	mono time.Duration
}

func (c *n18Clock) Wall() time.Time     { c.mu.Lock(); defer c.mu.Unlock(); return c.wall }
func (c *n18Clock) Mono() time.Duration { c.mu.Lock(); defer c.mu.Unlock(); return c.mono }
func TestN18LSPreAuthAndAfterQueueLedgerBoundary(t *testing.T) {
	blocked, _ := time.Parse(time.RFC3339, "2026-09-14T07:00:00Z")
	clock := &n18Clock{wall: blocked}
	var oauth, posts atomic.Int64
	var jump atomic.Bool
	gate := &orderguard.Gate{Policy: orderguard.Policy{}, Clock: clock}
	e, _ := testEgressWithLedgerFailure(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/token" {
			oauth.Add(1)
			w.Write([]byte(`{"access_token":"fixture-token","expires_in":3600}`))
			return
		}
		posts.Add(1)
		w.Write([]byte(`{"rsp_cd":"00000","CSPAT00801OutBlock2":{"OrdNo":123},"COSAT00301OutBlock2":{"OrdNo":123}}`))
	}, func(event map[string]any) error {
		if jump.Load() && event["kind"] == "send_started" && event["tr"] == "CSPAT00601" {
			clock.mu.Lock()
			clock.wall = blocked
			clock.mu.Unlock()
			gate.Policy = orderguard.Policy{} // actual policy invalidation after the ledger wait
		}
		return nil
	})
	e.orderGuard = gate // invalid policy must stop before OAuth or transport
	ctx := context.Background()
	for _, tr := range []string{"CSPAT00601", "CSPAT00701"} {
		req := executeFixture(tr, "execution/account-critical", map[string]any{tr + "InBlock1": map[string]any{"IsuNo": "A005930", "OrdQty": 1}})
		req.RequestID = tr
		if _, err := e.Execute(ctx, req); err == nil {
			t.Fatal(tr)
		}
	}
	if oauth.Load() != 0 || posts.Load() != 0 {
		t.Fatal("blocked LS used auth")
	}
	gate.Policy = orderguard.DefaultPolicy()
	for _, tr := range []string{"CSPAT00601", "CSPAT00701", "CSPAT00801", "COSAT00301"} {
		req := executeFixture(tr, "execution/account-critical", map[string]any{tr + "InBlock1": map[string]any{"IsuNo": "A005930", "OrdQty": 1}})
		req.RequestID = tr
		if _, err := e.Execute(ctx, req); err != nil {
			t.Fatal(err)
		}
	}
	if posts.Load() != 4 {
		t.Fatal("cancel/foreign positive controls missing")
	}
	clock.mu.Lock()
	clock.wall = blocked.Add(-time.Second)
	clock.mu.Unlock()
	jump.Store(true)
	req := executeFixture("CSPAT00601", "execution/account-critical", map[string]any{"CSPAT00601InBlock1": map[string]any{"IsuNo": "A005930", "OrdQty": 1}})
	req.RequestID = "late"
	result, err := e.Execute(ctx, req)
	if err != nil || result.Result != "blocked" || posts.Load() != 4 {
		t.Fatalf("after Acquire/ledger boundary err=%v sends=%d", err, posts.Load())
	}
	t.Logf("oauth=%d physical_mutations=%d; late Acquire/ledger crossing mutation=0", oauth.Load(), posts.Load())
}
