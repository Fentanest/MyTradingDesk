package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"math"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kiwoom"
)

func kiwoomAccountInfo(c *fiber.Ctx, d *Deps, profile string) error {
	cfg := d.Auth.Config()
	if cfg == nil {
		return errJSON(c, fiber.StatusServiceUnavailable, "config not loaded")
	}
	accountNo, productCode, err := cfg.KiwoomAccountFor(profile)
	if err != nil {
		return errJSON(c, fiber.StatusBadRequest, err.Error())
	}
	return c.JSON(successEnvelope("KIWOOM-ACCOUNT-INFO", fiber.Map{
		"account_no":              maskAccount(accountNo),
		"account_no_full":         accountNo,
		"account_type":            executionProfileDisplay(profile),
		"prod_code":               productCode,
		"is_vps":                  normalizeExecutionProfile(profile) == "paper",
		"mode":                    map[bool]string{true: "vps", false: "prod"}[normalizeExecutionProfile(profile) == "paper"],
		"provider":                "kiwoom",
		"provider_display":        executionProviderDisplay("kiwoom"),
		"account_profile":         normalizeExecutionProfile(profile),
		"account_profile_display": executionProfileDisplay(profile),
	}))
}

// kiwoomReadFailureMessage is the user-facing text of a failed account read; an
// unfinished paged read says how far it got instead of a generic failure.
func kiwoomReadFailureMessage(c *fiber.Ctx, err error) string {
	if text, ok := kiwoomProgressMessage(err); ok {
		c.Set(fiber.HeaderRetryAfter, "5")
		return text
	}
	return "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요."
}

func kiwoomBalance(c *fiber.Ctx, d *Deps, profile string) error {
	cacheKey := marketCacheKey("order-account", user(c), executionTradeMode(c, d), "kiwoom", normalizeExecutionProfile(profile), "balance")
	raw, _, summary, err := kiwoomBalanceRead(c, d, profile)
	if err != nil {
		logBrokerReadFailure("kiwoom", "kt00018", err)
		if entry, ok := loadStaleMarketCache(cacheKey); ok {
			stale := cloneMarketPayload(entry.payload)
			clearStaleSettlementDeposit(stale)
			stale["stale"] = true
			stale["stale_reason"], stale["status"] = kiwoomReadFailureMessage(c, err), "error"
			return c.Status(fiber.StatusBadGateway).JSON(stale)
		}
		return errJSON(c, fiber.StatusBadGateway, kiwoomReadFailureMessage(c, err))
	}
	depositErr := kiwoomAddDeposit(c, d, profile, raw, summary)
	observedAt := time.Now().UTC().Format(time.RFC3339Nano)
	summary["cached_at"] = observedAt
	result := successEnvelope("kt00018", summary)
	if depositErr != nil {
		return c.JSON(result)
	}
	// Preserve the last success for failures; normal balance requests still fetch.
	storeMarketCache(cacheKey, "kt00018", result, 0, orderAccountCacheStaleTTL)
	return c.JSON(cloneMarketPayload(result))
}

func kiwoomHoldings(c *fiber.Ctx, d *Deps, profile string) error {
	_, holdings, _, err := kiwoomBalanceRead(c, d, profile)
	if err != nil {
		logBrokerReadFailure("kiwoom", "kt00018", err)
		return errJSON(c, fiber.StatusBadGateway, kiwoomReadFailureMessage(c, err))
	}
	return c.JSON(successEnvelope("kt00018", holdings))
}

// kiwoomBalanceRead fetches kt00018 and normalizes it; a malformed row is a read failure.
func kiwoomBalanceRead(c *fiber.Ctx, d *Deps, profile string) (map[string]any, []fiber.Map, fiber.Map, error) {
	_, raw, err := kiwoomEvaluationBalance(c, d, profile)
	if err != nil {
		return nil, nil, nil, err
	}
	holdings, summary, err := kiwoomNormalizeBalance(raw)
	return raw, holdings, summary, err
}

func kiwoomBuyable(c *fiber.Ctx, d *Deps, profile string, code string, requestPrice int) error {
	if d.Kiwoom == nil || !d.Kiwoom.Available(profile) {
		return errJSON(c, fiber.StatusServiceUnavailable, "kiwoom credentials not configured")
	}
	price := requestPrice
	if price < 0 {
		price = 0
	}
	_, raw, err := d.Kiwoom.Call(
		c.Context(),
		profile,
		"/api/dostk/acnt",
		"kt00010",
		map[string]any{
			"stk_cd":  normalizeDomesticStockCode(code),
			"trde_tp": "2",
			"uv":      strconv.Itoa(price),
		},
	)
	if err != nil {
		logBrokerReadFailure("kiwoom", "kt00010", err)
		return errJSON(c, fiber.StatusBadGateway, "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.")
	}
	amount, valid := portfolioRequiredNumber(raw, "ord_alowa", "wthd_alowa")
	return c.JSON(successEnvelope("kt00010", domesticCashBuyable(code, price, amount, valid)))
}

func kiwoomPending(c *fiber.Ctx, d *Deps, profile string) error {
	cacheKey := marketCacheKey("order-pending", user(c), executionTradeMode(c, d), "kiwoom", normalizeExecutionProfile(profile))
	scope := executionScopeMode(executionTradeMode(c, d), "kiwoom", profile)
	if entry, ok := loadFreshMarketCache(cacheKey); ok {
		return c.JSON(mergeOptimisticPending(user(c), scope, cloneMarketPayload(entry.payload), reconcileMergeContext{d, executionProvider(c, d), executionProfile(c, d), "kr"}))
	}
	var orders []fiber.Map
	raw, err := kiwoomPendingPages(c.UserContext(), d.Kiwoom, profile)
	if err == nil {
		orders, err = kiwoomNormalizePendingOrders(raw)
	}
	if err != nil {
		logBrokerReadFailure("kiwoom", "ka10075", err)
		if entry, ok := loadStaleMarketCache(cacheKey); ok {
			stale := mergeOptimisticPending(user(c), scope, cloneMarketPayload(entry.payload), reconcileMergeContext{d, executionProvider(c, d), executionProfile(c, d), "kr"})
			stale["stale"] = true
			stale["stale_reason"], stale["status"] = "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.", "error"
			return c.Status(fiber.StatusBadGateway).JSON(stale)
		}
		return errJSON(c, fiber.StatusBadGateway, "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.")
	}
	out := successEnvelope("ka10075", fiber.Map{
		"orders":      orders,
		"total_count": len(orders),
	})
	out = mergeOptimisticPending(user(c), scope, out, reconcileMergeContext{d, executionProvider(c, d), executionProfile(c, d), "kr"})
	storeMarketCache(cacheKey, "ka10075", out, pendingOrdersCacheTTL, pendingOrdersCacheStaleTTL)
	return c.JSON(cloneMarketPayload(out))
}

