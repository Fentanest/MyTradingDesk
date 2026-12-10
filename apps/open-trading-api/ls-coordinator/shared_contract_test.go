package main

// Cross-repository lock for the LS coordinator common contract. The JSON
// document is copied byte-for-byte from the audit source; every assertion here
// fails when either the WTS implementation or the document drifts. Role-based
// differences (WTS order TRs, WS sessions, single-PROD credentials) are not
// asserted as shared contract.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
)

type sharedContractDocument struct {
	SchemaVersion int    `json:"schema_version"`
	ContractID    string `json:"contract_id"`
	Ledger        struct {
		RelativePath              string              `json:"relative_path"`
		MaxBytes                  int64               `json:"max_bytes"`
		KeepRotations             int                 `json:"keep_rotations"`
		StallLimitMS              int64               `json:"stall_limit_ms"`
		SchedulerHeartbeatLimitMS int64               `json:"scheduler_heartbeat_limit_ms"`
		MaxPendingRecords         int                 `json:"max_pending_records"`
		SharedKinds               []string            `json:"shared_kinds"`
		RequiredFieldsByKind      map[string][]string `json:"required_fields_by_kind"`
	} `json:"ledger"`
	WireProtocol struct {
		ExecuteResponseSharedFields []string       `json:"execute_response_shared_fields"`
		ExecuteHTTPStatus           map[string]int `json:"execute_http_status"`
		AuthSignatureHeader         string         `json:"auth_signature_header"`
	} `json:"wire_protocol"`
	RateAndRetry struct {
		SafetyMarginPercent            int  `json:"safety_margin_percent"`
		ReadMaxAttempts                int  `json:"read_max_attempts"`
		ReadRetryBackoffBaseMS         int  `json:"read_retry_backoff_base_ms"`
		ThrottleBackoffMaxMultiplier   int  `json:"throttle_backoff_max_multiplier"`
		CircuitBreakerFailureThreshold int  `json:"circuit_breaker_failure_threshold"`
		CircuitBreakerOpenMS           int  `json:"circuit_breaker_open_ms"`
		RunawayRepeatedCursorThreshold int  `json:"runaway_repeated_cursor_threshold"`
		CallerCancelTripsCircuit       bool `json:"caller_cancel_trips_circuit"`
		SharedRates                    map[string]struct {
			RequestsPerSecond int   `json:"requests_per_second"`
			IntervalNS        int64 `json:"interval_ns"`
		} `json:"shared_rates"`
		SharedTRPaths map[string]string `json:"shared_tr_paths"`
	} `json:"rate_and_retry"`
	RequestValidation struct {
		MaxBodyBytes          int64    `json:"max_body_bytes"`
		T8451AllowedExchgubun []string `json:"t8451_allowed_exchgubun"`
		MinuteChartTRs        []string `json:"minute_chart_trs"`
		MinuteChartAllowedKrx []string `json:"minute_chart_allowed_krx_mmk_gubun"`
	} `json:"request_validation"`
	OAuthToken struct {
		DailyExpiryTimezone  string `json:"daily_expiry_timezone"`
		DailyExpiryHour      int    `json:"daily_expiry_hour"`
		DailyExpiryMinute    int    `json:"daily_expiry_minute"`
		RefreshMarginSeconds int    `json:"refresh_margin_seconds"`
	} `json:"oauth_token"`
	ReadResponseClassification struct {
		ThrottleCode                    string   `json:"throttle_code"`
		EmptyCode                       string   `json:"empty_code"`
		InvalidTokenCode                string   `json:"invalid_token_code"`
		ReadSuccessCodes                []string `json:"read_success_codes"`
		MessageSubstringMatchingAllowed bool     `json:"message_substring_matching_allowed"`
		Vectors                         []struct {
			Name           string `json:"name"`
			Status         int    `json:"status"`
			Payload        string `json:"payload"`
			TransportError bool   `json:"transport_error"`
			Want           string `json:"want"`
		} `json:"vectors"`
	} `json:"read_response_classification"`
}

func loadSharedContract(t *testing.T) sharedContractDocument {
	t.Helper()
	// The contract lives at apps/open-trading-api/contracts; this package is
	// apps/open-trading-api/ls-coordinator, so it is one directory up.
	raw, err := os.ReadFile(filepath.Join("..", "contracts", "ls-coordinator-shared-contract.json"))
	if err != nil {
		t.Fatalf("read shared contract: %v", err)
	}
	var contract sharedContractDocument
	if err := json.Unmarshal(raw, &contract); err != nil {
		t.Fatalf("decode shared contract: %v", err)
	}
	return contract
}

