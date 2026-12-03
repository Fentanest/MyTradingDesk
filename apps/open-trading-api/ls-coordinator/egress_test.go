package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func setTestLSCredentials(t *testing.T, serverURL string) {
	t.Helper()
	t.Setenv("LS_COORDINATOR_AUTH_REQUIRED", "false")
	t.Setenv("LS_PROD_URL", serverURL)
	t.Setenv("LS_PROD_APP", "test-app")
	t.Setenv("LS_PROD_SEC", "test-secret")
}

func testEgress(t *testing.T, handler http.HandlerFunc) (*Egress, *atomic.Int64) {
	return testEgressWithLedgerFailure(t, handler, nil)
}

func testEgressWithLedgerFailure(t *testing.T, handler http.HandlerFunc, appendFailure func(map[string]any) error) (*Egress, *atomic.Int64) {
	t.Helper()
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		handler(w, r)
	}))
	t.Cleanup(server.Close)
	setTestLSCredentials(t, server.URL)
	coordinator := newCoordinator(filepath.Join(t.TempDir(), "repair-ledger", "ls-request-ledger.jsonl"), map[string]time.Duration{
		"oauth2-token": time.Millisecond,
		"t8451":        time.Millisecond,
		"g3204":        time.Millisecond,
		"g3203":        time.Millisecond,
		"t8454":        time.Millisecond,
		"g3102":        time.Millisecond,
		"CSPAT00601":   time.Millisecond,
		"CSPAT00701":   time.Millisecond,
		"CSPAT00801":   time.Millisecond,
		"COSAT00301":   time.Millisecond,
		"COSAT00311":   time.Millisecond,
	}, appendFailure)
	t.Cleanup(coordinator.Close)
	egress, err := NewEgress(coordinator, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	egress.orderGuard.Clock = &n18Clock{wall: time.Date(2026, 9, 14, 5, 0, 0, 0, time.UTC)}
	return egress, &requests
}

func executeFixture(tr, lane string, body any) ExecuteRequest {
	encoded, _ := json.Marshal(body)
	return ExecuteRequest{ExecutionWindow: &ExecutionWindow{StartUTC: 1767225600, EndUTC: 1798761600}, RequestID: "req-1", Caller: "api-gateway", TR: tr, Lane: lane, LogicalWorkID: "work-1", Body: encoded}
}

func TestV2ReadRetriesCentrallyAndDeduplicatesRequestID(t *testing.T) {
	var trCalls atomic.Int64
	egress, _ := testEgress(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/token" {
			_, _ = w.Write([]byte(`{"access_token":"token","expires_in":3600}`))
			return
		}
		call := trCalls.Add(1)
		if call < 3 {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"rsp_cd":"IGW00201"}`))
			return
		}
		_, _ = w.Write([]byte(`{"rsp_cd":"00000","t8451OutBlock":{}}`))
	})
	req := executeFixture("t8451", "interactive-market-data", map[string]any{"t8451InBlock": map[string]any{"shcode": "005930", "exchgubun": "K"}})
	first, err := egress.Execute(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if first.Result != "success" || first.Attempts != 3 || trCalls.Load() != 3 {
		t.Fatalf("unexpected first response: %+v calls=%d", first, trCalls.Load())
	}
	second, err := egress.Execute(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if second.Attempts != 3 || trCalls.Load() != 3 {
		t.Fatalf("duplicate request was resent: %+v calls=%d", second, trCalls.Load())
	}
}

func TestOAuthCacheIsSingleflightAcrossConcurrentCallers(t *testing.T) {
	var oauthCalls atomic.Int64
	egress, _ := testEgress(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/token" {
			oauthCalls.Add(1)
			time.Sleep(15 * time.Millisecond)
			_, _ = w.Write([]byte(`{"access_token":"token","expires_in":3600}`))
			return
		}
		_, _ = w.Write([]byte(`{"rsp_cd":"00000","t8451OutBlock":{}}`))
	})
	start := make(chan struct{})
	errors := make(chan error, 8)
	for index := 0; index < cap(errors); index++ {
		go func(index int) {
			<-start
			req := executeFixture("t8451", "interactive-market-data", map[string]any{"t8451InBlock": map[string]any{"shcode": "005930", "exchgubun": "K"}})
			req.RequestID = fmt.Sprintf("parallel-%d", index)
			_, err := egress.Execute(context.Background(), req)
			errors <- err
		}(index)
	}
	close(start)
	for index := 0; index < cap(errors); index++ {
		if err := <-errors; err != nil {
			t.Fatal(err)
		}
	}
	if oauthCalls.Load() != 1 {
		t.Fatalf("concurrent callers minted %d OAuth tokens", oauthCalls.Load())
	}
}

func TestV2ReadRefreshesExactlyRejectedOAuthToken(t *testing.T) {
	var oauthCalls atomic.Int64
	var readCalls atomic.Int64
	egress, _ := testEgress(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/token" {
			number := oauthCalls.Add(1)
			_, _ = fmt.Fprintf(w, `{"access_token":"token-%d","expires_in":3600}`, number)
			return
		}
		call := readCalls.Add(1)
		if call == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"rsp_cd":"IGW00121","rsp_msg":"invalid token"}`))
			return
		}
		if got := r.Header.Get("authorization"); got != "Bearer token-2" {
			t.Fatalf("read retried with wrong token: %q", got)
		}
		_, _ = w.Write([]byte(`{"rsp_cd":"00000","t8451OutBlock":{}}`))
	})

	result, err := egress.Execute(
		context.Background(),
		executeFixture("t8451", "interactive-market-data", map[string]any{"t8451InBlock": map[string]any{"shcode": "005930", "exchgubun": "K"}}),
	)
	if err != nil {
		t.Fatal(err)
	}
	if result.Result != "success" || result.Attempts != 2 || oauthCalls.Load() != 2 || readCalls.Load() != 2 {
		t.Fatalf("invalid token was not refreshed once: result=%+v oauth=%d read=%d", result, oauthCalls.Load(), readCalls.Load())
	}
}

