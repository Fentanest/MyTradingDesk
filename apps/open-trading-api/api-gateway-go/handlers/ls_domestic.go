package handlers

import (
	"fmt"
	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"strings"

	"github.com/gofiber/fiber/v2"
)

func lsAccountInfo(c *fiber.Ctx, d *Deps, profile string) error {
	account, _, err := lsAccount(d, profile)
	if err != nil {
		return errJSON(c, fiber.StatusBadRequest, err.Error())
	}
	return c.JSON(successEnvelope("LS-ACCOUNT-INFO", fiber.Map{
		"account_no":              maskAccount(account),
		"account_no_full":         account,
		"account_type":            executionProfileDisplay(profile),
		"prod_code":               "",
		"is_vps":                  false,
		"mode":                    "prod",
		"provider":                "ls",
		"provider_display":        executionProviderDisplay("ls"),
		"account_profile":         normalizeExecutionProfile(profile),
		"account_profile_display": executionProfileDisplay(profile),
	}))
}

func lsBalance(c *fiber.Ctx, d *Deps, profile string) error {
	_, raw, err := lsEvaluationBalance(c, d, profile)
	if err != nil {
		return errJSON(c, fiber.StatusBadGateway, err.Error())
	}
	_, summary := lsNormalizeBalance(raw)
	return c.JSON(successEnvelope("t0424", summary))
}

func lsHoldings(c *fiber.Ctx, d *Deps, profile string) error {
	_, raw, err := lsEvaluationBalance(c, d, profile)
	if err != nil {
		return errJSON(c, fiber.StatusBadGateway, err.Error())
	}
	holdings, _ := lsNormalizeBalance(raw)
	return c.JSON(successEnvelope("t0424", holdings))
}

func lsBuyable(c *fiber.Ctx, d *Deps, profile string, code string, requestPrice int) error {
	cacheKey := marketCacheKey("buyable", user(c), "prod", "ls", normalizeExecutionProfile(profile), code, c.Query("price", "0"))
	if entry, ok := loadFreshMarketCache(cacheKey); ok {
		return c.JSON(cloneMarketPayload(entry.payload))
	}
	account, password, err := lsAccount(d, profile)
	if err != nil {
		return errJSON(c, fiber.StatusBadRequest, err.Error())
	}
	_, raw, err := d.LS.Call(
		c.Context(),
		profile,
		"/stock/accno",
		"CSPAQ12200",
		map[string]any{
			"CSPAQ12200InBlock1": map[string]any{
				"RecCnt":   1,
				"AcntNo":   account,
				"Pwd":      password,
				"BalCreTp": "0",
			},
		},
	)
	if err != nil {
		if entry, ok := loadStaleMarketCache(cacheKey); ok {
			stale := cloneMarketPayload(entry.payload)
			stale["stale"] = true
			stale["stale_reason"] = err.Error()
			return c.JSON(stale)
		}
		return errJSON(c, fiber.StatusBadGateway, err.Error())
	}
	source := firstObjectByKeys(raw, "CSPAQ12200OutBlock2", "output", "data")
	if source == nil {
		source = raw
	}
	amount := int(mapFirstInt(source, "MnyOrdAbleAmt", "OrdAbleAmt", "Dps", "D2Dps", "cashBuyingPower", "amount"))
	price := requestPrice
	quantity := 0
	if price > 0 && amount > 0 {
		quantity = amount / price
	}
	out := successEnvelope("CSPAQ12200", fiber.Map{
		"stock_code":       normalizeStockCode(code),
		"price":            price,
		"amount":           amount,
		"quantity":         quantity,
		"amount_formatted": formatWon(amount),
	})
	storeMarketCache(cacheKey, "CSPAQ12200", out, buyableCacheTTL, buyableCacheStaleTTL)
	return c.JSON(cloneMarketPayload(out))
}