func TestSharedContractConstantsRateTableAndTRPaths(t *testing.T) {
	contract := loadSharedContract(t)
	if contract.SchemaVersion != 1 || contract.ContractID != "ls-coordinator-shared-v1" {
		t.Fatalf("contract identity: schema=%d id=%q", contract.SchemaVersion, contract.ContractID)
	}
	if contract.Ledger.MaxBytes != defaultLedgerMaxBytes ||
		contract.Ledger.KeepRotations != defaultLedgerKeep ||
		time.Duration(contract.Ledger.StallLimitMS)*time.Millisecond != ledgerStallLimit ||
		time.Duration(contract.Ledger.SchedulerHeartbeatLimitMS)*time.Millisecond != schedulerHeartbeatLimit ||
		contract.Ledger.MaxPendingRecords != maxPendingLedgerRecords ||
		contract.RateAndRetry.RunawayRepeatedCursorThreshold != runawayRepeatedCursor {
		t.Fatalf("ledger constants: doc=%+v barriers=%d keep=%d stall=%s heartbeat=%s pending=%d runaway=%d",
			contract.Ledger, defaultLedgerMaxBytes, defaultLedgerKeep, ledgerStallLimit, schedulerHeartbeatLimit, maxPendingLedgerRecords, runawayRepeatedCursor)
	}
	if got := contract.Ledger.RelativePath; got != filepath.Join("repair-ledger", "ls-request-ledger.jsonl") {
		t.Fatalf("ledger relative path=%q", got)
	}

	if len(contract.RateAndRetry.SharedRates) != 51 {
		t.Fatalf("shared_rates entries=%d, want 51", len(contract.RateAndRetry.SharedRates))
	}
	rates := officialRateTable()
	for tr, entry := range contract.RateAndRetry.SharedRates {
		interval, ok := rates[tr]
		if !ok {
			t.Errorf("shared rate TR %s missing from officialRateTable()", tr)
			continue
		}
		if interval != time.Duration(entry.IntervalNS) {
			t.Errorf("%s interval=%s, contract=%dns", tr, interval, entry.IntervalNS)
		}
	}

	if len(contract.RateAndRetry.SharedTRPaths) != 50 {
		t.Fatalf("shared_tr_paths entries=%d, want 50", len(contract.RateAndRetry.SharedTRPaths))
	}
	contracts := officialTRContracts()
	for tr, path := range contract.RateAndRetry.SharedTRPaths {
		entry, ok := contracts[tr]
		if !ok {
			t.Errorf("shared TR %s missing from officialTRContracts()", tr)
			continue
		}
		if entry.Path != path {
			t.Errorf("%s path=%q, contract=%q", tr, entry.Path, path)
		}
		if entry.Order {
			t.Errorf("shared read TR %s is marked as an order contract", tr)
		}
	}

	if contract.RequestValidation.MaxBodyBytes != 1<<20 {
		t.Errorf("max_body_bytes=%d, want 1MiB", contract.RequestValidation.MaxBodyBytes)
	}
	if contract.WireProtocol.AuthSignatureHeader != "X-LS-Signature" {
		t.Errorf("auth header=%q", contract.WireProtocol.AuthSignatureHeader)
	}
}

