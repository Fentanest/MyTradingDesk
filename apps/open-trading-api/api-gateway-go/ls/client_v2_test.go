package ls

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
)

func v2TestClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client := &Client{
		cfg: &config.Config{LSProdAccount: "account"}, coordinatorURL: server.URL,
		coordinatorHTTP: server.Client(), coordinatorSecret: []byte(strings.Repeat("s", 32)),
	}
	return client
}

func TestOrderCoordinatorTransportLossIsNotRetried(t *testing.T) {
	var calls atomic.Int32
	client := v2TestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		hijacker := w.(http.Hijacker)
		conn, _, _ := hijacker.Hijack()
		_ = conn.Close()
	})
	_, _, err := client.Call(context.Background(), "prod", "/stock/order", "CSPAT00601", map[string]any{"CSPAT00601InBlock1": map[string]any{"OrdQty": 1}})
	var unknown *ResultIndeterminateError
	if !errors.As(err, &unknown) || unknown.Result != "coordinator_transport_error" {
		t.Fatalf("unexpected error: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("order coordinator calls=%d", calls.Load())
	}
}

func TestExecuteV2HTTPAvailabilityRetryBudget(t *testing.T) {
	for _, tc := range []struct {
		name, tr, code string
		status, calls  int
		recover        bool
	}{
		{"read recovers from 503", "t1102", "service_unavailable", 503, 3, true},
		{"read recovers from 504", "t1102", "upstream_timeout", 504, 3, true},
		{"read exhausts 503", "t1102", "service_unavailable", 503, 3, false},
		{"read exhausts 504", "t1102", "upstream_timeout", 504, 3, false},
		{"order fails on first 503", "CSPAT00601", "service_unavailable", 503, 1, false},
		{"order fails on first 504", "CSPAT00601", "upstream_timeout", 504, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			client := v2TestClient(t, func(w http.ResponseWriter, r *http.Request) {
				call := calls.Add(1)
				if tc.recover && int(call) == tc.calls {
					var req executeV2Request
					if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
						t.Error(err)
					}
					_ = json.NewEncoder(w).Encode(executeV2Response{
						RequestID: req.RequestID, TR: req.TR, Status: 200, Result: "success",
					})
					return
				}
				w.WriteHeader(tc.status)
				_ = json.NewEncoder(w).Encode(map[string]string{"code": tc.code})
			})
			result, err := client.executeV2(context.Background(), "prod", tc.tr, laneForTR(tc.tr), "", "", map[string]any{}, 0)
			if tc.recover {
				if err != nil || result == nil || result.Result != "success" {
					t.Fatalf("recovered response=%+v error=%v", result, err)
				}
			} else {
				var statusErr interface{ StatusCode() int }
				if result != nil || !errors.As(err, &statusErr) || statusErr.StatusCode() != tc.status ||
					!strings.Contains(err.Error(), fmt.Sprintf("status=%d code=%s", tc.status, tc.code)) {
					t.Fatalf("failure response=%+v error=%v", result, err)
				}
			}
			if int(calls.Load()) != tc.calls {
				t.Fatalf("coordinator calls=%d want=%d", calls.Load(), tc.calls)
			}
		})
	}
}

func TestV2ResultAndContinuationAreDecoded(t *testing.T) {
	client := v2TestClient(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var request executeV2Request
		if json.Unmarshal(body, &request) != nil || request.TR != "t1102" {
			t.Fatalf("bad request: %s", body)
		}
		_ = json.NewEncoder(w).Encode(executeV2Response{RequestID: request.RequestID, TR: request.TR, Status: 200, Result: "success", Payload: json.RawMessage(`{"rsp_cd":"00000","t1102OutBlock":{"value":1}}`), Headers: map[string]string{"tr_cont": "Y", "tr_cont_key": "next"}, QueueWaitMS: 12, BrokerWaitMS: 34, Attempts: 2})
	})
	payload, parsed, err := client.CallWithContinuation(context.Background(), "prod", "/ignored", "t1102", map[string]any{"t1102InBlock": map[string]any{"shcode": "005930"}}, "cursor")
	if err != nil {
		t.Fatal(err)
	}
	out, ok := parsed["t1102OutBlock"].(map[string]any)
	if len(payload) == 0 || !ok || out["value"].(float64) != 1 {
		t.Fatalf("bad decoded payload: %s %#v", payload, parsed)
	}
	transport, ok := parsed["_ls_transport"].(map[string]any)
	if !ok || transport["queue_wait_ms"] != int64(12) || transport["broker_wait_ms"] != int64(34) || transport["attempts"] != 2 {
		t.Fatalf("transport timing was not exposed: %#v", parsed)
	}
	if transport["tr_cont"] != "Y" || transport["tr_cont_key"] != "next" {
		t.Fatalf("continuation proof was not exposed: %#v", transport)
	}
}

func TestDocumentedLSOrderCompletionCodesAreAccepted(t *testing.T) {
	for _, code := range []string{"00040", "00156"} {
		if !lsResponseCodeOK(code) {
			t.Fatalf("documented LS order completion code %s was rejected", code)
		}
	}
}

func TestLSBusinessResponseRequiresProviderCodeAndTRSpecificOutBlock(t *testing.T) {
	for name, payload := range map[string]map[string]any{
		"missing code":     {"t1102OutBlock": map[string]any{}},
		"provider error":   {"rsp_cd": "IGW99999", "t1102OutBlock": map[string]any{}},
		"foreign outblock": {"rsp_cd": "00000", "t9999OutBlock": map[string]any{}},
	} {
		t.Run(name, func(t *testing.T) {
			if err := validateLSBusinessResponse(payload, "t1102"); err == nil {
				t.Fatalf("payload unexpectedly accepted: %#v", payload)
			}
		})
	}
	if err := validateLSBusinessResponse(map[string]any{
		"rsp_cd": "00000", "t1102OutBlock": map[string]any{},
	}, "t1102"); err != nil {
		t.Fatalf("valid payload rejected: %v", err)
	}
	if err := validateLSBusinessResponse(map[string]any{
		"rsp_cd": "IGW40011", "rsp_msg": "조회할 자료가 없습니다.",
	}, "g3204"); err != nil {
		t.Fatalf("typed provider no-data rejected: %v", err)
	}
}

