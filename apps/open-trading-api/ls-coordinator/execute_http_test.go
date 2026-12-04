package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func readHTTPFixture() ExecuteRequest {
	req := executeFixture("t8454", "interactive-market-data", map[string]any{"t8454InBlock": map[string]any{"shcode": "005930"}})
	req.MaxPhysicalAttempts = 1
	return req
}

func executeHTTP(t *testing.T, handler http.Handler, ctx context.Context, req ExecuteRequest) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/v2/execute", bytes.NewReader(body)).WithContext(ctx))
	return response
}

func assertHTTPError(t *testing.T, response *httptest.ResponseRecorder, status int, code, reason string) {
	t.Helper()
	var payload struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil || response.Code != status ||
		payload.Code != code || !strings.Contains(payload.Message, reason) {
		t.Fatalf("want %d %s (%s); got %d %s", status, code, reason, response.Code, response.Body)
	}
}

func TestExecuteHTTPStalledLedger(t *testing.T) {
	for _, mode := range []string{"recover", "refresh", "deadline", "failed", "stopped", "canceled", "refresh-deadline", "refresh-canceled", "probe-failed"} {
		t.Run(mode, func(t *testing.T) {
			refresh := strings.HasPrefix(mode, "refresh")
			probe := mode == "probe-failed"
			refreshInterrupted := refresh && mode != "refresh"
			entered, release := make(chan struct{}), make(chan struct{})
			e, calls := testEgressWithLedgerFailure(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/oauth2/token" && refresh {
					_, _ = w.Write([]byte(`{"access_token":"fixture-token","expires_in":3600}`))
					return
				}
				if r.Header.Get("tr_cd") != "t8454" {
					t.Errorf("unexpected upstream request %s (%s)", r.URL.Path, r.Header.Get("tr_cd"))
				}
				_, _ = w.Write([]byte(`{"rsp_cd":"00000","t8454OutBlock":{},"t8454OutBlock1":[]}`))
			}, func(entry map[string]any) error {
				if entry["kind"] != "fixture_stall" {
					return nil
				}
				close(entered)
				<-release
				if mode == "failed" || probe {
					return errors.New("fixture fsync failure")
				}
				return nil
			})
			unblock := sync.OnceFunc(func() { close(release) })
			defer unblock()
			c := e.coordinator
			handler := coordinatorHandler(c, e)
			ctx, done := context.WithTimeout(context.Background(), testWaitLimit(t))
			defer done()
			stallReady := make(chan struct{})
			stall := func() {
				defer close(stallReady)
				job, err := c.queueLedger(map[string]any{"kind": "fixture_stall"}, nil)
				if err != nil {
					t.Error(err)
					return
				}
				select {
				case <-entered:
				case <-ctx.Done():
					t.Error("writer did not enter blocked write")
					return
				}
				// Age the live pending write to exercise real readiness and
				// scheduling without sleeping five seconds per HTTP case.
				c.writer.mu.Lock()
				job.at = time.Now().Add(-ledgerStallLimit)
				c.writer.mu.Unlock()
				if status := c.LedgerStatus(); !status.Stalled || !status.Durable {
					t.Errorf("fixture ledger = %+v", status)
				}
			}
			if probe {
				e.pool.mu.Lock()
				e.pool.health[keyFingerprint(e.appKey)] = keyHealth{Until: time.Now().Add(-time.Minute)}
				e.pool.mu.Unlock()
			}
			if refresh {
				// After the t8454 grant, make the next write stall before
				// the uncached OAuth call attempts its own permit.
				afterGrant := sync.OnceFunc(stall)
				e.now = func() time.Time {
					afterGrant()
					return time.Now()
				}
			} else {
				e.tokens[keyFingerprint(e.appKey)] = tokenEntry{
					keyID: keyFingerprint(e.appKey), value: "fixture-token", expires: time.Now().Add(time.Hour),
				}
				stall()
			}

			if mode == "recover" {
				for _, path := range []string{"/health/ready", "/health"} {
					ready := httptest.NewRecorder()
					handler.ServeHTTP(ready, httptest.NewRequest(http.MethodGet, path, nil))
					assertHTTPError(t, ready, http.StatusServiceUnavailable, "service_unavailable", "ledger delayed")
					var result struct {
						Details struct {
							Status string `json:"status"`
						} `json:"details"`
					}
					if err := json.Unmarshal(ready.Body.Bytes(), &result); err != nil || result.Details.Status != "not_ready" {
						t.Fatalf("%s: %s", path, ready.Body)
					}
				}
				order := executeFixture("CSPAT00601", "execution/account-critical", map[string]any{"CSPAT00601InBlock1": map[string]any{"OrdQty": 1}})
				assertHTTPError(t, executeHTTP(t, handler, ctx, order), http.StatusServiceUnavailable, "service_unavailable", "ledger delayed")
				if _, err := os.Stat(e.orderJournal.path); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("order journal write before readiness: stat error=%v", err)
				}
			}

			var cancel context.CancelFunc
			readCtx := ctx
			switch mode {
			case "deadline":
				readCtx, cancel = context.WithTimeout(ctx, time.Second)
				defer cancel()
			case "canceled", "refresh-canceled":
				readCtx, cancel = context.WithCancel(ctx)
				defer cancel()
			case "refresh-deadline":
				deadline := newManualDeadline(ctx)
				readCtx, cancel = deadline, deadline.expire
			}
			request := readHTTPFixture()
			ended := make(chan *httptest.ResponseRecorder, 1)
			go func() { ended <- executeHTTP(t, handler, readCtx, request) }()
			// The refresh case has an earlier business grant. Observe the
			// OAuth queue only after the fixture has stalled the next write.
			select {
			case <-stallReady:
			case early := <-ended:
				t.Fatalf("t8454 returned before the ledger stall: %d %s", early.Code, early.Body)
			case <-ctx.Done():
				t.Fatal("ledger stall was not armed")
			}
			ticker := time.NewTicker(time.Millisecond)
			defer ticker.Stop()
		waiting:
			for {
				select {
				case early := <-ended:
					t.Fatalf("t8454 returned before entering stalled queue: %d %s", early.Code, early.Body)
				case <-ctx.Done():
					t.Fatal("t8454 did not enter stalled queue")
				case <-ticker.C:
					c.mu.RLock()
					queued := c.queued
					c.mu.RUnlock()
					if queued == 1 {
						break waiting
					}
				}
			}
			if calls.Load() != 0 {
				t.Fatalf("upstream called before ledger recovery: %d", calls.Load())
			}
			if probe {
				e.pool.mu.Lock()
				probing := e.pool.health[keyFingerprint(e.appKey)].Probing
				e.pool.mu.Unlock()
				if !probing {
					t.Fatal("expired quarantine did not start OAuth recovery")
				}
			}
			var responseLimit <-chan time.Time
			if mode == "recover" || refreshInterrupted {
				timer := time.NewTimer(500 * time.Millisecond)
				defer timer.Stop()
				responseLimit = timer.C
			}
			switch mode {
			case "recover", "refresh", "failed", "probe-failed":
				unblock()
			case "stopped":
				c.stopScheduling()
			case "canceled", "refresh-canceled", "refresh-deadline":
				cancel()
			}
			select {
			case result := <-ended:
				switch mode {
				case "recover", "refresh":
					wantCalls := int64(1)
					if mode == "refresh" {
						wantCalls++ // one OAuth call, one business call
					}
					var out ExecuteResponse
					if err := json.Unmarshal(result.Body.Bytes(), &out); err != nil || result.Code != http.StatusOK ||
						out.Result != "success" || out.Attempts != 1 || calls.Load() != wantCalls {
						t.Fatalf("recovered t8454 = %d %s, upstream calls=%d", result.Code, result.Body, calls.Load())
					}
				case "deadline", "refresh-deadline":
					assertHTTPError(t, result, http.StatusGatewayTimeout, "upstream_timeout", "context deadline exceeded")
				case "failed", "probe-failed":
					assertHTTPError(t, result, http.StatusServiceUnavailable, "service_unavailable", "ledger is not durable")
				case "stopped":
					assertHTTPError(t, result, http.StatusServiceUnavailable, "service_unavailable", "coordinator stopped")
				case "canceled", "refresh-canceled":
					assertHTTPError(t, result, http.StatusServiceUnavailable, "service_unavailable", "context canceled")
				}
			case <-responseLimit:
				t.Fatal("queued t8454 did not respond within 500ms")
			case <-ctx.Done():
				t.Fatal("queued t8454 did not resolve")
			}
			if mode != "recover" && mode != "refresh" && calls.Load() != 0 {
				t.Fatalf("upstream called during %s: %d", mode, calls.Load())
			}
			if refreshInterrupted {
				key := keyFingerprint(e.appKey)
				var owner string
				if err := c.stateOp(func(states map[string]*trState) {
					owner = poolState(states, key, request.TR).owner
				}); err != nil || owner != "" {
					t.Fatalf("interrupted OAuth left the business permit held: owner=%q err=%v", owner, err)
				}
				unblock()
				request.RequestID += "-after-release"
				result := executeHTTP(t, handler, ctx, request)
				var out ExecuteResponse
				if err := json.Unmarshal(result.Body.Bytes(), &out); err != nil || result.Code != http.StatusOK ||
					out.Result != "success" || calls.Load() != 2 {
					t.Fatalf("next t8454 = %d %s, upstream calls=%d", result.Code, result.Body, calls.Load())
				}
				assertBusinessReleaseOrder(t, c.ledger, request.TR)
			}
			if probe {
				e.mu.Lock()
				_, cached := e.completed[orderKey(request.Caller, request.RequestID)]
				e.mu.Unlock()
				if cached {
					t.Fatal("durability failure polluted the completed-response cache")
				}
				_, err := c.Acquire(ctx, AcquireRequest{Caller: request.Caller, TR: request.TR, Lane: request.Lane})
				if err == nil || !strings.Contains(err.Error(), "ledger is not durable") {
					t.Fatalf("non-durable scheduler returned %v for quarantined key", err)
				}
			}
		})
	}
}

