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
	for _, mode := range []string{"recover", "refresh", "deadline", "failed", "stopped", "canceled"} {
		t.Run(mode, func(t *testing.T) {
			entered, release := make(chan struct{}), make(chan struct{})
			e, calls := testEgressWithLedgerFailure(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/oauth2/token" && mode == "refresh" {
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
				if mode == "failed" {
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
			if mode == "refresh" {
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
			case "canceled":
				readCtx, cancel = context.WithCancel(ctx)
				defer cancel()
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
			switch mode {
			case "recover", "refresh", "failed":
				unblock()
			case "stopped":
				c.stopScheduling()
			case "canceled":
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
				case "deadline":
					assertHTTPError(t, result, http.StatusGatewayTimeout, "upstream_timeout", "context deadline exceeded")
				case "failed":
					assertHTTPError(t, result, http.StatusServiceUnavailable, "service_unavailable", "ledger is not durable")
				case "stopped":
					assertHTTPError(t, result, http.StatusServiceUnavailable, "service_unavailable", "coordinator stopped")
				case "canceled":
					assertHTTPError(t, result, http.StatusServiceUnavailable, "service_unavailable", "context canceled")
				}
			case <-ctx.Done():
				t.Fatal("queued t8454 did not resolve")
			}
			if mode != "recover" && mode != "refresh" && calls.Load() != 0 {
				t.Fatalf("upstream called during %s: %d", mode, calls.Load())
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
