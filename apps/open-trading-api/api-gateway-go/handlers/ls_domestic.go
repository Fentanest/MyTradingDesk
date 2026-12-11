package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/ls"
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
	cacheKey := marketCacheKey("order-account", user(c), executionTradeMode(c, d), "ls", normalizeExecutionProfile(profile), "balance")
	_, summary, err := lsBalanceRead(c, d, profile)
	if err != nil {
		logBrokerReadFailure("ls", "t0424", err)
		if entry, ok := loadStaleMarketCache(cacheKey); ok {
			stale := cloneMarketPayload(entry.payload)
			clearStaleSettlementDeposit(stale)
			stale["stale"] = true
			stale["stale_reason"], stale["status"] = "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.", "error"
			return c.Status(fiber.StatusBadGateway).JSON(stale)
		}
		return errJSON(c, fiber.StatusBadGateway, "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.")
	}
	observedAt := time.Now().UTC().Format(time.RFC3339Nano)
	summary["cached_at"] = observedAt
	result := successEnvelope("t0424", summary)
	// Preserve the last success for failures; normal balance requests still fetch.
	storeMarketCache(cacheKey, "t0424", result, 0, orderAccountCacheStaleTTL)
	return c.JSON(cloneMarketPayload(result))
}

func lsHoldings(c *fiber.Ctx, d *Deps, profile string) error {
	holdings, _, err := lsBalanceRead(c, d, profile)
	if err != nil {
		logBrokerReadFailure("ls", "t0424", err)
		return errJSON(c, fiber.StatusBadGateway, "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.")
	}
	return c.JSON(successEnvelope("t0424", holdings))
}

// lsBalanceRead fetches t0424 and normalizes it; a malformed row is a read failure.
func lsBalanceRead(c *fiber.Ctx, d *Deps, profile string) ([]fiber.Map, fiber.Map, error) {
	_, raw, err := lsEvaluationBalance(c, d, profile)
	if err != nil {
		return nil, nil, err
	}
	return lsNormalizeBalance(raw)
}

func lsBuyable(c *fiber.Ctx, d *Deps, profile string, code string, requestPrice int) error {
	cacheKey := marketCacheKey("buyable", user(c), "prod", "ls", normalizeExecutionProfile(profile), code, c.Query("price", "0"))
	if entry, ok := loadFreshMarketCache(cacheKey); ok {
		return c.JSON(cloneMarketPayload(entry.payload))
	}
	account, password, err := lsAccount(d, profile)
	if err != nil {
		logBrokerReadFailure("ls", "CSPAQ12200", err)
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
		logBrokerReadFailure("ls", "CSPAQ12200", err)
		if entry, ok := loadStaleMarketCache(cacheKey); ok {
			stale := cloneMarketPayload(entry.payload)
			stale["stale"] = true
			stale["stale_reason"], stale["status"] = "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.", "error"
			return c.Status(fiber.StatusBadGateway).JSON(stale)
		}
		return errJSON(c, fiber.StatusBadGateway, "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.")
	}
	source := firstObjectByKeys(raw, "CSPAQ12200OutBlock2", "output", "data")
	if source == nil {
		source = raw
	}
	amount, valid := portfolioRequiredNumber(source, "MnyOrdAbleAmt", "OrdAbleAmt", "Dps", "D2Dps", "cashBuyingPower", "amount")
	out := successEnvelope("CSPAQ12200", domesticCashBuyable(code, requestPrice, amount, valid))
	storeMarketCache(cacheKey, "CSPAQ12200", out, buyableCacheTTL, buyableCacheStaleTTL)
	return c.JSON(cloneMarketPayload(out))
}