// The first grant was for the canceled read. Its release must be durable before
// the next business grant can authorize a send.
func assertBusinessReleaseOrder(t *testing.T, ledger, tr string) {
	t.Helper()
	file, err := os.ReadFile(ledger)
	if err != nil {
		t.Fatal(err)
	}
	var grants int
	var released bool
	for _, line := range bytes.Split(file, []byte("\n")) {
		var row struct {
			TR   string `json:"tr"`
			Kind string `json:"kind"`
		}
		if json.Unmarshal(line, &row) != nil || row.TR != tr {
			continue
		}
		switch row.Kind {
		case "grant":
			grants++
			if grants == 2 {
				if !released {
					t.Fatal("next grant preceded the canceled permit's durable rate_state")
				}
				return
			}
		case "rate_state":
			released = grants == 1
		}
	}
	t.Fatalf("expected two durable business grants, found %d", grants)
}

func TestExecuteHTTPCredentialUnavailable(t *testing.T) {
	for _, status := range []int{0, http.StatusUnauthorized, http.StatusForbidden} {
		name := http.StatusText(status)
		if status == 0 {
			name = "missing key"
		}
		t.Run(name, func(t *testing.T) {
			e, calls := testEgress(t, func(w http.ResponseWriter, r *http.Request) {
				if status == 0 || r.URL.Path != "/oauth2/token" {
					t.Errorf("unexpected upstream request: %s", r.URL.Path)
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				w.WriteHeader(status)
			})
			wantCalls := int64(1)
			if status == 0 {
				// Set an empty fixture pool before any request, on the scheduler.
				pool := newProdCredentialState("", "")
				e.coordinator.setPool(pool)
				e.pool = pool
				wantCalls = 0
			}
			result := executeHTTP(t, coordinatorHandler(e.coordinator, e), context.Background(), readHTTPFixture())
			var out ExecuteResponse
			if err := json.Unmarshal(result.Body.Bytes(), &out); err != nil || result.Code != http.StatusOK ||
				out.Result != "credential_unavailable" || !out.AllEligibleUnavailable || out.Attempts != 0 ||
				calls.Load() != wantCalls {
				t.Fatalf("credential response = %d %s, upstream calls=%d", result.Code, result.Body, calls.Load())
			}
		})
	}
}

func TestExecuteHTTPValidation(t *testing.T) {
	e, calls := testEgress(t, func(http.ResponseWriter, *http.Request) {
		t.Error("invalid request reached upstream")
	})
	handler := coordinatorHandler(e.coordinator, e)
	for _, tc := range []struct {
		change func(*ExecuteRequest)
		reason string
	}{
		{func(req *ExecuteRequest) { req.TR = "unknown" }, "no transport allowlist entry"},
		{func(req *ExecuteRequest) { req.Body = json.RawMessage(`{"wrongInBlock":{}}`) }, "does not belong to TR"},
		{func(req *ExecuteRequest) { req.Caller = "fixture" }, "unknown LS coordinator caller"},
	} {
		req := readHTTPFixture()
		tc.change(&req)
		assertHTTPError(t, executeHTTP(t, handler, context.Background(), req), http.StatusUnprocessableEntity, "validation_error", tc.reason)
	}
	if calls.Load() != 0 {
		t.Fatalf("invalid requests made %d upstream calls", calls.Load())
	}
}
