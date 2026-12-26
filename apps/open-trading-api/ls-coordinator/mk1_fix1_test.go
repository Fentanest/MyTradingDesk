package main

import (
	"context"
	"errors"
	"github.com/fentanest/mytradingdesk/pkg/svckit/testkit"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// R1: single-key env. The token single-flight leader's caller cancels while
// OAuth is in flight. Does that quarantine PROD and fail unrelated requests?
func TestMK1Fix1CancelledTokenLeaderPoisonsProd(t *testing.T) {
	var oauth, business atomic.Int64
	// The leader's caller deadline passes while its OAuth is in flight: it is
	// expired when that OAuth arrives, not after a fixed 80ms that a loaded
	// host can spend before sending it.
	ctx := testkit.NewManualDeadline(context.Background())
	e, _ := testEgress(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/token" {
			n := oauth.Add(1)
			if n == 1 {
				ctx.Expire()
				time.Sleep(300 * time.Millisecond)
			}
			_, _ = w.Write([]byte(`{"access_token":"tok","expires_in":3600}`))
			return
		}
		business.Add(1)
		_, _ = w.Write([]byte(`{"rsp_cd":"00000","CSPAT00601OutBlock2":{"OrdNo":"12345"}}`))
	})
	a := chartRequest("cancelled-leader")
	_, errA := e.Execute(ctx, a)
	if !errors.Is(errA, context.DeadlineExceeded) {
		t.Fatalf("cancel error=%v", errA)
	}
	if !e.pool.healthy(keyFingerprint(e.appKey)) {
		t.Error("cancellation quarantined PROD")
	}
	if got := e.credentials.Snapshot(); got.LastFailureAt != "" {
		t.Errorf("cancel recorded credential failure: %+v", got)
	}
	e.coordinator.stateOp(func(states map[string]*trState) {
		if states[rateKey(keyFingerprint(e.appKey), "oauth2-token")].failures != 0 {
			t.Error("cancel incremented OAuth failures")
		}
	})
	b := chartRequest("unrelated-after")
	out, err := e.Execute(context.Background(), b)
	t.Logf("B result=%q all=%v err=%v oauth=%d business=%d healthyProd=%v", out.Result, out.AllEligibleUnavailable, err, oauth.Load(), business.Load(), e.pool.healthy(keyFingerprint(e.appKey)))
	if err != nil || out.Result != "success" {
		t.Errorf("DEFECT: caller cancellation quarantined PROD; unrelated request got credential_unavailable with %d business sends", business.Load())
	}
	order := executeFixture("CSPAT00601", "execution/account-critical", map[string]any{"CSPAT00601InBlock1": map[string]any{"OrdQty": 1}})
	order.RequestID = "order-after-cancel"
	result, err := e.Execute(context.Background(), order)
	if err != nil || result.Result != "success" || result.Attempts != 1 || business.Load() != 2 || oauth.Load() != 2 {
		t.Fatalf("read/order recovery: %+v err=%v sends=%d oauth=%d", result, err, business.Load(), oauth.Load())
	}
}

// R2: single-key env. One transient OAuth 5xx; following request.
func TestMK1Fix1TransientOAuth5xxQuarantinesProd(t *testing.T) {
	var oauth, business atomic.Int64
	e, _ := testEgress(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/token" {
			if oauth.Add(1) == 1 {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			_, _ = w.Write([]byte(`{"access_token":"tok","expires_in":3600}`))
			return
		}
		business.Add(1)
		_, _ = w.Write([]byte(`{"rsp_cd":"00000","CSPAT00601OutBlock2":{"OrdNo":"12345"}}`))
	})
	first, err1 := e.Execute(context.Background(), chartRequest("first"))
	second, err2 := e.Execute(context.Background(), chartRequest("second"))
	order := executeFixture("CSPAT00601", "execution/account-critical", map[string]any{"CSPAT00601InBlock1": map[string]any{"OrdQty": 1}})
	order.RequestID = "order-after-blip"
	third, err3 := e.Execute(context.Background(), order)
	t.Logf("first=%q/%v second=%q/%v order=%q/%v oauth=%d business=%d", first.Result, err1, second.Result, err2, third.Result, err3, oauth.Load(), business.Load())
	if err1 == nil || first.Result != "" || err2 != nil || second.Result != "success" || err3 != nil || third.Result != "success" || third.Attempts != 1 || oauth.Load() != 2 || business.Load() != 2 {
		t.Errorf("DEFECT: one OAuth 502 (not an auth failure) quarantined the only key; next read got credential_unavailable")
	}
}

