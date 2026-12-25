package handlers

import (
	"encoding/json"
	"errors"
	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"time"

	"github.com/gofiber/fiber/v2"
)

const (
	pendingOrdersCacheTTL      = 8 * time.Second
	pendingOrdersCacheStaleTTL = 90 * time.Second
	orderHistoryCacheTTL       = 8 * time.Second
	orderHistoryCacheStaleTTL  = 90 * time.Second
	orderAccountCacheTTL       = 10 * time.Second
	orderAccountCacheStaleTTL  = 2 * time.Minute
)

// RegisterOrders wires /api/domestic-stock/order/* endpoints.
// All providers are dispatched through the unified AccountBroker interface
// (brokerFor); KIS forwards to the Rust core-engine, 키움·LS·토스 to their adapters.
func RegisterOrders(g fiber.Router, d *Deps) {
	RegisterOrderAuthority(g, d)
	g.Use("/order-resv", domesticReservationGuard(d))
	g.Use("/order-resv-rvsecncl", domesticReservationGuard(d))
	execute := func(c *fiber.Ctx) error { return handleDomesticOrderExecute(c, d) }
	g.Post("/execute", execute)
	// Automated callers submit one immutable order snapshot. The gateway owns
	// preview + revision revalidation; manual /execute still requires revision.
	g.Post("/execute-prepared", func(c *fiber.Ctx) error {
		if _, ok := c.Locals(orderInputKey{}).(trustedInputBounds); !ok {
			return inputUnknown(c, 422, "order_input_unavailable")
		}
		c.Locals("prepare_execution", true)
		return execute(c)
	})

	g.Post("/cancel", func(c *fiber.Ctx) error { return handleDomesticOrderCancel(c, d) })

	// 미체결 주문 조회
	g.Get("/pending", func(c *fiber.Ctx) error {
		return brokerFor(executionProvider(c, d)).Pending(c, d, executionProfile(c, d))
	})

	// 당일 주문/체결 이력 조회 — live 워치봇 정산과 운영 진단에서 사용한다.
	g.Get("/history", func(c *fiber.Ctx) error {
		return brokerFor(executionProvider(c, d)).History(c, d, executionProfile(c, d))
	})

	// 통합 계좌 정보 조회 (예수금 + 보유종목)
	g.Get("/account", func(c *fiber.Ctx) error {
		return brokerFor(executionProvider(c, d)).OrderAccount(c, d, executionProfile(c, d))
	})

	g.Post("/account/clear-cache", func(c *fiber.Ctx) error {
		clearMarketCacheForUser(user(c), "order-pending", "order-history", "order-account", "buyable")
		return c.JSON(fiber.Map{
			"status":  "success",
			"message": "다시 조회합니다",
		})
	})

	RegisterDomesticStockOrderGenerated(g, d)
}

func normalizeOrderHistoryDate(raw string, fallback string) string {
	if len(raw) == 8 {
		for _, ch := range raw {
			if ch < '0' || ch > '9' {
				return fallback
			}
		}
		return raw
	}
	return fallback
}

