package handlers

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/toss"
)

func tossAccountInfo(c *fiber.Ctx, d *Deps, profile string) error {
	if d.Toss == nil || !d.Toss.Available(profile) {
		return errJSON(c, fiber.StatusServiceUnavailable, "toss credentials not configured")
	}
	account, err := d.Toss.Account(c.Context(), profile)
	if err != nil {
		logBrokerReadFailure("toss", "TOSS-ACCOUNT-INFO", err)
		return errJSON(c, fiber.StatusBadGateway, "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.")
	}
	return c.JSON(successEnvelope("TOSS-ACCOUNT-INFO", fiber.Map{
		"account_no":              maskAccount(account.AccountNo),
		"account_no_full":         maskAccount(account.AccountNo),
		"account_type":            account.AccountType,
		"account_seq":             account.AccountSeq,
		"prod_code":               "",
		"is_vps":                  false,
		"mode":                    "prod",
		"provider":                "toss",
		"provider_display":        executionProviderDisplay("toss"),
		"account_profile":         normalizeExecutionProfile(profile),
		"account_profile_display": executionProfileDisplay(profile),
	}))
}

func tossBalance(c *fiber.Ctx, d *Deps, profile string) error {
	cacheKey := marketCacheKey("order-account", user(c), executionTradeMode(c, d), "toss", normalizeExecutionProfile(profile), "balance")
	_, summary, observedAt, err := tossAccountRead(c, d, profile)
	if err != nil {
		logBrokerReadFailure("toss", "TOSS-HOLDINGS", err)
		if entry, ok := loadStaleMarketCache(cacheKey); ok {
			stale := cloneMarketPayload(entry.payload)
			clearStaleSettlementDeposit(stale)
			stale["stale"] = true
			stale["stale_reason"], stale["status"] = "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.", "error"
			return c.Status(fiber.StatusBadGateway).JSON(stale)
		}
		return errJSON(c, fiber.StatusBadGateway, "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.")
	}
	summary["cached_at"] = observedAt.Format(time.RFC3339Nano)
	result := successEnvelope("TOSS-HOLDINGS", summary)
	// Preserve the last success for failures; normal balance requests still fetch.
	storeMarketCache(cacheKey, "TOSS-HOLDINGS", result, 0, orderAccountCacheStaleTTL)
	return c.JSON(cloneMarketPayload(result))
}

func tossHoldings(c *fiber.Ctx, d *Deps, profile string) error {
	holdings, _, _, err := tossAccountRead(c, d, profile)
	if err != nil {
		logBrokerReadFailure("toss", "TOSS-HOLDINGS", err)
		return errJSON(c, fiber.StatusBadGateway, "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.")
	}
	return c.JSON(successEnvelope("TOSS-HOLDINGS", holdings))
}

func tossBuyable(c *fiber.Ctx, d *Deps, profile string, code string, requestPrice int) error {
	if d.Toss == nil || !d.Toss.Available(profile) {
		return errJSON(c, fiber.StatusServiceUnavailable, "toss credentials not configured")
	}
	cacheKey := marketCacheKey("buyable", user(c), "prod", "toss", normalizeExecutionProfile(profile), code, c.Query("price", "0"))
	if entry, ok := loadFreshMarketCache(cacheKey); ok {
		return c.JSON(cloneMarketPayload(entry.payload))
	}
	_, raw, err := d.Toss.Call(
		c.Context(),
		profile,
		http.MethodGet,
		"/api/v1/buying-power?currency=KRW",
		nil,
		true,
	)
	if err != nil {
		logBrokerReadFailure("toss", "TOSS-BUYING-POWER", err)
		if entry, ok := loadStaleMarketCache(cacheKey); ok {
			stale := cloneMarketPayload(entry.payload)
			stale["stale"] = true
			stale["stale_reason"], stale["status"] = "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.", "error"
			return c.Status(fiber.StatusBadGateway).JSON(stale)
		}
		return errJSON(c, fiber.StatusBadGateway, "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.")
	}
	result := asMap(raw["result"])
	amount, valid := portfolioRequiredNumber(result, "cashBuyingPower")
	out := successEnvelope("TOSS-BUYING-POWER", domesticCashBuyable(code, requestPrice, amount, valid))
	storeMarketCache(cacheKey, "TOSS-BUYING-POWER", out, buyableCacheTTL, buyableCacheStaleTTL)
	return c.JSON(cloneMarketPayload(out))
}