func lsPending(c *fiber.Ctx, d *Deps, profile string) error {
	cacheKey := marketCacheKey("order-pending", user(c), executionTradeMode(c, d), "ls", normalizeExecutionProfile(profile))
	scope := executionScopeMode(executionTradeMode(c, d), "ls", profile)
	if entry, ok := loadFreshMarketCache(cacheKey); ok {
		return c.JSON(mergeOptimisticPending(user(c), scope, cloneMarketPayload(entry.payload)))
	}
	account, password, err := lsAccount(d, profile)
	if err != nil {
		return errJSON(c, fiber.StatusBadRequest, err.Error())
	}
	_, raw, err := d.LS.Call(
		c.Context(),
		profile,
		"/stock/accno",
		"t0425",
		map[string]any{
			"t0425InBlock": map[string]any{
				"accno":     account,
				"passwd":    password,
				"expcode":   "",
				"chegb":     "2",
				"medosu":    "0",
				"sortgb":    "1",
				"cts_ordno": "",
			},
		},
	)
	if err != nil {
		if entry, ok := loadStaleMarketCache(cacheKey); ok {
			stale := mergeOptimisticPending(user(c), scope, cloneMarketPayload(entry.payload))
			stale["stale"] = true
			stale["stale_reason"] = err.Error()
			return c.JSON(stale)
		}
		return errJSON(c, fiber.StatusBadGateway, err.Error())
	}
	orders := lsNormalizeOrders(raw, true)
	out := successEnvelope("t0425", fiber.Map{
		"orders":      orders,
		"total_count": len(orders),
	})
	out = mergeOptimisticPending(user(c), scope, out)
	storeMarketCache(cacheKey, "t0425", out, pendingOrdersCacheTTL, pendingOrdersCacheStaleTTL)
	return c.JSON(cloneMarketPayload(out))
}

func lsOrderHistory(c *fiber.Ctx, d *Deps, profile string) error {
	cacheKey := marketCacheKey("order-history", user(c), executionTradeMode(c, d), "ls", normalizeExecutionProfile(profile), c.Query("date_from"), c.Query("date_to"))
	if entry, ok := loadFreshMarketCache(cacheKey); ok {
		return c.JSON(cloneMarketPayload(entry.payload))
	}
	account, password, err := lsAccount(d, profile)
	if err != nil {
		return errJSON(c, fiber.StatusBadRequest, err.Error())
	}
	_, raw, err := d.LS.Call(
		c.Context(),
		profile,
		"/stock/accno",
		"t0425",
		map[string]any{
			"t0425InBlock": map[string]any{
				"accno":     account,
				"passwd":    password,
				"expcode":   "",
				"chegb":     "0",
				"medosu":    "0",
				"sortgb":    "1",
				"cts_ordno": "",
			},
		},
	)
	if err != nil {
		if entry, ok := loadStaleMarketCache(cacheKey); ok {
			stale := cloneMarketPayload(entry.payload)
			stale["stale"] = true
			stale["stale_reason"] = err.Error()
			return c.JSON(stale)
		}
		return errJSON(c, fiber.StatusBadGateway, err.Error())
	}
	orders := lsNormalizeOrders(raw, false)
	out := successEnvelope("t0425", fiber.Map{
		"orders":      orders,
		"total_count": len(orders),
	})
	storeMarketCache(cacheKey, "t0425", out, orderHistoryCacheTTL, orderHistoryCacheStaleTTL)
	return c.JSON(cloneMarketPayload(out))
}

func lsOrderAccount(c *fiber.Ctx, d *Deps, profile string) error {
	cacheKey := marketCacheKey("order-account", user(c), executionTradeMode(c, d), "ls", normalizeExecutionProfile(profile))
	if entry, ok := loadFreshMarketCache(cacheKey); ok {
		return c.JSON(cloneMarketPayload(entry.payload))
	}
	_, raw, err := lsEvaluationBalance(c, d, profile)
	if err != nil {
		if entry, ok := loadStaleMarketCache(cacheKey); ok {
			stale := cloneMarketPayload(entry.payload)
			stale["stale"] = true
			stale["stale_reason"] = err.Error()
			return c.JSON(stale)
		}
		return errJSON(c, fiber.StatusBadGateway, err.Error())
	}
	holdings, summary := lsNormalizeBalance(raw)
	result := successEnvelope("t0424", fiber.Map{
		"deposit":          summary,
		"holdings":         holdings,
		"holdings_count":   len(holdings),
		"provider":         "ls",
		"provider_display": executionProviderDisplay("ls"),
		"account_profile":  normalizeExecutionProfile(profile),
	})
	storeMarketCache(cacheKey, "t0424", result, orderAccountCacheTTL, orderAccountCacheStaleTTL)
	return c.JSON(cloneMarketPayload(result))
}

