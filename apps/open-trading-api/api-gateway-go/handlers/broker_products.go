package handlers

import (
	"encoding/json"
	"strings"

	"github.com/gofiber/fiber/v2"
)

// ProductBroker extends the existing domestic-stock contract without adding
// broker APIs. The generated route supplies its exact operation and KIS proxy;
// only the KIS adapter may invoke that proxy. No path matching or fall-through.
type ProductBroker interface {
	ProductOrder(*fiber.Ctx, *Deps, BrokerProduct, string, fiber.Handler) error
	ProductAccount(*fiber.Ctx, *Deps, BrokerProduct, string, fiber.Handler) error
}
type BrokerProduct string

const (
	OverseasStock        BrokerProduct = "overseas_stock"
	DomesticFutureOption BrokerProduct = "domestic_futureoption"
	DomesticBond         BrokerProduct = "domestic_bond"
	OverseasFutureOption BrokerProduct = "overseas_futureoption"
)

type ProductCapabilities struct {
	Order        bool `json:"order"`
	ReviseCancel bool `json:"revise_cancel"`
	Balance      bool `json:"balance"`
	History      bool `json:"history"`
	Pending      bool `json:"pending"`
	// DepositOrderable is the existing cash/orderable query, not a new cash API.
	DepositOrderable bool `json:"deposit_orderable"`
}

func productCapabilities(kis, overseas bool) map[BrokerProduct]ProductCapabilities {
	return map[BrokerProduct]ProductCapabilities{
		OverseasStock:        {Order: overseas, ReviseCancel: overseas, Balance: overseas, History: overseas, Pending: overseas, DepositOrderable: overseas},
		DomesticFutureOption: {Order: kis, ReviseCancel: kis, Balance: kis, History: kis, Pending: kis, DepositOrderable: kis},
		DomesticBond:         {Order: kis, ReviseCancel: kis, Balance: kis, History: kis, Pending: kis, DepositOrderable: kis},
		OverseasFutureOption: {Order: kis, ReviseCancel: kis, Balance: kis, History: kis, Pending: kis, DepositOrderable: kis},
	}
}
func unsupportedProduct(c *fiber.Ctx, provider string, product BrokerProduct, operation string) error {
	return c.Status(fiber.StatusNotImplemented).JSON(fiber.Map{"status": "error", "error_code": "broker_feature_unsupported", "broker": provider, "product": product, "operation": operation, "message": "selected broker does not implement this product operation"})
}

// overseasStockOrderBodyFields returns every string value stored under any of
// the names (case-insensitive). All values are returned so a request that mixes
// keys cannot pick which one is inspected by map iteration order.
func overseasStockOrderBodyFields(raw map[string]any, names ...string) []string {
	var out []string
	for key, value := range raw {
		for _, name := range names {
			if !strings.EqualFold(key, name) {
				continue
			}
			if text, ok := value.(string); ok {
				out = append(out, strings.TrimSpace(text))
			}
			break
		}
	}
	return out
}

// overseasStockOrderPayloadMaps returns the body plus any nested "request"
// object (any case): KIS order proxies flatten that wrapper before sending, so
// the guard must inspect it too.
func overseasStockOrderPayloadMaps(raw map[string]any) []map[string]any {
	maps := []map[string]any{raw}
	for key, value := range raw {
		if !strings.EqualFold(key, "request") {
			continue
		}
		if nested, ok := value.(map[string]any); ok {
			maps = append(maps, nested)
		}
	}
	return maps
}

// rejectOverseasFOSymbols refuses the request when ANY candidate symbol field
// in any given map is an overseas-futures master code.
func rejectOverseasFOSymbols(d *Deps, maps ...map[string]any) error {
	for _, raw := range maps {
		for _, symbol := range overseasStockOrderBodyFields(raw, "PDNO", "stock_code", "symbol") {
			if err := rejectUnsupportedOrderProduct(d, "us", symbol); err != nil {
				return err
			}
		}
	}
	return nil
}