func TestAccountIdentityRedactsEverythingButFourCharacterSuffix(t *testing.T) {
	client := &Client{cfg: &config.Config{LSProdAccount: "12345678901"}}
	identity := client.AccountIdentity("prod")
	encoded, err := json.Marshal(identity)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "12345678901") {
		t.Fatalf("raw account leaked: %s", encoded)
	}
	if !identity.Present || identity.Length != 11 || identity.Suffix4 != "8901" || identity.RedactedCharacters != 7 {
		t.Fatalf("unexpected identity: %#v", identity)
	}

	short := (&Client{cfg: &config.Config{LSProdAccount: "1234"}}).AccountIdentity("prod")
	if short.Suffix4 != "" || short.RedactedCharacters != 4 {
		t.Fatalf("short account must be fully redacted: %#v", short)
	}
}

func TestKnownQuotaRejectionRequiresCorrelatedProof(t *testing.T) {
	for _, tc := range []struct {
		name, raw      string
		status         int
		unknown, known bool
	}{
		{"known-200", `{"rsp_cd":"IGW00201","rsp_msg":"quota"}`, 200, false, true},
		{"known-429", `{"rsp_cd":"IGW00201"}`, 429, false, true},
		{"status-mismatch", `{"rsp_cd":"IGW00201"}`, 500, false, false},
		{"missing-code", `{"rsp_msg":"quota"}`, 200, false, false},
		{"legacy-unknown", `{"rsp_cd":"IGW00201"}`, 200, true, false},
		{"message-only", `{"rsp_cd":"OTHER_CODE","rsp_msg":"IGW00201"}`, 200, false, false},
		{"business-rejection", `{"rsp_cd":"01234","rsp_msg":"잔고 부족"}`, 200, false, true},
		{"http403-empty", ``, 403, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int64
			client := v2TestClient(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				var req executeV2Request
				json.NewDecoder(r.Body).Decode(&req)
				yes := true
				json.NewEncoder(w).Encode(executeV2Response{RequestID: req.RequestID, TR: req.TR, Status: tc.status, Result: "broker_rejected", Sent: &yes, Code: func() string {
					if tc.name == "http403-empty" {
						return ""
					}
					if tc.name == "business-rejection" {
						return "01234"
					}
					return "IGW00201"
				}(), OutcomeUnknown: tc.unknown, Payload: func() json.RawMessage {
					if tc.raw == "" {
						return nil
					}
					return json.RawMessage(tc.raw)
				}()})
			})
			_, _, err := client.Call(context.Background(), "prod", "/stock/order", "CSPAT00601", map[string]any{"CSPAT00601InBlock1": map[string]any{"OrdQty": 1}})
			var rejected *BrokerRejectionError
			var unknown *ResultIndeterminateError
			if errors.As(err, &rejected) != tc.known || errors.As(err, &unknown) == tc.known || calls.Load() != 1 {
				t.Fatalf("known%v calls%d err=%T %v", tc.known, calls.Load(), err, err)
			}
		})
	}
}

func TestOrderNumberIsPreservedWithoutSupplementaryCode(t *testing.T) {
	for _, tr := range []string{"CSPAT00601", "COSAT00301", "COSAT00311"} {
		for _, status := range []int{200, 500} {
			t.Run(tr+fmt.Sprint(status), func(t *testing.T) {
				var calls atomic.Int64
				client := v2TestClient(t, func(w http.ResponseWriter, r *http.Request) {
					calls.Add(1)
					var req executeV2Request
					json.NewDecoder(r.Body).Decode(&req)
					raw, _ := json.Marshal(map[string]any{tr + "OutBlock2": map[string]any{"OrdNo": 17}})
					yes := true
					json.NewEncoder(w).Encode(executeV2Response{RequestID: req.RequestID, TR: req.TR, Status: status, Result: "success", Sent: &yes, Payload: raw})
				})
				_, parsed, err := client.Call(context.Background(), "prod", "/ignored", tr, map[string]any{tr + "InBlock1": map[string]any{"OrdQty": 1}})
				if err != nil || calls.Load() != 1 {
					t.Fatal(err, calls.Load())
				}
				// The handler exposes this exact map as ls:raw. Exercise its
				// JSON boundary so a caller can consume the decision, not TRs.
				wrapped, marshalErr := json.Marshal(map[string]any{"ls": parsed})
				if marshalErr != nil {
					t.Fatal(marshalErr)
				}
				var envelope struct {
					LS struct {
						Decision orderguard.ResponseDecision `json:"_order_response"`
					} `json:"ls"`
				}
				if err := json.Unmarshal(wrapped, &envelope); err != nil {
					t.Fatal(err)
				}
				if !envelope.LS.Decision.Supported() || envelope.LS.Decision.Outcome != orderguard.ResponseAccepted || envelope.LS.Decision.OrderID != "17" {
					t.Fatalf("validated accepted decision missing at handler/caller boundary: %s", wrapped)
				}
				block, ok := parsed[tr+"OutBlock2"].(map[string]any)
				if !ok || block["OrdNo"] != float64(17) {
					t.Fatal("accepted order identifier lost", parsed)
				}
			})
		}
	}
}
