package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	lsbroker "github.com/koreainvestment/open-trading-api/api-gateway-go/ls"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
)

// buySellLabel returns the Korean order-type label used by optimistic-pending.
func buySellLabel(action string) string {
	if strings.EqualFold(action, "BUY") {
		return "매수"
	}
	return "매도"
}

// nowHHMMSS returns the current time as HHMMSS (optimistic-pending order_time).
// 낙관적 미체결 주문의 order_time. **국장·미장 공용이고 둘 다 KST 가 맞다.**
//
// 미장도 KST 인 근거: LS 해외 주문이력(`COSAQ00102`)의 `ord_tmd` 가 **한국 시각**이다
// (실측 — `kst.go::usTradeDate` 주석). 즉 체결 통보가 오면 교체될 값과 축이 같다.
// 같은 TR 에서 **일자는 ET, 시각은 KST** 로 축이 섞여 있으니 헷갈리지 말 것.
func nowHHMMSS() string { return time.Now().In(kstZone).Format("150405") }

// AccountBroker is the unified interface for every broker that uses a securities
// account: order placement/cancel and account/balance/holdings queries. Market
// data (quotes, orderbook, candles) is intentionally NOT here — that is served
// by the LS feed container, not per-broker account adapters.
//
// Adding a new broker = implement this interface + register it in brokerFor.
//
// Read methods (Pending/History/OrderAccount/AccountInfo/Balance/Holdings/Buyable)
// write their own response to the fiber context and return error, matching the
// existing per-broker handlers. Write methods (PlaceOrder/CancelOrder) return a
// brokerExecResult so the shared finishOrderExecute/finishOrderCancel can run the
// common audit + optimistic-pending + cache-clear + response logic once.
type AccountBroker interface {
	ProductBroker
	Name() string
	Capabilities() BrokerCapabilities

	// orders (/api/domestic-stock/order/*)
	PlaceOrder(c *fiber.Ctx, d *Deps, profile string, req brokerOrderExecuteRequest) (brokerExecResult, error)
	CancelOrder(c *fiber.Ctx, d *Deps, profile string, req brokerOrderCancelRequest) (brokerExecResult, error)
	Pending(c *fiber.Ctx, d *Deps, profile string) error
	History(c *fiber.Ctx, d *Deps, profile string) error
	OrderAccount(c *fiber.Ctx, d *Deps, profile string) error

	// account (/api/domestic-stock/account/*)
	AccountInfo(c *fiber.Ctx, d *Deps, profile string) error
	Balance(c *fiber.Ctx, d *Deps, profile string) error
	Holdings(c *fiber.Ctx, d *Deps, profile string) error
	Buyable(c *fiber.Ctx, d *Deps, profile, code string, requestPrice int) error
}

// BrokerCapabilities declares what a broker's account API supports, so callers
// can gate features instead of hardcoding per-broker special cases.
type BrokerRoutingMode string

const (
	RoutingSOR      BrokerRoutingMode = "sor_supported"
	RoutingExplicit BrokerRoutingMode = "explicit_exchange"
	RoutingAccount  BrokerRoutingMode = "account_level"
)

type BrokerCapabilities struct {
	Products             map[BrokerProduct]ProductCapabilities `json:"products"`
	RequiresAccountAuth  bool                                  `json:"requires_account_auth"`
	OverseasReference    bool                                  `json:"overseas_reference"`
	OverseasSessionField bool                                  `json:"overseas_session_field"`
	OrderNotice          string                                `json:"order_notice,omitempty"`
	// N6 single routing authority; SessionRouting cannot distinguish LS and Kiwoom.
	RoutingMode BrokerRoutingMode `json:"routing_mode"`
	// FillKind is the canonical watch-bot fill delivery contract. native means
	// broker push plus REST gap reconciliation, reconciled means REST history is
	// authoritative, and none means fill-trigger jobs must fail closed.
	FillKind string
	// BrokerResidentStop: broker-side resting stop order (B2). KIS via CNDT_PRIC,
	// 키움 via trde_tp=28 + cond_uv. LS/토스 = false (오픈API 미노출 → D2 소프트스톱).
	BrokerResidentStop bool
	// SessionRouting: the adapter maps time-of-day to exchange/order-type itself
	// (키움 resolveKiwoomRouting / LS resolveLsRouting). 토스 server-side = false.
	SessionRouting bool
	// Overseas: the broker has an implemented overseas-stock account/order
	// adapter. Every /api/overseas-stock/{order,account} non-KIS request is
	// rejected unless this capability is true; it is not a presentation flag.
	Overseas bool
	// OverseasReservation: the broker exposes the KIS-compatible overseas
	// reservation create/cancel routes. This is deliberately separate from
	// Overseas (the broad adapter gate) and the per-session market policy.
	OverseasReservation bool
}