func executeLSOrder(c *fiber.Ctx, d *Deps, profile string, req brokerOrderExecuteRequest) (fiber.Map, error) {
	if err := n18Check(d, orderguard.New); err != nil {
		return nil, err
	}
	if d.LS == nil || !d.LS.Available(profile) {
		return nil, fiber.NewError(400, "ls credentials not configured")
	}
	if req.Quantity <= 0 {
		return nil, fiber.NewError(400, "quantity must be positive")
	}
	account, password, err := lsAccount(d, profile)
	if err != nil {
		return nil, brokerPreflightError(err)
	}
	if req.Resolution == nil || req.Resolution.CapabilityRevision == "" {
		return nil, fiber.NewError(400, "order_resolution_required")
	}
	if req.Venue != "KRX" && req.Venue != "NXT" {
		return nil, fiber.NewError(400, "invalid LS venue")
	}
	if req.Resolution.ResolvedVenue != req.Venue {
		return nil, fiber.NewError(400, "order_resolution_venue_mismatch")
	}
	sideCode := "2"
	if req.Action == "SELL" {
		sideCode = "1"
	}
	priceType, orderPrice, mbrNo := req.Resolution.ResolvedOrderTypeCode, int(req.Resolution.NormalizedPrice), req.Venue

	inBlock := map[string]any{
		"AcntNo":        account,
		"InptPwd":       password,
		"IsuNo":         "A" + normalizeStockCode(req.StockCode),
		"OrdQty":        req.Quantity,
		"OrdPrc":        orderPrice,
		"BnsTpCode":     sideCode,
		"OrdprcPtnCode": priceType,
		"MgntrnCode":    "000",
		"LoanDt":        "",
		"OrdCndiTpCode": "0",
		"MbrNo":         mbrNo, // 거래소 라우팅(KRX/NXT) — 전수표상 필수
	}
	_, raw, err := d.LS.Call(
		c.Context(),
		profile,
		"/stock/order",
		"CSPAT00601",
		map[string]any{
			"CSPAT00601InBlock1": inBlock,
		},
	)
	if err != nil {
		return nil, err
	}
	orderID := lsExtractOrderID(raw, "CSPAT00601OutBlock2")
	return fiber.Map{
		"status":  "success",
		"message": "주문이 접수되었습니다",
		"data": fiber.Map{
			"requested_venue": req.Venue,
			"echoed_mbr_no":   asString(asMap(raw["CSPAT00601OutBlock1"])["MbrNo"]),
			"order_id":        orderID,
			"status":          "submitted",
			"message":         "주문이 접수되었습니다",
		},
		"logs": []any{},
		"ls":   raw,
	}, nil
}