func tossPending(c *fiber.Ctx, d *Deps, profile string) error {
	cacheKey := marketCacheKey("order-pending", user(c), executionTradeMode(c, d), "toss", normalizeExecutionProfile(profile))
	scope := executionScopeMode(executionTradeMode(c, d), "toss", profile)
	if entry, ok := loadFreshMarketCache(cacheKey); ok {
		return c.JSON(mergeOptimisticPending(user(c), scope, cloneMarketPayload(entry.payload), reconcileMergeContext{d, executionProvider(c, d), executionProfile(c, d), "kr"}))
	}
	orders, raw, err := tossFetchOpenOrders(c, d, profile)
	if err != nil {
		logBrokerReadFailure("toss", "TOSS-ORDERS-OPEN", err)
		if entry, ok := loadStaleMarketCache(cacheKey); ok {
			stale := mergeOptimisticPending(user(c), scope, cloneMarketPayload(entry.payload), reconcileMergeContext{d, executionProvider(c, d), executionProfile(c, d), "kr"})
			stale["stale"] = true
			stale["stale_reason"], stale["status"] = "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.", "error"
			return c.Status(fiber.StatusBadGateway).JSON(stale)
		}
		return errJSON(c, fiber.StatusBadGateway, "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.")
	}
	_ = raw
	out := successEnvelope("TOSS-ORDERS-OPEN", fiber.Map{
		"orders":      orders,
		"total_count": len(orders),
	})
	out = mergeOptimisticPending(user(c), scope, out, reconcileMergeContext{d, executionProvider(c, d), executionProfile(c, d), "kr"})
	storeMarketCache(cacheKey, "TOSS-ORDERS-OPEN", out, pendingOrdersCacheTTL, pendingOrdersCacheStaleTTL)
	return c.JSON(cloneMarketPayload(out))
}

func tossOrderHistory(c *fiber.Ctx, d *Deps, profile string) error {
	cacheKey := marketCacheKey("order-history", user(c), executionTradeMode(c, d), "toss", normalizeExecutionProfile(profile), c.Query("date_from"), c.Query("date_to"))
	if entry, ok := loadFreshMarketCache(cacheKey); ok {
		return c.JSON(cloneMarketPayload(entry.payload))
	}
	openOrders, _, err := tossFetchOrders(c, d, profile, "OPEN")
	if err != nil {
		logBrokerReadFailure("toss", "TOSS-ORDERS-HISTORY", err)
		if entry, ok := loadStaleMarketCache(cacheKey); ok {
			stale := cloneMarketPayload(entry.payload)
			stale["stale"] = true
			stale["stale_reason"], stale["status"] = "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.", "error"
			return c.Status(fiber.StatusBadGateway).JSON(stale)
		}
		return errJSON(c, fiber.StatusBadGateway, "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.")
	}
	closedOrders, _, err := tossFetchOrders(c, d, profile, "CLOSED")
	if err != nil {
		logBrokerReadFailure("toss", "TOSS-ORDERS-HISTORY", err)
		if entry, ok := loadStaleMarketCache(cacheKey); ok {
			stale := cloneMarketPayload(entry.payload)
			stale["stale"] = true
			stale["stale_reason"], stale["status"] = "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.", "error"
			return c.Status(fiber.StatusBadGateway).JSON(stale)
		}
		return errJSON(c, fiber.StatusBadGateway, "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.")
	}
	byOrder := make(map[string]fiber.Map, len(openOrders)+len(closedOrders))
	for _, order := range openOrders {
		byOrder[asString(order["order_no"])] = order
	}
	for _, order := range closedOrders {
		byOrder[asString(order["order_no"])] = order
	}
	orders := make([]fiber.Map, 0, len(byOrder))
	for _, order := range byOrder {
		orders = append(orders, order)
	}
	sort.Slice(orders, func(i, j int) bool {
		return asString(orders[i]["order_no"]) < asString(orders[j]["order_no"])
	})
	out := successEnvelope("TOSS-ORDERS-HISTORY", fiber.Map{
		"orders":      orders,
		"total_count": len(orders),
		"note":        "토스 공식 주문 목록의 OPEN 전건과 CLOSED cursor 전 페이지를 합친 주문이력입니다.",
	})
	storeMarketCache(cacheKey, "TOSS-ORDERS-HISTORY", out, orderHistoryCacheTTL, orderHistoryCacheStaleTTL)
	return c.JSON(cloneMarketPayload(out))
}

