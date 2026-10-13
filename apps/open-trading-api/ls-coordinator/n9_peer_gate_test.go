// N9 exercises the authenticated HTTP boundary and the same validated firewall
// snapshot, using synthetic credentials/state and mock OAuth only. Readiness of
// the coordinator alone, a cached token, and forwarded headers are not WS proof.
package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func n9PeerEgress(t *testing.T, oauth http.HandlerFunc) (*Egress, *atomic.Int64) {
	t.Helper()
	t.Setenv("LS_EGRESS_FIREWALL_STATE_REQUIRED", "false")
	e, calls := testEgress(t, oauth)
	e.authRequired = true
	e.authSecrets = map[string][]byte{}
	for _, p := range []string{"api-gateway", "core-engine", "ingestion", "ls-market-feed", "repair-operator"} {
		e.authSecrets[p] = []byte("synthetic-n9-secret-never-operational")
	}
	e.firewall = testFirewallGate(t, validFirewallState())
	e.firewall.localIPv4 = func() ([]string, error) { return []string{"172.30.0.8"}, nil }
	return e, calls
}
func n9Token(w http.ResponseWriter, r *http.Request) {
	w.Write([]byte(`{"access_token":"synthetic-only","expires_in":3600}`))
}
func n9PeerRequest(e *Egress, caller, peer string, badSignature bool) *httptest.ResponseRecorder {
	body, _ := json.Marshal(map[string]string{"caller": caller, "profile": "prod", "peer": "172.30.0.10", "remote_addr": "172.30.0.10:1234"})
	r := httptest.NewRequest(http.MethodPost, "http://coordinator.invalid/v2/ws-token", bytes.NewReader(body))
	r.RemoteAddr = peer
	r.Header.Set("X-Forwarded-For", "172.30.0.10")
	r.Header.Set("Forwarded", "for=172.30.0.10")
	r.Header.Set("X-Real-IP", "172.30.0.10")
	principal, _ := authPrincipalForCaller(caller)
	mac := hmac.New(sha256.New, e.authSecrets[principal])
	mac.Write(body)
	signature := hex.EncodeToString(mac.Sum(nil))
	if badSignature {
		signature = "00"
	}
	r.Header.Set("X-LS-Signature", signature)
	recorder := httptest.NewRecorder()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v2/ws-token", e.serveWSToken)
	mux.ServeHTTP(recorder, r)
	return recorder
}
func n9WriteState(t *testing.T, g *firewallStateGate, s firewallState) {
	t.Helper()
	b, _ := json.Marshal(s)
	tmp := g.path + ".next"
	if err := os.WriteFile(tmp, b, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, g.path); err != nil {
		t.Fatal(err)
	}
}
func n9Expect(t *testing.T, r *httptest.ResponseRecorder, status int) {
	t.Helper()
	if r.Code != status {
		t.Fatalf("HTTP=%d want=%d body=%s", r.Code, status, r.Body.String())
	}
	if status != 200 && bytes.Contains(r.Body.Bytes(), []byte("access_token")) {
		t.Fatal("token in denied response")
	}
}

