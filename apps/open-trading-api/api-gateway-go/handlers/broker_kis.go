package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
)

func kisStopPages(ctx context.Context, d *Deps, scope stopScope, history bool, venue string) ([][]byte, error) {
	if d.Auth == nil || d.KIS == nil || d.Auth.Config() == nil {
		return nil, errors.New("KIS execution account unavailable")
	}
	account, product := acctNumbers(d.Auth.Config(), "prod")
	if err := validateConfiguredAccount("prod", account, product); err != nil || account != scope.Account {
		return nil, errors.New("KIS execution account mismatch")
	}
	path, tr := "/uapi/domestic-stock/v1/trading/inquire-psbl-rvsecncl", "TTTC0084R"
	params := map[string]string{
		"CANO": account, "ACNT_PRDT_CD": product, "CTX_AREA_FK100": "", "CTX_AREA_NK100": "",
		"INQR_DVSN_1": "0", "INQR_DVSN_2": "1",
	}
	if history {
		if venue != "KRX" && venue != "NXT" && venue != "SOR" {
			return nil, errors.New("KIS stop history exchange unavailable")
		}
		path, tr = "/uapi/domestic-stock/v1/trading/inquire-daily-ccld", "TTTC0081R"
		params = kisDailyCcldParams(account, product, scope.TradingDate, scope.TradingDate, "00")
		params["EXCG_ID_DVSN_CD"] = venue
	}
	pages, end, err := kisAccountPages(ctx, d, scope.User, "prod", path, tr, params,
		"CTX_AREA_FK100", "CTX_AREA_NK100", "ctx_area_fk100", "ctx_area_nk100")
	raw := make([][]byte, 0, len(pages))
	for _, page := range pages {
		raw = append(raw, page.raw)
	}
	if err != nil {
		return raw, err
	}
	if end != "final" {
		return raw, errors.New("KIS stop query incomplete: " + end)
	}
	return raw, nil
}

// kisBroker is the default AccountBroker: KIS via the Rust core-engine for
// order placement/cancel, and KIS REST (through d.KIS) for account reads. This
// is the code that previously lived inline in the orders.go / account.go default
// (non-provider) branches; moving it here makes KIS just another broker.
type kisBroker struct{}

func (kisBroker) Name() string { return "kis" }

func (kisBroker) Capabilities() BrokerCapabilities {
	return BrokerCapabilities{Products: productCapabilities(true, true), RequiresAccountAuth: true, OverseasReference: true, RoutingMode: "sor_supported", FillKind: "native", BrokerResidentStop: brokerStopSpecFor("kis", "kr").Supported, Overseas: true, OverseasReservation: true}
}

func (kisBroker) PlaceOrder(c *fiber.Ctx, d *Deps, profile string, req brokerOrderExecuteRequest) (brokerExecResult, error) {
	if req.IsBrokerStop && !brokerStopSpecFor("kis", "kr").Supported {
		return brokerExecResult{}, errBrokerStopUnsupported("kis")
	}
	if err := rejectGTPStopConflict(req.Intent, req.StopPrice, req.IsBrokerStop); err != nil {
		return brokerExecResult{}, err
	}
	traceID := ensureMutationTraceID(c)
	c.Request().Header.Set("X-Trade-Mode", executionTradeMode(c, d))
	statusCode, respBody, contentType, err := callJSONWithAuthMutate(c, d.RustEngine, d, "/api/orders/execute", func(payload map[string]any) {
		delete(payload, "dry_run")
		applyKisOfficialPriceIntent(payload, req.Intent)
		applyKisBrokerStop(payload, req)
	})
	if err != nil {
		return brokerExecResult{}, asMutationError(err)
	}
	respBody = normalizeMutationPayloadBytes(respBody, statusCode, traceID)
	var payload fiber.Map
	if err := json.Unmarshal(respBody, &payload); err != nil {
		// Raw bytes are the source of truth (passed through to the client); a
		// non-JSON body just means we cannot extract OrgNo. Log, don't fail.
		log.Printf("kisBroker.PlaceOrder: order-execute response not JSON (using raw bytes): %v", err)
	}
	orgNo := ""
	if output := asMap(asMap(payload["kis"])["output"]); output != nil {
		orgNo = asString(output["KRX_FWDG_ORD_ORGNO"])
		if orgNo == "" {
			orgNo = asString(output["krx_fwdg_ord_orgno"])
		}
	}
	return brokerExecResult{Raw: respBody, StatusCode: statusCode, ContentType: contentType, Body: payload, OrgNo: orgNo}, nil
}