func kiwoomOrderHistory(c *fiber.Ctx, d *Deps, profile string) error {
	startDate := normalizeOrderHistoryDate(c.Query("date_from"), "")
	endDate := normalizeOrderHistoryDate(c.Query("date_to"), startDate)
	if startDate == "" && endDate != "" {
		startDate = endDate
	}
	if endDate == "" && startDate != "" {
		endDate = startDate
	}
	cacheKey := marketCacheKey("order-history", user(c), executionTradeMode(c, d), "kiwoom", normalizeExecutionProfile(profile), startDate, endDate)
	if entry, ok := loadFreshMarketCache(cacheKey); ok {
		return c.JSON(cloneMarketPayload(entry.payload))
	}
	// ka10076 has no date field in the official workbook. Period requests use
	// the date-capable kt00015 instead of guessing undocumented body keys.
	apiID, body := kiwoomHistoryRequest(startDate, endDate)
	var raw map[string]any
	var err error
	if apiID == "kt00015" {
		raw, err = fetchKiwoomLedgerPages(c.UserContext(), d.Kiwoom, profile, body)
	} else {
		_, raw, err = d.Kiwoom.Call(c.Context(), profile, "/api/dostk/acnt", apiID, body)
	}
	var orders []fiber.Map
	if err == nil {
		if apiID == "kt00015" {
			orders, err = kiwoomNormalizeLedgerOrders(raw)
		} else {
			orders, err = kiwoomNormalizeOrderHistory(raw)
		}
	}
	if err != nil {
		logBrokerReadFailure("kiwoom", apiID, err)
		if entry, ok := loadStaleMarketCache(cacheKey); ok {
			stale := cloneMarketPayload(entry.payload)
			stale["stale"] = true
			stale["stale_reason"], stale["status"] = "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.", "error"
			return c.Status(fiber.StatusBadGateway).JSON(stale)
		}
		return errJSON(c, fiber.StatusBadGateway, "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.")
	}
	out := successEnvelope(apiID, fiber.Map{
		"orders":      orders,
		"total_count": len(orders),
	})
	storeMarketCache(cacheKey, apiID, out, orderHistoryCacheTTL, orderHistoryCacheStaleTTL)
	return c.JSON(cloneMarketPayload(out))
}

func kiwoomOrderAccount(c *fiber.Ctx, d *Deps, profile string) error {
	cacheKey := marketCacheKey("order-account", user(c), executionTradeMode(c, d), "kiwoom", normalizeExecutionProfile(profile))
	if entry, ok := loadFreshMarketCache(cacheKey); ok {
		return c.JSON(cloneMarketPayload(entry.payload))
	}
	raw, holdings, summary, err := kiwoomBalanceRead(c, d, profile)
	if err != nil {
		logBrokerReadFailure("kiwoom", "kt00018", err)
		if entry, ok := loadStaleMarketCache(cacheKey); ok {
			stale := cloneMarketPayload(entry.payload)
			clearStaleSettlementDeposit(stale)
			stale["stale"] = true
			stale["stale_reason"], stale["status"] = "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.", "error"
			return c.Status(fiber.StatusBadGateway).JSON(stale)
		}
		return errJSON(c, fiber.StatusBadGateway, "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.")
	}
	depositErr := kiwoomAddDeposit(c, d, profile, raw, summary)
	observedAt := time.Now().UTC().Format(time.RFC3339Nano)
	result := successEnvelope("kt00018", fiber.Map{
		"cached_at":        observedAt,
		"deposit":          summary,
		"holdings":         holdings,
		"holdings_count":   len(holdings),
		"provider":         "kiwoom",
		"provider_display": executionProviderDisplay("kiwoom"),
		"account_profile":  normalizeExecutionProfile(profile),
	})
	if depositErr != nil {
		return c.JSON(result)
	}
	storeMarketCache(cacheKey, "kt00018", result, orderAccountCacheTTL, orderAccountCacheStaleTTL)
	return c.JSON(cloneMarketPayload(result))
}

func executeKiwoomOrder(c *fiber.Ctx, d *Deps, profile string, req brokerOrderExecuteRequest) (fiber.Map, error) {
	if err := rejectGTPStopConflict(req.Intent, req.StopPrice, req.IsBrokerStop); err != nil {
		return nil, err
	}
	// A1: 비-LS Prepare는 capability_revision이 비면 Resolve를 건너뛸 수 있다.
	// 알 수 없는 주문유형은 시장가로 추정하지 않고 즉시 차단한다(fail-closed).
	orderType := strings.ToLower(strings.TrimSpace(req.OrderType))
	if orderType != "limit" && orderType != "market" {
		return nil, fiber.NewError(fiber.StatusBadRequest, "invalid_order_type")
	}
	if err := n18Check(d, orderguard.New); err != nil {
		return nil, err
	}
	if d.Kiwoom == nil || !d.Kiwoom.Available(profile) {
		return nil, fiber.NewError(400, "kiwoom credentials not configured")
	}
	apiID := "kt10000"
	if strings.EqualFold(req.Action, "SELL") {
		apiID = "kt10001"
	}
	// 세션 라우팅: 진입 시각에 맞는 거래소(dmst_stex_tp)·매매구분(trde_tp)을 고른다.
	// KRX 마감·NXT 개장 시 NXT 연속매매로, 시간외 종가는 가격 0으로. 비거래시간 차단.
	wantMarket := orderType == "market"
	route := resolveKiwoomRouting(c, d, wantMarket)
	route = applyKiwoomRequestedVenue(route, req.Venue)
	if route.Block {
		return nil, fiber.NewError(400, route.Reason)
	}
	return executeKiwoomRoutedOrder(c, d, profile, req, route, apiID)
}