// isExplicitOverseasPlainCancel is true only when at least one
// RVSE_CNCL_DVSN_CD key exists and every one (any case, any map) is the string
// "02". Any non-string or other value fails closed.
func isExplicitOverseasPlainCancel(maps ...map[string]any) bool {
	seen := 0
	for _, raw := range maps {
		for key, value := range raw {
			if !strings.EqualFold(key, "RVSE_CNCL_DVSN_CD") {
				continue
			}
			text, ok := value.(string)
			if !ok || strings.TrimSpace(text) != "02" {
				return false
			}
			seen++
		}
	}
	return seen > 0
}

// rejectOverseasFOOnStockOrder blocks overseas-futures master codes on the
// overseas stock order routes before any broker transmission. Plain cancels
// (reservation cancel, RVSE_CNCL_DVSN_CD=02 on every spelling) stay allowed.
func rejectOverseasFOOnStockOrder(c *fiber.Ctx, d *Deps, operation string) error {
	if operation == "order-resv-ccnl" || len(c.Body()) == 0 {
		return nil
	}
	var raw map[string]any
	if err := json.Unmarshal(c.Body(), &raw); err != nil {
		return nil
	}
	maps := overseasStockOrderPayloadMaps(raw)
	if (operation == "order-rvsecncl" || operation == "daytime-order-rvsecncl") && isExplicitOverseasPlainCancel(maps...) {
		return nil
	}
	return rejectOverseasFOSymbols(d, maps...)
}

func brokerProductOrder(d *Deps, product BrokerProduct, operation string, kis fiber.Handler) fiber.Handler {
	return func(c *fiber.Ctx) error {
		if product == OverseasStock {
			if err := rejectOverseasFOOnStockOrder(c, d, operation); err != nil {
				return mutateErrJSON(c, err)
			}
		}
		return brokerFor(executionProvider(c, d)).ProductOrder(c, d, product, operation, kis)
	}
}
func brokerProductAccount(d *Deps, product BrokerProduct, operation string, kis fiber.Handler) fiber.Handler {
	return func(c *fiber.Ctx) error {
		return brokerFor(executionProvider(c, d)).ProductAccount(c, d, product, operation, kis)
	}
}
func (b kisBroker) ProductOrder(c *fiber.Ctx, d *Deps, product BrokerProduct, operation string, kis fiber.Handler) error {
	if !b.Capabilities().Products[product].Order {
		return unsupportedProduct(c, b.Name(), product, operation)
	}
	return kis(c)
}
func isOverseasAllWildcard(value string) bool {
	switch strings.ToUpper(strings.TrimSpace(value)) {
	case "", "%", "ALL":
		return true
	default:
		return false
	}
}

func normalizeKISOverseasAccountQuery(c *fiber.Ctx, d *Deps, operation string) {
	args := c.Request().URI().QueryArgs()
	switch operation {
	case "inquire-nccs":
		// KIS TTTS3018R/VTTS3018R (apps/open-trading-api/examples_llm/overseas_stock/inquire_nccs/inquire_nccs.py:49):
		// NASD 인 경우만 미국 전체(나스닥·뉴욕·아멕스) 조회되며 공백 입력 시 연속조회 불가하므로 와일드카드를 NASD로 정규화한다.
		if val, _ := firstQueryValue(c, "OVRS_EXCG_CD", "ovrs_excg_cd"); isOverseasAllWildcard(val) {
			args.Set("OVRS_EXCG_CD", "NASD")
			args.Del("ovrs_excg_cd")
		}
	case "inquire-ccnl":
		// KIS TTTS3035R/VTTS3035R: prod uses "%" for all symbols/exchanges; vps requires "".
		wildcard := "%"
		if executionTradeMode(c, d) == "vps" {
			wildcard = ""
		}
		if val, _ := firstQueryValue(c, "PDNO", "pdno"); isOverseasAllWildcard(val) {
			args.Set("PDNO", wildcard)
			args.Del("pdno")
		}
		if val, _ := firstQueryValue(c, "OVRS_EXCG_CD", "ovrs_excg_cd"); isOverseasAllWildcard(val) {
			args.Set("OVRS_EXCG_CD", wildcard)
			args.Del("ovrs_excg_cd")
		}
	}
}

