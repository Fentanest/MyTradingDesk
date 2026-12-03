package handlers

import (
	"encoding/json"
	"errors"
	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/internal/brokerauth"
	lspkg "github.com/koreainvestment/open-trading-api/api-gateway-go/ls"
	"net/http/httptest"
	"testing"
)

func TestMutationOutcomeClassification(t *testing.T) {
	// Historical sentences are NOT structured sender evidence. No broker calls.
	for _, tc := range []struct {
		name, message, code string
		status              int
		retry               bool
	}{
		{"accepted_body_unreadable", "parse order response", "result_indeterminate", 200, false},
		{"core_deadline", "Post core: context deadline exceeded", "result_indeterminate", 502, false},
		{"broker_504", "order failed: status=504 Gateway Timeout body=token request failed", "result_indeterminate", 200, false},
		{"send_timeout", "order send: operation timed out", "result_indeterminate", 200, false},
		{"response_eof", "unexpected EOF", "result_indeterminate", 502, false},
		{"unclassified", "unknown mutation error", "result_indeterminate", 502, false},
		{"not_sent", "Post core: dial tcp 127.0.0.1:1: connect: connection refused", "result_indeterminate", 502, false},
		{"rejected", "order failed: status=422 body=invalid quantity", "result_indeterminate", 200, false},
		{"kis_rejected", "order: 주문가능금액을 초과했습니다 (msg_cd=APBK0952, rt_cd=1)", "result_indeterminate", 200, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, _ := json.Marshal(map[string]any{"status": "error", "message": tc.message})
			var got map[string]any
			if err := json.Unmarshal(normalizeMutationPayloadBytes(body, tc.status, "fixture"), &got); err != nil {
				t.Fatal(err)
			}
			if got["error_code"] != tc.code || got["retryable"] != tc.retry {
				t.Fatalf("code/retryable = %v/%v; want %s/%v", got["error_code"], got["retryable"], tc.code, tc.retry)
			}
			if direct := buildMutationPayload(tc.status, tc.message, "fixture"); direct["error_code"] != got["error_code"] || direct["retryable"] != got["retryable"] {
				t.Fatal("local and proxied mutation classifications differ")
			}
		})
	}

}

func TestMutationPreservesCorePreflightDenial(t *testing.T) {
	body := normalizeMutationPayloadBytes([]byte(`{"status":"error","code":"n18_invalid_order_command","message":"주문 요청을 확인할 수 없어 전송하지 않았습니다","sent":false}`), 200, "fixture")
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatal(err)
	}
	if payload["error_code"] != "invalid_request" || payload["retryable"] != false {
		t.Fatalf("preflight denial lost: %s", body)
	}
}

// F7: real producer strings and explicit preflight evidence, without broker IO.
func TestF7CorePreflight(t *testing.T) {
	for _, message := range []string{"현재 세션에서 지원하지 않는 가격조건 (세션: KRX 애프터마켓)", "지원하지 않는 NXT GTP 가격조건", "NXT GTP는 프리마켓에서만 허용", "broker_stop_price_conflicts_with_explicit_price_intent", "invalid order side", "token request failed: timeout"} {
		t.Run(message, func(t *testing.T) {
			body, _ := json.Marshal(map[string]any{"status": "error", "message": message, "sent": false})
			var got map[string]any
			json.Unmarshal(normalizeMutationPayloadBytes(body, 200, "fixture"), &got)
			if got["error_code"] == "result_indeterminate" || got["retryable"] != false || got["message"] != message {
				t.Fatalf("preflight: %v", got)
			}
		})
	}
}