func TestSharedContractRequestValidationBoundaries(t *testing.T) {
	contract := loadSharedContract(t)
	readContracts := officialTRContracts()

	for _, venue := range contract.RequestValidation.T8451AllowedExchgubun {
		req := sharedContractRequest("t8451", "background", "api-gateway", map[string]any{
			"t8451InBlock": map[string]any{"gubun": "3", "exchgubun": venue},
		})
		if err := validateExecuteRequest(req, readContracts["t8451"]); err != nil {
			t.Errorf("allowed t8451 exchgubun %q rejected: %v", venue, err)
		}
	}
	for _, venue := range []string{"", "X"} {
		req := sharedContractRequest("t8451", "background", "api-gateway", map[string]any{
			"t8451InBlock": map[string]any{"gubun": "3", "exchgubun": venue},
		})
		if err := validateExecuteRequest(req, readContracts["t8451"]); err == nil {
			t.Errorf("invalid t8451 exchgubun %q accepted", venue)
		}
	}

	if got := contract.RequestValidation.MinuteChartTRs; len(got) != 2 || got[0] != "t8412" || got[1] != "t8452" {
		t.Fatalf("minute chart TRs=%v", got)
	}
	for _, tr := range contract.RequestValidation.MinuteChartTRs {
		for _, gubun := range contract.RequestValidation.MinuteChartAllowedKrx {
			req := sharedContractRequest(tr, "background", "repair-w2", map[string]any{
				tr + "InBlock": map[string]any{"krx_mmk_gubun": gubun},
			})
			if err := validateExecuteRequest(req, readContracts[tr]); err != nil {
				t.Errorf("allowed %s krx_mmk_gubun %q rejected: %v", tr, gubun, err)
			}
		}
		for _, gubun := range []string{"N", "X", ""} {
			req := sharedContractRequest(tr, "background", "repair-w2", map[string]any{
				tr + "InBlock": map[string]any{"krx_mmk_gubun": gubun},
			})
			if err := validateExecuteRequest(req, readContracts[tr]); err == nil {
				t.Errorf("invalid %s krx_mmk_gubun %q accepted", tr, gubun)
			}
		}
		missing := sharedContractRequest(tr, "background", "repair-w2", map[string]any{
			tr + "InBlock": map[string]any{},
		})
		if err := validateExecuteRequest(missing, readContracts[tr]); err == nil {
			t.Errorf("%s accepted a body without krx_mmk_gubun", tr)
		}
	}
}

func TestSharedContractReadClassificationVectors(t *testing.T) {
	contract := loadSharedContract(t)
	classification := contract.ReadResponseClassification
	if classification.MessageSubstringMatchingAllowed {
		t.Fatal("contract permits message substring matching")
	}
	if len(classification.Vectors) != 17 {
		t.Fatalf("classification vectors=%d, want 17", len(classification.Vectors))
	}
	for _, vector := range classification.Vectors {
		var transportErr error
		if vector.TransportError {
			transportErr = errors.New("shared contract transport failure")
		}
		if got := classifyLSRead(vector.Status, []byte(vector.Payload), transportErr); got != vector.Want {
			t.Errorf("vector %s: classifyLSRead=%q want %q", vector.Name, got, vector.Want)
		}
	}

	invalidTokenCases := map[string]bool{
		`{"rsp_cd":"IGW00121"}`:                            true,
		`{"rsp_cd":"IGW00121","rsp_msg":"invalid"}`:        true,
		`{"rsp_cd":"IGW00201","rsp_msg":"IGW00121"}`:       false,
		`{"rsp_cd":"00000","rsp_msg":"IGW00201 거래건수를 초과"}`: false,
		`{"rsp_cd":"OTHER","rsp_msg":"IGW40011"}`:          false,
		`IGW00121`:                                  false,
		`{"rsp_cd":"IGW00121"} trailing`:            false,
		`{"data":{"rsp_cd":"IGW00121"}}`:            false,
		`{"rsp_cd":"IGW00121","rsp_cd":"IGW00121"}`: false,
	}
	for payload, want := range invalidTokenCases {
		if got := lsInvalidToken([]byte(payload)); got != want {
			t.Errorf("lsInvalidToken(%s)=%t want %t", payload, got, want)
		}
	}
}