// handleDomesticOrderExecute is the KR execute handler body, shared by
// /api/domestic-stock/order/execute and the unified /api/orders/execute.
func handleDomesticOrderExecute(c *fiber.Ctx, d *Deps) error {
	if rejectDisabledLiveOrder(c, liveOrderDryRun(c, false)) {
		return nil
	}
	if err := orderguard.StrictJSON(c.Body()); err != nil {
		return n18Error(c, err)
	}
	if err := n18Check(d, orderguard.New); err != nil {
		return n18Error(c, err)
	}
	traceID := ensureMutationTraceID(c)
	var req struct {
		StockCode          string `json:"stock_code"`
		StockName          string `json:"stock_name"`
		Action             string `json:"action"`
		OrderType          string `json:"order_type"`
		Price              int    `json:"price"`
		Quantity           int    `json:"quantity"`
		SignalReason       string `json:"signal_reason"`
		DryRun             bool   `json:"dry_run"`
		StopPrice          int    `json:"stop_price"`
		UseBrokerStop      bool   `json:"use_broker_stop"`
		Venue              string `json:"venue"`
		CapabilityRevision string `json:"capability_revision"`
		Intent             string `json:"intent"`
	}
	if err := c.BodyParser(&req); err != nil {
		return errJSON(c, fiber.StatusBadRequest, "invalid json body")
	}
	provider := executionProvider(c, d)
	if err := rejectUnsupportedDomesticOrderProduct(d, req.StockCode); err != nil {
		return mutateErrJSON(c, err)
	}
	if !validDomesticOrderCode(provider, req.StockCode) {
		return errJSON(c, fiber.StatusBadRequest, "invalid_order_snapshot")
	}
	if err := rejectGTPStopConflict(req.Intent, req.StopPrice, req.UseBrokerStop); err != nil {
		return gtpStopConflictJSON(c)
	}
	profile := executionProfile(c, d)
	if d.OrderAuthority != nil {
		capability := d.OrderAuthority.Capability(provider, profile, "kr", req.StockCode, req.Action, req.Intent)
		if err := rejectDomesticAftermarketETP(capability, d.DataRoot, req.StockCode); err != nil {
			return mutateErrJSON(c, err)
		}
	}
	requestMode := executionTradeMode(c, d)
	scopeMode := executionScopeMode(requestMode, provider, profile)
	requestPayload := map[string]any{
		"stock_code":         req.StockCode,
		"action":             req.Action,
		"quantity":           req.Quantity,
		"price":              req.Price,
		"mode":               requestMode,
		"execution_provider": provider,
		"execution_profile":  profile,
	}
	if req.Venue != "" {
		requestPayload["venue"] = req.Venue
	}
	if req.DryRun {
		requestPayload["dry_run"] = true
	}
	requestSnapshot := mutationAuditRequestSnapshot(requestPayload)
	orderReq := brokerOrderExecuteRequest{StockCode: req.StockCode, StockName: req.StockName, Action: req.Action, OrderType: req.OrderType, Intent: req.Intent, Price: req.Price, Quantity: req.Quantity, Venue: req.Venue, StopPrice: req.StopPrice, IsBrokerStop: req.StopPrice > 0 || req.UseBrokerStop}
	resolution, prepareErr := d.OrderAuthority.Prepare(c, d, OrderResolutionRequest{Operation: "new", Market: "kr", StockCode: req.StockCode, Action: req.Action, Intent: req.Intent, Quantity: req.Quantity, Price: float64(req.Price), OrderType: req.OrderType, RequestedVenue: req.Venue}, req.CapabilityRevision, req.UseBrokerStop || req.StopPrice > 0, req.Venue != "", c.Locals("prepare_execution") == true)
	if prepareErr != nil {
		return finishOrderExecute(c, d, traceID, requestMode, scopeMode, requestSnapshot, orderReq, brokerExecResult{}, prepareErr)
	}
	orderReq.Resolution = resolution

	if !req.DryRun {
		if err := requireLiveOrderConfirmation(c); err != nil {
			return err
		}
	}
	if req.DryRun {
		statusCode, respBody, contentType, err := buildMutationDryRunResponse(
			c,
			d,
			requestSnapshot,
			"domestic order execute",
		)
		if err != nil {
			errorStatus := fiber.StatusBadGateway
			var fiberErr *fiber.Error
			if errors.As(err, &fiberErr) {
				errorStatus = fiberErr.Code
			}
			recordWriteAudit(d, writeAuditEvent{
				TraceID:    traceID,
				Category:   "order",
				Operation:  "execute",
				UserID:     user(c),
				Mode:       requestMode,
				Route:      c.Path(),
				Outcome:    "error",
				StatusCode: errorStatus,
				Message:    err.Error(),
				Request:    requestSnapshot,
			})
			return mutateErrJSON(c, err)
		}
		recordWriteAudit(d, writeAuditEvent{
			TraceID:    traceID,
			Category:   "order",
			Operation:  "execute",
			UserID:     user(c),
			Mode:       requestMode,
			Route:      c.Path(),
			Outcome:    "success",
			StatusCode: statusCode,
			Request:    requestSnapshot,
			Response:   mutationAuditResponseSnapshot(statusCode, respBody),
		})
		if contentType != "" {
			c.Set(fiber.HeaderContentType, contentType)
		}
		if statusCode >= fiber.StatusBadRequest {
			c.Locals(preserveBrokerErrorLocal, true)
		}
		return c.Status(statusCode).Send(respBody)
	}
	// 통일 브로커 디스패치 — 공통 감사·낙관적 미체결·캐시는 finishOrderExecute 한 곳에서.
	// B2: stop_price>0(또는 use_broker_stop)이면 브로커 잔류 스톱으로 발주(KIS CNDT_PRIC /
	// 키움 trde_tp=28+cond_uv). LS·토스는 미지원이라 해당 어댑터가 명확한 에러 반환.

	opID, regErr := d.preRegisterReconcile(c, reconcileOperationNew, provider, profile, "kr", req.StockCode, req.Action, req.Quantity, req.Price, "", traceID, req.StopPrice > 0 || req.UseBrokerStop)
	if regErr != nil {
		recordWriteAudit(d, writeAuditEvent{
			TraceID: traceID, Category: "order", Operation: "execute",
			UserID: user(c), Mode: requestMode, Route: c.Path(),
			Outcome: "error", StatusCode: fiber.StatusServiceUnavailable,
			Message: regErr.Error(), Request: requestSnapshot,
		})
		return reconcileBlockedResponse(c, regErr)
	}
	c.Locals(reconcileOpKey{}, opID)
	res, err := brokerFor(provider).PlaceOrder(c, d, profile, orderReq)
	return finishOrderExecute(c, d, traceID, requestMode, scopeMode, requestSnapshot, orderReq, res, err)
}