func TestF7BrokerOutcomes(t *testing.T) {
	for _, tc := range []struct {
		name          string
		err           error
		status        int
		code, message string
	}{
		{"LS venue", fiber.NewError(400, "주문 거래소를 선택해 주세요"), 400, "invalid_request", "주문 거래소를 선택해 주세요"},
		{"Toss stop", errBrokerStopUnsupported("toss"), 400, "invalid_request", "토스증권 스톱 주문 미지원"},
		{"LS rejection", errors.New("ls api error: 03181 주문가격이 하한가 미달입니다."), 502, "result_indeterminate", ""},
		{"Kiwoom rejection", errors.New("kiwoom api error: return_code=20 주문가능금액을 초과했습니다(20)"), 502, "result_indeterminate", ""},
		{"Toss rejection", errors.New("toss api error: order-not-found 주문을 찾을 수 없습니다"), 502, "result_indeterminate", ""},
		{"Toss HTTP rejection", errors.New(`toss request failed: status=422 body={
"error":{"code":"invalid-request","message":"주문 조건을 확인해 주세요"}}`), 502, "result_indeterminate", ""},
		{"LS coordinator unavailable", brokerauth.NewHTTPError("LS coordinator v2 rejected", 503, []byte(`{"code":"service_unavailable"}`)), 502, "result_indeterminate", ""},
		{"LS coordinator deadline", brokerauth.NewHTTPError("LS coordinator v2 rejected", 504, []byte(`{"code":"upstream_timeout"}`)), 502, "result_indeterminate", ""},
		{"LS timeout", &lspkg.ResultIndeterminateError{Result: "coordinator_transport_error", Cause: errors.New("context deadline exceeded")}, 502, "result_indeterminate", ""},
		{"Kiwoom timeout", errors.New("Post kiwoom: context deadline exceeded"), 502, "result_indeterminate", ""},
		{"Toss timeout", errors.New("Post toss: context deadline exceeded"), 502, "result_indeterminate", ""},
		{"Toss empty code", errors.New("toss api error:  오류"), 502, "result_indeterminate", ""},
		{"LS unknown code", errors.New("ls api error: 99999 확인되지 않은 코드"), 502, "result_indeterminate", ""},
		{"broker 5xx", errors.New(`toss request failed: status=504 body={"error":{"code":"invalid-request","message":"오류"}}`), 502, "result_indeterminate", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := fiber.New()
			app.Post("/order", func(c *fiber.Ctx) error { return formatBrokerErr(c, tc.err) })
			res, err := app.Test(httptest.NewRequest("POST", "/order", nil), testWaitLimitMS(t))
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			var got map[string]any
			json.NewDecoder(res.Body).Decode(&got)
			if res.StatusCode != tc.status || got["error_code"] != tc.code || got["retryable"] != false {
				t.Fatalf("status=%d payload=%v", res.StatusCode, got)
			}
			if _, coordinatorHTTPError := tc.err.(*brokerauth.HTTPError); coordinatorHTTPError {
				if sent, exists := got["sent"]; !exists || sent != nil {
					t.Fatalf("coordinator error must report an explicit null send status: %v", got)
				}
			}
			if tc.message != "" && got["message"] != tc.message {
				t.Fatalf("lost reason: %v", got)
			}
		})
	}
}

// QA-W-FIX-T: translating the core message must not change order classification.
func TestQAWFixTTranslatedPreflightKeepsCode(t *testing.T) {
	for _, message := range []string{"KIS environment not loaded", "한국투자증권 연결 정보가 없습니다. 계좌 설정을 확인해 주세요."} {
		body, _ := json.Marshal(map[string]any{"status": "error", "sent": false, "error_code": "upstream_not_configured", "message": message})
		var got map[string]any
		if err := json.Unmarshal(normalizeMutationPayloadBytes(body, 200, "fixture"), &got); err != nil {
			t.Fatal(err)
		}
		if got["error_code"] != "upstream_not_configured" || got["sent"] != false || got["retryable"] != false || got["message"] != message {
			t.Fatalf("translation changed preflight outcome: %v", got)
		}
	}
}

func TestMutationPreservesStructuredKnownRejection(t *testing.T) {
	raw := []byte(`{"status":"error","sent":true,"outcome":"rejected","error_code":"upstream_rejected","broker_code":"EGW00201","message":"지역화된 증권사 거절","hint":"호출 한도","retryable":false}`)
	var body map[string]any
	json.Unmarshal(normalizeMutationPayloadBytes(raw, 200, "fixture"), &body)
	if body["error_code"] != "upstream_rejected" || body["sent"] != true || body["outcome"] != "rejected" || body["retryable"] != false {
		t.Fatalf("structured broker proof replaced by prose: %v", body)
	}
}

func TestUnstructuredOrderFailuresCannotBecomeRejectionOrNoSend(t *testing.T) {
	for _, message := range []string{"toss request failed: status=429 body=", "kiwoom api error: return_code=5 wrong", "ls api error: 03181 wrong", "order failed: status=400", "order: x (rt_cd=1, msg_cd=egw00201)", "dial tcp: connection refused"} {
		status, payload := brokerOrderFailure(errors.New(message))
		if status != 502 || payload["outcome"] != "outcome_unknown" || payload["sent"] != nil || payload["retryable"] != false {
			t.Fatalf("sentence classified order: %q -> %d %+v", message, status, payload)
		}
		for _, httpStatus := range []int{200, 400, 429, 502} {
			raw, _ := json.Marshal(map[string]any{"status": "error", "message": message})
			var normalized map[string]any
			json.Unmarshal(normalizeMutationPayloadBytes(raw, httpStatus, "fixture"), &normalized)
			if normalized["outcome"] != "outcome_unknown" || normalized["sent"] != nil || normalized["retryable"] != false {
				t.Fatalf("gateway status/prose became proof: %d %s", httpStatus, raw)
			}
		}
	}
}