func cancelLSOrder(c *fiber.Ctx, d *Deps, profile string, req brokerOrderCancelRequest) (fiber.Map, error) {
	if req.IsModify {
		if err := n18Check(d, orderguard.Revise); err != nil {
			return nil, err
		}
	}
	if d.LS == nil || !d.LS.Available(profile) {
		return nil, fiber.NewError(400, "ls credentials not configured")
	}
	if strings.TrimSpace(req.OrderNo) == "" {
		return nil, fiber.NewError(400, "order_no is required")
	}
	if strings.TrimSpace(req.StockCode) == "" {
		return nil, fiber.NewError(400, "stock_code is required for ls cancel/modify")
	}
	if req.Qty <= 0 {
		return nil, fiber.NewError(400, "qty is required for ls cancel/modify")
	}
	account, password, err := lsAccount(d, profile)
	if err != nil {
		return nil, brokerPreflightError(err)
	}
	trID := "CSPAT00801"
	block := "CSPAT00801InBlock1"
	body := map[string]any{
		block: map[string]any{
			"OrgOrdNo": req.OrderNo,
			"AcntNo":   account,
			"InptPwd":  password,
			"IsuNo":    "A" + normalizeStockCode(req.StockCode),
			"OrdQty":   req.Qty,
		},
	}
	message := "주문이 취소되었습니다"
	if req.IsModify {
		trID = "CSPAT00701"
		block = "CSPAT00701InBlock1"
		if req.Resolution == nil || req.Resolution.CapabilityRevision == "" {
			return nil, fiber.NewError(400, "order_resolution_required")
		}
		priceType, orderPrice := req.Resolution.ResolvedOrderTypeCode, int(req.Resolution.NormalizedPrice)

		body = map[string]any{
			block: map[string]any{
				"OrgOrdNo":      req.OrderNo,
				"AcntNo":        account,
				"InptPwd":       password,
				"IsuNo":         "A" + normalizeStockCode(req.StockCode),
				"OrdQty":        req.Qty,
				"OrdPrc":        orderPrice,
				"OrdprcPtnCode": priceType,
				"OrdCndiTpCode": "0",
			},
		}
		message = "주문이 정정되었습니다"
	}
	_, raw, err := d.LS.Call(c.Context(), profile, "/stock/order", trID, body)
	if err != nil {
		return nil, err
	}
	return fiber.Map{
		"status":   "success",
		"success":  true,
		"order_no": req.OrderNo,
		"message":  message,
		"ls":       raw,
	}, nil
}

func lsAccount(d *Deps, profile string) (account, password string, err error) {
	if d == nil || d.Auth == nil || d.Auth.Config() == nil {
		return "", "", fmt.Errorf("config not loaded")
	}
	if d.LS == nil || !d.LS.Available(profile) {
		return "", "", fmt.Errorf("ls credentials not configured")
	}
	return d.Auth.Config().LSAccountFor(profile)
}

func lsEvaluationBalance(c *fiber.Ctx, d *Deps, profile string) ([]byte, map[string]any, error) {
	if d.LS == nil || !d.LS.Available(profile) {
		return nil, nil, fmt.Errorf("ls credentials not configured")
	}
	account, password, err := lsAccount(d, profile)
	if err != nil {
		return nil, nil, err
	}
	return d.LS.Call(
		c.Context(),
		profile,
		"/stock/accno",
		"t0424",
		map[string]any{
			"t0424InBlock": map[string]any{
				"accno":       account,
				"passwd":      password,
				"prcgb":       "1",
				"chegb":       "2",
				"dangb":       "0",
				"charge":      "1",
				"cts_expcode": "",
			},
		},
	)
}