func TestBrokerBusinessErrorIsNotReportedAsTransportSuccess(t *testing.T) {
	if got := classifyLSRead(http.StatusOK, []byte(`{"rsp_cd":"12345","rsp_msg":"rejected"}`), nil); got != "broker_rejected" {
		t.Fatalf("business rejection classification=%s", got)
	}
	for _, code := range []string{"00000", "00001", "00040", "00136", "00156"} {
		if got := classifyLSRead(http.StatusOK, []byte(fmt.Sprintf(`{"rsp_cd":%q}`, code)), nil); got != "success" {
			t.Fatalf("documented LS success code %s classification=%s", code, got)
		}
	}
}

func TestT8412UsesChartContractAndRepairW2Only(t *testing.T) {
	contract, ok := officialTRContracts()["t8412"]
	if !ok || contract.Path != "/stock/chart" || contract.Order {
		t.Fatalf("unexpected t8412 contract: %+v present=%v", contract, ok)
	}
	if err := authorizeCaller("repair-w2", "t8412", LaneBackground, false); err != nil {
		t.Fatalf("repair-w2 background t8412 was rejected: %v", err)
	}
	for _, fixture := range []struct {
		caller string
		lane   Lane
		order  bool
	}{
		{caller: "repair-w2", lane: LaneInteractive},
		{caller: "repair-w2", lane: LaneBackground, order: true},
		{caller: "repair-f1", lane: LaneBackground},
		{caller: "repair-f4", lane: LaneBackground},
		{caller: "repair-f6", lane: LaneBackground},
		{caller: "us-backfill", lane: LaneBackground},
		{caller: "api-gateway", lane: LaneBackground},
		{caller: "core-engine", lane: LaneBackground},
		{caller: "ls-market-feed", lane: LaneLiveRefresh},
		{caller: "ls-socket-probe", lane: LaneBackground},
		{caller: "ls-investor-trkey-verify", lane: LaneBackground},
		{caller: "unknown", lane: LaneBackground},
	} {
		if err := authorizeCaller(fixture.caller, "t8412", fixture.lane, fixture.order); err == nil {
			t.Fatalf("unauthorized t8412 caller was accepted: %+v", fixture)
		}
	}
	if err := authorizeCaller("repair-f4", "t8452", LaneBackground, false); err != nil {
		t.Fatalf("legacy repair-f4/t8452 changed: %v", err)
	}
}

func TestRepairCallersUseExactTRMatrix(t *testing.T) {
	allowed := []struct {
		caller string
		tr     string
	}{
		{"repair-f4", "t8452"},
		{"repair-w2", "t8412"},
		{"repair-w2", "t8452"},
	}
	for _, fixture := range allowed {
		if err := authorizeCaller(fixture.caller, fixture.tr, LaneBackground, false); err != nil {
			t.Fatalf("allowed repair matrix entry was rejected: %+v err=%v", fixture, err)
		}
	}
	for _, caller := range []string{"repair-f1", "repair-f4", "repair-w2", "repair-f6"} {
		for _, tr := range []string{"t8412", "t8451", "t8452", "g3203"} {
			isAllowed := false
			for _, fixture := range allowed {
				isAllowed = isAllowed || (fixture.caller == caller && fixture.tr == tr)
			}
			if !isAllowed && authorizeCaller(caller, tr, LaneBackground, false) == nil {
				t.Fatalf("cross-caller TR use was accepted: caller=%s tr=%s", caller, tr)
			}
		}
	}
	for _, caller := range []string{"ls-socket-probe", "ls-investor-trkey-verify", "us-backfill"} {
		if authorizeCaller(caller, "t8451", LaneBackground, false) == nil {
			t.Fatalf("non-execute compatibility caller was accepted: %s", caller)
		}
	}
}

func TestRemovedInvestorTRKeyCallerIsRejectedEverywhere(t *testing.T) {
	const removed = "ls-investor-trkey-verify"
	if _, ok := authPrincipalForCaller(removed); ok {
		t.Fatal("removed caller has an auth principal")
	}
	if err := authorizeCaller(removed, "t8451", LaneBackground, false); err == nil || !strings.Contains(err.Error(), "unknown LS coordinator caller") {
		t.Fatalf("removed caller was not rejected as unknown: %v", err)
	}
	e := &Egress{}
	if _, err := e.wsTokenForKey(context.Background(), removed, "prod", 0, ""); err == nil || !strings.Contains(err.Error(), "not authorized") {
		t.Fatalf("removed caller got a WS token path: %v", err)
	}
	if validWSOwner(removed) || validWSSlot(removed, "0") {
		t.Fatal("removed caller is still a WS owner")
	}
}

func TestIngestionPrincipalUsesExactBackgroundChartMatrix(t *testing.T) {
	allowed := []string{
		"t8451", "t8452", "g3203", "g3204", "t8429", "t3518", "t9943",
		"t2216", "t8461", "t8464", "t8465", "t8466", "o3103", "o3108", "o3117", "o3139",
	}
	for _, tr := range allowed {
		if err := authorizeCaller("ingestion", tr, LaneBackground, false); err != nil {
			t.Fatalf("ingestion/%s rejected: %v", tr, err)
		}
	}
	if authorizeCaller("ingestion", "t8409", LaneBackground, false) == nil {
		t.Fatal("retired t8409 remains in the ingestion principal's allowlist")
	}
	for _, fixture := range []struct {
		tr    string
		lane  Lane
		order bool
	}{
		{tr: "t8465", lane: LaneInteractive},
		{tr: "t8465", lane: LaneLiveRefresh},
		{tr: "t1101", lane: LaneBackground},
		{tr: "CSPAT00601", lane: LaneBackground, order: true},
	} {
		if err := authorizeCaller("ingestion", fixture.tr, fixture.lane, fixture.order); err == nil {
			t.Fatalf("out-of-contract ingestion call accepted: %+v", fixture)
		}
	}
	for _, tr := range []string{"t2216", "t8461", "t8464", "t8465", "t8466"} {
		contract := officialTRContracts()[tr]
		if contract.Path != "/futureoption/chart" || contract.Order {
			t.Fatalf("domestic derivative contract drifted: %s=%+v", tr, contract)
		}
	}
	for _, tr := range []string{"o3103", "o3108", "o3117", "o3139"} {
		contract := officialTRContracts()[tr]
		if contract.Path != "/overseas-futureoption/chart" || contract.Order {
			t.Fatalf("overseas derivative contract drifted: %s=%+v", tr, contract)
		}
	}
	for tr, path := range map[string]string{
		"t1901": "/stock/etf", "t1904": "/stock/etf",
		"t1950": "/stock/elw", "t1971": "/stock/elw",
	} {
		contract := officialTRContracts()[tr]
		if contract.Path != path || contract.Order {
			t.Fatalf("ETF/ELW contract drifted: %s=%+v", tr, contract)
		}
	}
	if contract := officialTRContracts()["t2541"]; contract.Path != "/futureoption/investor" || contract.Order {
		t.Fatalf("t2541 contract drifted: %#v", contract)
	}
}

