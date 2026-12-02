// Signed WS callers, readiness and token singleflight survive host policy removal.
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
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func n9PeerEgress(t *testing.T, oauth http.HandlerFunc) (*Egress, *atomic.Int64) {
	t.Helper()
	e, calls := testEgress(t, oauth)
	e.authRequired = true
	e.authSecrets = map[string][]byte{}
	for _, p := range []string{"api-gateway", "core-engine", "ingestion", "ls-market-feed", "repair-operator"} {
		e.authSecrets[p] = []byte("synthetic-n9-secret-never-operational")
	}
	return e, calls
}
func n9Token(w http.ResponseWriter, r *http.Request) {
	w.Write([]byte(`{"access_token":"synthetic-only","expires_in":3600}`))
}
func n9PeerRequest(e *Egress, caller, peer string, badSignature bool) *httptest.ResponseRecorder {
	return n9PeerTokenRequest(e, caller, peer, negotiatedWSTokenFixtureBody(e, caller), badSignature)
}
func n9PeerTokenRequest(e *Egress, caller, peer string, request map[string]any, badSignature bool) *httptest.ResponseRecorder {
	request["peer"] = "172.30.0.10"
	request["remote_addr"] = "172.30.0.10:1234"
	body, _ := json.Marshal(request)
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
func n9Expect(t *testing.T, r *httptest.ResponseRecorder, status int) {
	t.Helper()
	if r.Code != status {
		t.Fatalf("HTTP=%d want=%d body=%s", r.Code, status, r.Body.String())
	}
	if status != 200 && bytes.Contains(r.Body.Bytes(), []byte("access_token")) {
		t.Fatal("token in denied response")
	}
}

func TestWSReadyWithoutHostFirewallState(t *testing.T) {
	// Old compose/env and a stale file on the existing data mount are inert.
	path := filepath.Join(t.TempDir(), "ls-egress-firewall.state.json")
	t.Setenv("LS_EGRESS_FIREWALL_STATE_REQUIRED", "true")
	t.Setenv("LS_EGRESS_FIREWALL_STATE_FILE", path)
	t.Setenv("LS_EGRESS_FIREWALL_STATE_MAX_AGE_SECONDS", "1")
	e, calls := n9PeerEgress(t, n9Token)
	if err := e.Ready(); err != nil {
		t.Fatalf("first boot without state: %v", err)
	}
	if err := os.WriteFile(path, []byte(`{"status":"blocked","verified_at_unix":1}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := e.Ready(); err != nil {
		t.Fatalf("leftover state: %v", err)
	}
	n9Expect(t, n9PeerRequest(e, "ls-market-feed", "172.30.0.99:1234", false), 200)
	n9Expect(t, n9PeerRequest(e, "ls-market-feed", "", false), 200)
	if calls.Load() != 1 {
		t.Fatalf("OAuth/cache calls=%d", calls.Load())
	}
}

func TestN9HTTPAuthenticationBeforeOAuth(t *testing.T) {
	e, calls := n9PeerEgress(t, n9Token)
	n9Expect(t, n9PeerRequest(e, "ls-market-feed", "172.30.0.10:1234", true), 403)
	if calls.Load() != 0 {
		t.Fatal("denial sent OAuth")
	}
}

func TestN9OtherCallersKeepExistingReadyContract(t *testing.T) {
	e, calls := n9PeerEgress(t, n9Token)
	peer := "172.30.0.99:1234"
	negotiatedWSTokenFixtureBody(e, "core-engine")
	callers := []string{"ls-socket-probe"}
	boots := []string{"cccccccccccccccccccccccccccccccc"}
	for i, caller := range callers {
		request := map[string]any{"caller": caller, "profile": "prod"}
		response := n9PeerTokenRequest(e, caller, peer, request, false)
		n9Expect(t, response, 409)
		if !bytes.Contains(response.Body.Bytes(), []byte("unsupported_ws_session_contract")) {
			t.Fatal("legacy probe token failed for wrong reason", response.Code)
		}
		request["ws_session_schema_version"] = 1
		request["process_boot_id"] = boots[i]
		response = n9PeerTokenRequest(e, caller, peer, request, false)
		n9Expect(t, response, 503)
		if !bytes.Contains(response.Body.Bytes(), []byte("ws_session_owner_unconfirmed")) || calls.Load() != 0 {
			t.Fatal("unregistered probe reached OAuth or failed for wrong reason", response.Code, calls.Load())
		}
		if err := e.Ready(); err != nil {
			t.Fatal("probe rejection changed REST readiness", err)
		}
	}
	for i, caller := range callers {
		q := wsSessionRequest{SchemaVersion: 1, Caller: caller, Action: "start", BootID: boots[i]}
		if view, err := e.wsSessions.Apply(q); err != nil || !view.Complete {
			t.Fatal("probe boot registration did not preserve completeness", err)
		}
		request := map[string]any{"caller": caller, "profile": "prod", "ws_session_schema_version": 1, "process_boot_id": q.BootID}
		n9Expect(t, n9PeerTokenRequest(e, caller, peer, request, false), 200)
		if err := e.Ready(); err != nil {
			t.Fatal("probe registration changed REST readiness", err)
		}
	}
	removed := map[string]any{"caller": "ls-investor-trkey-verify", "profile": "prod", "ws_session_schema_version": 1, "process_boot_id": "dddddddddddddddddddddddddddddddd"}
	if code := n9PeerTokenRequest(e, "ls-investor-trkey-verify", peer, removed, false).Code; code == 200 {
		t.Fatal("removed caller received a WS token")
	}
	n9Expect(t, n9PeerRequest(e, "core-engine", peer, false), 200)
	n9Expect(t, n9PeerRequest(e, "api-gateway", "172.30.0.10:1234", false), 422)
	e.coordinator.healthy.Store(false)
	n9Expect(t, n9PeerRequest(e, "core-engine", "172.30.0.99:1234", false), 422)
	if calls.Load() != 1 {
		t.Fatal("caller/cache contract changed")
	}
}

func TestN9RechecksAfterTokenWaitAndConcurrentCache(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	e, calls := n9PeerEgress(t, func(w http.ResponseWriter, r *http.Request) { close(entered); <-release; n9Token(w, r) })
	result := make(chan *httptest.ResponseRecorder, 1)
	go func() { result <- n9PeerRequest(e, "ls-market-feed", "172.30.0.10:1234", false) }()
	select {
	case <-entered:
	case <-time.After(testWaitLimit(t)):
		t.Fatal("OAuth not entered")
	}
	e.orderJournal.healthy.Store(false)
	close(release)
	select {
	case r := <-result:
		n9Expect(t, r, 422)
	case <-time.After(testWaitLimit(t)):
		t.Fatal("token wait not ended")
	}
	e.orderJournal.healthy.Store(true)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := n9PeerRequest(e, "ls-market-feed", "172.30.0.99:1234", false)
			if r.Code != 200 {
				t.Errorf("concurrent status=%d want=200", r.Code)
			}
		}()
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatal("cache singleflight changed")
	}
}
