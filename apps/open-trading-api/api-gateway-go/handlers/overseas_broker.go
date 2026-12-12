package handlers

// Multi-broker overseas-stock account/order adapter.
//
// KIS keeps using the generated registry routes byte-for-byte. The middleware
// below only consumes non-KIS requests, after checking AccountBroker's real
// Overseas capability. Request fields and upstream TRs are based on the local
// broker specs in docs/broker-apis/; no session code is invented. In particular:
//   - Kiwoom: /api/us/ordr ust20000~3 + ust31490,
//     /api/us/acnt ust21050/70/21150/60 (ust21160 is a spec-family member;
//     this adapter currently calls the other three account TRs)
//   - LS: /overseas-stock/order COSAT00301/311 and account COSAQ/COSOQ TRs
//   - Toss: the common /api/v1/orders, holdings and order-info resources

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/ussession"

	"github.com/gofiber/fiber/v2"
)

// defaultOverseasRequestBudget 는 해외 잔고·주문 읽기 한 요청의 운영 상한이다.
// Rust 호출자의 15s 안에서 응답 3s 를 남긴다. 시험은
// Deps.OverseasRequestTimeout 으로 더 짧은 값을 주입한다.
const defaultOverseasRequestBudget = 12 * time.Second

func (d *Deps) overseasRequestBudget() time.Duration {
	if d != nil && d.OverseasRequestTimeout > 0 {
		return d.OverseasRequestTimeout
	}
	return defaultOverseasRequestBudget
}

type overseasSessionPolicy struct {
	Enabled           bool   `json:"enabled"`
	Verification      string `json:"verification"`
	Note              string `json:"note"`
	SuggestedProvider string `json:"suggested_provider,omitempty"`
}

type overseasPreparedCall struct {
	Mutation  orderguard.Operation `json:"-"`
	Provider  string               `json:"provider"`
	Operation string               `json:"operation"`
	Resource  string               `json:"resource"`
	Session   string               `json:"-"`
	// BrokerStop marks a kiwoom/us ust20001 trde_tp "34" STOP LIMIT order. Its
	// execution window kind is the stop code, which only the regular session opens.
	BrokerStop bool `json:"-"`
	// TossStop marks a toss/us conditional-order stop (POST
	// /api/v1/conditional-orders). Its window kind is "STOP", which opens every
	// calendar-open US session; the wire body is rebuilt by placeTossConditionalStop.
	TossStop   *tossStopOrder `json:"-"`
	Selector   string         `json:"selector,omitempty"`
	HTTPMethod string         `json:"http_method,omitempty"`
	Body       map[string]any `json:"body,omitempty"`
}

func normalizeOverseasSession(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "day", "daytime", "day-market":
		return "daytime"
	case "pre", "premarket", "pre-market":
		return "pre"
	case "after", "aftermarket", "after-market":
		return "after"
	case "regular", "main", "regular-market":
		return "regular"
	default:
		return "regular"
	}
}

// Native order types proven by the local broker field guides:
// Kiwoom ust20000/1 00/03; LS COSAT00301 03 is SELL-only.
// Extended-session market orders, KIS and Toss native codes are unverified.
func overseasOrderTypes(provider, session, action string) []string {
	types := []string{"limit"}
	if session == "regular" && (provider == "kiwoom" || provider == "ls" && action == "SELL") {
		types = append(types, "market")
	}
	return types
}

// overseasPolicy의 Enabled 는 us-broker-order-window-contract.json 에서만
// 도출한다. 계약에 없는 브로커·세션은 fail-closed(blocked).
func overseasPolicy(provider, session string) overseasSessionPolicy {
	session = normalizeOverseasSession(session)
	out := overseasPolicyNotes(provider, session)
	enabled := false
	if p, ok := ussession.BrokerOrderPolicyFor(provider); ok {
		switch session {
		case "daytime":
			enabled = p.DaytimeEnabled
		case "pre":
			enabled = p.PremarketEnabled
		case "regular":
			enabled = p.RegularEnabled
		case "after":
			enabled = p.AfterEnabled
		}
	}
	out.Enabled = enabled
	if !enabled {
		out.Verification = "blocked"
	}
	return out
}

func overseasPolicyNotes(provider, session string) overseasSessionPolicy {
	switch provider {
	case "kiwoom":
		if session == "daytime" {
			return overseasSessionPolicy{Enabled: true, Verification: "verified", Note: "키움 공지 seqid=70(2026-12-07 시행)이 미국주식 23시간 30분 거래를 공식화했습니다. 주간거래는 20:30~04:00 ET이며, ET 20:00~20:30는 정산 공백으로 주문을 접수하지 않습니다. 주문 API에는 세션 선택 필드가 없어 접수 시각 기준 서버 라우팅입니다."}
		}
		return overseasSessionPolicy{Enabled: true, Verification: "verified", Note: "키움 공지 seqid=70(2026-12-07 시행)이 프리·정규·애프터를 포함한 미국주식 23시간 30분 거래를 공식화했습니다(프리 04:00~09:30, 정규 09:30~16:00, 애프터 16:00~20:00 ET). ET 20:00~20:30는 정산 공백으로 주문을 접수하지 않으며, 주문 API에는 세션 선택 필드가 없어 접수 시각 기준 서버 라우팅입니다."}
	case "ls":
		if session == "daytime" {
			return overseasSessionPolicy{Enabled: false, Verification: "blocked", Note: "LS증권은 미국 주간거래 주문을 지원하지 않습니다.", SuggestedProvider: "kis"}
		}
		if session == "regular" {
			return overseasSessionPolicy{Enabled: true, Verification: "verified", Note: "LS COSAT00301 정규 미국시장 주문 경로입니다. 거래소는 NYSE(81)·NASDAQ(82)만 문서화되어 있습니다."}
		}
		return overseasSessionPolicy{Enabled: true, Verification: "unverified", Note: "LS OpenAPI는 프리·애프터 세션 파라미터와 접수 범위를 문서화하지 않았습니다. 81/82 주문 경로로 패스스루하며 브로커 응답이 접수 여부를 결정합니다.", SuggestedProvider: "kis"}
	case "toss":
		if session == "regular" {
			return overseasSessionPolicy{Enabled: true, Verification: "verified", Note: "토스 공통 주문 API가 미국 티커를 처리하며 서버가 주문 가능 시간을 검증합니다."}
		}
		return overseasSessionPolicy{Enabled: true, Verification: "unverified", Note: "토스 주문 요청에는 세션 선택 필드가 없습니다. 현재 시각 그대로 전송하고 order-hours-closed 등 공식 서버 응답으로 접수 여부를 판정합니다."}
	case "kis":
		return overseasSessionPolicy{Enabled: true, Verification: "verified", Note: "KIS 해외주식 세션별 공식 주문 경로를 사용합니다."}
	default:
		// 미등록 브로커는 세션별 주문 정책을 검증할 수 없으므로 fail-closed.
		return overseasSessionPolicy{Enabled: false, Verification: "blocked", Note: "등록되지 않은 해외주식 브로커는 주문 세션을 확인할 수 없습니다."}
	}
}

// RegisterOverseasBrokerCapabilities exposes the same policy used by the write
// gate. The UI never keeps a second hard-coded broker/session matrix.
func RegisterOverseasBrokerCapabilities(g fiber.Router, d *Deps) {
	g.Get("/capabilities", func(c *fiber.Ctx) error {
		broker := brokerFor(executionProvider(c, d))
		sessions := fiber.Map{}
		for _, session := range []string{"daytime", "pre", "regular", "after"} {
			sessions[session] = overseasPolicy(broker.Name(), session)
		}
		selected := normalizeOverseasSession(c.Query("session"))
		return c.JSON(fiber.Map{
			"broker":       broker.Name(),
			"overseas":     broker.Capabilities().Overseas,
			"reservation":  broker.Capabilities().OverseasReservation,
			"session":      selected,
			"policy":       overseasPolicy(broker.Name(), selected),
			"sessions":     sessions,
			"capabilities": broker.Capabilities(),
		})
	})
}