func (kisBroker) CancelOrder(c *fiber.Ctx, d *Deps, profile string, req brokerOrderCancelRequest) (brokerExecResult, error) {
	traceID := ensureMutationTraceID(c)
	c.Request().Header.Set("X-Trade-Mode", executionTradeMode(c, d))
	statusCode, respBody, contentType, err := callJSONWithAuthMutate(c, d.RustEngine, d, "/api/orders/cancel", func(payload map[string]any) {
		delete(payload, "dry_run")
	})
	if err != nil {
		return brokerExecResult{}, asMutationError(err)
	}
	respBody = normalizeMutationPayloadBytes(respBody, statusCode, traceID)
	var payload fiber.Map
	if err := json.Unmarshal(respBody, &payload); err != nil {
		// Raw bytes are passed through to the client; log the parse miss only.
		log.Printf("kisBroker.CancelOrder: order-cancel response not JSON (using raw bytes): %v", err)
	}
	return brokerExecResult{Raw: respBody, StatusCode: statusCode, ContentType: contentType, Body: payload}, nil
}

func (kisBroker) Pending(c *fiber.Ctx, d *Deps, profile string) error {
	provider := executionProvider(c, d)
	m := executionTradeMode(c, d)
	trID := "TTTC0081R"
	if m != "prod" {
		trID = "VTTC0081R"
	}
	day := kstDate()
	cacheKey := marketCacheKey("order-pending", user(c), m, provider, normalizeExecutionProfile(profile), day)
	scopeMode := executionScopeMode(m, provider, profile)
	if entry, ok := loadFreshMarketCache(cacheKey); ok {
		return c.JSON(mergeOptimisticPending(user(c), scopeMode, cloneMarketPayload(entry.payload), reconcileMergeContext{d, executionProvider(c, d), executionProfile(c, d), "kr"}))
	}
	cfg := d.Auth.Config()
	if cfg == nil {
		return errJSON(c, fiber.StatusServiceUnavailable, "config not loaded")
	}
	acct, prod := acctNumbers(cfg, m)
	if err := validateConfiguredAccount(m, acct, prod); err != nil {
		return errJSON(c, fiber.StatusBadRequest, err.Error())
	}
	query := kisDailyCcldParams(acct, prod, day, day, "02")
	if m != "prod" {
		query["EXCG_ID_DVSN_CD"] = "KRX" // Paper trading supports KRX only.
	}
	raw, err := kisDomesticRead(d,
		executionKISContext(c), user(c), m,
		"/uapi/domestic-stock/v1/trading/inquire-daily-ccld",
		trID,
		// 당일 체결 조회 구간(시작=종료=오늘). 국장 벽시계 날짜(kst.go).
		query,
		nil,
	)
	if err != nil {
		logBrokerReadFailure("kis", trID, err)
		if entry, ok := loadStaleMarketCache(cacheKey); ok {
			stale := mergeOptimisticPending(user(c), scopeMode, cloneMarketPayload(entry.payload), reconcileMergeContext{d, executionProvider(c, d), executionProfile(c, d), "kr"})
			stale["stale"] = true
			stale["stale_reason"] = "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요."
			stale["status"] = "error"
			return c.Status(fiber.StatusBadGateway).JSON(stale)
		}
		return errJSON(c, fiber.StatusBadGateway, "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.")
	}
	out, err := normalizedPending(trID, raw)
	if err != nil {
		logBrokerReadFailure("kis", trID, err)
		if entry, ok := loadStaleMarketCache(cacheKey); ok {
			stale := mergeOptimisticPending(user(c), scopeMode, cloneMarketPayload(entry.payload), reconcileMergeContext{d, executionProvider(c, d), executionProfile(c, d), "kr"})
			stale["stale"] = true
			stale["stale_reason"] = "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요."
			stale["status"] = "error"
			return c.Status(fiber.StatusBadGateway).JSON(stale)
		}
		return errJSON(c, fiber.StatusBadGateway, "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.")
	}
	out = mergeOptimisticPending(user(c), scopeMode, out, reconcileMergeContext{d, executionProvider(c, d), executionProfile(c, d), "kr"})
	storeMarketCache(cacheKey, trID, out, pendingOrdersCacheTTL, pendingOrdersCacheStaleTTL)
	return c.JSON(cloneMarketPayload(out))
}