func TestSharedContractOAuthDailyExpiryAndBoundaryReuse(t *testing.T) {
	contract := loadSharedContract(t)
	kst, err := time.LoadLocation(contract.OAuthToken.DailyExpiryTimezone)
	if err != nil {
		t.Fatalf("load %s: %v", contract.OAuthToken.DailyExpiryTimezone, err)
	}
	t.Setenv("TZ", "America/New_York")
	for _, tc := range []struct {
		name string
		now  time.Time
		want time.Time
	}{
		{"06:59-kst", time.Date(2026, 11, 9, 6, 59, 0, 0, kst), time.Date(2026, 11, 9, 7, 0, 0, 0, kst)},
		{"06:59:59-kst", time.Date(2026, 11, 9, 6, 59, 59, 0, kst), time.Date(2026, 11, 9, 7, 0, 0, 0, kst)},
		{"07:00-kst", time.Date(2026, 11, 9, 7, 0, 0, 0, kst), time.Date(2026, 11, 10, 7, 0, 0, 0, kst)},
		{"utc-evening", time.Date(2026, 11, 9, 21, 59, 0, 0, time.UTC), time.Date(2026, 11, 10, 7, 0, 0, 0, kst)},
	} {
		got, err := lsDailyTokenExpiry(tc.now)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if !got.Equal(tc.want) {
			t.Errorf("%s: expiry=%s want=%s", tc.name, got, tc.want)
		}
	}

	issued := time.Date(2026, 11, 9, 6, 58, 0, 0, kst)
	now := issued
	var mints atomic.Int64
	egress := sharedContractEgress(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/oauth2/token" {
			t.Errorf("unexpected upstream request %s", r.URL.Path)
			return
		}
		_, _ = fmt.Fprintf(w, `{"access_token":"shared-%d","expires_in":86400}`, mints.Add(1))
	})
	egress.now = func() time.Time { return now }
	first, err := egress.token(context.Background(), "prod")
	if err != nil {
		t.Fatal(err)
	}
	// 06:55-07:00 must reuse the token capped at that day's 07:00 instead of
	// minting on every request inside the refresh margin.
	now = time.Date(2026, 11, 9, 6, 59, 59, 0, kst)
	second, err := egress.token(context.Background(), "prod")
	if err != nil {
		t.Fatal(err)
	}
	if second != first || mints.Load() != 1 {
		t.Fatalf("boundary reuse minted=%d first==second %t", mints.Load(), first == second)
	}
	now = time.Date(2026, 11, 9, 7, 0, 0, 0, kst)
	third, err := egress.token(context.Background(), "prod")
	if err != nil {
		t.Fatal(err)
	}
	if third == first || mints.Load() != 2 {
		t.Fatalf("renewal at cutoff minted=%d reused=%t", mints.Load(), third == first)
	}
}

func TestSharedContractCallerCancelDoesNotTripCircuit(t *testing.T) {
	contract := loadSharedContract(t)
	if contract.RateAndRetry.CallerCancelTripsCircuit {
		t.Fatal("contract says caller cancellation trips the circuit")
	}
	coordinator := NewCoordinator(filepath.Join(t.TempDir(), "repair-ledger", "ls-request-ledger.jsonl"), map[string]time.Duration{"t8452": time.Millisecond})
	defer coordinator.Close()
	key := "shared-contract-key"
	if err := coordinator.stateOp(func(states map[string]*trState) { poolState(states, key, "t8452") }); err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	for index := 0; index < 15; index++ {
		coordinator.ReportTransport(canceled, context.Canceled, Report{
			KeyID: key, ID: fmt.Sprintf("cancel-%d", index), Caller: "core-engine",
			TR: "t8452", Lane: "background-repair/backfill", Sent: true, Result: "transport_error",
		})
	}
	var canceledFailures int
	var canceledCircuit time.Time
	if err := coordinator.stateOp(func(states map[string]*trState) {
		state := states[rateKey(key, "t8452")]
		if state != nil {
			canceledFailures, canceledCircuit = state.failures, state.circuitOpen
		}
	}); err != nil {
		t.Fatal(err)
	}
	if canceledFailures != 0 || !canceledCircuit.IsZero() {
		t.Fatalf("caller cancellation changed health: failures=%d circuit=%s", canceledFailures, canceledCircuit)
	}

	for index := 0; index < contract.RateAndRetry.CircuitBreakerFailureThreshold; index++ {
		coordinator.ReportTransport(context.Background(), errors.New("shared contract transport failure"), Report{
			KeyID: key, ID: fmt.Sprintf("failure-%d", index), Caller: "core-engine",
			TR: "t8452", Lane: "background-repair/backfill", Sent: true, Result: "transport_error",
		})
	}
	var failures int
	var circuit time.Time
	if err := coordinator.stateOp(func(states map[string]*trState) {
		state := states[rateKey(key, "t8452")]
		if state != nil {
			failures, circuit = state.failures, state.circuitOpen
		}
	}); err != nil {
		t.Fatal(err)
	}
	if failures != contract.RateAndRetry.CircuitBreakerFailureThreshold {
		t.Fatalf("transport failures=%d, want %d", failures, contract.RateAndRetry.CircuitBreakerFailureThreshold)
	}
	if !circuit.After(time.Now().Add(time.Duration(contract.RateAndRetry.CircuitBreakerOpenMS)*time.Millisecond - time.Second)) {
		t.Fatalf("real transport failures did not open the circuit: %s", circuit)
	}
}