// executeKiwoomRoutedOrder is the physical adapter boundary after the live
// session projection has selected a route. Keeping body construction and the
// broker call together lets tests prove the exact transmitted code without a
// Redis substitute or a real broker connection.
func executeKiwoomRoutedOrder(c *fiber.Ctx, d *Deps, profile string, req brokerOrderExecuteRequest, route kiwoomRouting, apiID string) (fiber.Map, error) {
	if req.IsBrokerStop && !brokerStopSpecFor("kiwoom", "kr").Supported {
		return nil, errBrokerStopUnsupported("kiwoom")
	}
	if err := rejectGTPStopConflict(req.Intent, req.StopPrice, req.IsBrokerStop); err != nil {
		return nil, err
	}
	// ord_uv: 시간외 종가(zeroPrice) 또는 시장가는 0, 그 외 지정가는 요청가.
	orderPrice := 0
	if !route.ZeroPrice && route.TrdeTp != "3" && req.Price > 0 {
		orderPrice = req.Price
	}
	body := map[string]any{
		"dmst_stex_tp": route.DmstStex,
		"stk_cd":       normalizeDomesticStockCode(req.StockCode),
		"ord_qty":      strconv.Itoa(req.Quantity),
		"trde_tp":      route.TrdeTp,
		"ord_uv":       strconv.Itoa(orderPrice),
	}
	if err := applyKiwoomGTPIntent(body, req.Intent, route); err != nil {
		return nil, err
	}
	applyKiwoomBrokerStop(body, req, orderPrice)
	if stop, ok := c.Locals(stopEvidenceKey{}).(stopEgress); ok {
		if err := stop.Ledger.change(stop.OperationID, func(record *stopRecord) error {
			cmd := record.Command
			if cmd.Scope != stop.Scope || record.Attempted || (cmd.Venue != "" && cmd.Venue != route.DmstStex) ||
				(record.WireVenue != "" && record.WireVenue != route.DmstStex) ||
				(cmd.TriggerPrice > 0 && (body["trde_tp"] != brokerStopSpecFor("kiwoom", "kr").OrderTypeCode || apiID != "kt10001" ||
					body["cond_uv"] != strconv.FormatUint(cmd.TriggerPrice, 10) ||
					body["ord_uv"] != strconv.FormatUint(cmd.LimitPrice, 10))) {
				return orderguard.InputUnavailable()
			}
			record.WireVenue = route.DmstStex
			return nil
		}); err != nil {
			return nil, err
		}
	}
	ctx, err := orderWindowContext(c, d, "kiwoom", "kr", route.DmstStex, asString(body["trde_tp"]), orderguard.New)
	if err != nil {
		return nil, err
	}
	responseRaw, raw, err := d.Kiwoom.Call(
		ctx,
		profile,
		"/api/dostk/ordr",
		apiID,
		body,
	)
	err = preserveCommonOrderResponse(d, responseRaw, err)
	if err != nil {
		return nil, err
	}
	orderID := kiwoomLooseString(raw["ord_no"])
	if orderID == "" {
		orderID = kiwoomLooseString(raw["ordno"])
	}
	return fiber.Map{
		"status":  "success",
		"message": "주문이 접수되었습니다",
		"data": fiber.Map{
			"order_id": orderID,
			"status":   "submitted",
			"message":  "주문이 접수되었습니다",
		},
		"logs":   []any{},
		"kiwoom": raw,
	}, nil
}

// Kiwoom GTP codes are accepted only for an explicit premarket GTP intent.
// The current limit/market ticket never selects them implicitly.
func applyKiwoomGTPIntent(body map[string]any, intent string, route kiwoomRouting) error {
	if !strings.HasSuffix(strings.ToLower(strings.TrimSpace(intent)), "_gtp") {
		return nil
	}
	code, ok := kiwoomGTPTradeType(intent)
	if !ok {
		return fiber.NewError(fiber.StatusBadRequest, "unsupported_kiwoom_gtp_intent")
	}
	if route.Block || !route.GTPAllowed || route.DmstStex != "NXT" {
		return fiber.NewError(fiber.StatusBadRequest, "kiwoom_gtp_requires_nxt_premarket")
	}
	body["trde_tp"] = code
	return nil
}

// applyKiwoomBrokerStop turns a kt10000/kt10001 order body into a B2 broker-resident
// stop: trde_tp=28(스톱지정가) + cond_uv=트리거가. ord_uv는 발동 후 체결 한도가(지정가
// 없으면 트리거가로). 응답 ord_no는 OCO 취소(kt10003)용. No-op for normal orders.
func applyKiwoomBrokerStop(body map[string]any, req brokerOrderExecuteRequest, orderPrice int) {
	spec := brokerStopSpecFor("kiwoom", "kr")
	if req.IsBrokerStop && req.StopPrice > 0 && spec.Supported {
		body["trde_tp"] = spec.OrderTypeCode
		body["cond_uv"] = strconv.Itoa(req.StopPrice)
		if orderPrice == 0 {
			body["ord_uv"] = strconv.Itoa(req.StopPrice)
		}
	}
}

// kiwoomBroker implements AccountBroker over the existing Kiwoom adapter funcs.
type kiwoomBroker struct{}

func (kiwoomBroker) Name() string { return "kiwoom" }

func (kiwoomBroker) Capabilities() BrokerCapabilities {
	return BrokerCapabilities{Products: productCapabilities(false, true), OverseasSessionField: true, OrderNotice: "키움은 실계좌입니다. dry-run 계약 점검 외 실주문 테스트를 금지합니다.", RoutingMode: "sor_supported", FillKind: "native", BrokerResidentStop: brokerStopSpecFor("kiwoom", "kr").Supported, SessionRouting: true, Overseas: true}
}

func (kiwoomBroker) PlaceOrder(c *fiber.Ctx, d *Deps, profile string, req brokerOrderExecuteRequest) (brokerExecResult, error) {
	return brokerBodyResult(executeKiwoomOrder(c, d, profile, req))
}

func (kiwoomBroker) CancelOrder(c *fiber.Ctx, d *Deps, profile string, req brokerOrderCancelRequest) (brokerExecResult, error) {
	return brokerBodyResult(cancelKiwoomOrder(c, d, profile, req))
}

func (kiwoomBroker) Pending(c *fiber.Ctx, d *Deps, profile string) error {
	return kiwoomPending(c, d, profile)
}
func (kiwoomBroker) History(c *fiber.Ctx, d *Deps, profile string) error {
	return kiwoomOrderHistory(c, d, profile)
}
func (kiwoomBroker) OrderAccount(c *fiber.Ctx, d *Deps, profile string) error {
	return kiwoomOrderAccount(c, d, profile)
}
func (kiwoomBroker) AccountInfo(c *fiber.Ctx, d *Deps, profile string) error {
	return kiwoomAccountInfo(c, d, profile)
}
func (kiwoomBroker) Balance(c *fiber.Ctx, d *Deps, profile string) error {
	return kiwoomBalance(c, d, profile)
}
func (kiwoomBroker) Holdings(c *fiber.Ctx, d *Deps, profile string) error {
	return kiwoomHoldings(c, d, profile)
}
func (kiwoomBroker) Buyable(c *fiber.Ctx, d *Deps, profile, code string, requestPrice int) error {
	return kiwoomBuyable(c, d, profile, code, requestPrice)
}

