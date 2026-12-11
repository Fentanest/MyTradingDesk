package handlers

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"

	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/gofiber/fiber/v2"
)

// RegisterUnifiedOrders wires the market-agnostic /api/orders/* surface.
// It owns no broker send path: KR delegates to the domestic handlers in
// orders.go, US KIS to proxyPostTR and US LS/Kiwoom/Toss to
// handleOverseasBrokerOrder, so N18, OrderAuthority, audit and the C1 error
// contract are inherited from those canonical paths.
func RegisterUnifiedOrders(g fiber.Router, d *Deps) {
	RegisterOrderAuthority(g, d)
	g.Post("/execute", func(c *fiber.Ctx) error { return unifiedOrderExecute(c, d) })
	g.Post("/cancel", func(c *fiber.Ctx) error { return unifiedOrderReviseCancel(c, d, false) })
	g.Post("/modify", func(c *fiber.Ctx) error { return unifiedOrderReviseCancel(c, d, true) })
	g.Get("/buyable", func(c *fiber.Ctx) error { return unifiedBuyable(c, d) })
	g.Post("/account/clear-cache", func(c *fiber.Ctx) error {
		clearMarketCacheForUser(user(c), "order-pending", "order-history", "order-account", "buyable")
		return c.JSON(fiber.Map{"status": "success", "message": "다시 조회합니다"})
	})
}

type unifiedExecuteRequest struct {
	Market             string  `json:"market"`
	StockCode          string  `json:"stock_code"`
	StockName          string  `json:"stock_name"`
	Action             string  `json:"action"`
	OrderType          string  `json:"order_type"`
	Price              float64 `json:"price"`
	Quantity           int     `json:"quantity"`
	Venue              string  `json:"venue"`
	Session            string  `json:"session"`
	RouteKind          string  `json:"route_kind"`
	CapabilityRevision string  `json:"capability_revision"`
	Intent             string  `json:"intent"`
	SignalReason       string  `json:"signal_reason"`
	DryRun             bool    `json:"dry_run"`
	StopPrice          float64 `json:"stop_price"`
	UseBrokerStop      bool    `json:"use_broker_stop"`
}

type unifiedReviseCancelRequest struct {
	Market             string  `json:"market"`
	OrderNo            string  `json:"order_no"`
	OrgNo              string  `json:"org_no"`
	StockCode          string  `json:"stock_code"`
	Venue              string  `json:"venue"`
	Action             string  `json:"action"`
	OrderType          string  `json:"order_type"`
	Qty                *int    `json:"qty"`
	QtyAllOrdYN        string  `json:"qty_all_ord_yn"`
	Price              float64 `json:"price"`
	OrdDvsn            string  `json:"ord_dvsn"`
	Session            string  `json:"session"`
	RouteKind          string  `json:"route_kind"`
	CapabilityRevision string  `json:"capability_revision"`
	DryRun             bool    `json:"dry_run"`
}

func unifiedReject(c *fiber.Ctx, message string) error {
	return formatBrokerErr(c, fiber.NewError(fiber.StatusBadRequest, message))
}

// unifiedKRBody validates the body and returns it as an object without the
// shared "market" discriminator, keeping the legacy KR schema (and integer
// prices) byte-identical for the delegated domestic handler.
func unifiedKRBody(c *fiber.Ctx, set map[string]any) error {
	decoder := json.NewDecoder(bytes.NewReader(c.Body()))
	decoder.UseNumber()
	raw := map[string]any{}
	if err := decoder.Decode(&raw); err != nil {
		return errJSON(c, fiber.StatusBadRequest, "invalid json body")
	}
	delete(raw, "market")
	for key, value := range set {
		raw[key] = value
	}
	body, err := json.Marshal(raw)
	if err != nil {
		return errJSON(c, fiber.StatusBadRequest, "invalid json body")
	}
	c.Request().SetBody(body)
	return nil
}

func unifiedMarket(c *fiber.Ctx) (string, error) {
	var probe struct {
		Market string `json:"market"`
	}
	if err := json.Unmarshal(c.Body(), &probe); err != nil {
		return "", errJSON(c, fiber.StatusBadRequest, "invalid json body")
	}
	switch probe.Market {
	case "kr", "us":
		return probe.Market, nil
	}
	return "", unifiedReject(c, "market must be kr or us")
}