func TestSharedContractLedgerStallAndDurabilityRecovery(t *testing.T) {
	t.Run("slow-non-permit-write-wakes-scheduler", func(t *testing.T) {
		entered, release := make(chan struct{}), make(chan struct{})
		var closed atomic.Bool
		coordinator := newCoordinator(filepath.Join(t.TempDir(), "repair-ledger", "ls-request-ledger.jsonl"),
			map[string]time.Duration{"t8451": time.Millisecond}, func(entry map[string]any) error {
				if entry["kind"] == "fixture_stall" && !closed.Swap(true) {
					close(entered)
					<-release
				}
				return nil
			})
		defer coordinator.Close()
		ctx := context.Background()
		if _, err := coordinator.Acquire(ctx, AcquireRequest{Caller: "api-gateway", TR: "t8451", Lane: "interactive", WorkUnit: "first"}); err != nil {
			t.Fatal(err)
		}
		job, err := coordinator.queueLedger(map[string]any{"kind": "fixture_stall"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		select {
		case <-entered:
		case <-time.After(testWaitLimit(t)):
			t.Fatal("non-permit write did not enter the slow disk boundary")
		}
		coordinator.writer.mu.Lock()
		job.at = time.Now().Add(-ledgerStallLimit)
		coordinator.writer.mu.Unlock()
		if status := coordinator.LedgerStatus(); !status.Stalled {
			t.Fatalf("aged non-permit write is not stalled: %+v", status)
		}
		if err := coordinator.stateOp(func(map[string]*trState) {}); err != nil {
			t.Fatal(err)
		}
		// The permit is due but the stalled ledger must keep admission closed.
		if err := coordinator.stateOp(func(states map[string]*trState) {
			poolState(states, "", "t8451").nextAllowed = time.Time{}
		}); err != nil {
			t.Fatal(err)
		}
		second := make(chan error, 1)
		go func() {
			_, err := coordinator.Acquire(context.Background(), AcquireRequest{Caller: "api-gateway", TR: "t8451", Lane: "interactive", WorkUnit: "second"})
			second <- err
		}()
		waitQueued(t, coordinator, 1, "second permit did not queue behind the stalled ledger")
		select {
		case err := <-second:
			t.Fatalf("stalled ledger admitted a permit: %v", err)
		default:
		}
		close(release)
		select {
		case err := <-second:
			if err != nil {
				t.Fatalf("scheduler did not recover after the slow write: %v", err)
			}
		case <-time.After(testWaitLimit(t)):
			t.Fatal("permit remained stuck after the slow write completed")
		}
	})

	t.Run("durability-failure-rejects-waiting-permits", func(t *testing.T) {
		var armed atomic.Bool
		coordinator := newCoordinator(filepath.Join(t.TempDir(), "repair-ledger", "ls-request-ledger.jsonl"),
			map[string]time.Duration{"t8451": time.Hour}, func(entry map[string]any) error {
				if entry["kind"] == "fixture_failure" && armed.Load() {
					return errors.New("fixture fsync failure")
				}
				return nil
			})
		defer coordinator.Close()
		ctx := context.Background()
		if _, err := coordinator.Acquire(ctx, AcquireRequest{Caller: "api-gateway", TR: "t8451", Lane: "interactive", WorkUnit: "first"}); err != nil {
			t.Fatal(err)
		}
		waiting := make(chan error, 1)
		go func() {
			_, err := coordinator.Acquire(context.Background(), AcquireRequest{Caller: "api-gateway", TR: "t8451", Lane: "background", WorkUnit: "waiting"})
			waiting <- err
		}()
		waitQueued(t, coordinator, 1, "second permit did not wait behind the TR interval")
		armed.Store(true)
		if err := coordinator.appendEntry(map[string]any{"kind": "fixture_failure"}); err == nil {
			t.Fatal("durability failure was not returned")
		}
		if status := coordinator.LedgerStatus(); status.Durable {
			t.Fatalf("ledger still durable after failure: %+v", status)
		}
		select {
		case err := <-waiting:
			if err == nil || !strings.Contains(err.Error(), "not durable") {
				t.Fatalf("waiting permit error=%v, want not durable", err)
			}
		case <-time.After(testWaitLimit(t)):
			t.Fatal("waiting permit was not rejected after the durability failure")
		}
		rejected := make(chan error, 1)
		go func() {
			_, err := coordinator.Acquire(context.Background(), AcquireRequest{Caller: "api-gateway", TR: "t8451", Lane: "interactive", WorkUnit: "new"})
			rejected <- err
		}()
		select {
		case err := <-rejected:
			if err == nil || !strings.Contains(err.Error(), "not durable") {
				t.Fatalf("new permit error=%v, want not durable", err)
			}
		case <-time.After(testWaitLimit(t)):
			t.Fatal("new permit was not rejected after the durability failure")
		}
	})
}

func TestSharedContractExecuteHTTPStatusMapping(t *testing.T) {
	statuses := loadSharedContract(t).WireProtocol.ExecuteHTTPStatus
	if statuses["invalid_request"] != http.StatusUnprocessableEntity ||
		statuses["unavailable_or_canceled"] != http.StatusServiceUnavailable ||
		statuses["deadline_exceeded"] != http.StatusGatewayTimeout ||
		statuses["internal_error"] != http.StatusInternalServerError {
		t.Fatalf("contract execute status map=%v", statuses)
	}

	readBody := map[string]any{"t8454InBlock": map[string]any{"shcode": "005930"}}

	t.Run("invalid", func(t *testing.T) {
		egress := sharedContractEgress(t, func(http.ResponseWriter, *http.Request) {})
		request := sharedContractRequest("unknown", "interactive-market-data", "api-gateway", readBody)
		response := sharedContractExecuteHTTP(t, coordinatorHandler(egress.coordinator, egress), context.Background(), request)
		sharedContractAssertHTTP(t, response, statuses["invalid_request"], "validation_error", "no transport allowlist entry")
	})

	t.Run("canceled", func(t *testing.T) {
		egress := sharedContractEgress(t, func(http.ResponseWriter, *http.Request) {})
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		response := sharedContractExecuteHTTP(t, coordinatorHandler(egress.coordinator, egress), ctx,
			sharedContractRequest("t8454", "interactive-market-data", "api-gateway", readBody))
		sharedContractAssertHTTP(t, response, statuses["unavailable_or_canceled"], "service_unavailable", "context canceled")
	})

	t.Run("deadline", func(t *testing.T) {
		egress := sharedContractEgress(t, func(http.ResponseWriter, *http.Request) {})
		deadline, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		defer cancel()
		response := sharedContractExecuteHTTP(t, coordinatorHandler(egress.coordinator, egress), deadline,
			sharedContractRequest("t8454", "interactive-market-data", "api-gateway", readBody))
		sharedContractAssertHTTP(t, response, statuses["deadline_exceeded"], "upstream_timeout", "context deadline exceeded")
	})

	t.Run("internal-fallback", func(t *testing.T) {
		entered, release := make(chan struct{}), make(chan struct{})
		var opened atomic.Bool
		egress := sharedContractEgress(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/oauth2/token" {
				_, _ = w.Write([]byte(`{"access_token":"shared","expires_in":3600}`))
				return
			}
			if opened.CompareAndSwap(false, true) {
				close(entered)
				<-release
			}
			_, _ = w.Write([]byte(`{"rsp_cd":"00000","t8454OutBlock":{}}`))
		})
		handler := coordinatorHandler(egress.coordinator, egress)
		request := sharedContractRequest("t8454", "interactive-market-data", "api-gateway", readBody)
		first := make(chan *httptest.ResponseRecorder, 1)
		go func() { first <- sharedContractExecuteHTTP(t, handler, context.Background(), request) }()
		select {
		case <-entered:
		case <-time.After(testWaitLimit(t)):
			t.Fatal("first shared request never became in-flight")
		}
		// The unclassified fallback branch of coordinatorHandler maps an error
		// that is neither validation, unavailability nor ctx cancellation to 500.
		fault := sharedContractFaultContext{Context: context.Background(), err: errors.New("shared contract internal fault")}
		response := sharedContractExecuteHTTP(t, handler, fault, request)
		sharedContractAssertHTTP(t, response, statuses["internal_error"], "internal_error", "shared contract internal fault")
		close(release)
		select {
		case completed := <-first:
			if completed.Code != http.StatusOK {
				t.Fatalf("first request status=%d body=%s", completed.Code, completed.Body)
			}
		case <-time.After(testWaitLimit(t)):
			t.Fatal("first shared request did not finish")
		}
	})
}