func cancelKiwoomOrder(c *fiber.Ctx, d *Deps, profile string, req brokerOrderCancelRequest) (fiber.Map, error) {
	// kt10002/kt10003: '0' means the whole remaining quantity; negatives are never valid.
	if req.Qty < 0 {
		return nil, fiber.NewError(400, "qty must be 0 or a positive integer for kiwoom cancel/modify")
	}
	if req.IsModify {
		if err := n18Check(d, orderguard.Revise); err != nil {
			return nil, err
		}
	}
	if d.Kiwoom == nil || !d.Kiwoom.Available(profile) {
		return nil, fiber.NewError(400, "kiwoom credentials not configured")
	}
	// Read the original order afresh; neither the current session nor client
	// input is evidence of the exchange where this order was submitted.
	rawPending, err := kiwoomPendingPages(c.UserContext(), d.Kiwoom, profile)
	if err != nil {
		return nil, brokerPreflightError(err)
	}
	venue, err := kiwoomOriginalVenue(rawPending, req.OrderNo, req.StockCode)
	if err != nil {
		return nil, brokerPreflightError(err)
	}
	stop, registeredStop := c.Locals(stopEvidenceKey{}).(stopEgress)
	if registeredStop {
		record, readErr := stop.Ledger.read(stop.OperationID)
		if readErr != nil || record.Command.Scope != stop.Scope || record.Command.Stop == nil ||
			record.Command.Stop.Venue != venue || !sameStopOrder(record.Command.Stop.OrderNo, req.OrderNo) {
			return nil, orderguard.InputUnavailable()
		}
	}
	apiID := "kt10003"
	body := map[string]any{
		"dmst_stex_tp": venue,
		"orig_ord_no":  req.OrderNo,
		"stk_cd":       normalizeDomesticStockCode(req.StockCode),
		"cncl_qty":     strconv.Itoa(req.Qty),
	}
	message := "주문이 취소되었습니다"
	if req.IsModify {
		apiID = "kt10002"
		body = map[string]any{
			"dmst_stex_tp": venue,
			"orig_ord_no":  req.OrderNo,
			"stk_cd":       normalizeDomesticStockCode(req.StockCode),
			"mdfy_qty":     strconv.Itoa(req.Qty),
			"mdfy_uv":      strconv.Itoa(req.Price),
		}
		message = "주문이 정정되었습니다"
	}
	op := orderguard.Cancel
	if req.IsModify {
		op = orderguard.Revise
	}
	kind := ""
	if req.IsModify {
		for _, row := range firstArrayObjectsByKeys(rawPending, "oso") {
			if strings.TrimLeft(mapFirstString(row, "ord_no"), "0") == strings.TrimLeft(req.OrderNo, "0") && normalizeStockCode(mapFirstString(row, "stk_cd")) == normalizeStockCode(req.StockCode) {
				kind = kiwoomOriginalOrderKind(mapFirstString(row, "trde_tp"))
			}
		}
	}
	ctx, err := orderWindowContext(c, d, "kiwoom", "kr", venue, kind, op)
	if err != nil {
		return nil, err
	}
	responseRaw, raw, err := d.Kiwoom.Call(ctx, profile, "/api/dostk/ordr", apiID, body)
	err = preserveCommonOrderResponse(d, responseRaw, err)
	if err != nil {
		return nil, err
	}
	if registeredStop {
		if err := stop.Ledger.change(stop.OperationID, func(record *stopRecord) error {
			if record.Command.Scope != stop.Scope || !record.Attempted {
				return errors.New("unverified Kiwoom cancellation attempt")
			}
			record.KiwoomAck = append(json.RawMessage(nil), responseRaw...)
			return nil
		}); err != nil {
			return nil, err
		}
	}
	return fiber.Map{
		"status":   "success",
		"success":  true,
		"order_no": req.OrderNo,
		"message":  message,
		"kiwoom":   raw,
	}, nil
}

func kiwoomEvaluationBalance(c *fiber.Ctx, d *Deps, profile string) ([]byte, map[string]any, error) {
	if d.Kiwoom == nil || !d.Kiwoom.Available(profile) {
		return nil, nil, fmt.Errorf("kiwoom credentials not configured")
	}
	raw, err := kiwoomDomesticPages(c.UserContext(), d.Kiwoom, profile, "kt00018",
		map[string]any{"qry_tp": "2", "dmst_stex_tp": "KRX"}, "acnt_evlt_remn_indv_tot")
	return nil, raw, err
}

// kt00001.entr is current KRW deposit (workbook B28:G28), not D+2
// estimated cash or buying power. kt00018.tot_evlt_amt is securities value.
// Total valuation adds d2_entra (B89:G89), so unsettled buys are counted once.
// Keep a failed/missing leg unknown and out of the complete account cache.
func kiwoomAddDeposit(c *fiber.Ctx, d *Deps, profile string, raw map[string]any, summary fiber.Map) error {
	summary["settlement_deposit"], summary["settlement_deposit_state"] = nil, "unavailable"
	summary["deposit"], summary["total_eval"] = nil, nil
	summary["cash_state"], summary["valuation_status"] = "unavailable", "partial"
	_, cash, err := d.Kiwoom.Call(c.UserContext(), profile, "/api/dostk/acnt", "kt00001", map[string]any{"qry_tp": "3"})
	if err != nil {
		logBrokerReadFailure("kiwoom", "kt00001", err)
		return err
	}
	addSettlementDeposit(summary, cash, "d2_entra")
	deposit, valid := portfolioRequiredNumber(cash, "entr")
	if !valid {
		return fmt.Errorf("kiwoom deposit unavailable")
	}
	summary["deposit"], summary["cash_state"] = deposit, "actual"
	settlementDeposit, valid := portfolioRequiredNumber(cash, "d2_entra")
	if !valid {
		return fmt.Errorf("kiwoom D+2 deposit unavailable")
	}
	summarySource := firstObjectByKeys(raw, "acnt_evlt_remn_tot", "output", "data")
	if summarySource == nil {
		summarySource = raw
	}
	evaluation, valid := portfolioRequiredNumber(summarySource, "tot_evlt_amt")
	if !valid {
		return fmt.Errorf("kiwoom evaluation unavailable")
	}
	summary["total_eval"] = evaluation + settlementDeposit
	summary["valuation_status"] = "complete"
	return nil
}