func tossOrderAccount(c *fiber.Ctx, d *Deps, profile string) error {
	cacheKey := marketCacheKey("order-account", user(c), executionTradeMode(c, d), "toss", normalizeExecutionProfile(profile))
	if entry, ok := loadFreshMarketCache(cacheKey); ok {
		return c.JSON(cloneMarketPayload(entry.payload))
	}
	holdings, summary, observedAt, err := tossAccountRead(c, d, profile)
	if err != nil {
		logBrokerReadFailure("toss", "TOSS-HOLDINGS", err)
		if entry, ok := loadStaleMarketCache(cacheKey); ok {
			stale := cloneMarketPayload(entry.payload)
			clearStaleSettlementDeposit(stale)
			stale["stale"] = true
			stale["stale_reason"], stale["status"] = "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.", "error"
			return c.Status(fiber.StatusBadGateway).JSON(stale)
		}
		return errJSON(c, fiber.StatusBadGateway, "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.")
	}
	result := successEnvelope("TOSS-HOLDINGS", fiber.Map{
		"cached_at":        observedAt.Format(time.RFC3339Nano),
		"deposit":          summary,
		"holdings":         holdings,
		"holdings_count":   len(holdings),
		"provider":         "toss",
		"provider_display": executionProviderDisplay("toss"),
		"account_profile":  normalizeExecutionProfile(profile),
	})
	storeMarketCache(cacheKey, "TOSS-HOLDINGS", result, orderAccountCacheTTL, orderAccountCacheStaleTTL)
	return c.JSON(cloneMarketPayload(result))
}

func executeTossOrder(c *fiber.Ctx, d *Deps, profile string, req brokerOrderExecuteRequest) (fiber.Map, error) {
	// A1: 알 수 없는 주문유형을 시장가로 조립하지 않는다(fail-closed).
	requestedType := strings.ToLower(strings.TrimSpace(req.OrderType))
	if requestedType != "limit" && requestedType != "market" {
		return nil, fiber.NewError(fiber.StatusBadRequest, "invalid_order_type")
	}
	capability := d.OrderAuthority.Capability("toss", profile, "kr", req.StockCode, req.Action, req.Intent)
	if capability.CalendarState != "KnownOpen" || len(capability.AllowedVenues) == 0 {
		return nil, fiber.NewError(400, "venue_unavailable_for_symbol")
	}
	if err := n18Check(d, orderguard.New); err != nil {
		return nil, err
	}
	if d.Toss == nil || !d.Toss.Available(profile) {
		return nil, fiber.NewError(400, "toss credentials not configured")
	}
	if req.Quantity <= 0 {
		return nil, fiber.NewError(400, "quantity must be positive")
	}
	side := "BUY"
	if strings.EqualFold(req.Action, "SELL") {
		side = "SELL"
	}
	orderType := "MARKET"
	body := map[string]any{
		"clientOrderId":         tossClientOrderID(c),
		"symbol":                normalizeDomesticStockCode(req.StockCode),
		"side":                  side,
		"orderType":             orderType,
		"timeInForce":           "DAY",
		"quantity":              strconv.Itoa(req.Quantity),
		"confirmHighValueOrder": true,
	}
	if requestedType == "limit" {
		orderType = "LIMIT"
		body["orderType"] = orderType
		body["price"] = strconv.Itoa(req.Price)
	}
	ctx, err := orderWindowContext(c, d, "toss", "kr", tossDomesticVenue(capability.AllowedVenues), orderType, orderguard.New)
	if err != nil {
		return nil, err
	}
	responseRaw, raw, err := d.Toss.Call(ctx, profile, http.MethodPost, "/api/v1/orders", body, true)
	err = preserveCommonOrderResponse(d, responseRaw, err)
	if err != nil {
		return nil, err
	}
	result := asMap(raw["result"])
	orderID := asString(result["orderId"])
	return fiber.Map{
		"status":  "success",
		"message": "주문이 접수되었습니다",
		"data": fiber.Map{
			"order_id": orderID,
			"status":   "submitted",
			"message":  "주문이 접수되었습니다",
		},
		"logs": []any{},
		"toss": raw,
	}, nil
}