func lsNormalizeBalance(raw map[string]any) ([]fiber.Map, fiber.Map) {
	summarySource := firstObjectByKeys(raw, "t0424OutBlock", "T0424OutBlock", "output", "data")
	if summarySource == nil {
		summarySource = raw
	}
	holdingsSource := firstArrayObjectsByKeys(raw, "t0424OutBlock1", "T0424OutBlock1", "output1", "items")
	holdings := make([]fiber.Map, 0, len(holdingsSource))
	for _, item := range holdingsSource {
		quantity := mapFirstInt(item, "janqty", "JanQty", "qty", "quantity")
		if quantity <= 0 {
			continue
		}
		holdings = append(holdings, fiber.Map{
			"stock_code":    normalizeStockCode(mapFirstString(item, "expcode", "ExpCode", "stock_code")),
			"stock_name":    mapFirstString(item, "hname", "Hname", "stock_name"),
			"quantity":      quantity,
			"avg_price":     mapFirstInt(item, "pamt", "Pamt", "avg_price"),
			"current_price": mapFirstInt(item, "price", "Price", "current_price"),
			"eval_amount":   mapFirstInt(item, "appamt", "AppAmt", "eval_amount"),
			"profit_loss":   mapFirstInt(item, "dtsunik", "Dtsunik", "profit_loss"),
			"profit_rate":   mapFirstFloat(item, "sunikrt", "SunikRt", "profit_rate"),
		})
	}
	purchaseAmount := mapFirstInt(summarySource, "mamt", "Mamt", "purchase_amount")
	evalAmount := mapFirstInt(summarySource, "tappamt", "TappAmt", "eval_amount")
	profitLoss := mapFirstInt(summarySource, "tdtsunik", "Tdtsunik", "profit_loss")
	summary := fiber.Map{
		"purchase_amount":       purchaseAmount,
		"eval_amount":           evalAmount,
		"profit_loss":           profitLoss,
		"profit_loss_formatted": formatSignedWon(profitLoss),
	}
	if deposit, state := portfolioCashValue(summarySource, "sunamt1", "Sunamt1"); state == portfolioCashActual {
		depositInt := int64(deposit)
		summary["deposit"] = depositInt
		summary["total_eval"] = depositInt + evalAmount
		summary["deposit_formatted"] = formatWon(depositInt)
		summary["total_eval_formatted"] = formatWon(depositInt + evalAmount)
	} else {
		summary["cash_state"] = string(state)
	}
	return holdings, summary
}

func lsNormalizeOrders(raw map[string]any, pendingOnly bool) []fiber.Map {
	items := firstArrayObjectsByKeys(raw, "t0425OutBlock1", "T0425OutBlock1", "output1", "orders")
	orders := make([]fiber.Map, 0, len(items))
	for _, item := range items {
		orderNo := mapFirstString(item, "ordno", "OrdNo", "order_no")
		if orderNo == "" {
			continue
		}
		orderQty := mapFirstInt(item, "qty", "Qty", "order_qty")
		filledQty := mapFirstInt(item, "cheqty", "CheQty", "filled_qty")
		unfilledQty := mapFirstInt(item, "ordrem", "OrdRem", "unfilled_qty")
		if unfilledQty == 0 && orderQty > filledQty {
			unfilledQty = orderQty - filledQty
		}
		if pendingOnly && unfilledQty <= 0 {
			continue
		}
		avgPrice := mapFirstInt(item, "cheprice", "ChePrice", "avg_price")
		if avgPrice == 0 {
			avgPrice = mapFirstInt(item, "price", "Price", "order_price")
		}
		orders = append(orders, fiber.Map{
			"order_no":                  orderNo,
			"orgordno":                  asString(item["orgordno"]),
			"org_no":                    asString(item["orgordno"]),
			"hogagb":                    asString(item["hogagb"]),
			"resolved_order_type_label": lsOrderTypeLabel(asString(item["hogagb"])),
			"exchname":                  asString(item["exchname"]),
			"order_venue":               asString(item["exchname"]),
			"stock_code":                normalizeStockCode(mapFirstString(item, "expcode", "ExpCode", "stock_code")),
			"stock_name":                mapFirstString(item, "hname", "Hname", "stock_name"),
			"order_type":                lsSideLabel(mapFirstString(item, "medosu", "Medosu", "order_type")),
			"order_qty":                 orderQty,
			"order_price":               mapFirstInt(item, "price", "Price", "order_price"),
			"avg_price":                 avgPrice,
			"total_filled_amount":       avgPrice * filledQty,
			"filled_qty":                filledQty,
			"unfilled_qty":              unfilledQty,
			"order_date":                kstDate(),
			"order_time":                mapFirstString(item, "ordtime", "OrdTime", "order_time"),
			"cancelled":                 strings.Contains(mapFirstString(item, "status", "Status"), "취소"),
			"status":                    firstNonEmptyString(mapFirstString(item, "status", "Status"), "open"),
		})
	}
	return orders
}

func lsSideLabel(value string) string {
	switch strings.TrimSpace(value) {
	case "1":
		return "매도"
	case "2":
		return "매수"
	default:
		return value
	}
}