func handleOverseasBrokerOrder(c *fiber.Ctx, d *Deps, broker AccountBroker, route string) error {
	if rejectDisabledLiveOrder(c, liveOrderDryRun(c, true)) {
		return nil
	}
	operation := map[string]string{"order": "order", "daytime-order": "daytime-order", "order-rvsecncl": "revise-cancel", "daytime-order-rvsecncl": "revise-cancel", "order-resv": "reservation", "order-resv-ccnl": "reservation-cancel"}[route]
	if operation == "" {
		return errJSON(c, fiber.StatusNotImplemented, "selected broker does not implement this overseas order route")
	}
	if (operation == "reservation" || operation == "reservation-cancel") && !broker.Capabilities().OverseasReservation {
		return errJSON(c, fiber.StatusNotImplemented, "selected broker does not expose a verified KIS-compatible overseas reservation route")
	}
	raw := map[string]any{}
	if len(c.Body()) > 0 {
		if err := c.BodyParser(&raw); err != nil {
			return errJSON(c, fiber.StatusBadRequest, "invalid json body")
		}
	}
	session := normalizeOverseasSession(mapString(raw, "session"))
	if operation == "daytime-order" || route == "daytime-order-rvsecncl" {
		session = "daytime"
	}
	prepared, err := prepareOverseasCall(c, broker.Name(), operation, raw)
	if err != nil {
		return errJSON(c, fiber.StatusBadRequest, err.Error())
	}
	if prepared.Mutation != orderguard.Cancel {
		if err := rejectOverseasFOSymbols(d, raw); err != nil {
			return mutateErrJSON(c, err)
		}
	}
	if prepared.TossStop != nil {
		prepared.Body["expireDate"] = tossUSExpireDate(d)
	}
	// A3: 정규화한 세션이 실행 창 종류를 결정한다. daytime 계열만 전용 창을
	// 쓰고, 나머지(프리·정규·애프터)는 비-주간 창으로 검증한다.
	if prepared.BrokerStop || prepared.TossStop != nil {
		// Keep the stop window kind chosen by prepareOverseasCall.
	} else if session == "daytime" {
		prepared.Session = "daytime"
	} else {
		prepared.Session = "non_daytime"
	}
	policy := overseasPolicy(broker.Name(), session)
	if prepared.Mutation != orderguard.Cancel && !policy.Enabled {
		return c.Status(fiber.StatusUnprocessableEntity).JSON(fiber.Map{
			"status": "error", "blocked": true, "message": policy.Note,
			"broker": broker.Name(), "session_policy": policy,
		})
	}
	if operation == "order" || operation == "daytime-order" {
		if mapString(raw, "ORD_DVSN") == "03" || overseasLooseFloat(mapString(raw, "OVRS_ORD_UNPR")) == 0 {
			action := "BUY"
			if side := strings.ToLower(mapString(raw, "ord_dv", "order_dv", "side")); side == "sell" || side == "ussell" {
				action = "SELL"
			}
			cap := d.OrderAuthority.Capability(broker.Name(), executionProfile(c, d), "us", mapString(raw, "PDNO"), action, "")
			if !containsVenue(cap.SupportedOrderTypes, "market") || session != "regular" {
				return errJSON(c, 400, "현재 주문유형을 사용할 수 없습니다")
			}
		}
	}
	if prepared.Provider == "toss" && d.Toss != nil {
		if err := d.Toss.CheckOrderAdmission(executionProfile(c, d), prepared.HTTPMethod, prepared.Resource, prepared.Body); err != nil {
			return n18Error(c, err)
		}
	}
	dryRun := mapBool(raw, "dry_run") || strings.EqualFold(c.Query("dry_run"), "true")
	traceID := ensureMutationTraceID(c)
	requestSnapshot := mutationAuditRequestSnapshot(raw)
	if !dryRun {
		if err := requireLiveOrderConfirmation(c); err != nil {
			return err
		}
	}
	if dryRun {
		response := fiber.Map{
			"status": "success", "dry_run": true,
			"message": "dry-run: broker write was not sent",
			"broker":  broker.Name(), "session_policy": policy,
			"data": fiber.Map{"order_id": "", "status": "validated", "adapter_request": prepared},
		}
		recordWriteAudit(d, writeAuditEvent{TraceID: traceID, Category: "overseas-order", Operation: operation, UserID: user(c), Mode: executionTradeMode(c, d), Route: c.Path(), Outcome: "success", StatusCode: fiber.StatusOK, Request: requestSnapshot, Response: mutationAuditResponseSnapshot(fiber.StatusOK, mustJSON(response))})
		return c.JSON(response)
	}
	reconcileOp := reconcileOperationNew
	switch prepared.Mutation {
	case orderguard.Cancel:
		reconcileOp = reconcileOperationCancel
	case orderguard.Revise:
		reconcileOp = reconcileOperationReplace
	}
	if operation == "order" || operation == "daytime-order" || operation == "revise-cancel" {
		side := "BUY"
		if sd := strings.ToLower(mapString(raw, "ord_dv", "order_dv", "side")); sd == "sell" || sd == "ussell" {
			side = "SELL"
		}
		opID, regErr := d.preRegisterReconcile(c, reconcileOp, broker.Name(), executionProfile(c, d), "us",
			strings.ToUpper(strings.TrimSpace(mapString(raw, "PDNO", "symbol", "stock_code"))), side,
			mapString(raw, "ORD_QTY", "FT_ORD_QTY", "quantity"), mapString(raw, "OVRS_ORD_UNPR", "FT_ORD_UNPR3", "price"),
			mapString(raw, "ORGN_ODNO", "orig_ord_no", "order_no"), traceID, prepared.BrokerStop || prepared.TossStop != nil)
		if regErr != nil {
			// Independent cancel is always sent; record the failed preparation
			// and go through the existing egress boundary (recovered later).
			if reconcileOp != reconcileOperationCancel {
				recordWriteAudit(d, writeAuditEvent{TraceID: traceID, Category: "overseas-order", Operation: operation, UserID: user(c), Mode: executionTradeMode(c, d), Route: c.Path(), Outcome: "error", StatusCode: fiber.StatusServiceUnavailable, Message: regErr.Error(), Request: requestSnapshot})
				return reconcileBlockedResponse(c, regErr)
			}
			recordWriteAudit(d, writeAuditEvent{TraceID: traceID, Category: "overseas-order", Operation: "reconcile-preregister", UserID: user(c), Mode: executionTradeMode(c, d), Route: c.Path(), Outcome: "error", StatusCode: fiber.StatusOK, Message: "provider=" + broker.Name() + " err=" + regErr.Error()})
			opID = ""
		}
		c.Locals(reconcileOpKey{}, opID)
	}
	response, err := executeOverseasCall(c, d, executionProfile(c, d), prepared)
	if err != nil {
		if opID, _ := c.Locals(reconcileOpKey{}).(string); opID != "" {
			var denial *orderguard.Denial
			if errors.As(err, &denial) && !denial.Sent {
				d.recordReconcileNoSend(opID, denial.Code)
			} else if recorded, _ := c.Locals(reconcileRecordedKey{}).(bool); !recorded {
				// No broker response was captured: the send stays unknown.
				d.recordReconcileTransportFailure(opID)
			}
		}
		recordWriteAudit(d, writeAuditEvent{TraceID: traceID, Category: "overseas-order", Operation: operation, UserID: user(c), Mode: executionTradeMode(c, d), Route: c.Path(), Outcome: "error", StatusCode: brokerErrorStatus(err), Message: err.Error(), Request: requestSnapshot})
		if result, ok := maybeLSResultIndeterminateJSON(c, err); ok {
			return result
		}
		return formatBrokerErr(c, err)
	}
	response["broker"] = broker.Name()
	response["session_policy"] = policy
	recordWriteAudit(d, writeAuditEvent{TraceID: traceID, Category: "overseas-order", Operation: operation, UserID: user(c), Mode: executionTradeMode(c, d), Route: c.Path(), Outcome: "success", StatusCode: fiber.StatusOK, Request: requestSnapshot, Response: mutationAuditResponseSnapshot(fiber.StatusOK, mustJSON(response))})
	return c.JSON(response)
}