func kiwoomNormalizeBalance(raw map[string]any) ([]fiber.Map, fiber.Map, error) {
	summarySource := firstObjectByKeys(raw, "acnt_evlt_remn_tot", "output", "data")
	if summarySource == nil {
		summarySource = raw
	}
	holdingsSource := firstArrayObjectsByKeys(raw, "acnt_evlt_remn_indv_tot", "output1", "items")
	holdings := make([]fiber.Map, 0, len(holdingsSource))
	for _, item := range holdingsSource {
		quantity, err := mapFirstRequiredInt(item, "rmnd_qty", "qty", "quantity")
		if err != nil {
			return nil, nil, err
		}
		holdings = append(holdings, fiber.Map{
			"stock_code":    normalizeDomesticStockCode(mapFirstString(item, "stk_cd", "stock_code")),
			"stock_name":    mapFirstString(item, "stk_nm", "stock_name"),
			"quantity":      quantity,
			"avg_price":     mapFirstOptionalInt(item, "pur_pric", "avg_price"),
			"current_price": mapFirstOptionalInt(item, "cur_prc", "current_price"),
			"eval_amount":   mapFirstOptionalInt(item, "evlt_amt"),
			"profit_loss":   mapFirstOptionalInt(item, "evltv_prft", "profit_loss"),
			"profit_rate":   mapFirstOptionalFloat(item, "prft_rt", "profit_rate"),
		})
	}
	return holdings, fiber.Map{
		"settlement_deposit":       nil,
		"settlement_deposit_state": "unavailable",
		"purchase_amount":          mapFirstOptionalInt(summarySource, "tot_pur_amt", "purchase_amount"),
		"eval_amount":              mapFirstOptionalInt(summarySource, "tot_evlt_amt"),
		"profit_loss":              mapFirstOptionalInt(summarySource, "tot_evlt_pl", "profit_loss"),
	}, nil
}

func kiwoomNormalizePendingOrders(raw map[string]any) ([]fiber.Map, error) {
	items := firstArrayObjectsByKeys(raw, "oso", "orders", "output", "output1")
	orders := make([]fiber.Map, 0, len(items))
	for _, item := range items {
		numbers, err := mapFirstRequiredInts(item, []string{"ord_qty", "order_qty"}, []string{"ord_pric", "order_price"},
			[]string{"cntr_qty", "ccld_qty", "filled_qty"}, []string{"oso_qty", "unfilled_qty"})
		if err != nil {
			return nil, err
		}
		orders = append(orders, fiber.Map{
			"venue":        kiwoomOrderVenue(item),
			"order_no":     mapFirstString(item, "ord_no", "order_no"),
			"stock_code":   normalizeDomesticStockCode(mapFirstString(item, "stk_cd", "stock_code")),
			"stock_name":   mapFirstString(item, "stk_nm", "stock_name"),
			"order_type":   firstNonEmptyString(mapFirstString(item, "io_tp_nm", "order_type"), strings.TrimSpace(mapFirstString(item, "trde_tp", "order_side"))),
			"order_qty":    numbers[0],
			"order_price":  numbers[1],
			"filled_qty":   numbers[2],
			"unfilled_qty": numbers[3],
			"order_time":   mapFirstString(item, "tm", "order_time"),
		})
	}
	return orders, nil
}

func kiwoomNormalizeOrderHistory(raw map[string]any) ([]fiber.Map, error) {
	items := firstArrayObjectsByKeys(raw, "filled_orders", "ccld", "output", "output1", "orders")
	orders := make([]fiber.Map, 0, len(items))
	for _, item := range items {
		numbers, err := mapFirstRequiredInts(item, []string{"ccld_qty", "filled_qty"}, []string{"ord_qty", "order_qty"},
			[]string{"oso_qty", "unfilled_qty"}, []string{"ord_pric", "order_price"})
		if err != nil {
			return nil, err
		}
		filledQty, orderQty, unfilledQty, orderPrice := numbers[0], numbers[1], numbers[2], numbers[3]
		// E08: a cancelled order legitimately has oso_qty=0. Do not resurrect it
		// as an outstanding remainder; preserve the broker's actual quantity.
		avgPrice, ok := mapFirstOptionalInt(item, "avg_pric", "avg_price").(int)
		if !ok || avgPrice == 0 {
			avgPrice, err = mapFirstRequiredInt(item, "ccld_pric", "filled_price", "order_price")
			if err != nil {
				return nil, err
			}
		}
		order := fiber.Map{
			"order_no":            mapFirstString(item, "ord_no", "order_no"),
			"original_order_no":   mapFirstString(item, "ori_ord", "orig_ord_no", "original_order_no"),
			"stock_code":          normalizeDomesticStockCode(mapFirstString(item, "stk_cd", "stock_code")),
			"stock_name":          mapFirstString(item, "stk_nm", "stock_name"),
			"order_type":          firstNonEmptyString(mapFirstString(item, "io_tp_nm", "order_type"), strings.TrimSpace(mapFirstString(item, "trde_tp", "order_side"))),
			"order_qty":           orderQty,
			"order_price":         orderPrice,
			"avg_price":           avgPrice,
			"total_filled_amount": avgPrice * filledQty,
			"filled_qty":          filledQty,
			"unfilled_qty":        unfilledQty,
			"order_date":          mapFirstString(item, "ord_dt", "order_date"),
			"order_time":          mapFirstString(item, "tm", "order_time"),
			"cancelled":           strings.Contains(mapFirstString(item, "ord_stat", "status"), "취소"),
			"status":              firstNonEmptyString(mapFirstString(item, "ord_stat", "status"), "filled"),
		}
		// AU-W-COST-F3: ka10076 체결요청 per-order 당일매매수수료/세금 (KRW). Absent
		// fields stay absent; the watch-bot then keeps its estimate.
		addSettledOrderCost(order, mapFirstOptionalInt(item, "tdy_trde_cmsn"), mapFirstOptionalInt(item, "tdy_trde_tax"))
		orders = append(orders, order)
	}
	return orders, nil
}