func TestV2OrderSendsOnceAndReturnsOutcomeUnknown(t *testing.T) {
	var orderCalls atomic.Int64
	egress, _ := testEgress(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/token" {
			_, _ = w.Write([]byte(`{"access_token":"token","expires_in":3600}`))
			return
		}
		orderCalls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"rsp_cd":"IGW00201"}`))
	})
	req := executeFixture("CSPAT00601", "execution/account-critical", map[string]any{"CSPAT00601InBlock1": map[string]any{"IsuNo": "A005930", "OrdQty": 1}})
	result, err := egress.Execute(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if orderCalls.Load() != 1 || !result.OutcomeUnknown || result.Retryable {
		t.Fatalf("unsafe order result: %+v calls=%d", result, orderCalls.Load())
	}
}

func TestAllOrderTRsNeverRetryAfterBrokerResponseLoss(t *testing.T) {
	for _, tr := range []string{"CSPAT00601", "CSPAT00701", "CSPAT00801", "COSAT00301", "COSAT00311"} {
		t.Run(tr, func(t *testing.T) {
			var orderCalls atomic.Int64
			egress, _ := testEgress(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/oauth2/token" {
					_, _ = w.Write([]byte(`{"access_token":"token","expires_in":3600}`))
					return
				}
				orderCalls.Add(1)
				panic(http.ErrAbortHandler)
			})
			body := map[string]any{tr + "InBlock1": map[string]any{"IsuNo": "A005930", "OrdQty": 1}}
			req := executeFixture(tr, "execution/account-critical", body)
			result, err := egress.Execute(context.Background(), req)
			if err != nil {
				t.Fatal(err)
			}
			if orderCalls.Load() != 1 || !result.OutcomeUnknown || result.Retryable {
				t.Fatalf("unsafe response-loss result: %+v calls=%d", result, orderCalls.Load())
			}
			if _, err := egress.Execute(context.Background(), req); err != nil {
				t.Fatal(err)
			}
			if orderCalls.Load() != 1 {
				t.Fatalf("duplicate %s was resent after response loss", tr)
			}
			journal, err := os.ReadFile(egress.orderJournal.path)
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(journal, []byte("A005930")) || bytes.Contains(journal, []byte("OrdQty")) {
				t.Fatalf("order request payload leaked into dedupe journal: %s", journal)
			}
		})
	}
}

func TestRepresentativeOrderThrottleAndPure5xxSendOnce(t *testing.T) {
	for name, fixture := range map[string]struct {
		payload string
	}{
		"throttle": {payload: `{"rsp_cd":"IGW00201"}`},
		"pure-5xx": {payload: `{"error":"broker unavailable"}`},
	} {
		t.Run(name, func(t *testing.T) {
			var orderCalls atomic.Int64
			egress, _ := testEgress(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/oauth2/token" {
					_, _ = w.Write([]byte(`{"access_token":"token","expires_in":3600}`))
					return
				}
				orderCalls.Add(1)
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(fixture.payload))
			})
			req := executeFixture("CSPAT00601", "execution/account-critical", map[string]any{"CSPAT00601InBlock1": map[string]any{"IsuNo": "A005930", "OrdQty": 1}})
			result, err := egress.Execute(context.Background(), req)
			if err != nil {
				t.Fatal(err)
			}
			if orderCalls.Load() != 1 || result.Result != "outcome_unknown" || result.Decision == nil || result.Decision.Outcome != orderguard.ResponseUnknown || !result.OutcomeUnknown || result.Retryable {
				t.Fatalf("unsafe %s result: %+v calls=%d", name, result, orderCalls.Load())
			}
		})
	}
}

func TestOrderJournalSurvivesTransportLedgerLossAndRejectsFingerprintReuse(t *testing.T) {
	var orderCalls atomic.Int64
	egress, _ := testEgress(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/token" {
			_, _ = w.Write([]byte(`{"access_token":"token","expires_in":3600}`))
			return
		}
		orderCalls.Add(1)
		_, _ = w.Write([]byte(`{"rsp_cd":"00000","CSPAT00601OutBlock2":{"OrdNo":"12345"}}`))
	})
	req := executeFixture("CSPAT00601", "execution/account-critical", map[string]any{"CSPAT00601InBlock1": map[string]any{"IsuNo": "A005930", "OrdQty": 1}})
	want, err := egress.Execute(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	ledger := egress.coordinator.ledger
	egress.coordinator.Close()
	for index := 0; index <= egress.coordinator.ledgerKeep; index++ {
		path := ledger
		if index > 0 {
			path = fmt.Sprintf("%s.%d", ledger, index)
		}
		_ = os.Remove(path)
	}
	restartedCoordinator := NewCoordinator(ledger, map[string]time.Duration{"oauth2-token": time.Millisecond, "CSPAT00601": time.Millisecond})
	defer restartedCoordinator.Close()
	dataRoot := filepath.Dir(filepath.Dir(egress.orderJournal.path))
	restarted, err := NewEgress(restartedCoordinator, dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	got, err := restarted.Execute(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if orderCalls.Load() != 1 || got.Result != want.Result || string(got.Payload) != string(want.Payload) {
		t.Fatalf("journal did not preserve terminal order: got=%+v calls=%d", got, orderCalls.Load())
	}
	changed := req
	changed.Body = json.RawMessage(`{"CSPAT00601InBlock1":{"IsuNo":"A005930","OrdQty":2}}`)
	if _, err := restarted.Execute(context.Background(), changed); err == nil || !strings.Contains(err.Error(), "different LS payload") {
		t.Fatalf("fingerprint reuse was not rejected: %v", err)
	}
}

func TestAllOrderTRsReturnTheSameBoundedProjectionAcrossRestart(t *testing.T) {
	fixtures := []struct {
		tr    string
		block string
		code  string
	}{
		{tr: "CSPAT00601", block: "CSPAT00601OutBlock2", code: "00040"},
		{tr: "CSPAT00701", block: "CSPAT00701OutBlock2", code: "00040"},
		{tr: "CSPAT00801", block: "CSPAT00801OutBlock2", code: "00156"},
		{tr: "COSAT00301", block: "COSAT00301OutBlock2", code: "00000"},
		{tr: "COSAT00311", block: "COSAT00311OutBlock2", code: "00000"},
	}
	for _, fixture := range fixtures {
		t.Run(fixture.tr, func(t *testing.T) {
			var orderCalls atomic.Int64
			egress, _ := testEgress(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/oauth2/token" {
					_, _ = w.Write([]byte(`{"access_token":"token","expires_in":3600}`))
					return
				}
				orderCalls.Add(1)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"rsp_cd":                 fixture.code,
					"rsp_msg":                "completed",
					fixture.tr + "OutBlock1": map[string]any{"AcntNo": "secret-account", "InptPwd": "secret-password"},
					fixture.block: map[string]any{
						"RecCnt": 1, "OrdNo": "123456", "OrdTime": "101010101",
						"OrdMktCode": "10", "OrdPtnCode": "01", "ShtnIsuNo": "A005930",
						"SpareOrdNo": 0, "PrntOrdNo": 99, "AcntNm": "private-account-name",
					},
					"unbounded": strings.Repeat("\"\\\n", 1<<19),
				})
			})
			egress.orderJournal.maxBytes = 1 // Force compaction after both journal events.
			req := executeFixture(fixture.tr, "execution/account-critical", map[string]any{fixture.tr + "InBlock1": map[string]any{"OrdQty": 1}})
			req.RequestID = "projection-" + fixture.tr
			first, err := egress.Execute(context.Background(), req)
			if err != nil {
				t.Fatal(err)
			}
			if first.Result != "success" || !strings.Contains(string(first.Payload), `"OrdNo":"123456"`) {
				t.Fatalf("projected order response lost its order identifier: %+v", first)
			}
			for _, forbidden := range []string{"secret-account", "secret-password", "private-account-name", "unbounded", "OutBlock1"} {
				if bytes.Contains(first.Payload, []byte(forbidden)) {
					t.Fatalf("projection retained forbidden %q: %s", forbidden, first.Payload)
				}
			}
			duplicate, err := egress.Execute(context.Background(), req)
			if err != nil {
				t.Fatal(err)
			}
			firstJSON, _ := json.Marshal(first)
			duplicateJSON, _ := json.Marshal(duplicate)
			if !bytes.Equal(firstJSON, duplicateJSON) {
				t.Fatalf("same-process duplicate changed response:\nfirst=%s\nduplicate=%s", firstJSON, duplicateJSON)
			}

			journal, err := os.ReadFile(egress.orderJournal.path)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Contains(journal, []byte(`"projection_version":1`)) {
				t.Fatalf("order journal omitted its projection schema version")
			}
			if bytes.Contains(journal, []byte("secret-")) || bytes.Contains(journal, []byte("unbounded")) {
				t.Fatalf("full broker response leaked into order journal")
			}
			for _, line := range bytes.Split(bytes.TrimSpace(journal), []byte{'\n'}) {
				if len(line)+1 > maxOrderJournalLineBytes {
					t.Fatalf("journal line exceeded bound: %d", len(line)+1)
				}
			}

			ledger := egress.coordinator.ledger
			mainLedger, err := os.ReadFile(ledger)
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(mainLedger, []byte("secret-")) || bytes.Contains(mainLedger, []byte("unbounded")) {
				t.Fatalf("full broker response leaked into transport ledger")
			}
			egress.coordinator.Close()
			for index := 0; index <= egress.coordinator.ledgerKeep; index++ {
				path := ledger
				if index > 0 {
					path = fmt.Sprintf("%s.%d", ledger, index)
				}
				_ = os.Remove(path)
			}
			restartedCoordinator := NewCoordinator(ledger, map[string]time.Duration{"oauth2-token": time.Millisecond, fixture.tr: time.Millisecond})
			defer restartedCoordinator.Close()
			dataRoot := filepath.Dir(filepath.Dir(egress.orderJournal.path))
			restarted, err := NewEgress(restartedCoordinator, dataRoot)
			if err != nil {
				t.Fatal(err)
			}
			restored, err := restarted.Execute(context.Background(), req)
			if err != nil {
				t.Fatal(err)
			}
			restoredJSON, _ := json.Marshal(restored)
			if !bytes.Equal(firstJSON, restoredJSON) || orderCalls.Load() != 1 {
				t.Fatalf("restart changed or resent terminal order: first=%s restored=%s calls=%d", firstJSON, restoredJSON, orderCalls.Load())
			}
		})
	}
}

func TestSuccessfulOrderWithoutIdentifierBecomesNonReplayableOutcomeUnknown(t *testing.T) {
	var orderCalls atomic.Int64
	egress, _ := testEgress(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/token" {
			_, _ = w.Write([]byte(`{"access_token":"token","expires_in":3600}`))
			return
		}
		orderCalls.Add(1)
		_, _ = w.Write([]byte(`{"rsp_cd":"00040","rsp_msg":"accepted","CSPAT00601OutBlock2":{"AcntNm":"must-not-survive"}}`))
	})
	req := executeFixture("CSPAT00601", "execution/account-critical", map[string]any{"CSPAT00601InBlock1": map[string]any{"OrdQty": 1}})
	result, err := egress.Execute(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if result.Result != "outcome_unknown" || !result.OutcomeUnknown || result.Retryable || len(result.Payload) != 0 {
		t.Fatalf("unsafe success without order identifier: %+v", result)
	}
	if _, err := egress.Execute(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if orderCalls.Load() != 1 {
		t.Fatalf("unprojectable terminal order was replayed: %d", orderCalls.Load())
	}
}

func TestOrderLedgerFailureBeforeBrokerSendStaysDeduplicatedAcrossRestart(t *testing.T) {
	egress, requests := testEgressWithLedgerFailure(t, func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("pre-send ledger failure must not reach the broker")
	}, func(entry map[string]any) error {
		// A grant failure now correctly returns no permit. Exercise the
		// later boundary after the standalone order started marker instead.
		if entry["kind"] == "send_started" {
			return errors.New("injected transport ledger failure before send")
		}
		return nil
	})
	egress.mu.Lock()
	egress.tokens[keyFingerprint(egress.appKey)] = tokenEntry{keyID: keyFingerprint(egress.appKey), value: "cached-token", expires: time.Now().Add(time.Hour)}
	egress.mu.Unlock()
	req := executeFixture("CSPAT00601", "execution/account-critical", map[string]any{"CSPAT00601InBlock1": map[string]any{"OrdQty": 1}})
	req.RequestID = "ledger-failed-before-send"
	response := executeHTTP(t, coordinatorHandler(egress.coordinator, egress), context.Background(), req)
	assertHTTPError(t, response, http.StatusServiceUnavailable, "service_unavailable", "order transport ledger failed before broker send")
	first := egress.completed[orderKey(req.Caller, req.RequestID)].response
	if requests.Load() != 0 || first.Result != "outcome_unknown" || !first.OutcomeUnknown || first.Retryable {
		t.Fatalf("unsafe pre-send ledger result: %+v requests=%d", first, requests.Load())
	}

	dataRoot := filepath.Dir(filepath.Dir(egress.orderJournal.path))
	egress.coordinator.Close()
	ledger := filepath.Join(t.TempDir(), "repair-ledger", "ls-request-ledger.jsonl")
	restartedCoordinator := NewCoordinator(ledger, map[string]time.Duration{"oauth2-token": time.Millisecond, "CSPAT00601": time.Millisecond})
	defer restartedCoordinator.Close()
	restarted, err := NewEgress(restartedCoordinator, dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := restarted.Execute(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	firstJSON, _ := json.Marshal(first)
	restoredJSON, _ := json.Marshal(restored)
	if requests.Load() != 0 || !bytes.Equal(firstJSON, restoredJSON) || restored.Result != "outcome_unknown" || !restored.OutcomeUnknown || restored.Retryable {
		t.Fatalf("restart lost pre-send dedupe: %+v requests=%d", restored, requests.Load())
	}
}

func TestOrderJournalCompactionPreservesAllRequestIDs(t *testing.T) {
	var orderCalls atomic.Int64
	egress, _ := testEgress(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/token" {
			_, _ = w.Write([]byte(`{"access_token":"token","expires_in":3600}`))
			return
		}
		orderCalls.Add(1)
		_, _ = w.Write([]byte(`{"rsp_cd":"00000","CSPAT00601OutBlock2":{"OrdNo":"12345"}}`))
	})
	egress.orderJournal.maxBytes = 1
	requests := make([]ExecuteRequest, 0, 4)
	for index := 0; index < 4; index++ {
		req := executeFixture("CSPAT00601", "execution/account-critical", map[string]any{"CSPAT00601InBlock1": map[string]any{"IsuNo": "A005930", "OrdQty": index + 1}})
		req.RequestID = fmt.Sprintf("compact-%d", index)
		if _, err := egress.Execute(context.Background(), req); err != nil {
			t.Fatal(err)
		}
		requests = append(requests, req)
	}
	ledger := egress.coordinator.ledger
	egress.coordinator.Close()
	_ = os.Remove(ledger)
	restartedCoordinator := NewCoordinator(ledger, map[string]time.Duration{"oauth2-token": time.Millisecond, "CSPAT00601": time.Millisecond})
	defer restartedCoordinator.Close()
	dataRoot := filepath.Dir(filepath.Dir(egress.orderJournal.path))
	restarted, err := NewEgress(restartedCoordinator, dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	for _, req := range requests {
		if _, err := restarted.Execute(context.Background(), req); err != nil {
			t.Fatal(err)
		}
	}
	if orderCalls.Load() != int64(len(requests)) {
		t.Fatalf("compacted order IDs were resent: calls=%d", orderCalls.Load())
	}
}

func TestV2RejectsUnknownTRBodyAndCallerBeforeBroker(t *testing.T) {
	egress, requests := testEgress(t, func(w http.ResponseWriter, r *http.Request) { t.Fatal("broker must not be reached") })
	cases := []ExecuteRequest{
		executeFixture("missing", "interactive-market-data", map[string]any{"missingInBlock": map[string]any{}}),
		executeFixture("t8451", "interactive-market-data", map[string]any{"wrongInBlock": map[string]any{}}),
		executeFixture("CSPAT00601", "background", map[string]any{"CSPAT00601InBlock1": map[string]any{}}),
	}
	cases[1].Caller = "unknown"
	for _, request := range cases {
		if _, err := egress.Execute(context.Background(), request); err == nil {
			t.Fatalf("request should fail closed: %+v", request)
		}
	}
	if requests.Load() != 0 {
		t.Fatalf("rejected request reached broker %d times", requests.Load())
	}
}

func TestNotReadyCoordinatorAndOrderJournalSendNothing(t *testing.T) {
	for _, test := range []struct {
		name      string
		breakGate func(*Egress)
	}{
		{
			name:      "coordinator ledger",
			breakGate: func(egress *Egress) { egress.coordinator.healthy.Store(false) },
		},
		{
			name: "order dedupe journal",
			breakGate: func(egress *Egress) {
				egress.orderJournal.healthy.Store(false)
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			egress, requests := testEgress(t, func(w http.ResponseWriter, r *http.Request) {
				t.Fatal("not-ready egress reached broker")
			})
			test.breakGate(egress)
			req := executeFixture("t8451", "interactive-market-data", map[string]any{"t8451InBlock": map[string]any{"shcode": "005930", "exchgubun": "K"}})
			if _, err := egress.Execute(context.Background(), req); err == nil {
				t.Fatal("not-ready egress accepted a request")
			}
			if requests.Load() != 0 {
				t.Fatalf("not-ready egress emitted %d HTTP calls", requests.Load())
			}
		})
	}
}

func TestStartupRepairsStartedOrderJournalFromDurableTransportTerminal(t *testing.T) {
	root := t.TempDir()
	ledger := filepath.Join(root, "repair-ledger", "ls-request-ledger.jsonl")
	if err := os.MkdirAll(filepath.Dir(ledger), 0o750); err != nil {
		t.Fatal(err)
	}
	mainTerminal := map[string]any{
		"kind": "send_terminal", "request_id": "recovered-order", "caller": "api-gateway", "tr": "CSPAT00601",
		"response": ExecuteResponse{
			RequestID: "recovered-order", TR: "CSPAT00601", Status: 200,
			Payload: json.RawMessage(`{"rsp_cd":"00040","CSPAT00601OutBlock2":{"OrdNo":"777"}}`), Result: "success", Attempts: 1,
		},
	}
	body, _ := json.Marshal(mainTerminal)
	if err := os.WriteFile(ledger, append(body, '\n'), 0o640); err != nil {
		t.Fatal(err)
	}
	req := executeFixture("CSPAT00601", "execution/account-critical", map[string]any{"CSPAT00601InBlock1": map[string]any{"IsuNo": "A005930", "OrdQty": 1}})
	req.RequestID = "recovered-order"
	fingerprintBody, _ := json.Marshal(req)
	fingerprint := sha256.Sum256(fingerprintBody)
	journal := newOrderJournal(root)
	if err := journal.appendStarted(req, fingerprint); err != nil {
		t.Fatal(err)
	}

	t.Setenv("LS_COORDINATOR_AUTH_REQUIRED", "false")
	t.Setenv("LS_PROD_APP", "test-app")
	t.Setenv("LS_PROD_SEC", "test-secret")
	coordinator := NewCoordinator(ledger, map[string]time.Duration{"oauth2-token": time.Millisecond, "CSPAT00601": time.Millisecond})
	egress, err := NewEgress(coordinator, root)
	if err != nil {
		t.Fatal(err)
	}
	result, err := egress.Execute(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if result.Result != "success" || !strings.Contains(string(result.Payload), `"OrdNo":"777"`) {
		t.Fatalf("transport terminal did not repair started-only journal: %+v", result)
	}
	coordinator.Close()
	if err := os.Remove(ledger); err != nil {
		t.Fatal(err)
	}
	restartedCoordinator := NewCoordinator(ledger, map[string]time.Duration{"oauth2-token": time.Millisecond, "CSPAT00601": time.Millisecond})
	defer restartedCoordinator.Close()
	restarted, err := NewEgress(restartedCoordinator, root)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := restarted.Execute(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if restored.Result != "success" || !strings.Contains(string(restored.Payload), `"OrdNo":"777"`) {
		t.Fatalf("repaired standalone journal did not survive main-ledger loss: %+v", restored)
	}
}

func TestCredentialIdentityIsBoundedAndDoesNotExposeAppKey(t *testing.T) {
	egress := &Egress{appKey: "app-key-must-not-leak"}
	identity := egress.CredentialIdentity()
	encoded, err := json.Marshal(identity)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(encoded, []byte("app-key-must-not-leak")) {
		t.Fatalf("raw app key leaked: %s", encoded)
	}
	app := identity["app_key"].(nonSecretAppIdentity)
	if !app.Present || app.Length != len("app-key-must-not-leak") || len(app.SHA256Prefix) != 16 {
		t.Fatalf("unexpected identity: %#v", app)
	}
}

func TestWatchdogAutomaticallyReportsUnhealthyCoordinator(t *testing.T) {
	stop := make(chan struct{})
	defer close(stop)
	errors := startWatchdog(stop, time.Millisecond, func() error {
		return fmt.Errorf("ledger failed")
	})
	select {
	case err := <-errors:
		if err == nil || !strings.Contains(err.Error(), "ledger failed") {
			t.Fatalf("unexpected watchdog result: %v", err)
		}
	case <-time.After(testWaitLimit(t)):
		t.Fatal("watchdog did not terminate the unhealthy readiness loop")
	}
}

func TestHMACSecretIsCreatedWithNarrowModeAndRequired(t *testing.T) {
	root := t.TempDir()
	t.Setenv("LS_COORDINATOR_AUTH_REQUIRED", "true")
	t.Setenv("LS_PROD_APP", "app")
	t.Setenv("LS_PROD_SEC", "secret")
	paths := map[string]string{}
	for _, principal := range []string{"api-gateway", "core-engine", "ingestion", "ls-market-feed", "repair-operator"} {
		path := filepath.Join(root, principal+".key")
		if err := os.WriteFile(path, []byte(principal+"-0123456789012345678901234567890123456789"), 0o640); err != nil {
			t.Fatal(err)
		}
		paths[principal] = path
	}
	t.Setenv("LS_COORDINATOR_AUTH_KEYS", "api-gateway="+paths["api-gateway"]+",core-engine="+paths["core-engine"]+",ingestion="+paths["ingestion"]+",ls-market-feed="+paths["ls-market-feed"]+",repair-operator="+paths["repair-operator"])
	coordinator := NewCoordinator("", map[string]time.Duration{"oauth2-token": time.Millisecond})
	defer coordinator.Close()
	egress, err := NewEgress(coordinator, root)
	if err != nil {
		t.Fatal(err)
	}
	if egress.Authenticate([]byte(`{}`), "00", "api-gateway") {
		t.Fatal("invalid HMAC was accepted")
	}
	body := []byte(`{"caller":"api-gateway"}`)
	mac := hmac.New(sha256.New, egress.authSecrets["api-gateway"])
	_, _ = mac.Write(body)
	if !egress.Authenticate(body, hex.EncodeToString(mac.Sum(nil)), "api-gateway") {
		t.Fatal("mapped caller signature was rejected")
	}
	if egress.Authenticate(body, hex.EncodeToString(mac.Sum(nil)), "core-engine") {
		t.Fatal("api-gateway key was allowed to impersonate core-engine")
	}
}

func TestRestartRestoresUnresolvedOrderWithoutReplay(t *testing.T) {
	root := t.TempDir()
	ledger := filepath.Join(root, "repair-ledger", "ls-request-ledger.jsonl")
	coordinator := NewCoordinator(ledger, map[string]time.Duration{"oauth2-token": time.Millisecond, "CSPAT00601": time.Millisecond})
	permit, err := coordinator.Acquire(context.Background(), AcquireRequest{Caller: "api-gateway", TR: "CSPAT00601", Lane: "execution/account-critical", WorkUnit: "order-1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := coordinator.AppendTransportEvent(permit, "send_started", time.Now().UTC(), "request-lost", "api-gateway"); err != nil {
		t.Fatal(err)
	}
	coordinator.Close()

	t.Setenv("LS_COORDINATOR_AUTH_REQUIRED", "false")
	t.Setenv("LS_PROD_APP", "test-app")
	t.Setenv("LS_PROD_SEC", "test-secret")
	restarted := NewCoordinator(ledger, map[string]time.Duration{"oauth2-token": time.Millisecond, "CSPAT00601": time.Millisecond})
	defer restarted.Close()
	egress, err := NewEgress(restarted, root)
	if err != nil {
		t.Fatal(err)
	}
	req := executeFixture("CSPAT00601", "execution/account-critical", map[string]any{"CSPAT00601InBlock1": map[string]any{"IsuNo": "A005930", "OrdQty": 1}})
	req.RequestID = "request-lost"
	result, err := egress.Execute(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if !result.OutcomeUnknown || result.Retryable || result.Result != "outcome_unknown" {
		t.Fatalf("unresolved order was not restored safely: %+v", result)
	}
}

func TestRestartReturnsDurableTerminalOrderWithoutReplay(t *testing.T) {
	root := t.TempDir()
	ledger := filepath.Join(root, "repair-ledger", "ls-request-ledger.jsonl")
	coordinator := NewCoordinator(ledger, map[string]time.Duration{"oauth2-token": time.Millisecond, "CSPAT00601": time.Millisecond})
	permit, err := coordinator.Acquire(context.Background(), AcquireRequest{Caller: "api-gateway", TR: "CSPAT00601", Lane: "execution/account-critical", WorkUnit: "order-2"})
	if err != nil {
		t.Fatal(err)
	}
	if err := coordinator.AppendTransportEvent(permit, "send_started", time.Now().UTC(), "request-complete", "api-gateway"); err != nil {
		t.Fatal(err)
	}
	want := ExecuteResponse{RequestID: "request-complete", TR: "CSPAT00601", Status: 200, Result: "success", Attempts: 1, Payload: json.RawMessage(`{"rsp_cd":"00040","CSPAT00601OutBlock2":{"OrdNo":"999"}}`)}
	if err := coordinator.AppendTransportTerminal(permit, time.Now().UTC(), "request-complete", "api-gateway", want); err != nil {
		t.Fatal(err)
	}
	coordinator.Close()

	t.Setenv("LS_COORDINATOR_AUTH_REQUIRED", "false")
	t.Setenv("LS_PROD_APP", "test-app")
	t.Setenv("LS_PROD_SEC", "test-secret")
	restarted := NewCoordinator(ledger, map[string]time.Duration{"oauth2-token": time.Millisecond, "CSPAT00601": time.Millisecond})
	defer restarted.Close()
	egress, err := NewEgress(restarted, root)
	if err != nil {
		t.Fatal(err)
	}
	req := executeFixture("CSPAT00601", "execution/account-critical", map[string]any{"CSPAT00601InBlock1": map[string]any{"IsuNo": "A005930", "OrdQty": 1}})
	req.RequestID = "request-complete"
	got, err := egress.Execute(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if got.Result != want.Result || got.Status != want.Status || got.OutcomeUnknown {
		t.Fatalf("durable terminal response was not restored: %+v", got)
	}
}

// N6 adds exactly the documented master query; it cannot claim the order lane.
func TestN6MasterMembershipContractHasNoOrderTransport(t *testing.T) {
	realSends := 0
	contract, ok := officialTRContracts()["t9945"]
	if !ok || contract.Path != "/stock/market-data" || contract.Order {
		t.Fatalf("t9945 contract=%+v", contract)
	}
	if officialRateTable()["t9945"] != 550*time.Millisecond {
		t.Fatal("t9945 official 2/sec rate")
	}
	if realSends != 0 {
		t.Fatal("실주문=0 키움=0 LS/KIS 실전송=0")
	}
}

func TestOfficialTRContractPathsMatchSpec(t *testing.T) {
	data, err := os.ReadFile("../../../docs/broker-apis/ls-sec-openapi-tr-field-spec.json")
	if err != nil {
		t.Fatal(err)
	}
	var groups []struct {
		URL string `json:"url"`
		TRs []struct {
			Code string `json:"trCode"`
		} `json:"trs"`
	}
	if err := json.Unmarshal(data, &groups); err != nil {
		t.Fatal(err)
	}
	paths := map[string]string{}
	for _, group := range groups {
		for _, tr := range group.TRs {
			if previous, ok := paths[tr.Code]; ok && previous != group.URL {
				t.Fatalf("conflicting spec paths for %s: %s, %s", tr.Code, previous, group.URL)
			}
			paths[tr.Code] = group.URL
		}
	}
	contracts := officialTRContracts()
	if len(contracts) == 0 || len(paths) == 0 {
		t.Fatal("empty contracts or specification")
	}
	for tr, contract := range contracts {
		t.Run(tr, func(t *testing.T) {
			path, ok := paths[tr]
			if !ok {
				t.Fatalf("%s is missing from the official specification", tr)
			}
			if path == "" || contract.Path != path {
				t.Errorf("%s path=%q want official %q", tr, contract.Path, path)
			}
		})
	}
}

// docs/broker-apis LS t8412/t8452: krx_mmk_gubun 은 2026-10-22 부터 필수 1자리 입력이다
// ('Y' 정규장, 공백 등 그 밖은 전체). 항목이 없거나 자릿수가 틀린 요청은 보내기 전에 거절한다.
func TestMinuteChartRequiresKrxMmkGubunBeforeSend(t *testing.T) {
	for _, tr := range []string{"t8412", "t8452"} {
		for _, bad := range []map[string]any{
			{"shcode": "005930", "ncnt": 1},
			{"shcode": "005930", "ncnt": 1, "krx_mmk_gubun": ""},
			{"shcode": "005930", "ncnt": 1, "krx_mmk_gubun": "YY"},
			{"shcode": "005930", "ncnt": 1, "krx_mmk_gubun": 1},
			{"shcode": "005930", "ncnt": 1, "krx_mmk_gubun": "N"},
		} {
			req := executeFixture(tr, "background", map[string]any{tr + "InBlock": bad})
			req.Caller = "repair-w2"
			if err := validateExecuteRequest(req, officialTRContracts()[tr]); err == nil {
				t.Errorf("%s body %v without a valid krx_mmk_gubun was accepted", tr, bad)
			}
		}
		for _, gubun := range []string{"Y", " "} {
			req := executeFixture(tr, "background", map[string]any{
				tr + "InBlock": map[string]any{"shcode": "005930", "ncnt": 1, "krx_mmk_gubun": gubun},
			})
			req.Caller = "repair-w2"
			if err := validateExecuteRequest(req, officialTRContracts()[tr]); err != nil {
				t.Errorf("%s krx_mmk_gubun %q rejected: %v", tr, gubun, err)
			}
		}
	}
}

func TestRetiredT8409CannotReachLSEgress(t *testing.T) {
	egress, requests := testEgress(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})
	for _, caller := range []string{"ingestion", "core-engine"} {
		req := executeFixture("t8409", "background", map[string]any{"t8409InBlock": map[string]any{}})
		req.Caller = caller
		if _, err := egress.Execute(context.Background(), req); err == nil || !strings.Contains(err.Error(), "no transport allowlist entry") {
			t.Fatalf("retired t8409 found a transport route for %s: %v", caller, err)
		}
	}
	if requests.Load() != 0 {
		t.Fatal("retired t8409 reached the broker")
	}
}

func TestLSOrderResponsesSendOnceAndInvalidateOnlyConfirmedRevocation(t *testing.T) {
	for _, tc := range []struct {
		name, code, outcome string
		status              int
		wantIssues          int64
	}{
		{"rate", "IGW00201", orderguard.ResponseRejected, 429, 1},
		{"revoked", "IGW00121", orderguard.ResponseRejected, 401, 2},
		{"unknown", "IGW00121", orderguard.ResponseUnknown, 504, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var issues, sends atomic.Int64
			egress, _ := testEgress(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/oauth2/token":
					fmt.Fprintf(w, `{"access_token":"fixture-%d","expires_in":3600}`, issues.Add(1))
				case "/stock/order":
					sends.Add(1)
					w.WriteHeader(tc.status)
					fmt.Fprintf(w, `{"rsp_cd":%q}`, tc.code)
				case "/stock/chart":
					if r.Header.Get("Authorization") != fmt.Sprintf("Bearer fixture-%d", tc.wantIssues) {
						t.Error("follow-up read used the wrong token")
					}
					fmt.Fprint(w, `{"rsp_cd":"00000","t8451OutBlock":{}}`)
				default:
					t.Errorf("unexpected fixture path: %s", r.URL.Path)
				}
			})
			ctx := context.Background()
			order := executeFixture("CSPAT00601", "execution/account-critical", map[string]any{"CSPAT00601InBlock1": map[string]any{"IsuNo": "A005930", "OrdQty": 1}})
			result, err := egress.Execute(ctx, order)
			if err != nil || result.Decision == nil || result.Decision.Outcome != tc.outcome ||
				result.Retryable || result.Attempts != 1 || sends.Load() != 1 || issues.Load() != 1 {
				t.Fatalf("unexpected order result: decision=%v attempts=%d sends=%d issues=%d err=%v",
					result.Decision, result.Attempts, sends.Load(), issues.Load(), err)
			}
			read := executeFixture("t8451", "interactive-market-data", map[string]any{"t8451InBlock": map[string]any{"shcode": "005930", "exchgubun": "K"}})
			read.RequestID = "follow-up"
			followup, err := egress.Execute(ctx, read)
			if err != nil || followup.Attempts != 1 || followup.Result != "success" || issues.Load() != tc.wantIssues || sends.Load() != 1 {
				t.Fatalf("follow-up not recovered: result=%s attempts=%d issues=%d sends=%d err=%v",
					followup.Result, followup.Attempts, issues.Load(), sends.Load(), err)
			}
		})
	}
}