// tossDomesticVenue는 capability의 실제 허용 거래소로 주문창 축을 좁힌다.
// NXT 비상장 종목이 15:30 이후 NXT 창을 타지 못하도록 KRX 단일 축을 쓴다.
func tossDomesticVenue(allowed []string) string {
	switch {
	case !containsVenue(allowed, "NXT"):
		return "KRX"
	case !containsVenue(allowed, "KRX"):
		return "NXT"
	default:
		return "SOR"
	}
}

func cancelTossOrder(c *fiber.Ctx, d *Deps, profile string, req brokerOrderCancelRequest) (fiber.Map, error) {
	if req.IsModify {
		if err := n18Check(d, orderguard.Revise); err != nil {
			return nil, err
		}
	}
	if d.Toss == nil || !d.Toss.Available(profile) {
		return nil, fiber.NewError(400, "toss credentials not configured")
	}
	if strings.TrimSpace(req.OrderNo) == "" {
		return nil, fiber.NewError(400, "order_no is required")
	}
	path := "/api/v1/orders/" + url.PathEscape(strings.TrimSpace(req.OrderNo)) + "/cancel"
	body := map[string]any{}
	message := "주문이 취소되었습니다"
	if req.IsModify {
		if req.Qty <= 0 {
			return nil, fiber.NewError(400, "qty is required for toss modify")
		}
		body = map[string]any{
			"orderType":             "MARKET",
			"quantity":              strconv.Itoa(req.Qty),
			"confirmHighValueOrder": true,
		}
		if req.Price > 0 {
			body["orderType"] = "LIMIT"
			body["price"] = strconv.Itoa(req.Price)
		}
		path = "/api/v1/orders/" + url.PathEscape(strings.TrimSpace(req.OrderNo)) + "/modify"
		message = "주문이 정정되었습니다"
	}
	op := orderguard.Cancel
	if req.IsModify {
		op = orderguard.Revise
	}
	// 정정은 종목의 실제 허용 거래소로 주문창 축을 좁힌다. 종목코드를 모르거나
	// 권한 계산기가 없으면 KRX 단일 축으로 fail-closed 한다(절대 SOR 아님).
	venue := "SOR"
	if req.IsModify {
		venue = "KRX"
		if code := strings.TrimSpace(req.StockCode); code != "" && d.OrderAuthority != nil {
			venue = tossDomesticVenue(d.OrderAuthority.Capability("toss", profile, "kr", code, "", "").AllowedVenues)
		}
	}
	ctx, err := orderWindowContext(c, d, "toss", "kr", venue, asString(body["orderType"]), op)
	if err != nil {
		return nil, err
	}
	responseRaw, raw, err := d.Toss.Call(ctx, profile, http.MethodPost, path, body, true)
	err = preserveCommonOrderResponse(d, responseRaw, err)
	if err != nil {
		return nil, err
	}
	return fiber.Map{
		"status":   "success",
		"success":  true,
		"order_no": req.OrderNo,
		"message":  message,
		"toss":     raw,
	}, nil
}