// addSettledOrderCost adds the broker's per-order settled commission and tax
// (whole KRW) when the response carries them.
func addSettledOrderCost(order fiber.Map, fee, tax any) {
	if value, ok := fee.(int); ok {
		order["fee_amount"] = max(value, -value)
	}
	if value, ok := tax.(int); ok {
		order["tax_amount"] = max(value, -value)
	}
}

// Shared broker field-pick helpers: walk a raw map trying each candidate key in
// order and return the first present/non-empty value. Used by BOTH the kiwoom and
// LS domestic normalizers (they share the "try several raw field names" pattern;
// only the key lists differ). The low-level coercion primitives further below
// (kiwoomLoose{String,Int,Float}) back these pickers.
func firstObjectByKeys(raw map[string]any, keys ...string) map[string]any {
	for _, key := range keys {
		if value, ok := raw[key]; ok {
			switch typed := value.(type) {
			case map[string]any:
				return typed
			case []any:
				if len(typed) == 0 {
					continue
				}
				if object, ok := typed[0].(map[string]any); ok {
					return object
				}
			}
		}
	}
	return nil
}

func firstArrayObjectsByKeys(raw map[string]any, keys ...string) []map[string]any {
	for _, key := range keys {
		if value, ok := raw[key]; ok {
			switch typed := value.(type) {
			case []any:
				rows := make([]map[string]any, 0, len(typed))
				for _, item := range typed {
					if object, ok := item.(map[string]any); ok {
						rows = append(rows, object)
					}
				}
				if len(rows) > 0 {
					return rows
				}
			case map[string]any:
				return []map[string]any{typed}
			}
		}
	}
	return nil
}

func mapFirstString(raw map[string]any, keys ...string) string {
	for _, key := range keys {
		if value, ok := raw[key]; ok {
			if text := kiwoomLooseString(value); text != "" {
				return text
			}
		}
	}
	return ""
}

// mapFirstOptionalInt / mapFirstOptionalFloat read the first non-blank alias.
// Missing, blank or non-numeric values stay nil; they are never confirmed as 0.
func mapFirstOptionalInt(raw map[string]any, keys ...string) any {
	for _, key := range keys {
		if value, ok := raw[key]; ok && kiwoomLooseString(value) != "" {
			return parseIntOptional(value)
		}
	}
	return nil
}

func mapFirstOptionalFloat(raw map[string]any, keys ...string) any {
	for _, key := range keys {
		if value, ok := raw[key]; ok && kiwoomLooseString(value) != "" {
			return parseFloat64Optional(value)
		}
	}
	return nil
}

// mapFirstRequiredInt is for quantities and order prices that decide a row's meaning.
func mapFirstRequiredInt(raw map[string]any, keys ...string) (int, error) {
	if parsed, ok := mapFirstOptionalInt(raw, keys...).(int); ok {
		return parsed, nil
	}
	return 0, fmt.Errorf("required number %s is missing or invalid", keys[0])
}

// mapFirstRequiredInts reads several required aliases groups in order.
func mapFirstRequiredInts(raw map[string]any, groups ...[]string) ([]int, error) {
	out := make([]int, len(groups))
	for index, keys := range groups {
		parsed, err := mapFirstRequiredInt(raw, keys...)
		if err != nil {
			return nil, err
		}
		out[index] = parsed
	}
	return out, nil
}

func kiwoomLooseString(value any) string {
	switch typed := value.(type) {
	case string:
		return strings.TrimSpace(typed)
	case fmt.Stringer:
		return strings.TrimSpace(typed.String())
	case float64:
		if math.Mod(typed, 1) == 0 {
			return strconv.FormatInt(int64(typed), 10)
		}
		return strconv.FormatFloat(typed, 'f', -1, 64)
	case int:
		return strconv.Itoa(typed)
	case int64:
		return strconv.FormatInt(typed, 10)
	default:
		return ""
	}
}

func kiwoomLooseInt(value any) int64 {
	switch typed := value.(type) {
	case float64:
		return int64(typed)
	case int:
		return int64(typed)
	case int64:
		return typed
	case string:
		cleaned := strings.ReplaceAll(strings.TrimSpace(typed), ",", "")
		if cleaned == "" {
			return 0
		}
		parsed, _ := strconv.ParseInt(cleaned, 10, 64)
		return parsed
	default:
		return 0
	}
}

func kiwoomLooseFloat(value any) float64 {
	switch typed := value.(type) {
	case float64:
		return typed
	case int:
		return float64(typed)
	case int64:
		return float64(typed)
	case string:
		cleaned := strings.ReplaceAll(strings.TrimSpace(typed), ",", "")
		parsed, _ := strconv.ParseFloat(cleaned, 64)
		return parsed
	default:
		return 0
	}
}

func mustJSON(value fiber.Map) []byte {
	encoded, _ := json.Marshal(value)
	return encoded
}

func (b kiwoomBroker) ProductOrder(c *fiber.Ctx, d *Deps, product BrokerProduct, operation string, kis fiber.Handler) error {
	if product != OverseasStock {
		return unsupportedProduct(c, b.Name(), product, operation)
	}
	return handleOverseasBrokerOrder(c, d, b, operation)
}

func (b kiwoomBroker) ProductAccount(c *fiber.Ctx, d *Deps, product BrokerProduct, operation string, kis fiber.Handler) error {
	if product != OverseasStock {
		return unsupportedProduct(c, b.Name(), product, operation)
	}
	return handleOverseasBrokerAccount(c, d, b, operation)
}

// kiwoomPagesInProgress reports a paged account query that has not finished yet.
// Nothing partial is returned with it: pages of one query are never joined across
// separate runs, because the account can change between runs and the pieces would
// describe different moments.
type kiwoomPagesInProgress struct {
	Received int
	Cause    error
}

func (e *kiwoomPagesInProgress) Error() string {
	return fmt.Sprintf("조회 진행 중: %d쪽 수신", e.Received)
}
func (e *kiwoomPagesInProgress) Unwrap() error        { return e.Cause }
func (e *kiwoomPagesInProgress) InProgressPages() int { return e.Received }

// kiwoomProgressMessage gives the user-facing text for an in-progress read.
func kiwoomProgressMessage(err error) (string, bool) {
	var progress *kiwoomPagesInProgress
	if errors.As(err, &progress) {
		return fmt.Sprintf("증권사 조회가 진행 중입니다(%d쪽 수신). 잠시 후 다시 표시됩니다.", progress.Received), true
	}
	return "", false
}