// brokerExecResult carries a write-op result back to the shared finisher.
// 키움/LS/토스 set Body only (JSON 200). KIS sets Raw+StatusCode+ContentType for
// byte-identical passthrough of the core-engine response, plus Body (parsed) and
// OrgNo for optimistic-pending and audit.
type brokerExecResult struct {
	Body        fiber.Map
	Raw         []byte
	StatusCode  int
	ContentType string
	OrgNo       string
}

// brokerBodyResult adapts the JSON-only broker implementations to the common
// finisher. Track 4 invariant: errors remain unchanged and successful bodies
// remain the exact fiber.Map returned by each adapter.
func brokerBodyResult(body fiber.Map, err error) (brokerExecResult, error) {
	if err != nil {
		return brokerExecResult{}, err
	}
	return brokerExecResult{Body: body}, nil
}

// brokerMutationError marks an error that should be rendered with mutateErrJSON
// (structured mutation payload, used by the KIS core-engine path) instead of the
// plain errJSON(BadGateway) used by the adapter paths.
type brokerMutationError struct{ err error }

func (e brokerMutationError) Error() string { return e.err.Error() }
func (e brokerMutationError) Unwrap() error { return e.err }

func asMutationError(err error) error { return brokerMutationError{err: err} }

// errBrokerStopUnsupported is returned when a broker-resident stop (B2) is
// requested for a broker whose API does not support it (LS/토스 — D2 소프트스톱 사용).
func errBrokerStopUnsupported(broker string) error {
	return fiber.NewError(400, fmt.Sprintf("%s 스톱 주문 미지원", executionProviderDisplay(broker)))
}

// All adapter write errors retain the phase/rejection evidence. Unknown results
// remain locked; account/read handlers continue using their ordinary envelopes.
func formatBrokerErr(c *fiber.Ctx, err error) error {
	if response, ok := maybeCommonOrderResponseJSON(c, err); ok {
		return response
	}
	if response, ok := maybeLSResultIndeterminateJSON(c, err); ok {
		return response
	}
	var me brokerMutationError
	if errors.As(err, &me) {
		return mutateErrJSON(c, me.err)
	}
	status, payload := brokerOrderFailure(err)
	payload["trace_id"] = ensureMutationTraceID(c)
	return c.Status(status).JSON(payload)
}

// Match only strings emitted at the client boundary, never arbitrary broker
// body text. LS has nonzero success codes: only a documented rejection is
// admitted here (official CSPAT00701 resExample, broker-apis field spec).
var brokerRejectionPattern = regexp.MustCompile(`(?s)^(?:ls api error: (03181)|kiwoom api error: return_code=(-?[0-9]+)|toss api error: ([a-z][a-z0-9-]*)) (.*)$`)
var brokerHTTPFailurePattern = regexp.MustCompile(`(?s)^(?:ls|kiwoom|toss) request failed: status=([0-9]{3}) (?:body|result)=(.*)$`)

func brokerOrderFailure(err error) (int, fiber.Map) {
	var responseErr *orderguard.ResponseError
	if errors.As(err, &responseErr) {
		status := fiber.StatusBadGateway
		if responseErr.Decision.Outcome == orderguard.ResponseRejected {
			status = fiber.StatusUnprocessableEntity
		}
		return status, fiber.Map(responseErr.Decision.ErrorPayload())
	}
	message := err.Error()
	status := brokerErrorStatus(err)
	brokerCode := ""
	code, hint := "result_indeterminate", "주문 결과를 확인하지 못했습니다 · 주문 내역을 확인해 주세요."
	var rejected *lsbroker.BrokerRejectionError
	if errors.As(err, &rejected) {
		hint := "증권사가 주문을 거절했습니다"
		if rejected.Code == "IGW00201" {
			hint = "증권사가 거절함(호출 한도)"
		}
		return 422, fiber.Map{"status": "error", "message": rejected.Message, "error_code": "upstream_rejected", "broker_code": rejected.Code, "sent": true, "outcome": "rejected", "retryable": false, "hint": hint}
	}
	var denial *orderguard.Denial
	if errors.As(err, &denial) {
		return 422, fiber.Map{"status": "error", "message": denial.Message, "code": denial.Code, "error_code": "invalid_request", "sent": false, "blocked": true, "retryable": false, "hint": "주문이 전송되지 않았습니다."}
	} else if status >= 400 && status < 500 && status != 408 {
		code, hint = "invalid_request", "주문 조건을 확인해 주세요."
	} else if match := brokerRejectionPattern.FindStringSubmatch(message); match != nil && match[2] != "0" {
		status, code, message = 422, "upstream_rejected", strings.TrimSpace(match[4])
		brokerCode = match[2]
		hint = "주문이 거절되었습니다."
		if brokerCode == "8005" {
			hint = "증권사가 거절함(토큰 무효)"
		} else if brokerCode == "1700" || brokerCode == "1701" || brokerCode == "1702" {
			hint = "증권사가 거절함(호출 한도)"
		}
	} else if match := brokerHTTPFailurePattern.FindStringSubmatch(message); match != nil {
		upstream, _ := strconv.Atoi(match[1])
		if upstream >= 400 && upstream < 500 && upstream != 408 {
			status, code, hint = upstream, "upstream_rejected", "주문이 거절되었습니다."
			// Keep diagnostics in the original error/audit; expose broker reason only.
			var body map[string]any
			if json.Unmarshal([]byte(match[2]), &body) == nil {
				if detail := asMap(body["error"]); detail != nil {
					body = detail
				}
				if reason := firstNonEmpty(body, "message", "return_msg", "rsp_msg"); reason != "" {
					message = reason
				}
			}
		}
	} else {
		// These prefixes are emitted before the order HTTP request, including
		// OAuth failures (a token request is not an order transmission).
		for _, prefix := range []string{"kiwoom token ", "toss token ", "kiwoom request encode failed:", "LS coordinator v2 encode:", "LS coordinator auth secret is unavailable", "LS coordinator URL is required", "config not loaded"} {
			if strings.HasPrefix(message, prefix) {
				status, code, hint = 400, "invalid_request", "증권사 연결 설정을 확인해 주세요."
				break
			}
		}
	}
	payload := fiber.Map{"status": "error", "message": message, "error_code": code, "retryable": false, "hint": hint}
	if brokerCode != "" {
		payload["broker_code"] = brokerCode
	}
	if code == "upstream_rejected" {
		payload["sent"] = true
		payload["outcome"] = "rejected"
	}
	return status, payload
}