func lsExtractOrderID(raw map[string]any, block string) string {
	source := firstObjectByKeys(raw, block, "output", "data")
	if source == nil {
		source = raw
	}
	return firstNonEmptyString(
		mapFirstString(source, "OrdNo", "ordno", "order_no", "order_id"),
	)
}

// lsBroker implements AccountBroker over the existing LS adapter funcs.
// LS open-API has no broker-resident stop TR (CSPAT00601 = limit/market only),
// so BrokerResidentStop is false → D2 소프트스톱으로 처리.
type lsBroker struct{}

func (lsBroker) Name() string { return "ls" }

func (lsBroker) Capabilities() BrokerCapabilities {
	return BrokerCapabilities{Products: productCapabilities(false, true), OverseasSessionField: true, RoutingMode: "explicit_exchange", FillKind: "native", SessionRouting: true, Overseas: true}
}

func (lsBroker) PlaceOrder(c *fiber.Ctx, d *Deps, profile string, req brokerOrderExecuteRequest) (brokerExecResult, error) {
	if req.IsBrokerStop {
		return brokerExecResult{}, errBrokerStopUnsupported("ls")
	}
	return brokerBodyResult(executeLSOrder(c, d, profile, req))
}

func (lsBroker) CancelOrder(c *fiber.Ctx, d *Deps, profile string, req brokerOrderCancelRequest) (brokerExecResult, error) {
	return brokerBodyResult(cancelLSOrder(c, d, profile, req))
}

func (lsBroker) Pending(c *fiber.Ctx, d *Deps, profile string) error {
	return lsPending(c, d, profile)
}
func (lsBroker) History(c *fiber.Ctx, d *Deps, profile string) error {
	return lsOrderHistory(c, d, profile)
}
func (lsBroker) OrderAccount(c *fiber.Ctx, d *Deps, profile string) error {
	return lsOrderAccount(c, d, profile)
}
func (lsBroker) AccountInfo(c *fiber.Ctx, d *Deps, profile string) error {
	return lsAccountInfo(c, d, profile)
}
func (lsBroker) Balance(c *fiber.Ctx, d *Deps, profile string) error {
	return lsBalance(c, d, profile)
}
func (lsBroker) Holdings(c *fiber.Ctx, d *Deps, profile string) error {
	return lsHoldings(c, d, profile)
}
func (lsBroker) Buyable(c *fiber.Ctx, d *Deps, profile, code string, requestPrice int) error {
	return lsBuyable(c, d, profile, code, requestPrice)
}

func (b lsBroker) ProductOrder(c *fiber.Ctx, d *Deps, product BrokerProduct, operation string, kis fiber.Handler) error {
	if product != OverseasStock {
		return unsupportedProduct(c, b.Name(), product, operation)
	}
	return handleOverseasBrokerOrder(c, d, b, operation)
}

func (b lsBroker) ProductAccount(c *fiber.Ctx, d *Deps, product BrokerProduct, operation string, kis fiber.Handler) error {
	if product != OverseasStock {
		return unsupportedProduct(c, b.Name(), product, operation)
	}
	return handleOverseasBrokerAccount(c, d, b, operation)
}

// ValidateResolution is LS's adapter-specific precondition, before any read.
func (lsBroker) ValidateResolution(req OrderResolutionRequest, revision string, brokerStop, hasVenue bool) error {
	if req.Operation == "new" && req.RequestedVenue != "KRX" && req.RequestedVenue != "NXT" {
		return fiber.NewError(400, "LS 주문 거래소는 KRX 또는 NXT여야 합니다")
	}
	if revision == "" {
		return fiber.NewError(400, "capability_revision_required")
	}
	if req.Operation == "modify" && hasVenue {
		return fiber.NewError(400, "modify_requested_venue_forbidden")
	}
	if req.Operation == "new" && brokerStop {
		return fiber.NewError(400, "LS broker stop unsupported")
	}
	return nil
}