func TestSharedContractLedgerKindsAndExecuteResponseFields(t *testing.T) {
	contract := loadSharedContract(t)
	ledgers := []string{}

	kindsLedger := filepath.Join(t.TempDir(), "repair-ledger", "ls-request-ledger.jsonl")
	coordinator := newCoordinator(kindsLedger, map[string]time.Duration{"t8451": time.Millisecond}, nil)
	pool := newProdCredentialState("shared-contract-app", "shared-contract-secret")
	coordinator.setPool(pool)
	permit, err := coordinator.Acquire(context.Background(), AcquireRequest{Caller: "api-gateway", TR: "t8451", Lane: "interactive", WorkUnit: "shared-kinds"})
	if err != nil {
		t.Fatal(err)
	}
	if err := coordinator.AppendTransportEvent(permit, "send_started", time.Now().UTC(), "req-shared-kinds", "api-gateway"); err != nil {
		t.Fatal(err)
	}
	if err := coordinator.AppendTransportTerminal(permit, time.Now().UTC(), "req-shared-kinds", "api-gateway", ExecuteResponse{
		RequestID: "req-shared-kinds", TR: "t8451", Result: "success", Headers: map[string]string{}, Payload: json.RawMessage(`{}`),
	}); err != nil {
		t.Fatal(err)
	}
	coordinator.Report(Report{KeyID: pool.key.ID, ID: permit.ID, Caller: "api-gateway", TR: "t8451", Lane: permit.Lane, Sent: true, Result: "success", Done: true})
	coordinator.quarantine(pool.key.ID)
	coordinator.Close()
	ledgers = append(ledgers, kindsLedger)

	restartLedger := filepath.Join(t.TempDir(), "repair-ledger", "ls-request-ledger.jsonl")
	first := NewCoordinator(restartLedger, map[string]time.Duration{"t8451": time.Hour})
	if _, err := first.Acquire(context.Background(), AcquireRequest{Caller: "api-gateway", TR: "t8451", Lane: "interactive", WorkUnit: "restart"}); err != nil {
		t.Fatal(err)
	}
	first.Close()
	restarted := NewCoordinator(restartLedger, map[string]time.Duration{"t8451": time.Hour})
	if err := restarted.stateOp(func(map[string]*trState) {}); err != nil {
		t.Fatal(err)
	}
	restarted.Close()
	ledgers = append(ledgers, restartLedger)

	shutdownLedger := filepath.Join(t.TempDir(), "repair-ledger", "ls-request-ledger.jsonl")
	stopping := NewCoordinator(shutdownLedger, map[string]time.Duration{"t8451": time.Hour})
	if _, err := stopping.Acquire(context.Background(), AcquireRequest{Caller: "api-gateway", TR: "t8451", Lane: "interactive", WorkUnit: "first"}); err != nil {
		t.Fatal(err)
	}
	rejected := make(chan error, 1)
	go func() {
		_, err := stopping.Acquire(context.Background(), AcquireRequest{Caller: "api-gateway", TR: "t8451", Lane: "background", WorkUnit: "queued"})
		rejected <- err
	}()
	waitQueued(t, stopping, 1, "queued permit did not wait before shutdown")
	stopping.Close()
	if err := <-rejected; err == nil {
		t.Fatal("queued permit survived shutdown")
	}
	ledgers = append(ledgers, shutdownLedger)

	rows := map[string][]map[string]any{}
	for _, path := range ledgers {
		for _, row := range sharedContractLedgerRows(t, path) {
			kind, _ := row["kind"].(string)
			rows[kind] = append(rows[kind], row)
		}
	}
	if len(contract.Ledger.SharedKinds) != 9 {
		t.Fatalf("contract shared kinds=%v", contract.Ledger.SharedKinds)
	}
	for _, kind := range contract.Ledger.SharedKinds {
		kindRows := rows[kind]
		if len(kindRows) == 0 {
			t.Errorf("shared ledger kind %s was never written", kind)
			continue
		}
		required := contract.Ledger.RequiredFieldsByKind[kind]
		if len(required) == 0 {
			t.Errorf("contract has no required fields for kind %s", kind)
			continue
		}
		for _, field := range required {
			if _, ok := kindRows[0][field]; !ok {
				t.Errorf("ledger kind %s missing required field %q: %v", kind, field, kindRows[0])
			}
		}
	}

	encoded, err := json.Marshal(ExecuteResponse{RequestID: "req-shared-fields", TR: "t8451", Headers: map[string]string{}})
	if err != nil {
		t.Fatal(err)
	}
	var responseFields map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &responseFields); err != nil {
		t.Fatal(err)
	}
	for _, field := range contract.WireProtocol.ExecuteResponseSharedFields {
		if _, ok := responseFields[field]; !ok {
			t.Errorf("ExecuteResponse JSON missing shared field %q: %s", field, encoded)
		}
	}
}