// Used only at sites known to precede the broker mutation call.
func brokerPreflightError(err error) error {
	if err == nil {
		return nil
	}
	return fiber.NewError(400, err.Error())
}

func brokerErrorStatus(err error) int {
	var fe *fiber.Error
	if errors.As(err, &fe) {
		return fe.Code
	}
	return fiber.StatusBadGateway
}

// brokerRegistry maps an explicit execution provider to its AccountBroker.
// Missing/unknown values return a fail-closed broker; they must never select KIS.
func brokerFor(provider string) AccountBroker {
	switch provider {
	case "kis":
		return kisBroker{}
	case "kiwoom":
		return kiwoomBroker{}
	case "ls":
		return lsBroker{}
	case "toss":
		return tossBroker{}
	default:
		return unavailableBroker{provider: provider}
	}
}

type unavailableBroker struct{ provider string }

func (b unavailableBroker) Name() string { return "unavailable" }
func (b unavailableBroker) Capabilities() BrokerCapabilities {
	return BrokerCapabilities{FillKind: "none"}
}
func (b unavailableBroker) err() error {
	return fmt.Errorf("execution provider %q is missing or unsupported", b.provider)
}
func (b unavailableBroker) PlaceOrder(*fiber.Ctx, *Deps, string, brokerOrderExecuteRequest) (brokerExecResult, error) {
	return brokerExecResult{}, b.err()
}
func (b unavailableBroker) CancelOrder(*fiber.Ctx, *Deps, string, brokerOrderCancelRequest) (brokerExecResult, error) {
	return brokerExecResult{}, b.err()
}
func (b unavailableBroker) Pending(*fiber.Ctx, *Deps, string) error              { return b.err() }
func (b unavailableBroker) History(*fiber.Ctx, *Deps, string) error              { return b.err() }
func (b unavailableBroker) OrderAccount(*fiber.Ctx, *Deps, string) error         { return b.err() }
func (b unavailableBroker) AccountInfo(*fiber.Ctx, *Deps, string) error          { return b.err() }
func (b unavailableBroker) Balance(*fiber.Ctx, *Deps, string) error              { return b.err() }
func (b unavailableBroker) Holdings(*fiber.Ctx, *Deps, string) error             { return b.err() }
func (b unavailableBroker) Buyable(*fiber.Ctx, *Deps, string, string, int) error { return b.err() }