// tossAccountRead fetches holdings with cash and normalizes them; a malformed
// holdings response is a read failure like a transport error.
func tossAccountRead(c *fiber.Ctx, d *Deps, profile string) ([]fiber.Map, fiber.Map, time.Time, error) {
	raw, cash, observedAt, cashErr, err := tossHoldingsWithCash(c, d, profile)
	if err != nil {
		return nil, nil, time.Time{}, err
	}
	holdings, summary, err := tossNormalizeHoldings(raw, cash, cashErr)
	return holdings, summary, observedAt, err
}

func tossHoldingsWithCash(c *fiber.Ctx, d *Deps, profile string) (map[string]any, *int, time.Time, error, error) {
	if d.Toss == nil || !d.Toss.Available(profile) {
		return nil, nil, time.Time{}, nil, fmt.Errorf("toss credentials not configured")
	}
	_, raw, err := d.Toss.Call(c.Context(), profile, http.MethodGet, "/api/v1/holdings", nil, true)
	if err != nil {
		return nil, nil, time.Time{}, nil, err
	}
	// Retain the holdings receipt time when the optional cash lookup fails.
	observedAt := time.Now().UTC()
	amount, cashErr := tossKRWBuyingPower(c.Context(), d.Toss, profile)
	if cashErr != nil {
		return raw, nil, observedAt, cashErr, nil
	}
	return raw, &amount, time.Now().UTC(), nil, nil
}

// Buying power is orderable KRW cash, not withdrawable cash or a settled deposit.
// Keep upstream errors and response bodies out of account-facing partial reasons.
func tossKRWBuyingPower(ctx context.Context, client *toss.Client, profile string) (int, error) {
	amount, err := tossBuyingPower(ctx, client, profile, "KRW")
	if err != nil {
		return 0, err
	}
	if amount > float64(int(^uint(0)>>1)) || math.Trunc(amount) != amount {
		return 0, fmt.Errorf("KRW buying power amount missing or invalid")
	}
	return int(amount), nil
}

func tossBuyingPower(ctx context.Context, client *toss.Client, profile, currency string) (float64, error) {
	_, raw, err := client.Call(ctx, profile, http.MethodGet, "/api/v1/buying-power?currency="+currency, nil, true)
	if err != nil {
		logBrokerReadFailure("toss", "TOSS-BUYING-POWER", err)
		return 0, fmt.Errorf("%s buying power request failed", currency)
	}
	result := asMap(raw["result"])
	if !strings.EqualFold(asString(result["currency"]), currency) {
		logBrokerReadFailure("toss", "TOSS-BUYING-POWER", fmt.Errorf("response schema: currency invalid"))
		return 0, fmt.Errorf("%s buying power currency missing or invalid", currency)
	}
	amount, state := portfolioCashValue(result, "cashBuyingPower")
	if state != portfolioCashActual || amount < 0 {
		logBrokerReadFailure("toss", "TOSS-BUYING-POWER", fmt.Errorf("response schema: amount invalid"))
		return 0, fmt.Errorf("%s buying power amount missing or invalid", currency)
	}
	return amount, nil
}

func tossFetchOpenOrders(c *fiber.Ctx, d *Deps, profile string) ([]fiber.Map, map[string]any, error) {
	return tossFetchOrders(c, d, profile, "OPEN")
}