const (
	kiwoomAccountMaxPages = 20
	kiwoomLedgerMaxPages  = 100
	// Reuse of a finished single-run result. Balance: about one refresh interval.
	// Ledger: longer than the 5 minute daily refresh cooldown so a walk that ended
	// after one refresh gave up is still delivered to the next one.
	kiwoomBalanceResultTTL = 45 * time.Second
	kiwoomLedgerResultTTL  = 10 * time.Minute
	kiwoomPageWalkAttempts = 3
	kiwoomPerPageJobBudget = 5 * time.Second
)

// Cause: Kiwoom allows 1 request/second for domestic account TRs (notice 68,
// 2026-11-12 18:00), so a 20-page balance needs 20+ seconds while a refresh has a
// fixed 25 s budget shared with other account TRs. The walk therefore runs as one
// uninterrupted job that outlives the request that started it; later requests join
// it. The result is published only when that single run reached the last page.
type kiwoomPageJob struct {
	done     chan struct{}
	pages    atomic.Int32
	result   map[string]any
	err      error
	finished time.Time
}

var kiwoomPageJobs = struct {
	sync.Mutex
	walks map[string]*kiwoomPageJob
}{walks: map[string]*kiwoomPageJob{}}

func kiwoomPageJobKey(client *kiwoom.Client, profile, tr, rowsKey string, body map[string]any) string {
	encoded, _ := json.Marshal(body)
	return fmt.Sprintf("%p|%s|%s|%s|%s", client, profile, tr, rowsKey, encoded)
}

func kiwoomPendingPages(ctx context.Context, client *kiwoom.Client, profile string) (map[string]any, error) {
	return kiwoomDomesticPages(ctx, client, profile, "ka10075",
		map[string]any{"all_stk_tp": "0", "trde_tp": "0", "stex_tp": "0", "stk_cd": ""}, "oso")
}

// Stop reconciliation keeps each native side and order-number field, including
// the acknowledgement quantity. The desktop aggregators normalize these rows
// for display and are not evidence for an order mutation.
func kiwoomStopAccountMatches(d *Deps, scope stopScope) bool {
	if d.Auth == nil || d.Kiwoom == nil || scope.Provider != "kiwoom" {
		return false
	}
	cfg := d.Auth.Config()
	return cfg != nil && cfg.KiwoomProdAccount == scope.Account
}

func kiwoomStopPages(ctx context.Context, d *Deps, scope stopScope, history bool, venue string) ([][]byte, error) {
	if !kiwoomStopAccountMatches(d, scope) {
		return nil, errors.New("Kiwoom execution account mismatch")
	}
	tr := "ka10075"
	body := map[string]any{"all_stk_tp": "1", "trde_tp": "1", "stex_tp": "0", "stk_cd": scope.Symbol}
	if history {
		if venue != "KRX" && venue != "NXT" {
			return nil, errors.New("Kiwoom stop history exchange unavailable")
		}
		tr = "kt00007"
		body = map[string]any{"ord_dt": scope.TradingDate, "qry_tp": "1", "stk_bond_tp": "1",
			"sell_tp": "1", "stk_cd": scope.Symbol, "fr_ord_no": "", "dmst_stex_tp": venue}
	}
	seen := map[string]bool{"": true}
	key := ""
	var pages [][]byte
	for len(pages) < kisPortfolioMaxPages {
		raw, _, next, err := d.Kiwoom.CallWithContinuation(ctx, "prod", "/api/dostk/acnt", tr, body, key)
		if err != nil {
			return pages, err
		}
		pages = append(pages, raw)
		if !next.More {
			return pages, nil
		}
		if seen[next.NextKey] {
			return pages, errors.New("Kiwoom stop query repeated a cursor")
		}
		key = next.NextKey
		seen[key] = true
	}
	return pages, errors.New("Kiwoom stop query incomplete")
}

// The result is complete or an error; a partial result is never returned.
func kiwoomDomesticPages(ctx context.Context, client *kiwoom.Client, profile, tr string, body map[string]any, rowsKey string, onPage ...func()) (map[string]any, error) {
	if client == nil {
		return nil, fmt.Errorf("조회 실패")
	}
	if tr == "ka10075" {
		// Pending orders feed cancel/modify; each caller reads its own fresh walk
		// (never a walk that started before the request).
		var pages atomic.Int32
		out, err := kiwoomWalkPages(ctx, client, profile, tr, body, rowsKey, kiwoomAccountMaxPages, &pages)
		if err == nil {
			for i := int32(0); i < pages.Load(); i++ {
				for _, observe := range onPage {
					observe()
				}
			}
		}
		return out, err
	}
	return kiwoomSharedPages(ctx, client, profile, tr, body, rowsKey, kiwoomAccountMaxPages, kiwoomBalanceResultTTL, onPage...)
}

func kiwoomSharedPages(ctx context.Context, client *kiwoom.Client, profile, tr string, body map[string]any, rowsKey string, maxPages int, ttl time.Duration, onPage ...func()) (map[string]any, error) {
	out, _, err := kiwoomSharedPagesObserved(ctx, nil, client, profile, tr, body, rowsKey, maxPages, ttl, onPage...)
	return out, err
}

// kiwoomSharedPagesObserved also returns when the broker response was actually
// received (the job's completion). A result delivered later than that — a job that
// finished after its requester gave up — keeps that time, never the delivery time.
// clock stamps the completion (the starting caller's clock; time.Now in production).
func kiwoomSharedPagesObserved(ctx context.Context, clock func() time.Time, client *kiwoom.Client, profile, tr string, body map[string]any, rowsKey string, maxPages int, ttl time.Duration, onPage ...func()) (map[string]any, time.Time, error) {
	if clock == nil {
		clock = time.Now
	}
	if client == nil {
		return nil, time.Time{}, fmt.Errorf("조회 실패")
	}
	key := kiwoomPageJobKey(client, profile, tr, rowsKey, body)
	kiwoomPageJobs.Lock()
	job := kiwoomPageJobs.walks[key]
	if job != nil {
		select {
		case <-job.done:
			if job.err != nil || time.Since(job.finished) >= ttl {
				delete(kiwoomPageJobs.walks, key)
				job = nil
			}
		default:
		}
	}
	if job == nil {
		job = &kiwoomPageJob{done: make(chan struct{})}
		kiwoomPageJobs.walks[key] = job
		go func() {
			jobCtx, cancel := context.WithTimeout(context.Background(), time.Duration(maxPages)*kiwoomPerPageJobBudget)
			defer cancel()
			result, err := kiwoomWalkPages(jobCtx, client, profile, tr, body, rowsKey, maxPages, &job.pages)
			kiwoomPageJobs.Lock()
			job.result, job.err, job.finished = result, err, clock()
			if err != nil && kiwoomPageJobs.walks[key] == job {
				delete(kiwoomPageJobs.walks, key)
			}
			kiwoomPageJobs.Unlock()
			close(job.done)
		}()
	}
	kiwoomPageJobs.Unlock()
	select {
	case <-job.done:
	case <-ctx.Done():
		return nil, time.Time{}, &kiwoomPagesInProgress{Received: int(job.pages.Load()), Cause: ctx.Err()}
	}
	if job.err != nil {
		return nil, time.Time{}, job.err
	}
	// Delivered: a later request reads fresh. Only a result nobody was waiting
	// for (finished after the requester gave up) stays available, until its TTL.
	kiwoomPageJobs.Lock()
	if kiwoomPageJobs.walks[key] == job {
		delete(kiwoomPageJobs.walks, key)
	}
	kiwoomPageJobs.Unlock()
	out := make(map[string]any, len(job.result))
	for k, v := range job.result {
		out[k] = v
	}
	out[rowsKey] = append([]any(nil), job.result[rowsKey].([]any)...)
	for i := int32(0); i < job.pages.Load(); i++ {
		for _, observe := range onPage {
			observe()
		}
	}
	return out, job.finished, nil
}