func unifiedOrderExecute(c *fiber.Ctx, d *Deps) error {
	if rejectDisabledLiveOrder(c, liveOrderDryRun(c, false)) {
		return nil
	}
	if err := orderguard.StrictJSON(c.Body()); err != nil {
		return n18Error(c, err)
	}
	market, err := unifiedMarket(c)
	if market == "" {
		return err
	}
	if market == "kr" {
		if err := unifiedKRBody(c, nil); err != nil {
			return err
		}
		return handleDomesticOrderExecute(c, d)
	}
	var req unifiedExecuteRequest
	if err := json.Unmarshal(c.Body(), &req); err != nil {
		return errJSON(c, fiber.StatusBadRequest, "invalid json body")
	}
	provider := executionProvider(c, d)
	code := strings.ToUpper(strings.TrimSpace(req.StockCode))
	action := strings.ToUpper(strings.TrimSpace(req.Action))
	orderType := strings.ToLower(strings.TrimSpace(req.OrderType))
	venue := strings.ToUpper(strings.TrimSpace(req.Venue))
	routeKind := firstNonEmptyString(strings.TrimSpace(req.RouteKind), "order")
	if code == "" {
		return unifiedReject(c, "stock_code is required")
	}
	if action != "BUY" && action != "SELL" {
		return unifiedReject(c, "action must be BUY or SELL")
	}
	if req.Quantity <= 0 {
		return unifiedReject(c, "quantity must be greater than 0")
	}
	if orderType != "limit" && orderType != "market" {
		return unifiedReject(c, "order_type must be limit or market")
	}
	if routeKind != "order" && routeKind != "daytime-order" && routeKind != "order-resv" {
		return unifiedReject(c, "route_kind must be order, daytime-order or order-resv")
	}
	if math.IsNaN(req.Price) || math.IsInf(req.Price, 0) || req.Price < 0 {
		return unifiedReject(c, "invalid_order_price")
	}
	if (req.StopPrice > 0 || req.UseBrokerStop) && !brokerStopSpecFor(provider, "us").Supported {
		return formatBrokerErr(c, errBrokerStopUnsupported(provider))
	}
	if provider != "toss" && venue == "" {
		return unifiedReject(c, "venue is required")
	}
	if d != nil && d.OrderAuthority != nil && (routeKind != "order-resv" || req.CapabilityRevision != "") {
		resolution, err := d.OrderAuthority.Resolve(c, d, OrderResolutionRequest{Operation: "new", Market: "us", StockCode: code, Action: action, Intent: req.Intent, Quantity: req.Quantity, Price: req.Price, OrderType: orderType, RequestedVenue: venue})
		if err != nil {
			return formatBrokerErr(c, brokerPreflightError(err))
		}
		if req.CapabilityRevision != "" {
			if err := checkResolutionRevision(req.CapabilityRevision, resolution); err != nil {
				return formatBrokerErr(c, brokerPreflightError(err))
			}
		}
	}
	broker := brokerFor(provider)
	products := broker.Capabilities().Products[OverseasStock]
	if !products.Order || (routeKind == "order-resv" && !broker.Capabilities().OverseasReservation) {
		return unsupportedProduct(c, provider, OverseasStock, routeKind)
	}
	ordDvsn := map[string]string{"limit": "00", "market": "03"}[orderType]
	side := map[string]string{"BUY": "buy", "SELL": "sell"}[action]
	switch provider {
	case "kis":
		body := map[string]any{
			"OVRS_EXCG_CD": venue, "PDNO": code,
			"ORD_SVR_DVSN_CD": "0",
		}
		if err := unifiedKISAccount(c, d, body); err != nil {
			return err
		}
		qty := strconv.Itoa(req.Quantity)
		unitPrice := fmt.Sprintf("%.2f", req.Price)
		apiURL, trID := "/uapi/overseas-stock/v1/trading/order", TRID{Real: "TTTT1002U", Paper: "VTTT1002U"}
		switch routeKind {
		case "order":
			body["ORD_QTY"], body["OVRS_ORD_UNPR"], body["ORD_DVSN"] = qty, unitPrice, ordDvsn
			body["CTAC_TLNO"], body["MGCO_APTM_ODNO"], body["ord_dv"] = "", "", side
			body["SLL_TYPE"] = map[string]string{"BUY": "", "SELL": "00"}[action]
		case "daytime-order":
			apiURL, trID = "/uapi/overseas-stock/v1/trading/daytime-order", TRID{Real: "TTTS6036U", Paper: ""}
			body["ORD_QTY"], body["OVRS_ORD_UNPR"], body["ORD_DVSN"] = qty, unitPrice, ordDvsn
			body["CTAC_TLNO"], body["MGCO_APTM_ODNO"], body["order_dv"] = "", "", side
		case "order-resv":
			apiURL, trID = "/uapi/overseas-stock/v1/trading/order-resv", TRID{Real: "TTTT3014U", Paper: "VTTT3014U"}
			body["FT_ORD_QTY"], body["FT_ORD_UNPR3"], body["ORD_DVSN"] = qty, unitPrice, ordDvsn
			body["ord_dv"] = map[string]string{"BUY": "usBuy", "SELL": "usSell"}[action]
		}
		if req.DryRun {
			body["dry_run"] = true
		}
		if err := unifiedSetBody(c, body); err != nil {
			return err
		}
		if err := proxyPostTR(d, apiURL, trID)(c); err != nil {
			return err
		}
	case "kiwoom", "ls", "toss":
		body := map[string]any{
			"PDNO": code, "OVRS_EXCG_CD": venue, "ORD_QTY": strconv.Itoa(req.Quantity),
			"OVRS_ORD_UNPR": fmt.Sprintf("%.2f", req.Price), "ORD_DVSN": ordDvsn,
			"ord_dv": side, "session": req.Session,
		}
		if routeKind == "daytime-order" {
			body["order_dv"] = side
		}
		if req.DryRun {
			body["dry_run"] = true
		}
		if err := unifiedSetBody(c, body); err != nil {
			return err
		}
		if err := handleOverseasBrokerOrder(c, d, broker, routeKind); err != nil {
			return err
		}
	default:
		return unsupportedProduct(c, provider, OverseasStock, routeKind)
	}
	unifiedNormalizeSuccess(c, "", req.DryRun, false)
	return nil
}