func tossFetchOrders(c *fiber.Ctx, d *Deps, profile, status string) ([]fiber.Map, map[string]any, error) {
	if d.Toss == nil || !d.Toss.Available(profile) {
		return nil, nil, fmt.Errorf("toss credentials not configured")
	}
	status = strings.ToUpper(strings.TrimSpace(status))
	if status != "OPEN" && status != "CLOSED" {
		return nil, nil, fmt.Errorf("unsupported toss order status group: %s", status)
	}
	orders := make([]fiber.Map, 0)
	var lastRaw map[string]any
	cursor := ""
	for page := 0; page < 100; page++ {
		path := "/api/v1/orders?status=" + url.QueryEscape(status) + "&limit=100"
		if cursor != "" {
			path += "&cursor=" + url.QueryEscape(cursor)
		}
		_, raw, err := d.Toss.Call(c.Context(), profile, http.MethodGet, path, nil, true)
		if err != nil {
			return nil, raw, err
		}
		lastRaw = raw
		pageOrders, err := tossNormalizeOrders(raw)
		if err != nil {
			return nil, raw, err
		}
		orders = append(orders, pageOrders...)
		result := asMap(raw["result"])
		hasNext, _ := result["hasNext"].(bool)
		next := asString(result["nextCursor"])
		if status == "OPEN" || !hasNext || next == "" || next == cursor {
			return orders, lastRaw, nil
		}
		cursor = next
	}
	return nil, lastRaw, fmt.Errorf("toss CLOSED order history exceeded 100 cursor pages")
}

func tossNormalizeHoldings(raw map[string]any, cash *int, cashErr error) ([]fiber.Map, fiber.Map, error) {
	result := asMap(raw["result"])
	if result == nil {
		return nil, nil, fmt.Errorf("toss holdings result is missing")
	}
	items := asArray(result["items"])
	holdings := make([]fiber.Map, 0, len(items))
	for _, item := range items {
		row := asMap(item)
		if row == nil {
			continue
		}
		code := normalizeDomesticStockCode(asString(row["symbol"]))
		if isTossUSRow(row) {
			continue
		}
		quantity, err := requiredInt(row, "quantity")
		if err != nil {
			return nil, nil, err
		}
		marketValue := asMap(row["marketValue"])
		profitLoss := asMap(row["profitLoss"])
		var rate any
		if parsed, ok := parseFloat64Optional(profitLoss["rate"]).(float64); ok {
			rate = parsed * 100
		}
		holdings = append(holdings, fiber.Map{
			"stock_code":    code,
			"stock_name":    asString(row["name"]),
			"quantity":      quantity,
			"avg_price":     parseIntOptional(row["averagePurchasePrice"]),
			"current_price": parseIntOptional(row["lastPrice"]),
			"eval_amount":   parseIntOptional(marketValue["amount"]),
			"profit_loss":   parseIntOptional(profitLoss["amount"]),
			"profit_rate":   rate,
		})
	}
	purchaseAmount := tossKRWAmount(result["totalPurchaseAmount"])
	evalAmount := tossKRWAmount(asMap(result["marketValue"])["amount"])
	profitAmount := tossKRWAmount(asMap(result["profitLoss"])["amount"])
	summary := fiber.Map{
		"settlement_deposit":       nil,
		"settlement_deposit_state": "unavailable",
		"purchase_amount":          purchaseAmount,
		"eval_amount":              evalAmount,
		"profit_loss":              profitAmount,
		"profit_loss_formatted":    formatSignedWon(profitAmount),
		"cash_basis":               "toss_krw_buying_power",
	}
	// eval_amount is the confirmed holdings subtotal, including when cash is unknown.
	evalKnown, hasEval := evalAmount.(int)
	if cash == nil || !hasEval {
		summary["valuation_status"] = "partial"
		summary["total_eval"] = nil
		summary["total_eval_formatted"] = "—"
		if cash == nil {
			summary["cash_state"] = "unavailable"
			summary["cash_reason"] = "주문가능 현금 조회 실패"
			summary["deposit"] = nil
			return holdings, summary, nil
		}
	} else {
		summary["total_eval"] = evalKnown + *cash
		summary["total_eval_formatted"] = formatWon(evalKnown + *cash)
		summary["valuation_status"] = "complete"
	}
	summary["deposit"] = *cash
	summary["deposit_formatted"] = formatWon(*cash)
	summary["cash_state"] = "actual"
	return holdings, summary, nil
}