// kiwoomPageSummary is every top-level field of a page except its rows and the
// per-response message. Totals must be the same on every page of one query; a
// difference means the account changed during the walk.
func kiwoomPageSummary(raw map[string]any, rowsKey string) string {
	summary := make(map[string]any, len(raw))
	for k, v := range raw {
		if k == rowsKey || k == "return_msg" {
			continue
		}
		summary[k] = v
	}
	encoded, _ := json.Marshal(summary)
	return string(encoded)
}

// kiwoomWalkPages reads one query from the first page to the last in a single run.
// If the page totals change between pages the walk restarts from page 1 (bounded).
func kiwoomWalkPages(ctx context.Context, client *kiwoom.Client, profile, tr string, body map[string]any, rowsKey string, maxPages int, pages *atomic.Int32) (map[string]any, error) {
	for attempt := 0; attempt < kiwoomPageWalkAttempts; attempt++ {
		pages.Store(0)
		var first map[string]any
		firstSummary := ""
		rows := []any{}
		key := ""
		seen, seenRows := map[string]bool{"": true}, map[string]bool{}
		changed := false
		for page := 0; page < maxPages; page++ {
			_, raw, cont, err := client.CallWithContinuation(ctx, profile, "/api/dostk/acnt", tr, body, key)
			if err != nil {
				return nil, err
			}
			values, ok := raw[rowsKey].([]any)
			// ka10075 oso is optional (Required N); an absent list on success is empty.
			if _, exists := raw[rowsKey]; tr == "ka10075" && rowsKey == "oso" && !exists {
				values, ok = []any{}, true
			}
			if !ok {
				return nil, fmt.Errorf("조회 실패")
			}
			for _, value := range values {
				if _, ok := value.(map[string]any); !ok {
					return nil, fmt.Errorf("조회 실패")
				}
			}
			signature, _ := json.Marshal(values)
			if len(values) > 0 && seenRows[string(signature)] {
				return nil, fmt.Errorf("조회 미완료")
			}
			seenRows[string(signature)] = true
			summary := kiwoomPageSummary(raw, rowsKey)
			if first == nil {
				first, firstSummary = raw, summary
			} else if summary != firstSummary {
				changed = true
				break
			}
			rows = append(rows, values...)
			pages.Add(1)
			if !cont.More {
				first[rowsKey] = rows
				return first, nil
			}
			if seen[cont.NextKey] {
				return nil, fmt.Errorf("조회 미완료")
			}
			seen[cont.NextKey], key = true, cont.NextKey
		}
		if !changed {
			return nil, fmt.Errorf("조회 미완료")
		}
	}
	return nil, fmt.Errorf("조회 불일치: 쪽 사이에 계좌 합계가 바뀌어 %d회 다시 시도했으나 일치하지 않음", kiwoomPageWalkAttempts)
}

func kiwoomOrderVenue(row map[string]any) string {
	if strings.EqualFold(mapFirstString(row, "sor_yn"), "Y") {
		return "SOR"
	}
	switch mapFirstString(row, "stex_tp") {
	case "1":
		return "KRX"
	case "2":
		return "NXT"
	}
	switch venue := strings.TrimSpace(mapFirstString(row, "stex_tp_txt")); venue {
	case "KRX", "NXT":
		return venue
	}
	return ""
}

func kiwoomOriginalVenue(raw map[string]any, orderNo, stockCode string) (string, error) {
	venue := ""
	for _, row := range firstArrayObjectsByKeys(raw, "oso") {
		if strings.TrimLeft(mapFirstString(row, "ord_no"), "0") != strings.TrimLeft(orderNo, "0") || normalizeDomesticStockCode(mapFirstString(row, "stk_cd")) != normalizeDomesticStockCode(stockCode) {
			continue
		}
		candidate := kiwoomOrderVenue(row)
		remaining, err := mapFirstRequiredInt(row, "oso_qty")
		if venue != "" || candidate == "" || err != nil || remaining <= 0 {
			return "", fmt.Errorf("원주문 확인 실패")
		}
		venue = candidate
	}
	if venue == "" {
		return "", fmt.Errorf("원주문 확인 실패")
	}
	return venue, nil
}

// kt10002 inherits the original type; ka10075 trde_tp is its output label.
// Current official order codes (62 was removed) are deliberately exhaustive.
func kiwoomOriginalOrderKind(label string) string {
	for code, name := range map[string]string{
		"0": "보통", "3": "시장가", "5": "조건부지정가", "6": "최유리지정가", "7": "최우선지정가",
		"10": "보통(IOC)", "13": "시장가(IOC)", "16": "최유리(IOC)", "20": "보통(FOK)", "23": "시장가(FOK)", "26": "최유리(FOK)",
		"28": "스톱지정가", "29": "중간가", "30": "중간가(IOC)", "31": "중간가(FOK)",
		"40": "보통(GTP)", "46": "최유리(GTP)", "47": "최우선(GTP)", "61": "장시작전시간외", "81": "장마감후시간외",
	} {
		if label == code || label == name {
			return code
		}
	}
	return map[string]string{"지정가": "0", "장전시간외": "61", "장후시간외": "81"}[label]
}
