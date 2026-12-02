package ls

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/internal/brokerauth"
)

type executeV2Request struct {
	ExecutionWindow *orderguard.ExecutionWindow `json:"execution_window,omitempty"`
	RequestID       string                      `json:"request_id"`
	Caller          string                      `json:"caller"`
	TR              string                      `json:"tr"`
	Lane            string                      `json:"lane"`
	LogicalWorkID   string                      `json:"logical_work_id"`
	Cursor          string                      `json:"cursor,omitempty"`
	Profile         string                      `json:"profile"`
	ContinuationKey string                      `json:"continuation_key,omitempty"`
	// 0 이면 조정기 기본(조회 3회). 1 이면 이 요청의 증권사 물리 시도를 1회로 제한한다.
	MaxPhysicalAttempts int            `json:"max_physical_attempts,omitempty"`
	Body                map[string]any `json:"body"`
}

type executeV2Response struct {
	Decision       *orderguard.ResponseDecision `json:"order_response,omitempty"`
	Session        *orderguard.ResponseTiming   `json:"session,omitempty"`
	Sent           *bool                        `json:"sent,omitempty"`
	Code           string                       `json:"code,omitempty"`
	RequestID      string                       `json:"request_id"`
	TR             string                       `json:"tr"`
	Status         int                          `json:"status"`
	Headers        map[string]string            `json:"headers"`
	Payload        json.RawMessage              `json:"payload"`
	Result         string                       `json:"result"`
	Retryable      bool                         `json:"retryable"`
	OutcomeUnknown bool                         `json:"outcome_unknown"`
	QueueWaitMS    int64                        `json:"queue_wait_ms"`
	BrokerWaitMS   int64                        `json:"broker_wait_ms"`
	Attempts       int                          `json:"attempts"`
	Error          string                       `json:"error"`
}

func (c *Client) sign(body []byte) (string, error) {
	if len(c.coordinatorSecret) < 32 {
		return "", fmt.Errorf("LS coordinator auth secret is unavailable")
	}
	mac := hmac.New(sha256.New, c.coordinatorSecret)
	_, _ = mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil)), nil
}