func unifiedOrderReviseCancel(c *fiber.Ctx, d *Deps, modify bool) error {
	if rejectDisabledLiveOrder(c, liveOrderDryRun(c, false)) {
		return nil
	}
	if err := orderguard.StrictJSON(c.Body()); err != nil {
		return n18Error(c, err)
	}
	market, err := unifiedMarket(c)
	if market == "" {
		return err
	}
	rvseCode := map[bool]string{false: "02", true: "01"}[modify]
	if market == "kr" {
		set := map[string]any{"rvse_cncl_dvsn_cd": rvseCode}
		if modify {
			var probe struct {
				OrdDvsn string `json:"ord_dvsn"`
			}
			_ = json.Unmarshal(c.Body(), &probe)
			if strings.TrimSpace(probe.OrdDvsn) == "" {
				set["ord_dvsn"] = "00"
			}
		}
		if err := unifiedKRBody(c, set); err != nil {
			return err
		}
		return handleDomesticOrderCancel(c, d)
	}
	var req unifiedReviseCancelRequest
	if err := json.Unmarshal(c.Body(), &req); err != nil {
		return errJSON(c, fiber.StatusBadRequest, "invalid json body")
	}
	provider := executionProvider(c, d)
	code := strings.ToUpper(strings.TrimSpace(req.StockCode))
	orderNo := strings.TrimSpace(req.OrderNo)
	venue := strings.ToUpper(strings.TrimSpace(req.Venue))
	routeKind := firstNonEmptyString(strings.TrimSpace(req.RouteKind), "order")
	if orderNo == "" {
		return unifiedReject(c, "order_no is required")
	}
	if code == "" {
		return unifiedReject(c, "stock_code is required")
	}
	// #118: the original order's exchange is never guessed or defaulted.
	if provider != "toss" && venue == "" {
		return unifiedReject(c, "원주문 거래소 확인 실패")
	}
	if routeKind != "order" && routeKind != "daytime-order" {
		return unifiedReject(c, "route_kind must be order or daytime-order")
	}
	action := strings.ToUpper(strings.TrimSpace(req.Action))
	qtyVal := 0
	qtyStr := ""
	// #48: a missing quantity stays distinct from 0 and is never filled in.
	if req.Qty != nil {
		if *req.Qty <= 0 {
			return unifiedReject(c, "qty must be greater than 0")
		}
		qtyVal = *req.Qty
		qtyStr = strconv.Itoa(qtyVal)
	}
	if modify {
		if req.Price <= 0 || math.IsNaN(req.Price) || math.IsInf(req.Price, 0) {
			return unifiedReject(c, "invalid_order_price")
		}
		if d != nil && d.OrderAuthority != nil {
			resolution, err := d.OrderAuthority.Resolve(c, d, OrderResolutionRequest{Operation: "modify", Market: "us", StockCode: code, Action: action, Quantity: qtyVal, Price: req.Price, OrderType: firstNonEmptyString(req.OrderType, "limit"), OrderNo: orderNo, OrgNo: req.OrgNo})
			if err != nil {
				return formatBrokerErr(c, brokerPreflightError(err))
			}
			if req.CapabilityRevision != "" {
				if err := checkResolutionRevision(req.CapabilityRevision, resolution); err != nil {
					return formatBrokerErr(c, brokerPreflightError(err))
				}
			}
		}
	}
	broker := brokerFor(provider)
	rvseRoute := "order-rvsecncl"
	if routeKind == "daytime-order" {
		rvseRoute = "daytime-order-rvsecncl"
	}
	if !broker.Capabilities().Products[OverseasStock].ReviseCancel {
		return unsupportedProduct(c, provider, OverseasStock, rvseRoute)
	}
	unitPrice := "0"
	if modify {
		unitPrice = fmt.Sprintf("%.2f", req.Price)
	}
	switch provider {
	case "kis":
		body := map[string]any{
			"OVRS_EXCG_CD": venue, "PDNO": code, "ORGN_ODNO": orderNo,
			"RVSE_CNCL_DVSN_CD": rvseCode, "ORD_QTY": qtyStr, "OVRS_ORD_UNPR": unitPrice,
			"MGCO_APTM_ODNO": "", "ORD_SVR_DVSN_CD": "0",
		}
		if err := unifiedKISAccount(c, d, body); err != nil {
			return err
		}
		if req.DryRun {
			body["dry_run"] = true
		}
		apiURL, trID := "/uapi/overseas-stock/v1/trading/order-rvsecncl", TRID{Real: "TTTT1004U", Paper: "VTTT1004U"}
		if routeKind == "daytime-order" {
			apiURL, trID = "/uapi/overseas-stock/v1/trading/daytime-order-rvsecncl", TRID{Real: "TTTS6038U", Paper: ""}
			body["CTAC_TLNO"] = ""
		}
		if err := unifiedSetBody(c, body); err != nil {
			return err
		}
		if err := proxyPostTR(d, apiURL, trID)(c); err != nil {
			return err
		}
	case "kiwoom", "ls", "toss":
		body := map[string]any{
			"PDNO": code, "OVRS_EXCG_CD": venue, "ORGN_ODNO": orderNo,
			"RVSE_CNCL_DVSN_CD": rvseCode, "ORD_QTY": qtyStr, "OVRS_ORD_UNPR": unitPrice,
			"ord_dv": map[string]string{"BUY": "buy", "SELL": "sell"}[action], "session": req.Session,
		}
		if req.DryRun {
			body["dry_run"] = true
		}
		if err := unifiedSetBody(c, body); err != nil {
			return err
		}
		if err := handleOverseasBrokerOrder(c, d, broker, rvseRoute); err != nil {
			return err
		}
	default:
		return unsupportedProduct(c, provider, OverseasStock, rvseRoute)
	}
	unifiedNormalizeSuccess(c, orderNo, req.DryRun, true)
	return nil
}