func (kisBroker) History(c *fiber.Ctx, d *Deps, profile string) error {
	provider := executionProvider(c, d)
	m := executionTradeMode(c, d)
	trID := "TTTC0081R"
	if m != "prod" {
		trID = "VTTC0081R"
	}
	startDate := normalizeOrderHistoryDate(c.Query("date_from"), kstDate())
	endDate := normalizeOrderHistoryDate(c.Query("date_to"), startDate)
	cacheKey := marketCacheKey("order-history", user(c), m, provider, normalizeExecutionProfile(profile), startDate, endDate)
	if entry, ok := loadFreshMarketCache(cacheKey); ok {
		return c.JSON(cloneMarketPayload(entry.payload))
	}
	cfg := d.Auth.Config()
	if cfg == nil {
		return errJSON(c, fiber.StatusServiceUnavailable, "config not loaded")
	}
	acct, prod := acctNumbers(cfg, m)
	if err := validateConfiguredAccount(m, acct, prod); err != nil {
		return errJSON(c, fiber.StatusBadRequest, err.Error())
	}
	query := kisDailyCcldParams(acct, prod, startDate, endDate, "00")
	if m != "prod" {
		query["EXCG_ID_DVSN_CD"] = "KRX" // Paper trading supports KRX only.
	}
	raw, err := kisDomesticRead(d,
		executionKISContext(c), user(c), m,
		"/uapi/domestic-stock/v1/trading/inquire-daily-ccld",
		trID,
		query,
		nil,
	)
	if err != nil {
		logBrokerReadFailure("kis", trID, err)
		if entry, ok := loadStaleMarketCache(cacheKey); ok {
			stale := cloneMarketPayload(entry.payload)
			stale["stale"] = true
			stale["stale_reason"] = "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요."
			stale["status"] = "error"
			return c.Status(fiber.StatusBadGateway).JSON(stale)
		}
		return errJSON(c, fiber.StatusBadGateway, "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.")
	}
	out, err := normalizedOrderHistory(trID, raw)
	if err != nil {
		logBrokerReadFailure("kis", trID, err)
		if entry, ok := loadStaleMarketCache(cacheKey); ok {
			stale := cloneMarketPayload(entry.payload)
			stale["stale"] = true
			stale["stale_reason"] = "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요."
			stale["status"] = "error"
			return c.Status(fiber.StatusBadGateway).JSON(stale)
		}
		return errJSON(c, fiber.StatusBadGateway, "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.")
	}
	storeMarketCache(cacheKey, trID, out, orderHistoryCacheTTL, orderHistoryCacheStaleTTL)
	return c.JSON(cloneMarketPayload(out))
}

