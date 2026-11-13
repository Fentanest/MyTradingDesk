package handlers

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
)

const (
	mutationTraceIDHeader   = "X-Trace-Id"
	mutationTraceIDLocalKey = "mutation-trace-id"
)

var mutationUpstreamStatusPattern = regexp.MustCompile(`^(?:order failed|generic order failed): status=(\d{3})\b`)

type mutationDiagnostic struct {
	ErrorCode      string
	Retryable      bool
	Hint           string
	UpstreamStatus string
}

func ensureMutationTraceID(c *fiber.Ctx) string {
	if c == nil {
		return generateMutationTraceID()
	}
	if existing := strings.TrimSpace(asString(c.Locals(mutationTraceIDLocalKey))); existing != "" {
		c.Set(mutationTraceIDHeader, existing)
		return existing
	}
	if header := strings.TrimSpace(c.Get(mutationTraceIDHeader)); header != "" {
		c.Locals(mutationTraceIDLocalKey, header)
		c.Set(mutationTraceIDHeader, header)
		return header
	}
	traceID := generateMutationTraceID()
	c.Locals(mutationTraceIDLocalKey, traceID)
	c.Set(mutationTraceIDHeader, traceID)
	return traceID
}

func generateMutationTraceID() string {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err == nil {
		return "mut-" + hex.EncodeToString(buf)
	}
	return fmt.Sprintf("mut-%d", time.Now().UnixNano())
}

// Unknown failures are not proof of rejection. In particular, the HTTP status
// here can be the gateway's status, not the broker's response status.
func classifyMutation(status int, message string) mutationDiagnostic {
	lower := strings.ToLower(strings.TrimSpace(message))
	diag := mutationDiagnostic{
		ErrorCode: "result_indeterminate",
		Hint:      "주문 결과를 확인하지 못했습니다 · 주문 내역을 확인해 주세요.",
	}
	if match := mutationUpstreamStatusPattern.FindStringSubmatch(lower); len(match) == 2 {
		diag.UpstreamStatus = match[1]
		// A received 5xx (or an unexpected success/redirect in an error) does
		// not establish whether the write was applied. Never retry it.
		if match[1][0] != '4' || match[1] == "408" {
			return diag
		}
		if match[1] == "429" {
			diag.ErrorCode = "upstream_rate_limited"
			diag.Hint = "주문 요청 한도를 초과했습니다."
		} else {
			diag.ErrorCode = "upstream_rejected"
			diag.Hint = "주문이 거절되었습니다 · 주문 조건과 계좌 상태를 확인해 주세요."
		}
		return diag
	}

	switch {
	case status == fiber.StatusBadRequest || lower == "invalid json body":
		diag.ErrorCode = "invalid_request"
		diag.Hint = "주문 요청을 확인해 주세요."
	case status == fiber.StatusForbidden:
		diag.ErrorCode = "confirmation_required"
		diag.Hint = "실전 주문 동의를 확인해 주세요."
	case lower == "upstream not configured" || lower == "kis environment not loaded":
		diag.ErrorCode = "upstream_not_configured"
		diag.Hint = "주문 연결을 사용할 수 없습니다."
	case strings.HasPrefix(lower, "order:") && strings.Contains(lower, "rt_cd="):
		// kis_rest::ensure_kis_success emits this only for rt_cd != 0.
		diag.ErrorCode = "upstream_rejected"
		diag.Hint = "주문이 거절되었습니다."
		if strings.Contains(lower, "msg_cd=egw00201") {
			diag.ErrorCode = "upstream_rate_limited"
			diag.Hint = "주문 요청 한도를 초과했습니다."
		}
	case strings.HasPrefix(message, "휴장일 — 주문 불가 (세션:") || strings.HasPrefix(message, "장 마감 — 주문 불가 (세션:"):
		// order_api's session guard returns before submit_order.
		diag.ErrorCode = "invalid_request"
		diag.Hint = "현재는 주문할 수 없습니다."
	case (strings.Contains(lower, "connection refused") || strings.Contains(lower, "dial tcp")) &&
		!strings.Contains(lower, "response") && !strings.Contains(lower, "body="):
		// Dial failures precede sending. A generic timeout/EOF/request error
		// supplies no such evidence, including gateway-to-core failures.
		diag.ErrorCode = "upstream_unreachable"
		diag.Retryable = true
		diag.Hint = "주문 연결에 실패했습니다 · 잠시 후 다시 시도해 주세요."
	}
	return diag
}