// R3: execution keeps its send-only interval. Read-response serialization is
// covered by TestResponseGuardActualEgressAcrossReadTRs after WTS-COORD-PACING.
func TestMK1Fix1HeldPermitSerializesSameTR(t *testing.T) {
	var mu sync.Mutex
	var starts []time.Time
	allSent := make(chan struct{})
	e, _ := testEgress(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/token" {
			_, _ = w.Write([]byte(`{"access_token":"tok","expires_in":3600}`))
			return
		}
		mu.Lock()
		starts = append(starts, time.Now())
		if len(starts) == 3 {
			close(allSent)
		}
		mu.Unlock()
		// Answer only once all three same-TR sends are in flight: a send that
		// waited for an earlier broker response would never arrive, and the
		// held one would only be answered at the test deadline.
		select {
		case <-allSent:
		case <-time.After(testWaitLimit(t)):
			t.Error("same-TR sends waited for broker responses")
		}
		_, _ = w.Write([]byte(`{"rsp_cd":"00000","CSPAT00601OutBlock2":{"OrdNo":"12345"}}`))
	})
	if _, err := e.token(context.Background(), "prod"); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			req := executeFixture("CSPAT00601", "execution/account-critical", map[string]any{"CSPAT00601InBlock1": map[string]any{"OrdQty": i + 1}})
			req.RequestID = "ser-" + string(rune('a'+i))
			req.LogicalWorkID = req.RequestID
			req.MaxPhysicalAttempts = 1
			out, err := e.Execute(context.Background(), req)
			if err != nil || out.Result != "success" {
				t.Errorf("concurrent request: %+v err=%v", out, err)
			}
		}(i)
	}
	wg.Wait()
	mu.Lock()
	defer mu.Unlock()
	if len(starts) != 3 {
		t.Fatalf("business sends=%d", len(starts))
	}
	t.Logf("send gaps with 1ms rate interval: %v %v", starts[1].Sub(starts[0]), starts[2].Sub(starts[1]))
}

func TestMK1Fix1OAuthFailureClassification(t *testing.T) {
	for _, scenario := range []string{"transport", "ready", "401", "403", "malformed"} {
		t.Run(scenario, func(t *testing.T) {
			var oauth, business atomic.Int64
			e, _ := testEgress(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/oauth2/token" {
					if oauth.Add(1) == 1 {
						switch scenario {
						case "401":
							w.WriteHeader(http.StatusUnauthorized)
							return
						case "403":
							w.WriteHeader(http.StatusForbidden)
							return
						case "malformed":
							_, _ = w.Write([]byte(`{}`))
							return
						}
					}
					_, _ = w.Write([]byte(`{"access_token":"tok","expires_in":3600}`))
					return
				}
				business.Add(1)
				_, _ = w.Write([]byte(`{"rsp_cd":"00000"}`))
			})
			base := e.http.Transport
			if base == nil {
				base = http.DefaultTransport
			}
			if scenario == "transport" {
				var once atomic.Bool
				e.http.Transport = mkTransport(func(r *http.Request) (*http.Response, error) {
					if !once.Swap(true) {
						return nil, errors.New("mock OAuth connection failure")
					}
					return base.RoundTrip(r)
				})
			}
			if scenario == "ready" {
				e.coordinator.healthy.Store(false)
			}
			_, err := e.tokenLease(context.Background(), e.appKey, e.appSecret, "ls:prod", false, false)
			if err == nil {
				t.Fatal("expected OAuth failure")
			}
			auth := scenario == "401" || scenario == "403"
			if errors.Is(err, errCredentialUnavailable) != auth || e.pool.healthy(keyFingerprint(e.appKey)) == auth {
				t.Fatalf("incorrect OAuth grade: err=%v healthy=%v", err, e.pool.healthy(keyFingerprint(e.appKey)))
			}
			e.coordinator.healthy.Store(true)
			out, err := e.Execute(context.Background(), chartRequest("following"))
			if auth {
				if err != nil || out.Result != "credential_unavailable" || !out.AllEligibleUnavailable || oauth.Load() != 1 || business.Load() != 0 {
					t.Fatalf("auth rejection escaped quarantine: %+v err=%v", out, err)
				}
			} else if err != nil || out.Result != "success" || business.Load() != 1 {
				t.Fatalf("non-auth failure poisoned next request: %+v err=%v", out, err)
			}
		})
	}
}

func TestMK1Fix1CompletedTransientProbeKeepsPriorQuarantine(t *testing.T) {
	var oauth atomic.Int64
	e, _ := testEgress(t, func(w http.ResponseWriter, r *http.Request) {
		if oauth.Add(1) == 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte(`{"access_token":"tok","expires_in":3600}`))
	})
	id := keyFingerprint(e.appKey)
	until := time.Now().Add(-time.Second)
	e.pool.mu.Lock()
	e.pool.health[id] = keyHealth{Until: until}
	e.pool.mu.Unlock()
	if !e.pool.beginProbe(id) {
		t.Fatal("probe not admitted")
	}
	if _, err := e.tokenLease(context.Background(), e.appKey, e.appSecret, "ls:prod", true, false); err == nil || errors.Is(err, errCredentialUnavailable) {
		t.Fatalf("probe grade=%v", err)
	}
	e.pool.mu.Lock()
	health := e.pool.health[id]
	e.pool.mu.Unlock()
	if health.Probing || !health.Until.Equal(until) || e.pool.healthy(id) {
		t.Fatalf("transient probe changed quarantine: %+v", health)
	}
	if !e.pool.beginProbe(id) {
		t.Fatal("completed probe left in-flight ownership")
	}
	if _, err := e.tokenLease(context.Background(), e.appKey, e.appSecret, "ls:prod", true, false); err != nil || !e.pool.healthy(id) {
		t.Fatalf("successful probe did not recover: %v", err)
	}
}