func (kisBroker) OrderAccount(c *fiber.Ctx, d *Deps, profile string) error {
	provider := executionProvider(c, d)
	cfg := d.Auth.Config()
	if cfg == nil {
		return errJSON(c, fiber.StatusServiceUnavailable, "config not loaded")
	}
	m := executionTradeMode(c, d)
	acct, prod := acctNumbers(cfg, m)
	if err := validateConfiguredAccount(m, acct, prod); err != nil {
		return errJSON(c, fiber.StatusBadRequest, err.Error())
	}
	trID := "TTTC8434R"
	if m != "prod" {
		trID = "VTTC8434R"
	}
	cacheKey := marketCacheKey("order-account", user(c), m, provider, normalizeExecutionProfile(profile))
	if entry, ok := loadFreshMarketCache(cacheKey); ok {
		return c.JSON(cloneMarketPayload(entry.payload))
	}
	raw, err := kisDomesticRead(d,
		executionKISContext(c), user(c), m,
		"/uapi/domestic-stock/v1/trading/inquire-balance",
		trID,
		kisBalanceParams(acct, prod),
		nil,
	)
	if err != nil {
		logBrokerReadFailure("kis", trID, err)
		if entry, ok := loadStaleMarketCache(cacheKey); ok {
			stale := cloneMarketPayload(entry.payload)
			clearStaleSettlementDeposit(stale)
			stale["stale"] = true
			stale["stale_reason"] = "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요."
			stale["status"] = "error"
			return c.Status(fiber.StatusBadGateway).JSON(stale)
		}
		return errJSON(c, fiber.StatusBadGateway, "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.")
	}
	observedAt := time.Now().UTC().Format(time.RFC3339Nano)
	holdings, summary, err := balanceParts(raw)
	if err != nil {
		logBrokerReadFailure("kis", trID, err)
		if entry, ok := loadStaleMarketCache(cacheKey); ok {
			stale := cloneMarketPayload(entry.payload)
			clearStaleSettlementDeposit(stale)
			stale["stale"] = true
			stale["stale_reason"] = "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요."
			stale["status"] = "error"
			return c.Status(fiber.StatusBadGateway).JSON(stale)
		}
		return errJSON(c, fiber.StatusBadGateway, "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.")
	}
	result := successEnvelope(trID, fiber.Map{
		"cached_at":      observedAt,
		"deposit":        summary,
		"holdings":       holdings,
		"holdings_count": len(holdings),
	})
	storeMarketCache(cacheKey, trID, result, orderAccountCacheTTL, orderAccountCacheStaleTTL)
	return c.JSON(cloneMarketPayload(result))
}

func (kisBroker) AccountInfo(c *fiber.Ctx, d *Deps, profile string) error {
	provider := executionProvider(c, d)
	cfg := d.Auth.Config()
	if cfg == nil {
		return errJSON(c, fiber.StatusServiceUnavailable, "config not loaded")
	}
	m := executionTradeMode(c, d)
	acct, prod := acctNumbers(cfg, m)
	return c.JSON(successEnvelope("ACCOUNT-INFO", fiber.Map{
		"account_no":              maskAccount(acct),
		"account_no_full":         acct + "-" + prod,
		"account_type":            accountTypeName(prod),
		"prod_code":               prod,
		"is_vps":                  m != "prod",
		"mode":                    modeLabel(m),
		"provider":                provider,
		"provider_display":        executionProviderDisplay(provider),
		"account_profile":         normalizeExecutionProfile(profile),
		"account_profile_display": executionProfileDisplay(profile),
	}))
}