// handleDomesticOrderCancel is the KR cancel/revise handler body, shared by
// /api/domestic-stock/order/cancel and the unified /api/orders/{cancel,modify}.
func handleDomesticOrderCancel(c *fiber.Ctx, d *Deps) error {
	if rejectDisabledLiveOrder(c, liveOrderDryRun(c, false)) {
		return nil
	}
	if err := orderguard.StrictJSON(c.Body()); err != nil {
		return n18Error(c, err)
	}
	traceID := ensureMutationTraceID(c)
	var rawRequest map[string]any
	if len(c.Body()) > 0 {
		if err := json.Unmarshal(c.Body(), &rawRequest); err != nil {
			return errJSON(c, fiber.StatusBadRequest, "invalid json body")
		}
	}
	if rawRequest == nil {
		rawRequest = map[string]any{}
	}
	operation, opErr := n18CancelOperation(rawRequest)
	if opErr != nil {
		return n18Error(c, opErr)
	}
	if err := n18Check(d, operation); err != nil {
		return n18Error(c, err)
	}
	var req struct {
		OrderNo string `json:"order_no"`
		DryRun  bool   `json:"dry_run"`
	}
	if err := c.BodyParser(&req); err != nil {
		return errJSON(c, fiber.StatusBadRequest, "invalid json body")
	}
	provider := executionProvider(c, d)
	profile := executionProfile(c, d)
	requestMode := executionTradeMode(c, d)
	scopeMode := executionScopeMode(requestMode, provider, profile)
	rawRequest["mode"] = requestMode
	rawRequest["execution_provider"] = provider
	rawRequest["execution_profile"] = profile
	requestSnapshot := mutationAuditRequestSnapshot(rawRequest)
	cancelReq := brokerOrderCancelRequest{OrderNo: req.OrderNo, StockCode: asString(rawRequest["stock_code"]), Qty: int(kiwoomLooseInt(rawRequest["qty"])), Price: int(kiwoomLooseInt(rawRequest["price"])), IsModify: asString(rawRequest["rvse_cncl_dvsn_cd"]) == "01"}
	if cancelReq.IsModify && cancelReq.StockCode != "" {
		if err := rejectUnsupportedDomesticOrderProduct(d, cancelReq.StockCode); err != nil {
			return mutateErrJSON(c, err)
		}
	}
	if cancelReq.StockCode != "" && !validDomesticOrderCode(provider, cancelReq.StockCode) {
		return errJSON(c, fiber.StatusBadRequest, "invalid_order_snapshot")
	}
	if cancelReq.IsModify {
		resolution, err := d.OrderAuthority.Prepare(c, d, OrderResolutionRequest{Operation: "modify", Market: "kr", StockCode: cancelReq.StockCode, Action: asString(rawRequest["action"]), Intent: asString(rawRequest["intent"]), Quantity: cancelReq.Qty, Price: float64(cancelReq.Price), OrderType: asString(rawRequest["order_type"]), OrderNo: req.OrderNo, OrgNo: asString(rawRequest["org_no"])}, asString(rawRequest["capability_revision"]), false, hasOrderVenue(rawRequest), false)
		if err != nil {
			return finishOrderCancel(c, d, traceID, requestMode, scopeMode, req.OrderNo, requestSnapshot, brokerExecResult{}, err)
		}
		cancelReq.Resolution = resolution
	}

	if !req.DryRun {
		if err := requireLiveOrderConfirmation(c); err != nil {
			return err
		}
	}
	if req.DryRun {
		statusCode, respBody, contentType, err := buildMutationDryRunResponse(
			c,
			d,
			requestSnapshot,
			"domestic order cancel/revise",
		)
		if err != nil {
			errorStatus := fiber.StatusBadGateway
			var fiberErr *fiber.Error
			if errors.As(err, &fiberErr) {
				errorStatus = fiberErr.Code
			}
			recordWriteAudit(d, writeAuditEvent{
				TraceID:    traceID,
				Category:   "order",
				Operation:  "cancel",
				UserID:     user(c),
				Mode:       requestMode,
				Route:      c.Path(),
				Outcome:    "error",
				StatusCode: errorStatus,
				Message:    err.Error(),
				Request:    requestSnapshot,
			})
			return mutateErrJSON(c, err)
		}
		recordWriteAudit(d, writeAuditEvent{
			TraceID:    traceID,
			Category:   "order",
			Operation:  "cancel",
			UserID:     user(c),
			Mode:       requestMode,
			Route:      c.Path(),
			Outcome:    "success",
			StatusCode: statusCode,
			Request:    requestSnapshot,
			Response:   mutationAuditResponseSnapshot(statusCode, respBody),
		})
		if contentType != "" {
			c.Set(fiber.HeaderContentType, contentType)
		}
		if statusCode >= fiber.StatusBadRequest {
			c.Locals(preserveBrokerErrorLocal, true)
		}
		return c.Status(statusCode).Send(respBody)
	}
	// 통일 브로커 디스패치 — KIS는 원문 바디를 코어엔진으로 포워딩(아래 필드는 비-KIS용).

	cancelOperation := reconcileOperationCancel
	if cancelReq.IsModify {
		cancelOperation = reconcileOperationReplace
	}
	opID := ""
	if cancelReq.StockCode != "" {
		var regErr error
		opID, regErr = d.preRegisterReconcile(c, cancelOperation, provider, profile, "kr", cancelReq.StockCode, asString(rawRequest["action"]), cancelReq.Qty, cancelReq.Price, req.OrderNo, traceID, false)
		if regErr != nil {
			if cancelReq.IsModify {
				return reconcileBlockedResponse(c, regErr)
			}
			// Independent cancel is always sent: record the failed
			// pre-registration and go on through the egress boundary.
			recordWriteAudit(d, writeAuditEvent{TraceID: traceID, Category: "order-cancel", Operation: "reconcile-preregister", UserID: user(c), Mode: requestMode, Route: c.Path(), Outcome: "error", StatusCode: fiber.StatusOK, Message: "provider=" + provider + " symbol=" + cancelReq.StockCode + " err=" + regErr.Error()})
			opID = ""
		}
	}
	c.Locals(reconcileOpKey{}, opID)
	res, err := brokerFor(provider).CancelOrder(c, d, profile, cancelReq)
	return finishOrderCancel(c, d, traceID, requestMode, scopeMode, req.OrderNo, requestSnapshot, res, err)
}