func TestSharedContractOrderUnknownStaysHALT(t *testing.T) {
	body := map[string]any{"CSPAT00601InBlock1": map[string]any{"IsuNo": "A005930", "OrdQty": 1}}
	for name, payload := range map[string]string{
		"broken-body":      `{`,
		"missing-order-id": `{"rsp_cd":"00040","CSPAT00601OutBlock2":{}}`,
	} {
		t.Run(name, func(t *testing.T) {
			var posts atomic.Int64
			egress := sharedContractEgress(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/oauth2/token" {
					_, _ = w.Write([]byte(`{"access_token":"shared","expires_in":3600}`))
					return
				}
				posts.Add(1)
				_, _ = w.Write([]byte(payload))
			})
			request := sharedContractRequest("CSPAT00601", "execution/account-critical", "api-gateway", body)
			result, err := egress.Execute(context.Background(), request)
			if err != nil {
				t.Fatal(err)
			}
			if posts.Load() != 1 || result.Result != "outcome_unknown" || !result.OutcomeUnknown ||
				result.Retryable || result.Sent == nil || !*result.Sent {
				t.Fatalf("order unknown invariant drifted: posts=%d result=%+v", posts.Load(), result)
			}
			if result.Decision == nil || result.Decision.Outcome != orderguard.ResponseUnknown {
				t.Fatalf("order decision lost unknown: %+v", result.Decision)
			}
			if _, err := egress.Execute(context.Background(), request); err != nil {
				t.Fatal(err)
			}
			if posts.Load() != 1 {
				t.Fatalf("unknown order was resent: posts=%d", posts.Load())
			}
		})
	}
}