func (kisBroker) Balance(c *fiber.Ctx, d *Deps, profile string) error {
	cacheKey := marketCacheKey("order-account", user(c), executionTradeMode(c, d), "kis", normalizeExecutionProfile(profile), "balance")
	m := executionTradeMode(c, d)
	trID := "TTTC8434R"
	if m != "prod" {
		trID = "VTTC8434R"
	}
	cfg := d.Auth.Config()
	if cfg == nil {
		return errJSON(c, fiber.StatusServiceUnavailable, "config not loaded")
	}
	acct, prod := acctNumbers(cfg, m)
	if err := validateConfiguredAccount(m, acct, prod); err != nil {
		return errJSON(c, fiber.StatusBadRequest, err.Error())
	}
	raw, err := kisDomesticRead(d,
		executionKISContext(c), user(c), m,
		"/uapi/domestic-stock/v1/trading/inquire-balance",
		trID,
		kisBalanceParams(acct, prod),
		nil,
	)
	if err != nil {
		logBrokerReadFailure("kis", trID, err)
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
	_, summary, err := balanceParts(raw)
	if err != nil {
		logBrokerReadFailure("kis", trID, err)
		if entry, ok := loadStaleMarketCache(cacheKey); ok {
			stale := cloneMarketPayload(entry.payload)
			clearStaleSettlementDeposit(stale)
			stale["stale"] = true
			stale["stale_reason"], stale["status"] = "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.", "error"
			return c.Status(fiber.StatusBadGateway).JSON(stale)
		}
		return errJSON(c, fiber.StatusBadGateway, "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.")
	}
	summary["cached_at"] = observedAt
	result := successEnvelope(trID, summary)
	// Preserve the last success for failures; normal balance requests still fetch.
	storeMarketCache(cacheKey, trID, result, 0, orderAccountCacheStaleTTL)
	return c.JSON(cloneMarketPayload(result))
}

func (kisBroker) Holdings(c *fiber.Ctx, d *Deps, profile string) error {
	m := executionTradeMode(c, d)
	trID := "TTTC8434R"
	if m != "prod" {
		trID = "VTTC8434R"
	}
	cfg := d.Auth.Config()
	if cfg == nil {
		return errJSON(c, fiber.StatusServiceUnavailable, "config not loaded")
	}
	acct, prod := acctNumbers(cfg, m)
	if err := validateConfiguredAccount(m, acct, prod); err != nil {
		return errJSON(c, fiber.StatusBadRequest, err.Error())
	}
	raw, err := kisDomesticRead(d,
		executionKISContext(c), user(c), m,
		"/uapi/domestic-stock/v1/trading/inquire-balance",
		trID,
		kisBalanceParams(acct, prod),
		nil,
	)
	if err != nil {
		logBrokerReadFailure("kis", trID, err)
		return errJSON(c, fiber.StatusBadGateway, "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.")
	}
	holdings, _, err := balanceParts(raw)
	if err != nil {
		logBrokerReadFailure("kis", trID, err)
		return errJSON(c, fiber.StatusBadGateway, "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.")
	}
	return c.JSON(successEnvelope(trID, holdings))
}

func (kisBroker) Buyable(c *fiber.Ctx, d *Deps, profile, code string, requestPrice int) error {
	provider := executionProvider(c, d)
	m := executionTradeMode(c, d)
	trID := "TTTC8908R"
	if m != "prod" {
		trID = "VTTC8908R"
	}
	cacheKey := marketCacheKey("buyable", user(c), m, provider, normalizeExecutionProfile(profile), code, c.Query("price", "0"))
	if entry, ok := loadFreshMarketCache(cacheKey); ok {
		return c.JSON(cloneMarketPayload(entry.payload))
	}
	cfg := d.Auth.Config()
	if cfg == nil {
		return errJSON(c, fiber.StatusServiceUnavailable, "config not loaded")
	}
	acct, prod := acctNumbers(cfg, m)
	if err := validateConfiguredAccount(m, acct, prod); err != nil {
		return errJSON(c, fiber.StatusBadRequest, err.Error())
	}
	raw, err := d.KIS.Call(
		executionKISContext(c), user(c), m,
		fiber.MethodGet,
		"/uapi/domestic-stock/v1/trading/inquire-psbl-order",
		trID,
		map[string]string{
			"CANO":                 acct,
			"ACNT_PRDT_CD":         prod,
			"PDNO":                 code,
			"ORD_UNPR":             "0",
			"ORD_DVSN":             "01",
			"CMA_EVLU_AMT_ICLD_YN": "N",
			"OVRS_ICLD_YN":         "N",
		},
		nil,
	)
	if err != nil {
		logBrokerReadFailure("kis", trID, err)
		if entry, ok := loadStaleMarketCache(cacheKey); ok {
			stale := cloneMarketPayload(entry.payload)
			stale["stale"] = true
			stale["stale_reason"], stale["status"] = "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.", "error"
			return c.Status(fiber.StatusBadGateway).JSON(stale)
		}
		return errJSON(c, fiber.StatusBadGateway, "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.")
	}
	out, err := normalizedBuyable(trID, raw, code, requestPrice)
	if err != nil {
		logBrokerReadFailure("kis", trID, err)
		if entry, ok := loadStaleMarketCache(cacheKey); ok {
			stale := cloneMarketPayload(entry.payload)
			stale["stale"] = true
			stale["stale_reason"], stale["status"] = "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.", "error"
			return c.Status(fiber.StatusBadGateway).JSON(stale)
		}
		return errJSON(c, fiber.StatusBadGateway, "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.")
	}
	storeMarketCache(cacheKey, trID, out, buyableCacheTTL, buyableCacheStaleTTL)
	return c.JSON(cloneMarketPayload(out))
}

func (kisBroker) overseasBuyableRaw(c *fiber.Ctx, d *Deps, mode, code, exchange string, price float64) ([]byte, error) {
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
	return d.KIS.Call(executionKISContext(c), user(c), mode, fiber.MethodGet, "/uapi/overseas-stock/v1/trading/inquire-psamount", trID,
		map[string]string{"CANO": acct, "ACNT_PRDT_CD": prod, "OVRS_EXCG_CD": exchange, "OVRS_ORD_UNPR": fmt.Sprintf("%.4f", price), "ITEM_CD": code}, nil)
}

// applyKisBrokerStop injects stop_price into the core-engine order body for a B2
// broker-resident stop. The core-engine (order_api.rs) turns a non-zero
// stop_price into KIS CNDT_PRIC (ord_dvsn forced). No-op for normal orders.
func applyKisBrokerStop(payload map[string]any, req brokerOrderExecuteRequest) {
	if req.IsBrokerStop && req.StopPrice > 0 && brokerStopSpecFor("kis", "kr").Supported {
		payload["stop_price"] = req.StopPrice
	}
}

func kisAftermarketOrderDivision(intent string) (string, bool) {
	code, ok := map[string]string{
		"limit": "41", "limit_ioc": "42", "limit_fok": "43",
		"best_limit": "44", "best_limit_ioc": "45", "best_limit_fok": "46",
		"priority_limit": "47",
	}[strings.ToLower(strings.TrimSpace(intent))]
	return code, ok
}

func applyKisOfficialPriceIntent(payload map[string]any, intent string) {
	normalized := strings.ToLower(strings.TrimSpace(intent))
	if normalized == "pre_offhours_close" {
		payload["intent"] = normalized
		return
	}
	if _, ok := kisAftermarketOrderDivision(normalized); ok {
		payload["intent"] = normalized
		return
	}
	if _, ok := map[string]string{"limit_gtp": "27", "best_limit_gtp": "28", "priority_limit_gtp": "29"}[normalized]; ok {
		payload["intent"] = normalized
	}
}

// kisDailyCcldParams is the shared inquire-daily-ccld query (was duplicated
// across kisBroker.Pending and kisBroker.History). The two call sites differ
// only in the date range and CCLD_DVSN ("02" 미체결, "00" 전체).
func kisDailyCcldParams(acct, prod, startDate, endDate, ccldDvsn string) map[string]string {
	return map[string]string{
		"CANO":            acct,
		"ACNT_PRDT_CD":    prod,
		"INQR_STRT_DT":    startDate,
		"INQR_END_DT":     endDate,
		"SLL_BUY_DVSN_CD": "00",
		"INQR_DVSN":       "00",
		"PDNO":            "",
		"CCLD_DVSN":       ccldDvsn,
		"EXCG_ID_DVSN_CD": "ALL",
		"ORD_GNO_BRNO":    "",
		"ODNO":            "",
		"INQR_DVSN_3":     "00",
		"INQR_DVSN_1":     "",
		"CTX_AREA_FK100":  "",
		"CTX_AREA_NK100":  "",
	}
}

// kisBalanceParams is the shared inquire-balance query (was duplicated across the
// orders /account and account /balance,/holdings handlers).
func kisBalanceParams(acct, prod string) map[string]string {
	return map[string]string{
		"CANO":         acct,
		"ACNT_PRDT_CD": prod,
		// 2026-09-14 의미: N=KRX 정규장 종가, X=NXT, Y=KRX+NXT 통합시세.
		// 기존 조회 의미와 같은 N을 유지한다.
		"AFHR_FLPR_YN":          "N",
		"OFL_YN":                "",
		"INQR_DVSN":             "02",
		"UNPR_DVSN":             "01",
		"FUND_STTL_ICLD_YN":     "N",
		"FNCG_AMT_AUTO_RDPT_YN": "N",
		"PRCS_DVSN":             "01",
		"CTX_AREA_FK100":        "",
		"CTX_AREA_NK100":        "",
	}
}