// unifiedKISAccount injects the server-side KIS account. A raw account field
// from the client is never read; without a loaded config the delegated
// proxy path keeps its own config_missing handling and audit.
func unifiedKISAccount(c *fiber.Ctx, d *Deps, body map[string]any) error {
	if d == nil || d.Auth == nil {
		return nil
	}
	cfg := d.Auth.Config()
	if cfg == nil {
		return nil
	}
	acct, prod := acctNumbers(cfg, executionTradeMode(c, d))
	if err := validateConfiguredAccount(executionTradeMode(c, d), acct, prod); err != nil {
		return unifiedReject(c, err.Error())
	}
	body["CANO"], body["ACNT_PRDT_CD"] = acct, prod
	return nil
}

func unifiedSetBody(c *fiber.Ctx, body map[string]any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return errJSON(c, fiber.StatusBadRequest, "invalid json body")
	}
	c.Request().SetBody(raw)
	return nil
}

// unifiedNormalizeSuccess adds the shared OrderResponse fields to a delegated
// success. Error responses are left exactly as the canonical path wrote them
// (C1 contract); no message-based classification happens here.
func unifiedNormalizeSuccess(c *fiber.Ctx, requestOrderNo string, dryRun, reviseCancel bool) {
	statusCode := c.Response().StatusCode()
	body := c.Response().Body()
	if statusCode >= fiber.StatusBadRequest || !mutationCallSucceeded(statusCode, body) {
		return
	}
	var payload map[string]any
	if json.Unmarshal(body, &payload) != nil || payload == nil {
		return
	}
	data := asMap(payload["data"])
	if data == nil {
		data = map[string]any{}
	}
	orderID := mapString(data, "order_id")
	if orderID == "" {
		orderID = mapString(asMap(asMap(payload["kis"])["output"]), "ODNO", "odno")
	}
	if orderID == "" {
		orderID = mapString(asMap(payload["output"]), "ODNO", "odno")
	}
	if orderID == "" {
		orderID = mapString(payload, "order_id")
	}
	data["order_id"] = orderID
	isDryRun := dryRun || mapBool(payload, "dry_run")
	if mapString(data, "status") == "" {
		data["status"] = map[bool]string{true: "validated", false: "submitted"}[isDryRun]
	}
	message := firstNonEmptyString(mapString(data, "message"), mapString(payload, "message"), "주문 요청이 접수되었습니다")
	data["message"] = message
	payload["data"] = data
	payload["status"] = "success"
	if mapString(payload, "message") == "" {
		payload["message"] = message
	}
	if reviseCancel {
		payload["success"] = true
		payload["dry_run"] = isDryRun
		payload["order_no"] = firstNonEmptyString(orderID, requestOrderNo)
	}
	if !isDryRun {
		clearMarketCacheForUser(user(c), "order-pending", "order-history", "order-account", "buyable")
	}
	c.Status(statusCode)
	_ = c.JSON(payload)
}