func tossNormalizeOrders(raw map[string]any) ([]fiber.Map, error) {
	result := asMap(raw["result"])
	if result == nil {
		return nil, fmt.Errorf("toss orders result is missing")
	}
	rows := asArray(result["orders"])
	orders := make([]fiber.Map, 0, len(rows))
	for _, item := range rows {
		row := asMap(item)
		if row == nil {
			continue
		}
		code := normalizeDomesticStockCode(asString(row["symbol"]))
		if isTossUSRow(row) {
			continue
		}
		orderQty, err := requiredInt(row, "quantity")
		if err != nil {
			return nil, err
		}
		execution := asMap(row["execution"])
		// The spec reports filledQuantity=0 when nothing has filled.
		filledQty, err := requiredInt(execution, "filledQuantity")
		if err != nil {
			return nil, err
		}
		// MARKET orders carry price=null by spec; 0 is the existing market-order marker.
		orderPrice := 0
		if !strings.EqualFold(asString(row["orderType"]), "MARKET") {
			if orderPrice, err = requiredInt(row, "price"); err != nil {
				return nil, err
			}
		}
		unfilledQty := max(orderQty-filledQty, 0)
		status := asString(row["status"])
		if strings.Contains(status, "CANCELED") || strings.Contains(status, "REJECTED") || status == "FILLED" {
			unfilledQty = 0
		}
		avgPrice, ok := parseIntOptional(execution["averageFilledPrice"]).(int)
		if !ok || avgPrice == 0 {
			avgPrice = orderPrice
		}
		totalFilledAmount, ok := parseIntOptional(execution["filledAmount"]).(int)
		if !ok || totalFilledAmount == 0 {
			totalFilledAmount = avgPrice * filledQty
		}
		orderedAt := asString(row["orderedAt"])
		order := fiber.Map{
			"order_no":            asString(row["orderId"]),
			"stock_code":          code,
			"stock_name":          asString(row["symbol"]),
			"order_type":          tossSideLabel(asString(row["side"])),
			"order_qty":           orderQty,
			"order_price":         orderPrice,
			"avg_price":           avgPrice,
			"total_filled_amount": totalFilledAmount,
			"filled_qty":          filledQty,
			"unfilled_qty":        unfilledQty,
			"order_date":          tossCompactDate(orderedAt),
			"order_time":          tossCompactTime(orderedAt),
			"cancelled":           strings.Contains(status, "CANCELED"),
			"status":              status,
		}
		// AU-W-COST-F3: OrderExecution.commission/tax = 총 체결 수수료/세금 (KRW).
		addSettledOrderCost(order, parseIntOptional(execution["commission"]), parseIntOptional(execution["tax"]))
		orders = append(orders, order)
	}
	return orders, nil
}

// tossKRWAmount reads a KRW amount object; an unknown amount stays nil.
func tossKRWAmount(value any) any {
	if object := asMap(value); object != nil {
		for _, key := range []string{"krw", "amount", "amountAfterCost"} {
			if hasValue(object[key]) {
				return parseIntOptional(object[key])
			}
		}
		return nil
	}
	return parseIntOptional(value)
}

func tossSideLabel(value string) string {
	if strings.EqualFold(value, "BUY") {
		return "매수"
	}
	if strings.EqualFold(value, "SELL") {
		return "매도"
	}
	return value
}

func tossCompactDate(value string) string {
	if parsed, err := time.Parse(time.RFC3339, value); err == nil {
		return parsed.Format("20060102")
	}
	if len(value) >= 10 {
		return strings.ReplaceAll(value[:10], "-", "")
	}
	return ""
}