func (b kisBroker) ProductAccount(c *fiber.Ctx, d *Deps, product BrokerProduct, operation string, kis fiber.Handler) error {
	if !b.Capabilities().Products[product].Balance {
		return unsupportedProduct(c, b.Name(), product, operation)
	}
	if product == OverseasStock {
		normalizeKISOverseasAccountQuery(c, d, operation)
		if operation == "inquire-balance" && d != nil && d.KIS != nil && d.Auth != nil {
			return kisOverseasBalance(c, d)
		}
	}
	return kis(c)
}
func (b unavailableBroker) ProductOrder(c *fiber.Ctx, d *Deps, product BrokerProduct, operation string, kis fiber.Handler) error {
	return unsupportedProduct(c, b.provider, product, operation)
}
func (b unavailableBroker) ProductAccount(c *fiber.Ctx, d *Deps, product BrokerProduct, operation string, kis fiber.Handler) error {
	return unsupportedProduct(c, b.provider, product, operation)
}

// overseasProductBrokerBase implements ProductBroker for brokers whose product
// surface is limited to overseas stocks. The outer broker embeds it with its
// provider name initialized by brokerFor.
type overseasProductBrokerBase struct {
	provider string
}

func (b overseasProductBrokerBase) Name() string { return b.provider }

func (b overseasProductBrokerBase) Capabilities() BrokerCapabilities {
	return BrokerCapabilities{}
}

type overseasProductBrokerIdentity interface {
	Name() string
	Capabilities() BrokerCapabilities
}

func (b overseasProductBrokerBase) ProductOrder(c *fiber.Ctx, d *Deps, product BrokerProduct, operation string, kis fiber.Handler) error {
	if product != OverseasStock {
		return unsupportedProduct(c, b.provider, product, operation)
	}
	return handleOverseasBrokerOrder(c, d, b, operation)
}

func (b overseasProductBrokerBase) ProductAccount(c *fiber.Ctx, d *Deps, product BrokerProduct, operation string, kis fiber.Handler) error {
	if product != OverseasStock {
		return unsupportedProduct(c, b.provider, product, operation)
	}
	return handleOverseasBrokerAccount(c, d, b, operation)
}

// serveDomesticPendingOrders owns the shared cache/merge/stale/error envelope
// for Kiwoom and Toss domestic pending-order reads.
func serveDomesticPendingOrders(c *fiber.Ctx, d *Deps, provider, trID, profile string, fetch func() ([]fiber.Map, error)) error {
	cacheKey := marketCacheKey("order-pending", user(c), executionTradeMode(c, d), provider, normalizeExecutionProfile(profile))
	scope := executionScopeMode(executionTradeMode(c, d), provider, profile)
	mergeContext := reconcileMergeContext{d, executionProvider(c, d), executionProfile(c, d), "kr"}
	if entry, ok := loadFreshMarketCache(cacheKey); ok {
		return c.JSON(mergeOptimisticPending(user(c), scope, cloneMarketPayload(entry.payload), mergeContext))
	}
	orders, err := fetch()
	if err != nil {
		logBrokerReadFailure(provider, trID, err)
		if entry, ok := loadStaleMarketCache(cacheKey); ok {
			stale := mergeOptimisticPending(user(c), scope, cloneMarketPayload(entry.payload), mergeContext)
			stale["stale"] = true
			stale["stale_reason"], stale["status"] = "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.", "error"
			return c.Status(fiber.StatusBadGateway).JSON(stale)
		}
		return errJSON(c, fiber.StatusBadGateway, "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.")
	}
	out := successEnvelope(trID, fiber.Map{
		"orders":      orders,
		"total_count": len(orders),
	})
	out = mergeOptimisticPending(user(c), scope, out, mergeContext)
	storeMarketCache(cacheKey, trID, out, pendingOrdersCacheTTL, pendingOrdersCacheStaleTTL)
	return c.JSON(cloneMarketPayload(out))
}

// serveDomesticHoldings owns the shared error/success envelope for Kiwoom,
// LS, and Toss domestic holdings reads.
func serveDomesticHoldings(c *fiber.Ctx, provider, trID string, fetch func() ([]fiber.Map, error)) error {
	holdings, err := fetch()
	if err != nil {
		logBrokerReadFailure(provider, trID, err)
		return errJSON(c, fiber.StatusBadGateway, "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요.")
	}
	return c.JSON(successEnvelope(trID, holdings))
}