// sharedContractRequest mirrors the signed /v2/execute envelope used by the
// gateway: one TR input block and a signed execution window.
func sharedContractRequest(tr, lane, caller string, body map[string]any) ExecuteRequest {
	encoded, err := json.Marshal(body)
	if err != nil {
		panic(err)
	}
	return ExecuteRequest{
		ExecutionWindow: &ExecutionWindow{StartUTC: 1767225600, EndUTC: 1798761600},
		RequestID:       "shared-" + tr,
		Caller:          caller,
		TR:              tr,
		Lane:            lane,
		LogicalWorkID:   "shared-work-" + tr,
		Body:            encoded,
	}
}

type sharedContractClock struct{ wall time.Time }

func (c sharedContractClock) Wall() time.Time     { return c.wall }
func (c sharedContractClock) Mono() time.Duration { return 0 }

func sharedContractEgress(t *testing.T, handler http.HandlerFunc) *Egress {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	t.Setenv("LS_COORDINATOR_AUTH_REQUIRED", "false")
	t.Setenv("LS_COORDINATOR_CREDENTIALS_DIR", "")
	t.Setenv("LS_PROD_URL", server.URL)
	t.Setenv("LS_PROD_APP", "shared-contract-app")
	t.Setenv("LS_PROD_SEC", "shared-contract-secret")
	coordinator := NewCoordinator(filepath.Join(t.TempDir(), "repair-ledger", "ls-request-ledger.jsonl"), map[string]time.Duration{
		"oauth2-token": time.Millisecond,
		"t8451":        time.Millisecond,
		"t8454":        time.Millisecond,
		"t8452":        time.Millisecond,
		"CSPAT00601":   time.Millisecond,
	})
	t.Cleanup(coordinator.Close)
	egress, err := NewEgress(coordinator, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	egress.orderGuard.Clock = sharedContractClock{wall: time.Date(2026, 9, 14, 5, 0, 0, 0, time.UTC)}
	return egress
}

func sharedContractExecuteHTTP(t *testing.T, handler http.Handler, ctx context.Context, request ExecuteRequest) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/v2/execute", strings.NewReader(string(body))).WithContext(ctx))
	return response
}

func sharedContractAssertHTTP(t *testing.T, response *httptest.ResponseRecorder, status int, code, reason string) {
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

type sharedContractFaultContext struct {
	context.Context
	err error
}

func (c sharedContractFaultContext) Done() <-chan struct{} {
	done := make(chan struct{})
	close(done)
	return done
}

func (c sharedContractFaultContext) Err() error { return c.err }

func sharedContractLedgerRows(t *testing.T, path string) []map[string]any {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read ledger %s: %v", path, err)
	}
	var rows []map[string]any
	for _, line := range strings.Split(string(body), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var row map[string]any
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			t.Fatalf("decode ledger row %q: %v", line, err)
		}
		rows = append(rows, row)
	}
	return rows
}