func buildMutationPayload(status int, message, traceID string) fiber.Map {
	diag := classifyMutation(status, message)
	payload := fiber.Map{
		"status":     "error",
		"message":    message,
		"error_code": diag.ErrorCode,
		"retryable":  diag.Retryable,
		"trace_id":   traceID,
	}
	if diag.Hint != "" {
		payload["hint"] = diag.Hint
	}
	if diag.UpstreamStatus != "" {
		payload["upstream_status"] = diag.UpstreamStatus
	}
	return payload
}

func normalizeMutationPayloadBytes(body []byte, status int, traceID string) []byte {
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		return body
	}
	if rawDecision, present := payload["order_response"]; present {
		encoded, _ := json.Marshal(rawDecision)
		var decision orderguard.ResponseDecision
		if json.Unmarshal(encoded, &decision) != nil || !decision.Supported() {
			decision = orderguard.DecideOrderResponse(orderguard.ResponseInput{})
		}
		if decision.Outcome != orderguard.ResponseAccepted {
			for key, value := range decision.ErrorPayload() {
				payload[key] = value
			}
			payload["trace_id"] = traceID
			normalized, err := json.Marshal(payload)
			if err == nil {
				return normalized
			}
			return body
		}
	}
	if strings.TrimSpace(asString(payload["status"])) != "error" && status < http.StatusBadRequest {
		return body
	}

	message := strings.TrimSpace(firstNonEmpty(payload, "message", "detail", "error"))
	if message == "" {
		message = "unknown mutation error"
	}
	diag := classifyMutation(status, message)
	// All core preflight returns carry explicit proof that submit_* was not reached.
	if sent, ok := payload["sent"].(bool); ok && !sent {
		diag = mutationDiagnostic{ErrorCode: "invalid_request", Hint: "주문 조건을 확인해 주세요."}
		if strings.HasPrefix(message, "token ") || strings.HasPrefix(message, "appkey/appsecret") {
			diag = mutationDiagnostic{ErrorCode: "auth_failed", Hint: "증권사 인증을 확인해 주세요."}
		} else if message == "KIS environment not loaded" || message == "한국투자증권 연결 정보가 없습니다. 계좌 설정을 확인해 주세요." {
			diag = mutationDiagnostic{ErrorCode: "upstream_not_configured", Hint: "주문 연결을 사용할 수 없습니다."}
		}
	}
	// The core's structured broker proof is more specific than its localized
	// message. Do not erase a known rejection by reclassifying prose.
	if sent, ok := payload["sent"].(bool); ok && sent && payload["outcome"] == "rejected" && payload["error_code"] == "upstream_rejected" {
		diag = mutationDiagnostic{ErrorCode: "upstream_rejected", Hint: firstNonEmpty(payload, "hint")}
		if diag.Hint == "" {
			diag.Hint = "주문이 거절되었습니다."
		}
	}
	payload["status"] = "error"
	payload["message"] = message
	payload["error_code"] = diag.ErrorCode
	payload["retryable"] = diag.Retryable
	payload["trace_id"] = traceID
	if diag.Hint != "" {
		payload["hint"] = diag.Hint
	}
	if diag.UpstreamStatus != "" {
		payload["upstream_status"] = diag.UpstreamStatus
	}

	normalized, err := json.Marshal(payload)
	if err != nil {
		return body
	}
	return normalized
}

func mutationCallSucceeded(status int, body []byte) bool {
	if status >= http.StatusBadRequest {
		return false
	}
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		return true
	}
	if strings.EqualFold(asString(payload["status"]), "error") {
		return false
	}
	if success, ok := payload["success"].(bool); ok && !success {
		return false
	}
	return true
}