func unifiedBuyable(c *fiber.Ctx, d *Deps) error {
	market := strings.ToLower(strings.TrimSpace(c.Query("market")))
	code := strings.ToUpper(strings.TrimSpace(firstNonEmptyString(c.Query("stock_code"), c.Query("code"))))
	priceParam := strings.TrimSpace(c.Query("price", "0"))
	price, err := strconv.ParseFloat(priceParam, 64)
	if err != nil || math.IsNaN(price) || math.IsInf(price, 0) || price < 0 {
		return errJSON(c, fiber.StatusBadRequest, "invalid price")
	}
	provider, profile := executionProvider(c, d), executionProfile(c, d)
	switch market {
	case "kr":
		return brokerFor(provider).Buyable(c, d, profile, code, int(math.Round(price)))
	case "us":
	default:
		return errJSON(c, fiber.StatusBadRequest, "market must be kr or us")
	}
	exchange := strings.ToUpper(strings.TrimSpace(c.Query("exchange")))
	if code == "" || (provider != "toss" && exchange == "") {
		return errJSON(c, fiber.StatusBadRequest, "stock_code and exchange are required")
	}
	mode := executionTradeMode(c, d)
	cacheKey := marketCacheKey("buyable", user(c), mode, provider, normalizeExecutionProfile(profile), "us", code, exchange, priceParam)
	if entry, ok := loadFreshMarketCache(cacheKey); ok {
		return c.JSON(cloneMarketPayload(entry.payload))
	}
	data, err := unifiedUSBuyableData(c, d, provider, profile, mode, code, exchange, price)
	if err != nil {
		logBrokerReadFailure(provider, "us-buyable", err)
		message := "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요."
		if entry, ok := loadStaleMarketCache(cacheKey); ok {
			stale := cloneMarketPayload(entry.payload)
			stale["stale"] = true
			stale["stale_reason"], stale["status"] = message, "error"
			return c.Status(fiber.StatusBadGateway).JSON(stale)
		}
		return errJSON(c, fiber.StatusBadGateway, message)
	}
	out := fiber.Map{"status": "success", "data": data}
	storeMarketCache(cacheKey, "US-BUYABLE", out, buyableCacheTTL, buyableCacheStaleTTL)
	return c.JSON(cloneMarketPayload(out))
}