func prepareOverseasCall(c *fiber.Ctx, provider, operation string, raw map[string]any) (overseasPreparedCall, error) {
	stopRequested := (asString(raw["stop_price"]) != "" && asString(raw["stop_price"]) != "0") || mapBool(raw, "use_broker_stop")
	if stopRequested && !brokerStopSpecFor(provider, "us").Supported {
		return overseasPreparedCall{}, errBrokerStopUnsupported(provider)
	}
	symbol := strings.ToUpper(strings.TrimSpace(mapString(raw, "PDNO", "symbol", "stock_code")))
	exchange := mapString(raw, "OVRS_EXCG_CD", "exchange")
	qty := mapString(raw, "ORD_QTY", "FT_ORD_QTY", "quantity")
	price := mapString(raw, "OVRS_ORD_UNPR", "FT_ORD_UNPR3", "price")
	if symbol == "" {
		return overseasPreparedCall{}, fmt.Errorf("PDNO is required")
	}
	operationCode := mapString(raw, "RVSE_CNCL_DVSN_CD")
	isModify := operation == "revise-cancel" && operationCode == "01"
	isCancel := operation == "revise-cancel" && operationCode == "02"
	if operation == "revise-cancel" && !isModify && !isCancel {
		return overseasPreparedCall{}, orderguard.Invalid()
	}
	mutation := orderguard.New
	if isCancel {
		mutation = orderguard.Cancel
	} else if isModify {
		mutation = orderguard.Revise
	}
	// A price key holding null, bool, object or array is unreadable, not "no price":
	// it must never fall through to a market order.
	if !isCancel {
		for _, key := range []string{"OVRS_ORD_UNPR", "FT_ORD_UNPR3", "price"} {
			if value, present := raw[key]; present {
				switch value.(type) {
				case string, float64:
				default:
					return overseasPreparedCall{}, fmt.Errorf("OVRS_ORD_UNPR must be a non-negative number")
				}
			}
		}
	}
	if !isModify && !isCancel {
		if parsed, ok := tossBalanceNumber(qty); !ok || parsed <= 0 || parsed != math.Trunc(parsed) {
			return overseasPreparedCall{}, fmt.Errorf("ORD_QTY must be a positive whole number")
		}
	}
	// An unreadable price must never turn into a market order (price 0).
	if strings.TrimSpace(price) != "" {
		if parsed, ok := tossBalanceNumber(price); !ok || parsed < 0 {
			return overseasPreparedCall{}, fmt.Errorf("OVRS_ORD_UNPR must be a non-negative number")
		}
	}
	side := strings.ToLower(mapString(raw, "ord_dv", "order_dv", "side"))
	isSell := side == "sell" || side == "ussell"
	original := mapString(raw, "ORGN_ODNO", "orig_ord_no", "order_no")
	if !isModify && !isCancel {
		kind := mapString(raw, "ORD_DVSN")
		market := kind == "03" || overseasLooseFloat(price) == 0
		if market && (kind != "03" || overseasLooseFloat(price) != 0 || !containsVenue(overseasOrderTypes(provider, normalizeOverseasSession(mapString(raw, "session")), map[bool]string{true: "SELL", false: "BUY"}[isSell]), "market")) {
			return overseasPreparedCall{}, fmt.Errorf("현재 주문유형을 사용할 수 없습니다")
		}
	}

	switch provider {
	case "kiwoom":
		stex, err := kiwoomOverseasExchange(exchange)
		if err != nil {
			return overseasPreparedCall{}, err
		}
		apiID := "ust20000"
		body := map[string]any{"stex_tp": stex, "stk_cd": symbol}
		if stopRequested {
			// Broker-resident STOP LIMIT (ust20001 trde_tp "34"). Official wire:
			// docs/broker-apis/attachments/kiwoom/getApiInfoListAjax-20261111.json
			// resp_data[299] ust20001 (stop_pric, ord_uv, ord_qty, stex_tp, stk_cd) and
			// notice seqid=70. The spec does not state whether "34" is accepted outside
			// the US regular session, so every other session fails closed here and in
			// the execution window (kind "34" opens only the calendar `regular` window).
			if operation != "order" || isModify || isCancel || !isSell {
				return overseasPreparedCall{}, errors.New(kiwoomUSStopRegularOnly)
			}
			if requested := mapString(raw, "session"); requested != "" && normalizeOverseasSession(requested) != "regular" {
				return overseasPreparedCall{}, errors.New(kiwoomUSStopRegularOnly)
			}
			stop, stopOK := parseScaledUSD4(mapString(raw, "stop_price"))
			limit, limitOK := parseScaledUSD4(price)
			shares, sharesOK := parseScaledUSD4(qty)
			if !stopOK || !limitOK || !sharesOK || stop == 0 || limit == 0 || shares == 0 || shares%usStopPriceScale != 0 {
				return overseasPreparedCall{}, fmt.Errorf("증권사 손절에는 양의 손절가·지정가와 정수 수량이 필요합니다")
			}
			spec := brokerStopSpecFor("kiwoom", "us")
			body["ord_qty"] = formatScaledUSD4(shares)
			body["ord_uv"] = formatScaledUSD4(limit)
			body["stop_pric"] = formatScaledUSD4(stop)
			body["trde_tp"] = spec.OrderTypeCode
			return overseasPreparedCall{Provider: provider, Operation: operation, Mutation: mutation, Resource: "/api/us/ordr",
				Selector: "ust20001", HTTPMethod: http.MethodPost, Body: body, BrokerStop: true, Session: spec.OrderTypeCode}, nil
		}
		if isModify {
			apiID = "ust20002"
			body["orig_ord_no"] = original
			body["mdfy_uv"] = price
		} else if isCancel {
			apiID = "ust20003"
			body["orig_ord_no"] = original
		} else {
			if isSell {
				apiID = "ust20001"
			}
			body["ord_qty"] = qty
			body["ord_uv"] = price
			if mapString(raw, "ORD_DVSN") == "03" {
				body["ord_uv"] = ""
			}
			body["trde_tp"] = map[bool]string{true: "03", false: "00"}[overseasLooseFloat(price) <= 0]
		}
		if (isModify || isCancel) && original == "" {
			return overseasPreparedCall{}, fmt.Errorf("ORGN_ODNO is required")
		}
		return overseasPreparedCall{Provider: provider, Operation: operation, Mutation: mutation, Resource: "/api/us/ordr", Selector: apiID, HTTPMethod: http.MethodPost, Body: body}, nil
	case "ls":
		market, err := lsOverseasMarket(exchange)
		if err != nil {
			return overseasPreparedCall{}, err
		}
		selector := "COSAT00301"
		block := "COSAT00301InBlock1"
		ordPattern := "02"
		if isSell {
			ordPattern = "01"
		}
		if isCancel {
			ordPattern = "08"
		}
		if isModify {
			selector = "COSAT00311"
			block = "COSAT00311InBlock1"
			ordPattern = "07"
		}
		if (isModify || isCancel) && original == "" {
			return overseasPreparedCall{}, fmt.Errorf("ORGN_ODNO is required")
		}
		var orderQty int64 // COSAT00311 official field guide requires 0.
		if !isModify {
			parsed := overseasLooseFloat(qty)
			orderQty = int64(parsed)
			if orderQty <= 0 {
				return overseasPreparedCall{}, fmt.Errorf("ORD_QTY must be greater than 0")
			}
			if float64(orderQty) != parsed {
				return overseasPreparedCall{}, fmt.Errorf("ORD_QTY must be a positive whole number")
			}
		}
		body := map[string]any{block: map[string]any{
			"RecCnt": 1, "OrdPtnCode": ordPattern, "OrgOrdNo": original,
			"OrdMktCode": market, "IsuNo": symbol, "OrdQty": orderQty,
			"OvrsOrdPrc":    overseasLooseFloat(price),
			"OrdprcPtnCode": map[bool]string{true: "03", false: "00"}[overseasLooseFloat(price) <= 0],
			"BrkTpCode":     "",
		}}
		return overseasPreparedCall{Provider: provider, Operation: operation, Mutation: mutation, Resource: "/overseas-stock/order", Selector: selector, HTTPMethod: http.MethodPost, Body: body}, nil
	case "toss":
		if stopRequested {
			// Broker-resident conditional order (toss_openapi.json POST
			// /api/v1/conditional-orders: SINGLE/LIMIT SELL; overseas orders fire in
			// every tradable session). Only a new confirmed-exchange sell with
			// positive trigger/limit prices and a whole share count is allowed.
			venue, venueErr := kiwoomOverseasExchange(exchange)
			venue = map[string]string{"ND": "NAS", "NY": "NYS", "NA": "AMS"}[venue]
			if operation != "order" || isModify || isCancel || !isSell || venueErr != nil || venue == "" {
				return overseasPreparedCall{}, errors.New(tossStopRegularOnly)
			}
			stop, stopOK := parseScaledUSD4(mapString(raw, "stop_price"))
			limit, limitOK := parseScaledUSD4(price)
			shares, sharesOK := parseScaledUSD4(qty)
			if !stopOK || !limitOK || !sharesOK || stop == 0 || limit == 0 || shares == 0 || shares%usStopPriceScale != 0 ||
				shares/usStopPriceScale > math.MaxInt32 {
				return overseasPreparedCall{}, fmt.Errorf("증권사 손절에는 양의 손절가·지정가와 정수 수량이 필요합니다")
			}
			order := &tossStopOrder{Action: "SELL", StockCode: symbol, Venue: venue, Quantity: int(shares / usStopPriceScale),
				Trigger: formatScaledUSD4(stop), Limit: formatScaledUSD4(limit), Positive: true}
			body := tossConditionalStopBody(tossClientOrderID(c), tossStopSymbol("us", symbol), order.Quantity, order.Trigger, order.Limit, "")
			return overseasPreparedCall{Provider: provider, Operation: operation, Mutation: mutation, Resource: "/api/v1/conditional-orders",
				HTTPMethod: http.MethodPost, Body: body, TossStop: order, Session: brokerStopSpecFor("toss", "us").OrderTypeCode}, nil
		}
		if isCancel {
			if original == "" {
				return overseasPreparedCall{}, fmt.Errorf("ORGN_ODNO is required")
			}
			if c != nil {
				if _, registered := c.Locals(stopEvidenceKey{}).(stopEgress); registered {
					// A registered stop is a conditional order, not an ordinary order.
					if !realStopOrderFor("toss", original) {
						return overseasPreparedCall{}, fmt.Errorf("ORGN_ODNO is required")
					}
					return overseasPreparedCall{Provider: provider, Operation: operation, Mutation: mutation, Resource: "/api/v1/conditional-orders/" + url.PathEscape(original), HTTPMethod: http.MethodDelete}, nil
				}
			}
			return overseasPreparedCall{Provider: provider, Operation: operation, Mutation: mutation, Resource: "/api/v1/orders/" + url.PathEscape(original) + "/cancel", HTTPMethod: http.MethodPost, Body: map[string]any{}}, nil
		}
		if isModify {
			if original == "" {
				return overseasPreparedCall{}, fmt.Errorf("ORGN_ODNO is required")
			}
			// Toss explicitly forbids quantity on US modify; this path changes price only.
			body := map[string]any{"orderType": "LIMIT", "price": price, "confirmHighValueOrder": true}
			return overseasPreparedCall{Provider: provider, Operation: operation, Mutation: mutation, Resource: "/api/v1/orders/" + url.PathEscape(original) + "/modify", HTTPMethod: http.MethodPost, Body: body}, nil
		}
		orderType := "LIMIT"
		body := map[string]any{
			"clientOrderId": tossClientOrderID(c), "symbol": symbol,
			"side":      map[bool]string{true: "SELL", false: "BUY"}[isSell],
			"orderType": orderType, "timeInForce": "DAY", "quantity": qty,
			"confirmHighValueOrder": true,
		}
		if overseasLooseFloat(price) > 0 {
			body["price"] = price
		} else {
			body["orderType"] = "MARKET"
		}
		return overseasPreparedCall{Provider: provider, Operation: operation, Mutation: mutation, Resource: "/api/v1/orders", HTTPMethod: http.MethodPost, Body: body}, nil
	default:
		return overseasPreparedCall{}, fmt.Errorf("unsupported overseas broker %s", provider)
	}
}