// finishOrderExecute runs the shared post-PlaceOrder logic (audit + optimistic
// pending + cache clear + response) for every broker. Behavior is preserved from
// the previous per-provider branches in orders.go.
func finishOrderExecute(
	c *fiber.Ctx,
	d *Deps,
	traceID, requestMode, scopeMode string,
	requestSnapshot map[string]any,
	req brokerOrderExecuteRequest,
	res brokerExecResult,
	err error,
) error {
	if err != nil {
		recordWriteAudit(d, writeAuditEvent{
			TraceID: traceID, Category: "order", Operation: "execute",
			UserID: user(c), Mode: requestMode, Route: c.Path(),
			Outcome: "error", StatusCode: brokerErrorStatus(err),
			Message: err.Error(), Request: requestSnapshot,
		})
		return formatBrokerErr(c, err)
	}

	statusCode := res.StatusCode
	if statusCode == 0 {
		statusCode = fiber.StatusOK
	}
	// Audit outcome: KIS (Raw) derives from mutationCallSucceeded; adapters always
	// audited success when no transport error (blocked orders included), preserved.
	outcome := "success"
	var respSnapshot map[string]any
	if res.Raw != nil {
		if !mutationCallSucceeded(statusCode, res.Raw) {
			outcome = "error"
		}
		respSnapshot = mutationAuditResponseSnapshot(statusCode, res.Raw)
	} else {
		respSnapshot = mutationAuditResponseSnapshot(fiber.StatusOK, mustJSON(res.Body))
	}

	// Optimistic pending: both old paths gated on body status=="success" + order_id.
	if asString(res.Body["status"]) == "success" {
		if orderID := asString(asMap(res.Body["data"])["order_id"]); orderID != "" {
			pending := fiber.Map{
				"order_no":     orderID,
				"stock_code":   req.StockCode,
				"stock_name":   req.StockName,
				"order_type":   buySellLabel(req.Action),
				"order_qty":    req.Quantity,
				"order_price":  req.Price,
				"filled_qty":   0,
				"unfilled_qty": req.Quantity,
				"order_time":   nowHHMMSS(),
			}
			if res.OrgNo != "" {
				pending["org_no"] = res.OrgNo
			}
			if req.Resolution != nil {
				pending["order_price"] = req.Resolution.NormalizedPrice
				pending["resolved_order_type_label"] = req.Resolution.ResolvedOrderTypeLabel
				pending["hogagb"] = req.Resolution.ResolvedOrderTypeCode
			}
			pending["requested_venue"] = req.Venue
			for _, key := range []string{"echoed_mbr_no", "accepted_venue", "order_venue", "executed_venue"} {
				if value := asMap(res.Body["data"])[key]; value != nil {
					pending[key] = value
				}
			}
			rememberOptimisticPending(user(c), scopeMode, pending)
			clearMarketCacheForUser(user(c), "order-pending", "order-account", "buyable")
		}
	}
	recordWriteAudit(d, writeAuditEvent{
		TraceID: traceID, Category: "order", Operation: "execute",
		UserID: user(c), Mode: requestMode, Route: c.Path(),
		Outcome: outcome, StatusCode: statusCode,
		Request: requestSnapshot, Response: respSnapshot,
	})

	if res.Raw != nil {
		if res.ContentType != "" {
			c.Set(fiber.HeaderContentType, res.ContentType)
		}
		if statusCode >= fiber.StatusBadRequest {
			preserveBrokerError(c)
		}
		return c.Status(statusCode).Send(res.Raw)
	}
	return c.JSON(res.Body)
}

// finishOrderCancel runs the shared post-CancelOrder logic for every broker.
func finishOrderCancel(
	c *fiber.Ctx,
	d *Deps,
	traceID, requestMode, scopeMode, orderNo string,
	requestSnapshot map[string]any,
	res brokerExecResult,
	err error,
) error {
	if err != nil {
		recordWriteAudit(d, writeAuditEvent{
			TraceID: traceID, Category: "order", Operation: "cancel",
			UserID: user(c), Mode: requestMode, Route: c.Path(),
			Outcome: "error", StatusCode: brokerErrorStatus(err),
			Message: err.Error(), Request: requestSnapshot,
		})
		return formatBrokerErr(c, err)
	}

	statusCode := res.StatusCode
	if statusCode == 0 {
		statusCode = fiber.StatusOK
	}
	var respSnapshot map[string]any
	outcome := "success"
	if res.Raw != nil {
		if !mutationCallSucceeded(statusCode, res.Raw) {
			outcome = "error"
		}
		respSnapshot = mutationAuditResponseSnapshot(statusCode, res.Raw)
	} else {
		respSnapshot = mutationAuditResponseSnapshot(fiber.StatusOK, mustJSON(res.Body))
	}

	discardOptimisticPending(user(c), scopeMode, orderNo)
	clearMarketCacheForUser(user(c), "order-pending", "order-account", "buyable")

	recordWriteAudit(d, writeAuditEvent{
		TraceID: traceID, Category: "order", Operation: "cancel",
		UserID: user(c), Mode: requestMode, Route: c.Path(),
		Outcome: outcome, StatusCode: statusCode,
		Request: requestSnapshot, Response: respSnapshot,
	})

	if res.Raw != nil {
		if res.ContentType != "" {
			c.Set(fiber.HeaderContentType, res.ContentType)
		}
		if statusCode >= fiber.StatusBadRequest {
			preserveBrokerError(c)
		}
		return c.Status(statusCode).Send(res.Raw)
	}
	return c.JSON(res.Body)
}
