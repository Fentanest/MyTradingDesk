package handlers

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"net/http"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
)

const (
	mutationTraceIDHeader   = "X-Trace-Id"
	mutationTraceIDLocalKey = "mutation-trace-id"
)

// This type is constructed only at a known pre-dispatch boundary. The code is
// supplied by that boundary's state, never inferred from a broker sentence.
type mutationPreflightFailure struct {
	status              int
	code, message, hint string
}

func (e *mutationPreflightFailure) Error() string { return e.message }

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

// Unstructured core/RPC errors have no phase or broker-rejection proof.
func buildMutationPayload(_ int, _ string, traceID string) fiber.Map {
	decision := orderguard.DecideOrderResponse(orderguard.ResponseInput{Available: true, Complete: false})
	payload := fiber.Map(decision.ErrorPayload())
	payload["trace_id"] = traceID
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
	// Explicit pre-send proof and an older structured rejection envelope are
	// trusted internal contracts. HTTP status and human prose are not evidence.
	var normalizedPayload fiber.Map
	if sent, ok := payload["sent"].(bool); ok && !sent {
		normalizedPayload = fiber.Map{"status": "error", "message": message, "error_code": firstNonEmpty(payload, "error_code"), "retryable": false}
		if normalizedPayload["error_code"] == "" {
			normalizedPayload["error_code"] = "invalid_request"
		}
	} else if sent, ok := payload["sent"].(bool); ok && sent && payload["outcome"] == "rejected" && payload["error_code"] == "upstream_rejected" {
		decision := orderguard.DecideOrderResponse(orderguard.ResponseInput{Available: true, Complete: true, RejectionConfirmed: true, Code: asString(payload["broker_code"])})
		normalizedPayload = fiber.Map(decision.ErrorPayload())
	} else {
		normalizedPayload = buildMutationPayload(status, message, traceID)
	}
	for key, value := range normalizedPayload {
		payload[key] = value
	}
	payload["trace_id"] = traceID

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