func tossCompactTime(value string) string {
	if parsed, err := time.Parse(time.RFC3339, value); err == nil {
		return parsed.Format("150405")
	}
	if len(value) >= 19 {
		return strings.ReplaceAll(value[11:19], ":", "")
	}
	return ""
}

func tossClientOrderID(c *fiber.Ctx) string {
	traceID := ensureMutationTraceID(c)
	cleaned := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			return r
		}
		return '-'
	}, traceID)
	if len(cleaned) > 36 {
		return cleaned[:36]
	}
	return cleaned
}

// tossBroker implements AccountBroker over the existing Toss adapter funcs.
// 일반 주문은 LIMIT/MARKET만(세션은 토스 서버가 처리). 증권사 손절은 조건주문
// (POST /api/v1/conditional-orders, 국내는 KRX 정규장 한정)으로 toss_stop.go 가 맡는다.
type tossBroker struct{}

func (tossBroker) Name() string { return "toss" }

func (tossBroker) Capabilities() BrokerCapabilities {
	return BrokerCapabilities{Products: productCapabilities(false, true), OverseasSessionField: true, RoutingMode: "account_level", FillKind: "reconciled", Overseas: true, BrokerResidentStop: brokerStopSpecFor("toss", "kr").Supported}
}

func (tossBroker) PlaceOrder(c *fiber.Ctx, d *Deps, profile string, req brokerOrderExecuteRequest) (brokerExecResult, error) {
	if req.IsBrokerStop {
		// Conditional order (SINGLE/LIMIT SELL), KRX regular session only.
		return brokerBodyResult(executeTossConditionalStop(c, d, profile, "kr", "", n18Now(d).In(kstZone).Format("2006-01-02"), req))
	}
	return brokerBodyResult(executeTossOrder(c, d, profile, req))
}

func (tossBroker) CancelOrder(c *fiber.Ctx, d *Deps, profile string, req brokerOrderCancelRequest) (brokerExecResult, error) {
	if stop, registered := c.Locals(stopEvidenceKey{}).(stopEgress); registered && !req.IsModify {
		// A registered stop is a conditional order, not an ordinary order.
		return brokerBodyResult(cancelTossConditionalStop(c, d, profile, "kr", stop, req))
	}
	return brokerBodyResult(cancelTossOrder(c, d, profile, req))
}

func (tossBroker) Pending(c *fiber.Ctx, d *Deps, profile string) error {
	return tossPending(c, d, profile)
}
func (tossBroker) History(c *fiber.Ctx, d *Deps, profile string) error {
	return tossOrderHistory(c, d, profile)
}
func (tossBroker) OrderAccount(c *fiber.Ctx, d *Deps, profile string) error {
	return tossOrderAccount(c, d, profile)
}
func (tossBroker) AccountInfo(c *fiber.Ctx, d *Deps, profile string) error {
	return tossAccountInfo(c, d, profile)
}
func (tossBroker) Balance(c *fiber.Ctx, d *Deps, profile string) error {
	return tossBalance(c, d, profile)
}
func (tossBroker) Holdings(c *fiber.Ctx, d *Deps, profile string) error {
	return tossHoldings(c, d, profile)
}
func (tossBroker) Buyable(c *fiber.Ctx, d *Deps, profile, code string, requestPrice int) error {
	return tossBuyable(c, d, profile, code, requestPrice)
}

func (b tossBroker) ProductOrder(c *fiber.Ctx, d *Deps, product BrokerProduct, operation string, kis fiber.Handler) error {
	if product != OverseasStock {
		return unsupportedProduct(c, b.Name(), product, operation)
	}
	return handleOverseasBrokerOrder(c, d, b, operation)
}

func (b tossBroker) ProductAccount(c *fiber.Ctx, d *Deps, product BrokerProduct, operation string, kis fiber.Handler) error {
	if product != OverseasStock {
		return unsupportedProduct(c, b.Name(), product, operation)
	}
	return handleOverseasBrokerAccount(c, d, b, operation)
}