func lsPending(c *fiber.Ctx, d *Deps, profile string) error {
	cacheKey := marketCacheKey("order-pending", user(c), executionTradeMode(c, d), "ls", normalizeExecutionProfile(profile))
	scope := executionScopeMode(executionTradeMode(c, d), "ls", profile)
	if entry, ok := loadFreshMarketCache(cacheKey); ok {
		return c.JSON(mergeOptimisticPending(user(c), scope, cloneMarketPayload(entry.payload), reconcileMergeContext{d, executionProvider(c, d), executionProfile(c, d), "kr"}))
	}
	account, password, err := lsAccount(d, profile)
	if err != nil {
		logBrokerReadFailure("ls", "t0425", err)
		return errJSON(c, fiber.StatusBadRequest, err.Error())
	}
	// t0425 queries the current book; it has no date input. Capture before I/O.
	bookDate := kstDate()
	raw, err := lsDomesticPages(
		c.UserContext(), d.LS, profile,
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
	var orders []fiber.Map
	if err == nil {
		orders, err = lsNormalizeOrders(raw, true, bookDate)
	}
	if err != nil {
		logBrokerReadFailure("ls", "t0425", err)
		if entry, ok := loadStaleMarketCache(cacheKey); ok {
			stale := mergeOptimisticPending(user(c), scope, cloneMarketPayload(entry.payload), reconcileMergeContext{d, executionProvider(c, d), executionProfile(c, d), "kr"})
			stale["stale"] = true
			stale["stale_reason"], stale["status"] = "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.", "error"
			return c.Status(fiber.StatusBadGateway).JSON(stale)
		}
		return errJSON(c, fiber.StatusBadGateway, "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.")
	}
	out := successEnvelope("t0425", fiber.Map{
		"orders":      orders,
		"total_count": len(orders),
	})
	out = mergeOptimisticPending(user(c), scope, out, reconcileMergeContext{d, executionProvider(c, d), executionProfile(c, d), "kr"})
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
		logBrokerReadFailure("ls", "t0425", err)
		return errJSON(c, fiber.StatusBadRequest, err.Error())
	}
	// t0425 queries the current book; it has no date input. Capture before I/O.
	bookDate := kstDate()
	raw, err := lsDomesticPages(
		c.UserContext(), d.LS, profile,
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
	var orders []fiber.Map
	if err == nil {
		orders, err = lsNormalizeOrders(raw, false, bookDate)
	}
	if err != nil {
		logBrokerReadFailure("ls", "t0425", err)
		if entry, ok := loadStaleMarketCache(cacheKey); ok {
			stale := cloneMarketPayload(entry.payload)
			stale["stale"] = true
			stale["stale_reason"], stale["status"] = "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.", "error"
			return c.Status(fiber.StatusBadGateway).JSON(stale)
		}
		return errJSON(c, fiber.StatusBadGateway, "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.")
	}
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
	holdings, summary, err := lsBalanceRead(c, d, profile)
	if err != nil {
		logBrokerReadFailure("ls", "t0424", err)
		if entry, ok := loadStaleMarketCache(cacheKey); ok {
			stale := cloneMarketPayload(entry.payload)
			clearStaleSettlementDeposit(stale)
			stale["stale"] = true
			stale["stale_reason"], stale["status"] = "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.", "error"
			return c.Status(fiber.StatusBadGateway).JSON(stale)
		}
		return errJSON(c, fiber.StatusBadGateway, "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.")
	}
	observedAt := time.Now().UTC().Format(time.RFC3339Nano)
	result := successEnvelope("t0424", fiber.Map{
		"cached_at":        observedAt,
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

func lsDomesticOrderSymbol(raw string) string {
	code := normalizeDomesticOrderCode(raw)
	if code == "" || strings.HasPrefix(code, "Q") {
		return code
	}
	return "A" + code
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
		"IsuNo":         lsDomesticOrderSymbol(req.StockCode),
		"OrdQty":        req.Quantity,
		"OrdPrc":        orderPrice,
		"BnsTpCode":     sideCode,
		"OrdprcPtnCode": priceType,
		"MgntrnCode":    "000",
		"LoanDt":        "",
		"OrdCndiTpCode": "0",
		"MbrNo":         mbrNo, // 거래소 라우팅(KRX/NXT) — 전수표상 필수
	}
	ctx, err := orderWindowContext(c, d, "ls", "kr", mbrNo, priceType, orderguard.New)
	if err != nil {
		return nil, err
	}
	_, raw, err := d.LS.Call(
		ctx,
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
			"IsuNo":    lsDomesticOrderSymbol(req.StockCode),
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
				"IsuNo":         lsDomesticOrderSymbol(req.StockCode),
				"OrdQty":        req.Qty,
				"OrdPrc":        orderPrice,
				"OrdprcPtnCode": priceType,
				"OrdCndiTpCode": "0",
			},
		}
		message = "주문이 정정되었습니다"
	}
	op := orderguard.Cancel
	if req.IsModify {
		op = orderguard.Revise
	}
	venue := ""
	if req.Resolution != nil {
		venue = req.Resolution.ResolvedVenue
	}
	ctx, err := orderWindowContext(c, d, "ls", "kr", venue, asString(asMap(body[block])["OrdprcPtnCode"]), op)
	if err != nil {
		return nil, err
	}
	_, raw, err := d.LS.Call(ctx, profile, "/stock/order", trID, body)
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
	raw, err := lsDomesticPages(
		c.UserContext(), d.LS, profile,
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
	return nil, raw, err
}

func lsNormalizeBalance(raw map[string]any) ([]fiber.Map, fiber.Map, error) {
	// IGW40011 passes the LS client without an OutBlock. Without the summary block
	// the cash and evaluation are unknown, and an empty holdings list is not proof
	// of no holdings — fail the read instead.
	summarySource := firstObjectByKeys(raw, "t0424OutBlock", "T0424OutBlock", "output", "data")
	if summarySource == nil {
		return nil, nil, fmt.Errorf("ls t0424 summary block is missing")
	}
	holdingsSource := firstArrayObjectsByKeys(raw, "t0424OutBlock1", "T0424OutBlock1", "output1", "items")
	holdings := make([]fiber.Map, 0, len(holdingsSource))
	for _, item := range holdingsSource {
		quantity, err := mapFirstRequiredInt(item, "janqty", "JanQty", "qty", "quantity")
		if err != nil {
			return nil, nil, err
		}
		if quantity <= 0 {
			continue
		}
		holdings = append(holdings, fiber.Map{
			"stock_code":    normalizeDomesticOrderCode(mapFirstString(item, "expcode", "ExpCode", "stock_code")),
			"stock_name":    mapFirstString(item, "hname", "Hname", "stock_name"),
			"quantity":      quantity,
			"avg_price":     mapFirstOptionalInt(item, "pamt", "Pamt", "avg_price"),
			"current_price": mapFirstOptionalInt(item, "price", "Price", "current_price"),
			"eval_amount":   mapFirstOptionalInt(item, "appamt", "AppAmt", "eval_amount"),
			"profit_loss":   mapFirstOptionalInt(item, "dtsunik", "Dtsunik", "profit_loss"),
			"profit_rate":   mapFirstOptionalFloat(item, "sunikrt", "SunikRt", "profit_rate"),
		})
	}
	evalAmount := mapFirstOptionalInt(summarySource, "tappamt", "TappAmt", "eval_amount")
	profitLoss := mapFirstOptionalInt(summarySource, "tdtsunik", "Tdtsunik", "profit_loss")
	summary := fiber.Map{
		"purchase_amount":       mapFirstOptionalInt(summarySource, "mamt", "Mamt", "purchase_amount"),
		"eval_amount":           evalAmount,
		"profit_loss":           profitLoss,
		"profit_loss_formatted": formatSignedWon(profitLoss),
	}
	addSettlementDeposit(summary, summarySource, "sunamt1", "Sunamt1")
	if deposit, state := portfolioCashValue(summarySource, "sunamt1", "Sunamt1"); state == portfolioCashActual {
		depositInt := int(deposit)
		summary["deposit"] = depositInt
		summary["deposit_formatted"] = formatWon(depositInt)
		summary["total_eval"], summary["total_eval_formatted"] = nil, "—"
		if evalKnown, ok := evalAmount.(int); ok {
			summary["total_eval"] = depositInt + evalKnown
			summary["total_eval_formatted"] = formatWon(depositInt + evalKnown)
		}
	} else {
		summary["cash_state"] = string(state)
	}
	return holdings, summary, nil
}

func lsNormalizeOrders(raw map[string]any, pendingOnly bool, requestDate ...string) ([]fiber.Map, error) {
	items := firstArrayObjectsByKeys(raw, "t0425OutBlock1", "T0425OutBlock1", "output1", "orders")
	orders := make([]fiber.Map, 0, len(items))
	for _, item := range items {
		orderNo := mapFirstString(item, "ordno", "OrdNo", "order_no")
		if orderNo == "" {
			continue
		}
		numbers, err := mapFirstRequiredInts(item, []string{"qty", "Qty", "order_qty"}, []string{"cheqty", "CheQty", "filled_qty"},
			[]string{"ordrem", "OrdRem", "unfilled_qty"}, []string{"price", "Price", "order_price"})
		if err != nil {
			return nil, err
		}
		orderQty, filledQty, unfilledQty, orderPrice := numbers[0], numbers[1], numbers[2], numbers[3]
		if unfilledQty == 0 && orderQty > filledQty {
			unfilledQty = orderQty - filledQty
		}
		if pendingOnly && unfilledQty <= 0 {
			continue
		}
		avgPrice, ok := mapFirstOptionalInt(item, "cheprice", "ChePrice", "avg_price").(int)
		if !ok || avgPrice == 0 {
			avgPrice = orderPrice
		}
		orderDate := mapFirstString(item, "orddt", "OrdDt", "ord_dt", "order_date")
		if orderDate == "" && len(requestDate) > 0 {
			orderDate = requestDate[0]
		}
		orders = append(orders, fiber.Map{
			"order_no":                  orderNo,
			"orgordno":                  asString(item["orgordno"]),
			"org_no":                    asString(item["orgordno"]),
			"hogagb":                    asString(item["hogagb"]),
			"resolved_order_type_label": lsOrderTypeLabel(asString(item["hogagb"])),
			"exchname":                  asString(item["exchname"]),
			"order_venue":               asString(item["exchname"]),
			"stock_code":                normalizeDomesticOrderCode(mapFirstString(item, "expcode", "ExpCode", "stock_code")),
			"stock_name":                mapFirstString(item, "hname", "Hname", "stock_name"),
			"order_type":                lsSideLabel(mapFirstString(item, "medosu", "Medosu", "order_type")),
			"order_qty":                 orderQty,
			"order_price":               orderPrice,
			"avg_price":                 avgPrice,
			"total_filled_amount":       avgPrice * filledQty,
			"filled_qty":                filledQty,
			"unfilled_qty":              unfilledQty,
			"order_date":                orderDate,
			"order_time":                mapFirstString(item, "ordtime", "OrdTime", "order_time"),
			"cancelled":                 strings.Contains(mapFirstString(item, "status", "Status"), "취소"),
			"status":                    firstNonEmptyString(mapFirstString(item, "status", "Status"), "open"),
		})
	}
	return orders, nil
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
	if req.IsBrokerStop && !brokerStopSpecFor("ls", "kr").Supported {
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

// Both the body CTS and transport continuation key belong to the same page.
// Preserve the first summary (account-wide totals), append only detail rows.
func lsDomesticPages(ctx context.Context, client *ls.Client, profile, tr string, body map[string]any, onPage ...func()) (map[string]any, error) {
	inputKey, outputKey, rowsKey := tr+"InBlock", tr+"OutBlock", tr+"OutBlock1"
	cursorField := "cts_expcode"
	if tr == "t0425" {
		cursorField = "cts_ordno"
	}
	input := map[string]any{}
	for k, v := range asMap(body[inputKey]) {
		input[k] = v
	}
	request := map[string]any{inputKey: input}
	var merged map[string]any
	rows := []any{}
	key := ""
	seen, seenRows := map[string]bool{}, map[string]bool{}
	for page := 0; page < 20; page++ {
		_, raw, err := client.CallWithContinuation(ctx, profile, "/stock/accno", tr, request, key)
		// t0425 omits both blocks when the first, final current-book page
		// has no rows. Accept only the exact observed success envelope;
		// a partial block or a later-page omission is still a read failure.
		if page == 0 && strings.TrimSpace(mapString(input, cursorField)) == "" && lsEmptyOrderBook(raw, tr) {
			raw[outputKey] = map[string]any{cursorField: ""}
			raw[rowsKey] = []any{}
			err = nil
		}
		if err != nil && lsReadNoData(raw, tr) {
			err = nil
		}
		if err != nil {
			return merged, err
		}
		if len(asMap(raw[outputKey])) == 0 {
			return merged, fmt.Errorf("조회 실패")
		}
		values, ok := raw[rowsKey].([]any)
		if !ok {
			return merged, fmt.Errorf("조회 실패")
		}
		for _, value := range values {
			if _, ok := value.(map[string]any); !ok {
				return merged, fmt.Errorf("조회 실패")
			}
		}
		signature, _ := json.Marshal(values)
		if len(values) > 0 && seenRows[string(signature)] {
			return merged, fmt.Errorf("조회 미완료")
		}
		seenRows[string(signature)] = true
		for _, observe := range onPage {
			observe()
		}
		if merged == nil {
			merged = raw
		}
		rows = append(rows, values...)
		merged[rowsKey] = rows
		transport := asMap(raw["_ls_transport"])
		cursor := strings.TrimSpace(mapString(asMap(raw[outputKey]), cursorField))
		// t0424 also returns "0" in production. Only an empty body CTS
		// proves completion when the header does not request another page.
		if strings.TrimSpace(mapString(transport, "tr_cont")) != "Y" {
			if cursor == "" {
				return merged, nil
			}
			return merged, fmt.Errorf("조회 미완료")
		}
		key = strings.TrimSpace(mapString(transport, "tr_cont_key"))
		if key == "" || cursor == "" || (seen["key:"+key] || seen["cursor:"+cursor]) {
			return merged, fmt.Errorf("조회 미완료")
		}
		seen["key:"+key], seen["cursor:"+cursor] = true, true
		input[cursorField] = cursor
	}
	return merged, fmt.Errorf("조회 미완료")
}

// lsEmptyOrderBook recognizes LS's observed blockless t0425 no-row reply.
// It is used only by the read-list pagination above, never by the order
// membership/original-order checks (which continue requiring broker blocks).
func lsEmptyOrderBook(raw map[string]any, tr string) bool {
	if tr != "t0425" || len(raw) != 3 ||
		asString(raw["rsp_cd"]) != "00000" || asString(raw["rsp_msg"]) != "조회가 완료되었습니다." {
		return false
	}
	transport := asMap(raw["_ls_transport"])
	cont := asString(transport["tr_cont"])
	return asInt(transport["http_status"]) == 200 && (cont == "" || cont == "N") &&
		asString(transport["tr_cont_key"]) == ""
}

// A documented no-history business response is not a generic success code.
// Require the exact code/message, an explicitly empty detail list, and the
// final-page signal. Domestic summaries must exist; cash values still need
// their own validation. Overseas no-data keeps its observed N-only boundary.
func lsReadNoData(raw map[string]any, tr string) bool {
	rowsKey := ""
	transport := asMap(raw["_ls_transport"])
	final := asString(transport["tr_cont"]) == "N"
	switch tr {
	case "t0424", "t0425":
		rowsKey = tr + "OutBlock1"
		summary := asMap(raw[tr+"OutBlock"])
		if len(summary) == 0 {
			return false
		}
		cursorField := "cts_expcode"
		if tr == "t0425" {
			cursorField = "cts_ordno"
		}
		final = strings.TrimSpace(mapString(transport, "tr_cont")) != "Y" && strings.TrimSpace(mapString(summary, cursorField)) == ""
	case "COSOQ00201":
		rowsKey = tr + "OutBlock4"
	default:
		return false
	}
	rows, ok := raw[rowsKey].([]any)
	return ok && len(rows) == 0 &&
		asString(raw["rsp_cd"]) == "02679" &&
		strings.TrimSpace(asString(raw["rsp_msg"])) == "조회내역이 없습니다." &&
		asInt(transport["http_status"]) == 200 && final
}