// maxPhysical 이 1 이면 조정기의 증권사 재시도와 이 클라이언트의 조정기 재전송을 모두 끈다(실패는 실패 그대로).
func (c *Client) executeV2(ctx context.Context, profile, tr, lane, cursor, continuationKey string, body map[string]any, maxPhysical int) (*executeV2Response, error) {
	if c.coordinatorURL == "" {
		return nil, fmt.Errorf("LS coordinator URL is required; standalone LS REST is disabled")
	}
	requestID := orderguard.SubmissionID(ctx)
	if requestID == "" {
		requestID = fmt.Sprintf("api-gateway-%d-%d", time.Now().UTC().UnixNano(), c.requestSequence.Add(1))
	}
	logicalWorkID := tr
	if cursor != "" {
		logicalWorkID += ":" + cursor
	}
	encoded, err := json.Marshal(executeV2Request{ExecutionWindow: orderguard.WindowFromContext(ctx), RequestID: requestID, Caller: "api-gateway", TR: tr, Lane: lane, LogicalWorkID: logicalWorkID, Cursor: cursor, Profile: normalizeProfile(profile), ContinuationKey: continuationKey, MaxPhysicalAttempts: maxPhysical, Body: body})
	if err != nil {
		return nil, fmt.Errorf("LS coordinator v2 encode: %w", err)
	}
	signature, err := c.sign(encoded)
	if err != nil {
		return nil, err
	}
	order := isLSOrderTR(tr)
	maxAttempts := 3
	if order || maxPhysical == 1 {
		maxAttempts = 1
	}
	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.coordinatorURL+"/v2/execute", bytes.NewReader(encoded))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-LS-Signature", signature)
		if order {
			orderguard.MarkSubmissionDispatched(ctx)
		}
		resp, err := c.coordinatorHTTP.Do(req)
		if err != nil {
			lastErr = err
			if order {
				return nil, &ResultIndeterminateError{TR: tr, Result: "coordinator_transport_error", Cause: err}
			}
			if attempt < maxAttempts {
				if waitErr := waitLSRetry(ctx, attempt); waitErr != nil {
					return nil, waitErr
				}
				continue
			}
			return nil, brokerauth.NewTransportError("LS coordinator v2 execute", err)
		}
		payload, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if readErr != nil {
			lastErr = fmt.Errorf("LS coordinator v2 response read: %w", readErr)
			if order {
				return nil, &ResultIndeterminateError{TR: tr, Result: "coordinator_response_read_error", UpstreamStatus: fmt.Sprintf("%d", resp.StatusCode), Cause: readErr}
			}
			if attempt < maxAttempts {
				if waitErr := waitLSRetry(ctx, attempt); waitErr != nil {
					return nil, waitErr
				}
				continue
			}
			return nil, lastErr
		}
		if resp.StatusCode >= 500 && attempt < maxAttempts && !order {
			lastErr = fmt.Errorf("LS coordinator HTTP %d", resp.StatusCode)
			if waitErr := waitLSRetry(ctx, attempt); waitErr != nil {
				return nil, waitErr
			}
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, brokerauth.NewHTTPError("LS coordinator v2 rejected", resp.StatusCode, payload)
		}
		var result executeV2Response
		if err := json.Unmarshal(payload, &result); err != nil {
			return nil, fmt.Errorf("LS coordinator v2 decode: %w", err)
		}
		if result.RequestID != requestID || !strings.EqualFold(strings.TrimSpace(result.TR), strings.TrimSpace(tr)) {
			return nil, fmt.Errorf("LS coordinator v2 response correlation mismatch")
		}
		if result.Result == "blocked" && !result.OutcomeUnknown && result.Sent != nil && !*result.Sent {
			return &result, &orderguard.Denial{Code: result.Code, Message: result.Error}
		}
		if order {
			if result.Decision == nil && !result.OutcomeUnknown {
				// Compatibility with an old coordinator that never produced
				// a common result; this is its first semantic classification.
				d := orderguard.ClassifyOrderResponse("ls", "", tr, result.Status, result.Payload, true)
				if result.Result == "broker_rejected" && result.Code != d.Code {
					d = d.Unproven()
				}
				result.Decision = &d
			}
			if result.Decision != nil && !result.Decision.Supported() {
				d := orderguard.DecideOrderResponse(orderguard.ResponseInput{})
				result.Decision = &d
			}
			if result.OutcomeUnknown || result.Decision == nil {
				var d *orderguard.ResponseDecision
				if result.Decision != nil {
					unknown := result.Decision.Unproven()
					d = &unknown
				}
				return &result, &ResultIndeterminateError{TR: tr, Result: result.Result, Decision: d}
			}
			if result.Decision.Outcome == orderguard.ResponseRejected {
				return &result, &BrokerRejectionError{TR: tr, Code: result.Decision.Code, Message: "증권사가 주문을 거절했습니다", Decision: result.Decision}
			}
			if result.Decision.Outcome != orderguard.ResponseAccepted {
				return &result, &ResultIndeterminateError{TR: tr, Result: result.Result, Decision: result.Decision}
			}
		}
		if len(result.Payload) == 0 && !result.OutcomeUnknown {
			return nil, fmt.Errorf("LS coordinator v2 response payload is missing")
		}
		if result.OutcomeUnknown {
			return &result, &ResultIndeterminateError{TR: tr, Result: result.Result, UpstreamStatus: fmt.Sprintf("%d", result.Status)}
		}
		return &result, nil
	}
	return nil, fmt.Errorf("LS coordinator v2 retries exhausted: %w", lastErr)
}

func laneForTR(tr string) string {
	upper := strings.ToUpper(strings.TrimSpace(tr))
	if strings.HasPrefix(upper, "CSPAT") || strings.HasPrefix(upper, "COSAT") || strings.HasPrefix(upper, "CSPAQ") || strings.HasPrefix(upper, "COSAQ") || strings.HasPrefix(upper, "COSOQ") || upper == "T0424" || upper == "T0425" {
		return "execution/account-critical"
	}
	return "interactive-market-data"
}