func TestN9PeerHTTPAdmissionBeforeOAuthAndCachedToken(t *testing.T) {
	e, calls := n9PeerEgress(t, n9Token)
	n9Expect(t, n9PeerRequest(e, "ls-market-feed", "172.30.0.99:1234", false), 422)
	if calls.Load() != 0 || len(e.tokens) != 0 {
		t.Fatal("unadmitted peer minted token")
	}
	s := validFirewallState()
	s.WSSources = []string{"172.30.0.10", "172.30.0.99"}
	n9WriteState(t, e.firewall, s)
	n9Expect(t, n9PeerRequest(e, "ls-market-feed", "172.30.0.99:1234", false), 200)
	if calls.Load() != 1 {
		t.Fatalf("OAuth=%d", calls.Load())
	}
	n9WriteState(t, e.firewall, validFirewallState())
	n9Expect(t, n9PeerRequest(e, "ls-market-feed", "172.30.0.99:1234", false), 422)
	n9Expect(t, n9PeerRequest(e, "ls-market-feed", "172.30.0.10:1234", false), 200)
	if calls.Load() != 1 {
		t.Fatal("cached-token gate retried OAuth")
	}
}
func TestN9PeerHTTPMalformedSpoofAndAuthentication(t *testing.T) {
	e, calls := n9PeerEgress(t, n9Token)
	for _, peer := range []string{"", "172.30.0.10", "host:1234", "[2001:db8::1]:1234", "172.30.0.10:bad", "172.30.0.10:65536", "172.30.0.10:0", "172.30.0.99:1234"} {
		t.Run(peer, func(t *testing.T) { n9Expect(t, n9PeerRequest(e, "ls-market-feed", peer, false), 422) })
	}
	n9Expect(t, n9PeerRequest(e, "ls-market-feed", "172.30.0.10:1234", true), 403)
	if calls.Load() != 0 {
		t.Fatal("denial sent OAuth")
	}
}
func TestN9PeerHTTPInvalidFirewallAndExplicitOptOut(t *testing.T) {
	cases := map[string]func(*firewallState){"blocked": func(s *firewallState) { s.Status = "blocked" }, "stale": func(s *firewallState) { s.UpdatedAtUnix = 1; s.VerifiedAtUnix = 1; s.DNSObservedAtUnix = 1 }, "boot": func(s *firewallState) { s.BootID = "other" }, "fingerprint": func(s *firewallState) { s.PolicyFingerprint = "other" }, "endpoint": func(s *firewallState) { s.EndpointInventoryFingerprint = "other" }, "duplicate": func(s *firewallState) { s.WSSources = []string{"172.30.0.10", "172.30.0.10"} }}
	e, calls := n9PeerEgress(t, n9Token)
	for name, edit := range cases {
		t.Run(name, func(t *testing.T) {
			s := validFirewallState()
			edit(&s)
			n9WriteState(t, e.firewall, s)
			n9Expect(t, n9PeerRequest(e, "ls-market-feed", "172.30.0.10:1234", false), 422)
		})
	}
	if calls.Load() != 0 {
		t.Fatal("invalid state sent OAuth")
	}
	e.firewall.required = false
	n9Expect(t, n9PeerRequest(e, "ls-market-feed", "", false), 200)
}
func TestN9PeerOtherCallersKeepExistingReadyContract(t *testing.T) {
	e, calls := n9PeerEgress(t, n9Token)
	for _, caller := range []string{"core-engine", "ls-socket-probe", "ls-investor-trkey-verify"} {
		n9Expect(t, n9PeerRequest(e, caller, "172.30.0.99:1234", false), 200)
	}
	n9Expect(t, n9PeerRequest(e, "api-gateway", "172.30.0.10:1234", false), 422)
	s := validFirewallState()
	s.Status = "blocked"
	n9WriteState(t, e.firewall, s)
	n9Expect(t, n9PeerRequest(e, "core-engine", "172.30.0.99:1234", false), 422)
	if calls.Load() != 1 {
		t.Fatal("caller/cache contract changed")
	}
}
func TestN9PeerMembershipUsesValidatedSnapshot(t *testing.T) {
	s := validFirewallState()
	g := testFirewallGate(t, s)
	var reads int
	g.localIPv4 = func() ([]string, error) {
		reads++
		replacement := s
		replacement.WSSources = []string{"172.30.0.10", "172.30.0.99"}
		replacement.Status = "blocked"
		n9WriteState(t, g, replacement)
		return []string{s.RestSource}, nil
	}
	if err := g.ReadyForWSPeer("172.30.0.99:1234"); err == nil {
		t.Fatal("unvalidated replacement admitted peer")
	}
	if reads != 1 {
		t.Fatalf("validation reads=%d", reads)
	}
}
func TestN9PeerRechecksAfterTokenWaitAndConcurrentCache(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	e, calls := n9PeerEgress(t, func(w http.ResponseWriter, r *http.Request) { close(entered); <-release; n9Token(w, r) })
	result := make(chan *httptest.ResponseRecorder, 1)
	go func() { result <- n9PeerRequest(e, "ls-market-feed", "172.30.0.10:1234", false) }()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("OAuth not entered")
	}
	s := validFirewallState()
	s.WSSources = []string{"172.30.0.11", "172.30.0.99"}
	n9WriteState(t, e.firewall, s)
	close(release)
	select {
	case r := <-result:
		n9Expect(t, r, 422)
	case <-time.After(2 * time.Second):
		t.Fatal("token wait not ended")
	}
	n9WriteState(t, e.firewall, validFirewallState())
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			peer := "172.30.0.10:1234"
			want := 200
			if i%2 == 0 {
				peer = "172.30.0.99:1234"
				want = 422
			}
			r := n9PeerRequest(e, "ls-market-feed", peer, false)
			if r.Code != want {
				t.Errorf("concurrent status=%d want=%d", r.Code, want)
			}
		}(i)
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatal("cache singleflight changed")
	}
}

func TestN9PeerFreshnessBoundary(t *testing.T) {
	for _, tc := range []struct {
		name string
		age  time.Duration
		want int
	}{
		{"maximum", 180 * time.Second, 200}, {"expired", 180*time.Second + time.Nanosecond, 422},
		{"future_allowance", -30 * time.Second, 200}, {"future_invalid", -30*time.Second - time.Nanosecond, 422},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, calls := n9PeerEgress(t, n9Token)
			s := validFirewallState()
			e.firewall.now = func() time.Time { return time.Unix(s.UpdatedAtUnix, 0).Add(tc.age) }
			n9Expect(t, n9PeerRequest(e, "ls-market-feed", "172.30.0.10:1234", false), tc.want)
			if tc.want == 422 && calls.Load() != 0 {
				t.Fatal("expired admission minted OAuth")
			}
		})
	}
}