func executeOverseasCall(c *fiber.Ctx, d *Deps, profile string, call overseasPreparedCall) (fiber.Map, error) {
	op := call.Mutation
	if op != orderguard.New && op != orderguard.Cancel && op != orderguard.Revise {
		return nil, orderguard.SessionUnavailable()
	}
	ctx, windowErr := orderWindowContext(c, d, call.Provider, "us", "", call.Session, op)
	if windowErr != nil {
		var denial *orderguard.Denial
		if (call.BrokerStop || call.TossStop != nil) && errors.As(windowErr, &denial) {
			// Keep the machine-readable code; tell the operator why.
			return nil, &orderguard.Denial{Code: denial.Code, Message: kiwoomUSStopRegularOnly, PolicyRevision: denial.PolicyRevision}
		}
		return nil, windowErr
	}
	stopEgressEvidence, registeredStop := c.Locals(stopEvidenceKey{}).(stopEgress)
	if call.Provider == "kiwoom" && registeredStop {
		if err := verifyKiwoomUSStopEgress(stopEgressEvidence, call); err != nil {
			return nil, err
		}
	}
	if call.TossStop != nil {
		// The shared Toss conditional-order adapter owns the ledger check, window
		// admission and wire send for both markets.
		return placeTossStopOverseas(c, d, profile, call)
	}
	if call.Provider == "toss" && registeredStop && call.Mutation == orderguard.Cancel {
		return cancelTossStopOverseas(c, d, profile, stopEgressEvidence, call)
	}
	var responseRaw []byte
	var raw map[string]any
	var err error
	switch call.Provider {
	case "kiwoom":
		if d.Kiwoom == nil || !d.Kiwoom.Available(profile) {
			return nil, fiber.NewError(400, "kiwoom credentials not configured")
		}
		responseRaw, raw, err = d.Kiwoom.Call(ctx, profile, call.Resource, call.Selector, call.Body)
		if err == nil && registeredStop && call.Mutation == orderguard.Cancel {
			// The native ust20003 ACK stays in the private stop record, like kt10003.
			if ackErr := stopEgressEvidence.Ledger.change(stopEgressEvidence.OperationID, func(record *stopRecord) error {
				if record.Command.Scope != stopEgressEvidence.Scope || !record.Attempted {
					return errors.New("unverified Kiwoom US cancellation attempt")
				}
				record.KiwoomAck = append(json.RawMessage(nil), responseRaw...)
				return nil
			}); ackErr != nil {
				return nil, ackErr
			}
		}
	case "ls":
		if d.LS == nil || !d.LS.Available(profile) {
			return nil, fiber.NewError(400, "ls credentials not configured")
		}
		responseRaw, raw, err = d.LS.Call(ctx, profile, call.Resource, call.Selector, call.Body)
	case "toss":
		if d.Toss == nil || !d.Toss.Available(profile) {
			return nil, fiber.NewError(400, "toss credentials not configured")
		}
		responseRaw, raw, err = d.Toss.Call(ctx, profile, call.HTTPMethod, call.Resource, call.Body, true)
	}
	if opID, _ := c.Locals(reconcileOpKey{}).(string); opID != "" && len(responseRaw) > 0 {
		status := fiber.StatusOK
		if err != nil {
			status = brokerErrorStatus(err)
		}
		tr := call.Selector
		if call.Provider == "toss" {
			tr = ""
		}
		d.recordReconcileHttpOutcome(opID, call.Provider, call.Resource, tr, status, responseRaw)
		c.Locals(reconcileRecordedKey{}, true)
	}
	err = preserveCommonOrderResponse(d, responseRaw, err)
	if err != nil {
		return nil, err
	}
	orderID := ""
	switch call.Provider {
	case "kiwoom":
		orderID = mapString(raw, "ord_no", "order_no")
	case "ls":
		orderID = mapString(firstObjectByKeys(raw, "COSAT00301OutBlock2", "COSAT00311OutBlock2"), "OrdNo", "ord_no")
	case "toss":
		orderID = mapString(asMap(raw["result"]), "orderId", "order_id")
	}
	return fiber.Map{
		"status": "success", "message": "주문 요청이 접수되었습니다",
		"data":        fiber.Map{"order_id": orderID, "status": "submitted"},
		call.Provider: raw,
	}, nil
}

func handleOverseasBrokerAccount(c *fiber.Ctx, d *Deps, broker AccountBroker, operation string) error {
	profile := executionProfile(c, d)
	var payload fiber.Map
	var err error
	switch operation {
	case "inquire-balance":
		payload, err = overseasBalance(c, d, broker.Name(), profile)
	case "inquire-nccs":
		payload, err = overseasOrders(c, d, broker.Name(), profile, true)
	case "inquire-ccnl":
		payload, err = overseasOrders(c, d, broker.Name(), profile, false)
	case "inquire-psamount":
		payload, err = overseasBuyable(c, d, broker.Name(), profile)
	default:
		return errJSON(c, fiber.StatusNotImplemented, "selected broker does not implement this KIS-only overseas account route")
	}
	if err != nil {
		logBrokerReadFailure(broker.Name(), operation, err)
		if operation == "inquire-balance" {
			return errJSON(c, fiber.StatusBadGateway, "해외 잔고 조회 지연")
		}
		if operation == "inquire-ccnl" || operation == "inquire-nccs" {
			// Do not expose broker response text, or an incomplete list, to consumers.
			status := fiber.StatusBadGateway
			message := "주문 조회 실패"
			if e, ok := err.(*fiber.Error); ok {
				status = e.Code
				switch status {
				case fiber.StatusBadRequest:
					message = e.Message
				case fiber.StatusUnprocessableEntity:
					message = "조회 기간을 줄여 주세요"
				}
			}
			if errors.Is(err, context.DeadlineExceeded) {
				status, message = fiber.StatusGatewayTimeout, "주문 조회 시간 초과. 다시 조회해 주세요"
			}
			return errJSON(c, status, message)
		}
		return errJSON(c, fiber.StatusBadGateway, "주문 가능 금액 조회 실패")
	}
	payload["broker"] = broker.Name()
	payload["session_policy"] = overseasPolicy(broker.Name(), c.Query("session"))
	return c.JSON(payload)
}