func unifiedUSBuyableData(c *fiber.Ctx, d *Deps, provider, profile, mode, code, exchange string, price float64) (fiber.Map, error) {
	data := fiber.Map{"stock_code": code, "price": price, "currency": "USD", "amount": nil, "quantity": nil, "exchange_rate": nil, "amount_state": "unavailable", "quantity_state": "unavailable"}
	switch provider {
	case "kis":
		if d == nil || d.KIS == nil || d.Auth == nil {
			return nil, fmt.Errorf("kis client not configured")
		}
		cfg := d.Auth.Config()
		if cfg == nil {
			return nil, fmt.Errorf("config not loaded")
		}
		acct, prod := acctNumbers(cfg, mode)
		if err := validateConfiguredAccount(mode, acct, prod); err != nil {
			return nil, err
		}
		trID := "TTTS3007R"
		if mode != "prod" {
			trID = "VTTS3007R"
		}
		raw, err := d.KIS.Call(executionKISContext(c), user(c), mode, fiber.MethodGet, "/uapi/overseas-stock/v1/trading/inquire-psamount", trID,
			map[string]string{"CANO": acct, "ACNT_PRDT_CD": prod, "OVRS_EXCG_CD": exchange, "OVRS_ORD_UNPR": fmt.Sprintf("%.4f", price), "ITEM_CD": code}, nil)
		if err != nil {
			return nil, err
		}
		doc, err := parseKISBody(raw)
		if err != nil {
			return nil, err
		}
		if rt := mapString(doc, "rt_cd"); rt != "" && rt != "0" {
			return nil, fmt.Errorf("kis inquire-psamount rt_cd=%s", rt)
		}
		out := asMap(doc["output"])
		if out == nil {
			return nil, fmt.Errorf("KIS overseas buyable output is missing")
		}
		if amount, ok := tossBalanceNumber(mapString(out, "ovrs_ord_psbl_amt")); ok {
			data["amount"], data["amount_state"] = amount, "actual"
		}
		if quantity, ok := tossBalanceNumber(mapString(out, "max_ord_psbl_qty", "ord_psbl_qty")); ok {
			data["quantity"], data["quantity_state"] = quantity, "actual"
		}
		if rate, ok := tossBalanceNumber(mapString(out, "exrt")); ok {
			data["exchange_rate"] = rate
		}
		if cur := mapString(out, "tr_crcy_cd"); cur != "" {
			data["currency"] = cur
		}
		return data, nil
	case "kiwoom", "ls", "toss":
		args := c.Request().URI().QueryArgs()
		args.Set("ITEM_CD", code)
		args.Set("OVRS_EXCG_CD", exchange)
		args.Set("OVRS_ORD_UNPR", strconv.FormatFloat(price, 'f', -1, 64))
		raw, err := overseasBuyable(c, d, provider, profile)
		if err != nil {
			return nil, err
		}
		out := asMap(raw["output"])
		amount, ok := out["ovrs_ord_psbl_amt"].(float64)
		if !ok {
			return nil, fmt.Errorf("%s overseas buying power unavailable", provider)
		}
		data["amount"], data["amount_state"] = amount, "actual"
		if rate, ok := out["exrt"].(float64); ok {
			data["exchange_rate"] = rate
		}
		if provider == "kiwoom" {
			if quantity, ok := out["max_ord_psbl_qty"].(float64); ok {
				data["quantity"], data["quantity_state"] = quantity, "actual"
			}
			return data, nil
		}
		// LS/Toss expose cash only; quantity is an estimate and needs a price.
		if price > 0 {
			data["quantity"], data["quantity_state"] = math.Floor(amount/price), "estimated"
		}
		return data, nil
	}
	return nil, fmt.Errorf("unsupported overseas broker %s", provider)
}
