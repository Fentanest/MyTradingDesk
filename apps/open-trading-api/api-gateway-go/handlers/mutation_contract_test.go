package handlers

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestMutationOutcomeClassification(t *testing.T) {
	// Real producer strings: kis_rest::OrderTransport/ensure_kis_success,
	// proxy.go's Do/ReadAll. No broker calls.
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
		{"not_sent", "Post core: dial tcp 127.0.0.1:1: connect: connection refused", "upstream_unreachable", 502, true},
		{"rejected", "order failed: status=422 body=invalid quantity", "upstream_rejected", 200, false},
		{"kis_rejected", "order: 주문가능금액을 초과했습니다 (msg_cd=APBK0952, rt_cd=1)", "upstream_rejected", 200, false},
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
	if got := classifyMutation(http.StatusBadRequest, "invalid json body"); got.ErrorCode != "invalid_request" || got.Retryable {
		t.Fatalf("preflight: %+v", got)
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