func overseasBalance(c *fiber.Ctx, d *Deps, provider, profile string) (fiber.Map, error) {
	var raw map[string]any
	var err error
	switch provider {
	case "kiwoom":
		if d.Kiwoom == nil || !d.Kiwoom.Available(profile) {
			return nil, fmt.Errorf("kiwoom credentials not configured")
		}
		ctx, cancel := context.WithTimeout(c.UserContext(), d.overseasRequestBudget())
		defer cancel()
		rows, raw, evalTotal, observed, err := kiwoomOverseasHoldings(ctx, d, profile)
		if err != nil {
			return nil, err
		}
		output := make([]fiber.Map, 0, len(rows))
		for _, row := range rows {
			output = append(output, fiber.Map{
				"ovrs_pdno": mapString(row, "stk_cd"), "ovrs_cblc_qty": mapString(row, "poss_qty", "qty"),
				"ord_psbl_qty": mapString(row, "sell_alowq"), "pchs_avg_pric": mapString(row, "frgn_stk_book_uv"),
				"now_pric2": mapString(row, "now_pric"), "ovrs_stck_evlu_amt": mapString(row, "evlt_amt"),
				"frcr_evlu_pfls_amt": mapString(row, "pl_amt"), "evlu_pfls_rt": mapString(row, "pl_rt"),
				"ovrs_excg_cd": kiwoomExchangeNameCode(mapString(row, "stex_nm")), "tr_crcy_cd": mapString(row, "crnc_code"),
			})
		}
		var cash *float64
		if _, cashRaw, cashErr := d.Kiwoom.Call(ctx, profile, "/api/us/acnt", "ust21160", map[string]any{}); cashErr == nil {
			if amount, ok := portfolioRequiredNumber(cashRaw, "d0_usd_fx_entr"); ok {
				cash = &amount
			}
		}
		summary := map[string]any{"tot_evlu_pfls_amt": mapString(raw, "tot_pl_amt"), "tot_pftrt": mapString(raw, "tot_pl_rt"), "frcr_buy_amt_smtl2": mapString(raw, "tot_prch_amt"), "ovrs_rlzt_pfls_amt2": mapString(raw, "tdy_pl_amt")}
		overseasEquityFields(summary, evalTotal, cash, overseasCashBasisKiwoom, observed)
		return fiber.Map{"rt_cd": "0", "msg1": "키움증권 미국주식 잔고", "output1": output, "output2": summary}, nil
	case "ls":
		if d.LS == nil || !d.LS.Available(profile) {
			return nil, fmt.Errorf("ls credentials not configured")
		}
		// **일자 축은 미국 동부(ET) 날짜다 — 실측 근거는 `kst.go::usTradeDate`.**
		// 종전에는 한국 날짜를 보내, 한국시간 00:00~13:00 구간(미장 마감 직후 포함)에서
		// 하루 앞선 장부일을 조회했다.
		ctx, cancel := context.WithTimeout(c.UserContext(), d.overseasRequestBudget())
		defer cancel()
		body := map[string]any{"COSOQ00201InBlock1": map[string]any{"RecCnt": 1, "BaseDt": usTradeDate(), "CrcyCode": "ALL", "AstkBalTpCode": "00"}}
		cursor := ""
		seen := map[string]bool{}
		output := make([]fiber.Map, 0)
		var summary map[string]any
		var currency []map[string]any
		var observed time.Time
		lsEval, lsEvalValid := 0.0, true
		for calls := 0; ; calls++ {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if calls >= 10 {
				return nil, fiber.NewError(fiber.StatusUnprocessableEntity, "조회 미완료")
			}
			_, raw, err = d.LS.CallWithContinuation(ctx, profile, "/overseas-stock/accno", "COSOQ00201", body, cursor)
			// Reuse the same exact no-data contract as the portfolio reader.
			// A failed later page cannot prove an empty balance.
			if err != nil && cursor == "" && lsReadNoData(raw, "COSOQ00201") {
				err = nil
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if err != nil {
				return nil, err
			}
			rows, rowsErr := overseasOrderRows(raw, "COSOQ00201OutBlock4")
			if rowsErr != nil {
				return nil, rowsErr
			}
			if calls == 0 {
				observed = time.Now()
			}
			for _, row := range rows {
				switch strings.ToUpper(strings.TrimSpace(mapString(row, "CrcyCode"))) {
				case "USD":
					if amount, ok := portfolioRequiredNumber(row, "FcurrEvalAmt"); ok && amount >= 0 {
						lsEval += amount
					} else {
						lsEvalValid = false
					}
				case "":
					lsEvalValid = false
				}
				output = append(output, fiber.Map{"ovrs_pdno": mapString(row, "ShtnIsuNo"), "ovrs_cblc_qty": mapString(row, "AstkBalQty"), "ord_psbl_qty": mapString(row, "AstkSellAbleQty"), "pchs_avg_pric": mapString(row, "FcstckUprc"), "now_pric2": mapString(row, "OvrsScrtsCurpri"), "ovrs_stck_evlu_amt": mapString(row, "FcurrEvalAmt"), "frcr_evlu_pfls_amt": mapString(row, "FcurrEvalPnlAmt"), "evlu_pfls_rt": mapString(row, "PnlRat"), "ovrs_excg_cd": lsMarketExchange(mapString(row, "FcurrMktCode")), "tr_crcy_cd": mapString(row, "CrcyCode")})
			}
			// Account totals are not page subtotals. Keep the first summary;
			// currency rows may occur on later pages and must also be retained.
			if calls == 0 {
				summary = firstObjectByKeys(raw, "COSOQ00201OutBlock2")
			}
			currency = append(currency, firstArrayObjectsByKeys(raw, "COSOQ00201OutBlock3")...)
			transport := asMap(raw["_ls_transport"])
			cont := strings.TrimSpace(mapString(transport, "tr_cont"))
			next := strings.TrimSpace(mapString(transport, "tr_cont_key"))
			// tr_cont determines completion; terminal responses may retain a key.
			if cont != "Y" {
				break
			}
			if next == "" || seen[next] {
				return nil, fmt.Errorf("조회 미완료")
			}
			seen[next], cursor = true, next
		}
		usd := map[string]any{}
		for _, row := range currency {
			if mapString(row, "CrcyCode") == "USD" {
				usd = row
				break
			}
		}
		// Preserve the legacy numeric mapping, but identify its actual source:
		// OutBlock2.ConvEvalPnlAmt is KRW-converted valuation P/L, not USD realized P/L.
		lsSummary := map[string]any{
			"tot_evlu_pfls_amt": mapString(usd, "FcurrEvalPnlAmt"), "tot_pftrt": mapString(usd, "PnlRat"),
			"frcr_buy_amt_smtl2": mapString(usd, "FcurrBuyAmt"), "ovrs_rlzt_pfls_amt2": mapString(summary, "ConvEvalPnlAmt"),
			"ovrs_rlzt_pfls_crcy_cd": "KRW", "ovrs_rlzt_pfls_label": "원화 환산 평가손익",
		}
		var lsEvalTotal, lsCash *float64
		if lsEvalValid {
			lsEvalTotal = &lsEval
		}
		currencyAny := make([]any, 0, len(currency))
		for _, row := range currency {
			currencyAny = append(currencyAny, row)
		}
		if amount, ok := portfolioLSUSDCash(map[string]any{"COSOQ00201OutBlock3": currencyAny}); ok {
			lsCash = &amount
		}
		overseasEquityFields(lsSummary, lsEvalTotal, lsCash, overseasCashBasisLS, observed)
		return fiber.Map{"rt_cd": "0", "msg1": mapString(raw, "rsp_msg"), "output1": output, "output2": lsSummary}, nil
	case "toss":
		if d.Toss == nil || !d.Toss.Available(profile) {
			return nil, fmt.Errorf("toss credentials not configured")
		}
		_, raw, err = d.Toss.Call(c.Context(), profile, http.MethodGet, "/api/v1/holdings", nil, true)
		if err != nil {
			return nil, err
		}
		observed := time.Now()
		result := asMap(raw["result"])
		rows := asArray(result["items"])
		output := make([]fiber.Map, 0, len(rows))
		var totalBuy, totalEval, totalPnl float64
		var purchaseCount, evalCount, profitCount int
		for _, item := range rows {
			row := asMap(item)
			if row == nil || !isTossUSRow(row) {
				continue
			}
			marketValue := asMap(row["marketValue"])
			pnl := asMap(row["profitLoss"])
			buy, hasBuy := tossBalanceNumber(mapString(marketValue, "purchaseAmount"), mapString(row, "totalPurchaseAmount"), mapString(row, "purchaseAmount"))
			var rowBuy any
			if hasBuy {
				rowBuy = buy
				purchaseCount++
			}
			eval, hasEval := overseasAmount(marketValue)
			var rowEval any
			if hasEval {
				rowEval = eval
				evalCount++
			}
			profit, hasProfit := tossBalanceNumber(mapString(pnl, "usd"), mapString(pnl, "amount"), mapString(pnl, "amountAfterCost"))
			var rowProfit, rowRate any
			if hasProfit {
				rowProfit = profit
				profitCount++
			}
			if rate, ok := tossBalanceNumber(mapString(pnl, "rate")); ok {
				rowRate = rate * 100
			}
			totalBuy += buy
			totalEval += eval
			totalPnl += profit
			output = append(output, fiber.Map{"ovrs_pdno": mapString(row, "symbol"), "ovrs_cblc_qty": mapString(row, "quantity"), "ord_psbl_qty": mapString(row, "sellableQuantity", "quantity"), "pchs_avg_pric": mapString(row, "averagePurchasePrice"), "pchs_frcr_amt": rowBuy, "now_pric2": mapString(row, "lastPrice"), "ovrs_stck_evlu_amt": rowEval, "frcr_evlu_pfls_amt": rowProfit, "evlu_pfls_rt": rowRate, "ovrs_excg_cd": "NAS", "tr_crcy_cd": "USD"})
		}
		var buyAmount, profitRate any
		// A partial purchase sum is not a valid denominator for the whole account.
		if purchaseCount == len(output) {
			buyAmount, profitRate = totalBuy, float64(0)
			if totalBuy != 0 {
				profitRate = totalPnl / totalBuy * 100
			}
		}
		// Sums over rows with an unknown amount are unknown, not partial sums.
		var pnlTotal any
		if profitCount == len(output) {
			pnlTotal = totalPnl
		} else {
			profitRate = nil
		}
		summary := map[string]any{"tot_evlu_pfls_amt": pnlTotal, "tot_pftrt": profitRate, "frcr_buy_amt_smtl2": buyAmount}
		var tossEval, tossCash *float64
		if evalCount == len(output) {
			tossEval = &totalEval
		}
		// Same official cash policy as portfolio_source; web enrichment never feeds this route.
		if cash, cashErr := tossBuyingPower(c.Context(), d.Toss, profile, "USD"); cashErr == nil {
			tossCash = &cash
		}
		overseasEquityFields(summary, tossEval, tossCash, overseasCashBasisToss, observed)
		return fiber.Map{"rt_cd": "0", "msg1": "토스 미국주식 보유잔고", "output1": output, "output2": summary}, nil
	}
	return nil, fmt.Errorf("unsupported overseas broker")
}

// overseasOrderDates preserves explicit broker ledger dates. A one-sided range
// denotes that day; an omitted range keeps the broker's current-day semantics.
func overseasOrderDates(c *fiber.Ctx, daily bool) ([]string, error) {
	start, end := c.Query("ORD_STRT_DT"), c.Query("ORD_END_DT")
	if start == "" && end == "" {
		return []string{""}, nil
	}
	if start == "" {
		start = end
	}
	if end == "" {
		end = start
	}
	first, err1 := time.Parse("20060102", start)
	last, err2 := time.Parse("20060102", end)
	if err1 != nil || err2 != nil || first.After(last) {
		return nil, fiber.NewError(fiber.StatusBadRequest, "조회 기간 확인")
	}
	// Toss accepts a range in one request; do not enumerate its calendar days.
	if !daily {
		return []string{start, end}, nil
	}
	// The watch bot requests eight inclusive calendar days. Reject wider
	// daily-ledger fanout before any upstream call or allocation.
	if last.Sub(first) > 7*24*time.Hour {
		return nil, fiber.NewError(fiber.StatusUnprocessableEntity, "조회 기간을 줄여 주세요")
	}
	dates := []string{}
	for day := first; !day.After(last); day = day.AddDate(0, 0, 1) {
		dates = append(dates, day.Format("20060102"))
	}
	return dates, nil
}

// Missing/malformed lists are not verified empty results.
func overseasOrderRows(raw map[string]any, key string) ([]map[string]any, error) {
	items, ok := raw[key].([]any)
	if !ok {
		return nil, fmt.Errorf("overseas orders: missing %s list", key)
	}
	rows := make([]map[string]any, 0, len(items))
	for _, item := range items {
		row, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("overseas orders: invalid %s row", key)
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func overseasOrders(c *fiber.Ctx, d *Deps, provider, profile string, pending bool) (fiber.Map, error) {
	dates, err := overseasOrderDates(c, provider == "kiwoom" || provider == "ls")
	if err != nil {
		return nil, err
	}
	// Leave three seconds for the HTTP response within the Rust caller's 15s
	// timeout. This budget covers every date, page, cooldown and client retry.
	ctx, cancel := context.WithTimeout(c.UserContext(), d.overseasRequestBudget())
	defer cancel()
	symbol := strings.ToUpper(strings.TrimSpace(c.Query("PDNO")))
	if isOverseasAllWildcard(symbol) {
		symbol = ""
	}
	mapped := make([]fiber.Map, 0)
	switch provider {
	case "kiwoom", "ls":
		if provider == "kiwoom" && (d.Kiwoom == nil || !d.Kiwoom.Available(profile)) {
			return nil, fmt.Errorf("kiwoom credentials not configured")
		}
		if provider == "ls" && (d.LS == nil || !d.LS.Available(profile)) {
			return nil, fmt.Errorf("ls credentials not configured")
		}
		markets := []string{""}
		if provider == "ls" {
			exchange := strings.ToUpper(strings.TrimSpace(c.Query("OVRS_EXCG_CD")))
			switch exchange {
			case "", "%", "ALL":
				markets = []string{"82", "81"}
			default:
				market, exchangeErr := lsOverseasMarket(exchange)
				if exchangeErr != nil {
					return nil, fiber.NewError(fiber.StatusBadRequest, "조회 거래소 확인")
				}
				markets = []string{market}
			}
			if dates[0] == "" {
				dates[0] = usTradeDate()
			}
		}
		// Kiwoom's ledger `ord_dt` is the KST date, while callers send ET dates.
		// Cover the ET range's KST tail with one extra day via IANA conversion
		// (never a fixed offset). An implicit empty date is never fabricated.
		if provider == "kiwoom" && len(dates) > 0 && dates[0] != "" {
			lastET, parseErr := time.ParseInLocation("20060102", dates[len(dates)-1], ussession.Location())
			if parseErr != nil {
				return nil, fiber.NewError(fiber.StatusBadRequest, "조회 기간 확인")
			}
			endKST := lastET.AddDate(0, 0, 1).Add(-time.Nanosecond).In(kstZone).Format("20060102")
			if endKST > dates[len(dates)-1] {
				dates = append(dates, endKST)
			}
		}
		const maxCalls = 10
		if len(dates)*len(markets) > maxCalls {
			return nil, fiber.NewError(fiber.StatusUnprocessableEntity, "조회 기간을 줄여 주세요")
		}
		type ledgerScope struct{ date, market string }
		scopes := make([]ledgerScope, 0, len(dates)*len(markets))
		for _, date := range dates {
			for _, market := range markets {
				scopes = append(scopes, ledgerScope{date, market})
			}
		}
		calls := 0
		seenLSOrders := map[[3]string]bool{}
		for _, scope := range scopes {
			date, market := scope.date, scope.market
			cursor := ""
			seen := map[string]bool{}
			for {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				// Request-wide bound across dates, markets, pages and rate retries.
				if calls >= maxCalls {
					return nil, fiber.NewError(fiber.StatusUnprocessableEntity, "조회 기간을 줄여 주세요")
				}
				calls++
				var raw map[string]any
				var more bool
				var next, listKey string
				if provider == "kiwoom" {
					apiID := "ust21150"
					body := map[string]any{"ord_dt": date, "query_tp": "2", "slby_tp": "0", "stex_tp": "", "stk_cd": symbol, "oppo_trde_tp": "%", "fr_ord_no": ""}
					if pending {
						apiID = "ust21050"
						body = map[string]any{"ord_dt": date, "slby_tp": "0", "stex_tp": "", "stk_cd": symbol}
					}
					if symbol != "" {
						// The broker requires the exchange together with a symbol,
						// despite both fields being optional in the workbook. Keep
						// both blank for the account-wide reads used by the watch bot.
						stex, exchangeErr := kiwoomOverseasExchange(c.Query("OVRS_EXCG_CD"))
						if exchangeErr != nil {
							return nil, fiber.NewError(fiber.StatusBadRequest, "조회 거래소 확인")
						}
						body["stex_tp"] = stex
					}
					_, response, continuation, callErr := d.Kiwoom.CallWithContinuation(ctx, profile, "/api/us/acnt", apiID, body, cursor)
					// These two read TRs are outside the client's read-retry
					// allowlist. Reuse its registered cooldown, same date/cursor,
					// and retry once within this request's total call/time budget.
					if code := mapString(response, "return_code"); callErr != nil && calls < maxCalls &&
						(code == "1700" || code == "1701" || code == "1702") {
						calls++
						_, response, continuation, callErr = d.Kiwoom.CallWithContinuation(ctx, profile, "/api/us/acnt", apiID, body, cursor)
					}
					raw, err = response, callErr
					more, next, listKey = continuation.More, continuation.NextKey, "result_list"
					// Only these two history TRs define code 20 / detail 571758
					// as no history. The delimiters match the exact detail code,
					// not a numeric prefix. Preserve pagination and date traversal.
					if err != nil && mapString(raw, "return_code") == "20" &&
						strings.Contains(mapString(raw, "return_msg"), "(571758:") {
						if rows, ok := raw[listKey].([]any); raw[listKey] == nil || (ok && len(rows) == 0) {
							raw[listKey] = []any{}
							err = nil
						}
					}
				} else {
					body := map[string]any{"COSAQ00102InBlock1": map[string]any{"RecCnt": 1, "QryTpCode": "1", "BkseqTpCode": "1", "OrdMktCode": market, "BnsTpCode": "0", "IsuNo": symbol, "SrtOrdNo": 999999999, "OrdDt": date, "ExecYn": "0", "CrcyCode": "000", "ThdayBnsAppYn": "0", "LoanBalHldYn": "0"}}
					_, raw, err = d.LS.CallWithContinuation(ctx, profile, "/overseas-stock/accno", "COSAQ00102", body, cursor)
					transport := asMap(raw["_ls_transport"])
					more = strings.TrimSpace(mapString(transport, "tr_cont")) == "Y"
					next, listKey = strings.TrimSpace(mapString(transport, "tr_cont_key")), "COSAQ00102OutBlock3"
					// COSAQ00102's observed no-history response is HTTP 200,
					// rsp_cd 02679 and an explicit empty OutBlock3, tr_cont N.
					// Keep this exception here, not in the shared LS success
					// codes. Missing rows, other errors and pagination failures
					// still cannot establish a complete empty day.
					if err != nil && cursor == "" && mapString(transport, "tr_cont") == "N" &&
						mapString(raw, "rsp_cd") == "02679" && mapString(raw, "rsp_msg") == "조회내역이 없습니다." {
						if rows, ok := raw[listKey].([]any); ok && len(rows) == 0 {
							err = nil
						}
					}
					// Only tr_cont=Y advances; a terminal transport key is ignored.
				}
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				if err != nil {
					return nil, err
				}
				rows, rowsErr := overseasOrderRows(raw, listKey)
				if rowsErr != nil {
					return nil, rowsErr
				}
				for _, row := range rows {
					if provider == "kiwoom" {
						if symbol != "" && !strings.EqualFold(symbol, mapString(row, "stk_cd")) {
							continue
						}
						if pending {
							remaining, ok := tossBalanceNumber(mapString(row, "ord_remnq"))
							if !ok {
								return nil, fmt.Errorf("overseas orders: remaining quantity unavailable")
							}
							if remaining <= 0 {
								continue
							}
						}
						// These day-scoped TRs omit a row date. Keep the queried ledger
						// date; an implicit current-day query remains unknown (empty).
						kiwoomRow := kisOrderRow(date, mapString(row, "ord_no"), mapString(row, "orig_ord_no"), mapString(row, "stk_cd"), mapString(row, "frgn_stk_nm"), mapString(row, "slby_tp", "slby_tp_nm"), mapString(row, "ord_qty"), mapString(row, "cntr_qty"), mapString(row, "ord_remnq"), mapString(row, "ord_uv"), mapString(row, "cntr_uv"), mapString(row, "ord_time"), mapString(row, "ord_stat", "ord_stat_nm"), kiwoomExchangeNameCode(mapString(row, "stex_nm")), mapString(row, "crnc_code"), mapString(row, "text1"))
						// Same interpretation as holdings/open orders: unknown stays "" (거래소 미확인), never the queried exchange.
						kiwoomRow["ovrs_excg_cd"] = kiwoomRow["tr_mket_name"]
						mapped = append(mapped, kiwoomRow)
					} else {
						if symbol != "" && !strings.EqualFold(symbol, mapString(row, "ShtnIsuNo", "IsuNo")) {
							continue
						}
						if pending {
							remaining, ok := tossBalanceNumber(mapString(row, "UnercQty"))
							if !ok {
								return nil, fmt.Errorf("overseas orders: remaining quantity unavailable")
							}
							if remaining <= 0 {
								continue
							}
						}
						orderNo := mapString(row, "OrdNo")
						marketCode := mapString(row, "OrdMktCode")
						if orderNo != "" && marketCode != "" {
							key := [3]string{date, orderNo, marketCode}
							if seenLSOrders[key] {
								continue
							}
							seenLSOrders[key] = true
						}
						lsRow := kisOrderRow(date, orderNo, mapString(row, "OrgOrdNo"), mapString(row, "ShtnIsuNo", "IsuNo"), mapString(row, "JpnMktHanglIsuNm"), mapString(row, "OrdPtnCode", "OrdPtnNm"), mapString(row, "OrdQty"), mapString(row, "ExecQty"), mapString(row, "UnercQty"), mapString(row, "OvrsOrdPrc"), mapString(row, "OvrsExecPrc"), mapString(row, "OrdTime"), mapString(row, "OrdTrxPtnNm"), mapString(row, "MktNm"), mapString(row, "CrcyCode"), "")
						switch marketCode {
						case "81":
							lsRow["ovrs_excg_cd"] = "NYS"
						case "82":
							lsRow["ovrs_excg_cd"] = "NAS"
						default:
							lsRow["ovrs_excg_cd"] = ""
						}
						mapped = append(mapped, lsRow)
					}
				}
				if !more {
					break
				}
				if next == "" || seen[next] {
					return nil, fmt.Errorf("overseas orders: invalid continuation")
				}
				seen[next], cursor = true, next
			}
		}
	case "toss":
		if d.Toss == nil || !d.Toss.Available(profile) {
			return nil, fmt.Errorf("toss credentials not configured")
		}
		query := url.Values{"status": {"CLOSED"}, "limit": {"100"}}
		if pending {
			query.Set("status", "OPEN")
		}
		if symbol != "" {
			query.Set("symbol", symbol)
		}
		start, end := dates[0], dates[len(dates)-1]
		if start != "" {
			// The public overseas range is ET; Toss from/to are inclusive KST
			// calendar days. Fetch the covering KST window then filter in ET.
			first, _ := time.ParseInLocation("20060102", start, ussession.Location())
			last, _ := time.ParseInLocation("20060102", end, ussession.Location())
			query.Set("from", first.In(kstZone).Format("2006-01-02"))
			query.Set("to", last.AddDate(0, 0, 1).Add(-time.Nanosecond).In(kstZone).Format("2006-01-02"))
		}
		seen := map[string]bool{}
		for page := 0; ; page++ {
			if page >= 100 {
				return nil, fmt.Errorf("overseas orders: page limit")
			}
			_, raw, callErr := d.Toss.Call(ctx, profile, http.MethodGet, "/api/v1/orders?"+query.Encode(), nil, true)
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if callErr != nil {
				return nil, callErr
			}
			result := asMap(raw["result"])
			rows, rowsErr := overseasOrderRows(result, "orders")
			if rowsErr != nil {
				return nil, rowsErr
			}
			for _, row := range rows {
				if !isTossUSOrder(row) || (symbol != "" && !strings.EqualFold(symbol, mapString(row, "symbol"))) {
					continue
				}
				orderedAt, parseErr := time.Parse(time.RFC3339, mapString(row, "orderedAt"))
				date := ""
				if parseErr == nil {
					date = orderedAt.In(ussession.Location()).Format("20060102")
				}
				// Do not guess a date, or silently drop a row whose scope is unknown.
				if start != "" {
					if date == "" {
						return nil, fmt.Errorf("overseas orders: order date unavailable")
					}
					if date < start || date > end {
						continue
					}
				}
				exec := asMap(row["execution"])
				qty, qtyOK := tossBalanceNumber(mapString(row, "quantity"))
				filled, filledOK := tossBalanceNumber(mapString(exec, "filledQuantity"))
				if !qtyOK || !filledOK {
					return nil, fmt.Errorf("overseas orders: order quantity unavailable")
				}
				remaining := math.Max(0, qty-filled)
				tossRow := kisOrderRow(date, mapString(row, "orderId"), "", mapString(row, "symbol"), mapString(row, "symbol"), mapString(row, "side"), fmt.Sprint(qty), fmt.Sprint(filled), fmt.Sprint(remaining), mapString(row, "price"), mapString(exec, "averageFilledPrice"), tossCompactTime(mapString(row, "orderedAt")), mapString(row, "status"), "", mapString(row, "currency"), "")
				// Unknown exchange stays "" so wildcard callers ("%") never fabricate a venue.
				tossRow["ovrs_excg_cd"] = ""
				mapped = append(mapped, tossRow)
			}
			// OPEN is documented as unpaginated. CLOSED needs an explicit end.
			if pending {
				break
			}
			more, ok := result["hasNext"].(bool)
			if !ok {
				return nil, fmt.Errorf("overseas orders: missing completion flag")
			}
			if !more {
				break
			}
			next := mapString(result, "nextCursor")
			if next == "" || seen[next] {
				return nil, fmt.Errorf("overseas orders: invalid continuation")
			}
			seen[next] = true
			query.Set("cursor", next)
		}
	default:
		return nil, fmt.Errorf("unsupported overseas broker")
	}
	return fiber.Map{"rt_cd": "0", "msg1": "주문 조회 완료", "output": mapped}, nil
}

func overseasBuyable(c *fiber.Ctx, d *Deps, provider, profile string) (fiber.Map, error) {
	symbol := c.Query("ITEM_CD")
	price, _ := tossBalanceNumber(c.Query("OVRS_ORD_UNPR"))
	exchange := c.Query("OVRS_EXCG_CD")
	var amount, quantity, exchangeRate float64
	switch provider {
	case "kiwoom":
		if d.Kiwoom == nil || !d.Kiwoom.Available(profile) {
			return nil, fmt.Errorf("kiwoom credentials not configured")
		}
		stex, err := kiwoomOverseasExchange(exchange)
		if err != nil {
			return nil, err
		}
		_, raw, err := d.Kiwoom.Call(c.Context(), profile, "/api/us/ordr", "ust31490", map[string]any{"stex_tp": stex, "stk_cd": symbol, "uv": c.Query("OVRS_ORD_UNPR")})
		if err != nil {
			return nil, err
		}
		var amountOK, quantityOK bool
		amount, amountOK = tossBalanceNumber(mapString(raw, "min_ord_alowa", "ord_alowa_100", "ord_alowa_50"))
		quantity, quantityOK = tossBalanceNumber(mapString(raw, "min_ord_alowq", "ord_alowq_100", "ord_alowq_50"))
		if !amountOK || !quantityOK {
			return nil, fmt.Errorf("kiwoom overseas buying power unavailable")
		}
		exchangeRate, _ = tossBalanceNumber(mapString(raw, "exch_rate"))
	case "ls":
		if d.LS == nil || !d.LS.Available(profile) {
			return nil, fmt.Errorf("ls credentials not configured")
		}
		_, raw, err := d.LS.Call(c.Context(), profile, "/overseas-stock/accno", "COSOQ02701", map[string]any{"COSOQ02701InBlock1": map[string]any{"RecCnt": 1, "CrcyCode": "ALL"}})
		if err != nil {
			return nil, err
		}
		amountOK := false
		for _, row := range firstArrayObjectsByKeys(raw, "COSOQ02701OutBlock3") {
			if mapString(row, "CrcyCode") == "USD" {
				amount, amountOK = tossBalanceNumber(mapString(row, "FcurrOrdAbleAmt", "PrexchOrdAbleAmt"))
				exchangeRate, _ = tossBalanceNumber(mapString(row, "BaseXchrat"))
				break
			}
		}
		if !amountOK {
			return nil, fmt.Errorf("ls overseas buying power unavailable")
		}
		if price > 0 {
			quantity = float64(int64(amount / price))
		}
	case "toss":
		if d.Toss == nil || !d.Toss.Available(profile) {
			return nil, fmt.Errorf("toss credentials not configured")
		}
		_, raw, err := d.Toss.Call(c.Context(), profile, http.MethodGet, "/api/v1/buying-power?currency=USD", nil, true)
		if err != nil {
			return nil, err
		}
		var amountOK bool
		amount, amountOK = tossBalanceNumber(mapString(asMap(raw["result"]), "cashBuyingPower"))
		if !amountOK {
			return nil, fmt.Errorf("toss overseas buying power unavailable")
		}
		if price > 0 {
			quantity = float64(int64(amount / price))
		}
	default:
		return nil, fmt.Errorf("unsupported overseas broker")
	}
	return fiber.Map{"rt_cd": "0", "msg1": "해외 매수가능 조회", "output": fiber.Map{"tr_crcy_cd": "USD", "ovrs_ord_psbl_amt": amount, "max_ord_psbl_qty": quantity, "ord_psbl_qty": quantity, "echm_af_ord_psbl_amt": amount, "echm_af_ord_psbl_qty": quantity, "exrt": exchangeRate}}, nil
}

// overseasQuantityOrNil keeps a readable quantity as sent and turns a blank
// or unreadable one into null: an unknown quantity is never read as 0.
func overseasQuantityOrNil(value string) any {
	if _, ok := tossBalanceNumber(value); !ok {
		return nil
	}
	return value
}

func kisOrderRow(orderDate, orderNo, original, symbol, name, side, qty, filled, remaining, price, filledPrice, orderTime, status, exchange, currency, reject string) fiber.Map {
	sideCode := "02"
	sideLabel := side
	upper := strings.ToUpper(side)
	if upper == "SELL" || side == "1" || side == "01" || strings.Contains(side, "매도") {
		sideCode = "01"
	}
	if sideLabel == "1" || strings.EqualFold(sideLabel, "SELL") {
		sideLabel = "매도"
	} else if sideLabel == "2" || strings.EqualFold(sideLabel, "BUY") {
		sideLabel = "매수"
	}
	return fiber.Map{"ord_dt": orderDate, "odno": orderNo, "orgn_odno": original, "pdno": symbol, "prdt_name": name, "sll_buy_dvsn_cd": sideCode, "sll_buy_dvsn_cd_name": sideLabel, "ft_ord_qty": overseasQuantityOrNil(qty), "ft_ccld_qty": overseasQuantityOrNil(filled), "nccs_qty": overseasQuantityOrNil(remaining), "ft_ord_unpr3": price, "ft_ccld_unpr3": filledPrice, "ord_tmd": orderTime, "prcs_stat_name": status, "tr_mket_name": exchange, "tr_crcy_cd": firstNonEmptyString(currency, "USD"), "rjct_rson": reject}
}

func mapString(raw map[string]any, keys ...string) string {
	for _, key := range keys {
		if raw != nil && hasValue(raw[key]) {
			return strings.TrimSpace(asString(raw[key]))
		}
	}
	return ""
}

func mapBool(raw map[string]any, key string) bool {
	if raw == nil {
		return false
	}
	switch value := raw[key].(type) {
	case bool:
		return value
	case string:
		return strings.EqualFold(value, "true") || value == "1"
	case float64:
		return value != 0
	}
	return false
}

func overseasLooseFloat(value string) float64 {
	cleaned := strings.ReplaceAll(strings.TrimSpace(value), ",", "")
	parsed, _ := strconv.ParseFloat(cleaned, 64)
	return parsed
}

// Toss balances distinguish an unavailable amount from a successfully parsed zero.
func tossBalanceNumber(values ...string) (float64, bool) {
	for _, value := range values {
		cleaned := strings.ReplaceAll(strings.TrimSpace(value), ",", "")
		if parsed, err := strconv.ParseFloat(cleaned, 64); err == nil && !math.IsNaN(parsed) && !math.IsInf(parsed, 0) {
			return parsed, true
		}
	}
	return 0, false
}

func kiwoomOverseasExchange(value string) (string, error) {
	switch strings.ToUpper(strings.TrimSpace(value)) {
	case "NAS", "NASD", "NASDAQ", "BAQ", "ND":
		return "ND", nil
	case "NYS", "NYSE", "BAY", "NY":
		return "NY", nil
	case "AMS", "AMEX", "BAA", "NA":
		return "NA", nil
	default:
		return "", fmt.Errorf("unsupported Kiwoom overseas exchange %q", value)
	}
}

func lsOverseasMarket(value string) (string, error) {
	switch strings.ToUpper(strings.TrimSpace(value)) {
	case "NAS", "NASD", "NASDAQ", "BAQ", "ND", "82":
		return "82", nil
	case "NYS", "NYSE", "BAY", "NY", "81":
		return "81", nil
	case "AMS", "AMEX", "BAA", "NA":
		return "", fmt.Errorf("LS official OpenAPI does not document an AMEX OrdMktCode")
	default:
		return "", fmt.Errorf("unsupported LS overseas exchange %q", value)
	}
}

// kiwoomExchangeNameCode maps the Kiwoom balance/unfilled `stex_nm` (거래소명) to
// NAS/NYS/AMS. The official spec (docs/broker-apis/kiwoom-rest-api-structure-and-
// functional-spec-ko.md:484 and :589) spells the exchanges only as
// "`NA`: AMEX, `ND`: NASDAQ, `NY`: NYSE" and lists no `stex_nm` value set
// (:599 "`stex_nm` | 거래소명 | String | N | 30 |"). So only the exact spec names
// NASDAQ / NYSE / AMEX are recognized; anything else is unknown ("") and the
// screens show 거래소 미확인. Nothing is guessed (real accounts).
func kiwoomExchangeNameCode(value string) string {
	switch strings.ToUpper(strings.TrimSpace(value)) {
	case "NASDAQ":
		return "NAS"
	case "NYSE":
		return "NYS"
	case "AMEX":
		return "AMS"
	}
	return ""
}

// lsMarketExchange maps the LS COSOQ00201 `FcurrMktCode` (외화시장코드). The field
// itself carries no legend (ls-sec-openapi-tr-field-spec-ko.md:22035), but the
// LS order-market legend is "81 : 뉴욕거래소 / 82 : NASDAQ" (same file :16279) and
// the TR's response example pairs `"FcurrMktCode": "82"` with
// `"MktTpNm": "NASDAQ"`. The exchange lists use "81 : 뉴욕/아멕스, 82 : 나스닥"
// (:7556), so 81 cannot separate NYSE from AMEX: only 82 is recognized (NAS);
// 81 and anything else is unknown ("").
func lsMarketExchange(value string) string {
	if strings.TrimSpace(value) == "82" {
		return "NAS"
	}
	return ""
}

// overseasAmount reads the first present amount; ok=false means unknown, not 0.
func overseasAmount(raw map[string]any) (float64, bool) {
	for _, key := range []string{"usd", "amount", "amountAfterCost"} {
		if raw != nil && hasValue(raw[key]) {
			return tossBalanceNumber(asString(raw[key]))
		}
	}
	return 0, false
}

func isTossUSRow(row map[string]any) bool {
	switch strings.ToUpper(strings.TrimSpace(mapString(row, "marketCountry"))) {
	case "US":
		return true
	case "KR":
		return false
	default:
		return normalizeDomesticStockCode(mapString(row, "symbol")) == ""
	}
}
func isTossUSOrder(row map[string]any) bool { return isTossUSRow(row) }

// verifyKiwoomUSStopEgress binds the physical ust20001/ust20003 wire to the
// registered stop command before the one-shot send is claimed: any difference in
// symbol, exchange, quantity, order number or either price blocks the send.
func verifyKiwoomUSStopEgress(stop stopEgress, call overseasPreparedCall) error {
	record, err := stop.Ledger.read(stop.OperationID)
	if err != nil || record.Command.Scope != stop.Scope {
		return orderguard.InputUnavailable()
	}
	cmd := record.Command
	wireVenue, err := kiwoomOverseasExchange(cmd.Venue)
	if cmd.Stop != nil {
		wireVenue, err = kiwoomOverseasExchange(cmd.Stop.Venue)
	}
	if err != nil || call.Body["stex_tp"] != wireVenue || call.Body["stk_cd"] != cmd.Symbol {
		return orderguard.InputUnavailable()
	}
	switch {
	case cmd.Stop != nil:
		if call.Selector != "ust20003" || !sameStopOrder(asString(call.Body["orig_ord_no"]), cmd.Stop.OrderNo) {
			return orderguard.InputUnavailable()
		}
	case cmd.TriggerPrice > 0:
		if call.Selector != "ust20001" || call.Body["trde_tp"] != brokerStopSpecFor("kiwoom", "us").OrderTypeCode ||
			call.Body["stop_pric"] != formatScaledUSD4(cmd.TriggerPrice) || call.Body["ord_uv"] != formatScaledUSD4(cmd.LimitPrice) ||
			call.Body["ord_qty"] != strconv.FormatUint(cmd.Quantity, 10) {
			return orderguard.InputUnavailable()
		}
	}
	return nil
}

// tossUSExpireDate is the US trading day (YYYY-MM-DD) of the current session; a
// daytime order after 20:00 ET belongs to the next trading day.
func tossUSExpireDate(d *Deps) string {
	return ussession.At(n18Now(d)).TradingDate
}

func placeTossStopOverseas(c *fiber.Ctx, d *Deps, profile string, call overseasPreparedCall) (fiber.Map, error) {
	response, err := placeTossConditionalStop(c, d, profile, "us", call.TossStop.Venue, tossUSExpireDate(d), *call.TossStop)
	if err != nil {
		return nil, err
	}
	return fiber.Map{"status": "success", "message": response["message"], "data": response["data"], "toss": response["toss"]}, nil
}

func cancelTossStopOverseas(c *fiber.Ctx, d *Deps, profile string, stop stopEgress, call overseasPreparedCall) (fiber.Map, error) {
	id := strings.TrimPrefix(call.Resource, "/api/v1/conditional-orders/")
	if unescaped, err := url.PathUnescape(id); err == nil {
		id = unescaped
	}
	response, err := cancelTossConditionalStop(c, d, profile, "us", stop, brokerOrderCancelRequest{OrderNo: id})
	if err != nil {
		return nil, err
	}
	return fiber.Map{"status": "success", "message": response["message"],
		"data": fiber.Map{"order_id": id, "status": "cancelled"}, "toss": response["toss"]}, nil
}
