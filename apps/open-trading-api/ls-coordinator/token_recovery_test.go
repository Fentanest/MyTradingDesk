package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestOAuthDailyExpiryAndBoundaryReuse(t *testing.T) {
	// Deliberately use a non-Korean host TZ as well as a UTC fake clock.
	t.Setenv("TZ", "America/New_York")
	for _, tc := range []struct {
		name              string
		hour, minute, ttl int
	}{{"evening-12h", 21, 47, 43200}, {"evening-24h", 21, 47, 86400}, {"boundary-24h", 6, 58, 86400}} {
		t.Run(tc.name, func(t *testing.T) {
			kst, err := time.LoadLocation("Asia/Seoul")
			if err != nil {
				t.Fatal(err)
			}
			issued := time.Date(2026, 11, 9, tc.hour, tc.minute, 0, 0, kst)
			cutoff := time.Date(2026, 11, 10, 7, 0, 0, 0, kst)
			if tc.hour < 7 {
				cutoff = cutoff.AddDate(0, 0, -1)
			}
			now := issued.UTC()
			var mints atomic.Int64
			e, _ := testEgress(t, func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprintf(w, `{"access_token":"fixture-%d","expires_in":%d}`, mints.Add(1), tc.ttl)
			})
			e.now = func() time.Time { return now }
			get := func() string {
				t.Helper()
				v, err := e.token(context.Background(), "prod")
				if err != nil {
					t.Fatal(err)
				}
				return v
			}
			first := get()
			if !e.tokens[keyFingerprint(e.appKey)].expires.Equal(cutoff) {
				t.Fatal("daily cutoff not applied")
			}
			// Repeated requests in the five-minute margin must reuse this lease.
			for _, remaining := range []time.Duration{time.Minute, 30 * time.Second, time.Nanosecond} {
				now = cutoff.Add(-remaining).UTC()
				if get() != first {
					t.Fatal("premature renewal at daily boundary")
				}
			}
			if mints.Load() != 1 {
				t.Fatalf("before cutoff mints=%d, want 1", mints.Load())
			}
			now = cutoff.UTC()
			if get() == first || mints.Load() != 2 {
				t.Fatal("first request at cutoff did not renew exactly once")
			}
			_ = get()
			if mints.Load() != 2 {
				t.Fatal("duplicate renewal after cutoff")
			}
			t.Logf("before 07:00: initial=1 additional=0; at/after 07:00: additional=1; ttl=%d", tc.ttl)
		})
	}
}

func negotiatedWSTokenFixtureBody(e *Egress, caller string) map[string]any {
	// Prepare the negotiated process identities once, outside the request under
	// test. Unauthorized requests still cross the unchanged signature/role gate.
	e.mu.Lock()
	if e.wsSessions == nil {
		var err error
		e.wsSessions, err = newWSSessions(e.coordinator, keyFingerprint(e.appKey))
		if err != nil {
			panic(err)
		}
	}
	boots := map[string]string{"ls-market-feed": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "core-engine": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}
	for owner, boot := range boots {
		v := e.wsSessions.Snapshot()
		if _, err := e.wsSessions.Apply(wsSessionRequest{SchemaVersion: 1, Caller: owner, Action: "start", BootID: boot, PreviousBootID: v.Owners[owner]}); err != nil {
			panic(err)
		}
	}
	e.mu.Unlock()
	return map[string]any{"caller": caller, "profile": "prod", "ws_session_schema_version": 1, "process_boot_id": boots[caller]}
}

// Exercise the actual signed HTTP handler; never print request/response tokens.
func rejectedWSTokenRequest(e *Egress, caller, rejected string, badSignature bool) (int, string) {
	request := negotiatedWSTokenFixtureBody(e, caller)
	request["rejected_token"] = rejected
	body, _ := json.Marshal(request)
	r := httptest.NewRequest(http.MethodPost, "/v2/ws-token", bytes.NewReader(body))
	principal, _ := authPrincipalForCaller(caller)
	mac := hmac.New(sha256.New, e.authSecrets[principal])
	mac.Write(body)
	signature := hex.EncodeToString(mac.Sum(nil))
	if badSignature {
		signature = "00"
	}
	r.Header.Set("X-LS-Signature", signature)
	w := httptest.NewRecorder()
	e.serveWSToken(w, r)
	var response struct {
		Token string `json:"access_token"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &response)
	return w.Code, response.Token
}

func TestWSTokenRejectionRefreshesOnlyMatchingLease(t *testing.T) {
	var mints atomic.Int64
	e, _ := n9PeerEgress(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"access_token":"fixture-%d","expires_in":86400}`, mints.Add(1))
	})
	_, first := rejectedWSTokenRequest(e, "ls-market-feed", "", false)
	if mints.Load() != 1 || first == "" {
		t.Fatal("initial token missing")
	}
	// Authorization precedes invalidation, including feedback from a valid but
	// unauthorized caller and a signature that does not cover the secret body.
	for _, tc := range []struct {
		caller string
		bad    bool
		status int
	}{{"ls-market-feed", true, 403}, {"api-gateway", false, 422}} {
		status, _ := rejectedWSTokenRequest(e, tc.caller, first, tc.bad)
		if status != tc.status || mints.Load() != 1 {
			t.Fatal("unauthorized feedback reached OAuth")
		}
	}
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			status, token := rejectedWSTokenRequest(e, "ls-market-feed", first, false)
			if status != 200 || token == first || token == "" {
				t.Error("matching rejection did not return replacement")
			}
		}()
	}
	wg.Wait()
	if mints.Load() != 2 {
		t.Fatalf("two shards caused %d mints, want 2 including initial", mints.Load())
	}
	for _, stale := range []string{first, "fixture-already-past"} {
		status, current := rejectedWSTokenRequest(e, "ls-market-feed", stale, false)
		if status != 200 || current == first || mints.Load() != 2 {
			t.Fatal("stale feedback invalidated replacement")
		}
	}
	// A stale snapshot must also fail if the provider reused the same bytes.
	id := keyFingerprint(e.appKey)
	stale := e.tokens[id]
	stale.generation--
	if e.invalidateGeneration(stale) {
		t.Fatal("stale generation invalidated current lease")
	}
	_, _ = rejectedWSTokenRequest(e, "ls-market-feed", first, false)
	if mints.Load() != 2 {
		t.Fatal("stale generation forced another mint")
	}
	t.Log("two simultaneous rejections: additional mints=1; repeated/past rejection: additional mints=0")
}

func TestWSTokenRejectionIssuanceFailureUsesCredentialProtection(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusBadGateway} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			var mints atomic.Int64
			e, _ := n9PeerEgress(t, func(w http.ResponseWriter, r *http.Request) {
				if mints.Add(1) > 1 {
					w.WriteHeader(status)
					return
				}
				w.Write([]byte(`{"access_token":"fixture-initial","expires_in":86400}`))
			})
			_, first := rejectedWSTokenRequest(e, "ls-market-feed", "", false)
			code, token := rejectedWSTokenRequest(e, "ls-market-feed", first, false)
			if code != 422 || token != "" || mints.Load() != 2 {
				t.Fatal("failed mint was retried or returned rejected token")
			}
			if status == http.StatusUnauthorized {
				for i := 0; i < 3; i++ {
					_, _ = rejectedWSTokenRequest(e, "ls-market-feed", first, false)
				}
				if mints.Load() != 2 || e.pool.healthy(keyFingerprint(e.appKey)) {
					t.Fatal("OAuth auth failure bypassed quarantine/probe cooldown")
				}
			}
		})
	}
}