func mutationAuditRequestSnapshot(payload map[string]any) map[string]any {
	if payload == nil {
		return nil
	}
	snapshot := map[string]any{}
	copyIfPresent(snapshot, "stock_code", payload, "stock_code", "code", "PDNO")
	copyIfPresent(snapshot, "exchange", payload, "exchange", "OVRS_EXCG_CD")
	copyIfPresent(snapshot, "action", payload, "action", "side", "ord_dv", "order_dv")
	copyIfPresent(snapshot, "quantity", payload, "quantity", "qty", "ORD_QTY", "FT_ORD_QTY")
	copyIfPresent(snapshot, "price", payload, "price", "OVRS_ORD_UNPR", "FT_ORD_UNPR3")
	copyIfPresent(snapshot, "order_no", payload, "order_no", "ORGN_ODNO")
	copyIfPresent(snapshot, "reserved_order_no", payload, "OVRS_RSVN_ODNO")
	copyIfPresent(snapshot, "revise_cancel_code", payload, "rvse_cncl_dvsn_cd", "RVSE_CNCL_DVSN_CD")
	copyIfPresent(snapshot, "mode", payload, "mode")
	copyIfPresent(snapshot, "dry_run", payload, "dry_run")
	copyIfPresent(snapshot, "api_url", payload, "api_url")
	copyIfPresent(snapshot, "tr_id_real", payload, "tr_id_real")
	copyIfPresent(snapshot, "tr_id_paper", payload, "tr_id_paper")
	if len(snapshot) == 0 {
		return nil
	}
	return snapshot
}

func mutationAuditResponseSnapshot(status int, body []byte) map[string]any {
	snapshot := map[string]any{
		"http_status": status,
	}
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		if text := strings.TrimSpace(string(body)); text != "" {
			snapshot["raw"] = text
		}
		return snapshot
	}

	copyIfPresent(snapshot, "sent", payload, "sent")
	copyIfPresent(snapshot, "code", payload, "code")
	for _, provider := range []string{"kiwoom", "toss", "ls", "kis"} {
		if raw := asMap(payload[provider]); raw != nil {
			copyIfPresent(snapshot, "order_session", raw, "_order_session")
			if transport := asMap(raw["_ls_transport"]); transport != nil {
				copyIfPresent(snapshot, "order_session", transport, "session")
			}
		}
	}
	copyIfPresent(snapshot, "status", payload, "status")
	copyIfPresent(snapshot, "message", payload, "message")
	copyIfPresent(snapshot, "error_code", payload, "error_code")
	copyIfPresent(snapshot, "retryable", payload, "retryable")
	copyIfPresent(snapshot, "hint", payload, "hint")
	copyIfPresent(snapshot, "trace_id", payload, "trace_id")
	copyIfPresent(snapshot, "upstream_status", payload, "upstream_status")
	copyIfPresent(snapshot, "tr_id", payload, "tr_id")
	copyIfPresent(snapshot, "dry_run", payload, "dry_run")

	if data := asMap(payload["data"]); data != nil {
		copyIfPresent(snapshot, "order_id", data, "order_id", "ODNO", "odno")
		copyIfPresent(snapshot, "data_status", data, "status")
		copyIfPresent(snapshot, "org_no", data, "KRX_FWDG_ORD_ORGNO", "krx_fwdg_ord_orgno")
	}

	if kisRaw := asMap(payload["kis_raw"]); kisRaw != nil {
		copyIfPresent(snapshot, "kis_message", kisRaw, "msg1")
		copyIfPresent(snapshot, "kis_msg_code", kisRaw, "msg_cd")
		copyIfPresent(snapshot, "kis_rt_code", kisRaw, "rt_cd")
		if output := asMap(kisRaw["output"]); output != nil {
			copyIfPresent(snapshot, "order_id", output, "ODNO", "odno")
			copyIfPresent(snapshot, "org_no", output, "KRX_FWDG_ORD_ORGNO", "krx_fwdg_ord_orgno")
		}
	}

	if kis := asMap(payload["kis"]); kis != nil {
		copyIfPresent(snapshot, "kis_message", kis, "msg1")
		copyIfPresent(snapshot, "kis_msg_code", kis, "msg_cd")
		copyIfPresent(snapshot, "kis_rt_code", kis, "rt_cd")
		if output := asMap(kis["output"]); output != nil {
			copyIfPresent(snapshot, "order_id", output, "ODNO", "odno")
			copyIfPresent(snapshot, "org_no", output, "KRX_FWDG_ORD_ORGNO", "krx_fwdg_ord_orgno")
		}
	}

	return snapshot
}

func copyIfPresent(dst map[string]any, dstKey string, src map[string]any, srcKeys ...string) {
	if dst == nil || src == nil {
		return
	}
	for _, key := range srcKeys {
		if value, ok := src[key]; ok && hasMeaningfulMutationValue(value) {
			dst[dstKey] = value
			return
		}
	}
}

func hasMeaningfulMutationValue(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case string:
		return strings.TrimSpace(typed) != ""
	default:
		return true
	}
}
