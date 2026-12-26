package handlers

// Desk product info is one common catalogue/read path for KR and US desks.
// Stocks keep the existing four-panel route; only listed ETF/ETN reads use the
// existing ProductMarketData adapter, so MVP WTS #57 adds no second broker
// adapter and no direct KIS transport here. Unsupported product families and
// US ETF/ETN answer without any external call (U5).

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	kstpkg "github.com/fentanest/mytradingdesk/pkg/svckit/kst"
	"github.com/fentanest/mytradingdesk/pkg/svckit/symnorm"
	"github.com/gofiber/fiber/v2"
)

const (
	deskProductInfoCacheTTL       = 60 * time.Second
	deskProductInfoRefreshMinimum = 10 * time.Second
	deskProductInfoFetchedLayout  = time.RFC3339
)

type DeskProductFact struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	Value  string `json:"value"`
	Status string `json:"status"`
	Note   string `json:"note,omitempty"`
}

type DeskProductComponent struct {
	Code       string `json:"code"`
	Name       string `json:"name"`
	WeightPct  string `json:"weight_pct,omitempty"`
	Price      string `json:"price,omitempty"`
	EvalAmount string `json:"eval_amount,omitempty"`
	ChangePct  string `json:"change_pct,omitempty"`
}

type DeskProductComponents struct {
	Status string                 `json:"status"`
	Items  []DeskProductComponent `json:"items"`
	Note   string                 `json:"note,omitempty"`
}

type DeskProductUnsupportedField struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	Reason string `json:"reason"`
}

type DeskProductInfoResponse struct {
	Market            string                        `json:"market"`
	Symbol            string                        `json:"symbol"`
	Name              string                        `json:"name,omitempty"`
	ProductType       string                        `json:"product_type"`
	ProductLabel      string                        `json:"product_label"`
	OrderSupported    bool                          `json:"order_supported"`
	SupportStatus     string                        `json:"support_status"`
	SnapshotNature    string                        `json:"snapshot_nature"`
	FetchedAt         string                        `json:"fetched_at"`
	SourceLabel       string                        `json:"source_label"`
	Facts             []DeskProductFact             `json:"facts"`
	Components        DeskProductComponents         `json:"components"`
	UnsupportedFields []DeskProductUnsupportedField `json:"unsupported_fields"`
	Notice            string                        `json:"notice,omitempty"`
}

type deskProductInfoEntry struct {
	info      DeskProductInfoResponse
	fetchedAt time.Time
	expires   time.Time
}

type deskProductInfoFlight struct {
	done chan struct{}
	info DeskProductInfoResponse
}

type deskProductInfoCache struct {
	mu      sync.Mutex
	entries map[string]deskProductInfoEntry
	flights map[string]*deskProductInfoFlight
}

var deskProductInfoCacheStore = newDeskProductInfoCache()

func newDeskProductInfoCache() *deskProductInfoCache {
	return &deskProductInfoCache{
		entries: map[string]deskProductInfoEntry{},
		flights: map[string]*deskProductInfoFlight{},
	}
}

func RegisterDeskProductInfo(g fiber.Router, d *Deps) {
	g.Get("/product-info", deskProductInfoHandler(d))
}

func deskProductInfoHandler(d *Deps) fiber.Handler {
	return func(c *fiber.Ctx) error {
		market := strings.ToLower(strings.TrimSpace(c.Query("market")))
		if market != "kr" && market != "us" {
			return errJSON(c, fiber.StatusBadRequest, "조회할 시장을 확인해 주세요.")
		}
		symbol := strings.ToUpper(strings.TrimSpace(c.Query("symbol")))
		if symbol == "" {
			return errJSON(c, fiber.StatusBadRequest, "조회할 종목을 확인해 주세요.")
		}
		explicit := normalizeDeskProductType(c.Query("product_type"))
		refresh := strings.TrimSpace(c.Query("refresh")) == "1"
		// The data root isolates tests and deployments that share a process.
		key := dataRootOf(d) + "|" + market + ":" + symbol + ":" + explicit

		info := deskProductInfoCacheStore.load(key, refresh, func() (DeskProductInfoResponse, bool) {
			return buildDeskProductInfo(c.UserContext(), d, market, symbol, explicit)
		})
		return c.JSON(info)
	}
}

func (cache *deskProductInfoCache) load(key string, refresh bool, build func() (DeskProductInfoResponse, bool)) DeskProductInfoResponse {
	if info, ok := cache.hit(key, refresh); ok {
		return info
	}
	cache.mu.Lock()
	if info, ok := cache.hitLocked(key, refresh); ok {
		cache.mu.Unlock()
		return info
	}
	if flight, ok := cache.flights[key]; ok {
		cache.mu.Unlock()
		<-flight.done
		return flight.info
	}
	flight := &deskProductInfoFlight{done: make(chan struct{})}
	cache.flights[key] = flight
	cache.mu.Unlock()

	info, cacheable := build()
	flight.info = info

	cache.mu.Lock()
	if cacheable {
		fetchedAt := time.Now().UTC()
		if parsed, err := time.Parse(deskProductInfoFetchedLayout, info.FetchedAt); err == nil {
			fetchedAt = parsed
		}
		cache.entries[key] = deskProductInfoEntry{info: info, fetchedAt: fetchedAt, expires: time.Now().Add(deskProductInfoCacheTTL)}
	}
	delete(cache.flights, key)
	cache.mu.Unlock()
	close(flight.done)
	return info
}

func (cache *deskProductInfoCache) hit(key string, refresh bool) (DeskProductInfoResponse, bool) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	return cache.hitLocked(key, refresh)
}

func (cache *deskProductInfoCache) hitLocked(key string, refresh bool) (DeskProductInfoResponse, bool) {
	entry, ok := cache.entries[key]
	if !ok {
		return DeskProductInfoResponse{}, false
	}
	now := time.Now()
	if !now.Before(entry.expires) {
		return DeskProductInfoResponse{}, false
	}
	if refresh && now.Sub(entry.fetchedAt) >= deskProductInfoRefreshMinimum {
		return DeskProductInfoResponse{}, false
	}
	return entry.info, true
}

func normalizeDeskProductType(value string) string {
	switch strings.ToLower(strings.ReplaceAll(strings.TrimSpace(value), "-", "_")) {
	case "etf", "etn", "stock", "elw", "domestic_fo", "overseas_fo", "domestic_bond":
		return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(value), "-", "_"))
	default:
		return ""
	}
}

func deskProductLabel(productType string) string {
	switch productType {
	case "stock":
		return "주식"
	case "etf":
		return "ETF"
	case "etn":
		return "ETN"
	case "elw":
		return "ELW"
	case "domestic_fo":
		return "국내 선물·옵션"
	case "overseas_fo":
		return "해외 선물·옵션"
	case "domestic_bond":
		return "국내 채권"
	default:
		return "상품"
	}
}

func deskProductOrderSupported(productType string) bool {
	switch productType {
	case "stock", "etf", "etn":
		return true
	default:
		return false
	}
}

// classifyDomesticMasterSymbol classifies a domestic equity/ETF/ETN master row.
// Shared between product_info.go and symbols.go so search filters and product-info
// always agree on KR ETF/ETN classification.
func classifyDomesticMasterSymbol(row Symbol) string {
	switch {
	case (row.ETFGubun == "1" && row.SecurityGroup == "08"),
		(row.SecurityGroup == "EF" && (row.ETFGubun == "1" || row.ETFGubun == "8")):
		return "etf"
	case (row.ETFGubun == "2" && row.SecurityGroup == "15"),
		(row.SecurityGroup == "EN" && (row.ETFGubun == "2" || row.ETFGubun == "9")):
		return "etn"
	default:
		return "stock"
	}
}

func classifyUSMasterSymbol(row usSymbol) string {
	switch {
	case row.SecurityType == "3" && (row.Classification == "001" || row.Classification == "005"):
		return "etf"
	case row.SecurityType == "3" && (row.Classification == "002" || row.Classification == "006"):
		return "etn"
	default:
		return "stock"
	}
}

func classifyDeskProduct(market, symbol, dataRoot string) (string, string) {
	stores := sharedCatalogStores(dataRoot)
	switch market {
	case "kr":
		if list, err := stores.kr.loadCurrent(); err == nil {
			for _, row := range list {
				if !strings.EqualFold(strings.TrimSpace(row.Code), symbol) {
					continue
				}
				return classifyDomesticMasterSymbol(row), strings.TrimSpace(row.Name)
			}
		}
		if bond, ok := stores.krBonds.find(symbol); ok {
			return "domestic_bond", bond.Name
		}
		if fo, ok := stores.krFO.find(symbol); ok {
			return "domestic_fo", fo.Name
		}
		if elw, ok := stores.krELW.find(symbol); ok {
			return "elw", elw.Name
		}
		if validBondSecuritySymbol(symbol) && strings.HasPrefix(symbol, "KR") {
			return "domestic_bond", ""
		}
		// ELW-shaped code absent from every master (stale elw.json or none): never "stock".
		if isLikelyKRELWCode(strings.ToUpper(strings.TrimSpace(symbol))) {
			return "elw", ""
		}
		return "stock", ""
	case "us":
		for _, row := range stores.us.loadCurrent() {
			if !strings.EqualFold(strings.TrimSpace(row.Symbol), symbol) {
				continue
			}
			return classifyUSMasterSymbol(row), firstNonEmptyString(strings.TrimSpace(row.NameKo), strings.TrimSpace(row.NameEn))
		}
		if fo, ok := stores.usFO.find(symbol); ok {
			return "overseas_fo", firstNonEmptyString(fo.Name, fo.UnderlyingName, fo.Symbol)
		}
		return "stock", ""
	default:
		return "stock", ""
	}
}

func buildDeskProductInfo(ctx context.Context, d *Deps, market, symbol, explicit string) (DeskProductInfoResponse, bool) {
	info := DeskProductInfoResponse{
		Market:            market,
		Symbol:            symbol,
		FetchedAt:         time.Now().UTC().Format(deskProductInfoFetchedLayout),
		Facts:             []DeskProductFact{},
		Components:        DeskProductComponents{Status: "empty", Items: []DeskProductComponent{}},
		UnsupportedFields: []DeskProductUnsupportedField{},
	}
	classifiedType, catalogName := classifyDeskProduct(market, symbol, dataRootOf(d))
	productType := explicit
	if productType == "" {
		productType = classifiedType
	}
	info.ProductType = productType
	info.ProductLabel = deskProductLabel(productType)
	info.OrderSupported = deskProductOrderSupported(productType)
	info.Name = catalogName

	if productType == "overseas_fo" {
		if market != "us" {
			info.SupportStatus = "unsupported"
			info.SnapshotNature = "none"
			info.SourceLabel = "종목 마스터"
			info.Notice = "해외 선물·옵션은 미장(해외) 시장에서만 조회할 수 있습니다"
			return info, true
		}
		cacheable := fillLSOverseasFutureProductInfo(ctx, d, &info)
		return info, cacheable
	}

	switch {
	case productType == "stock":
		info.SupportStatus = "supported"
		info.SnapshotNature = "none"
		info.SourceLabel = "종목 마스터"
		return info, true
	case market == "us":
		if productType == "domestic_bond" || productType == "domestic_fo" || productType == "elw" {
			info.SupportStatus = "unsupported"
			info.SnapshotNature = "none"
			info.SourceLabel = "종목 마스터"
			info.Notice = info.ProductLabel + "은 국내 시장에서만 조회할 수 있습니다"
			if productType == "elw" {
				info.Notice = "ELW는 국내 시장에서만 조회할 수 있습니다"
			}
			return info, true
		}
		info.SupportStatus = "partial"
		info.SnapshotNature = "catalog_only"
		info.SourceLabel = "종목 마스터"
		info.Components = DeskProductComponents{Status: "unsupported", Items: []DeskProductComponent{}, Note: "미장은 구성종목 정보를 제공하지 않습니다"}
		for _, field := range []DeskProductUnsupportedField{
			{Key: "nav", Label: "NAV", Reason: "미장 조회 원천 미제공"},
			{Key: "disparity", Label: "괴리율", Reason: "미장 조회 원천 미제공"},
			{Key: "tracking_error", Label: "추적오차율", Reason: "미장 조회 원천 미제공"},
			{Key: "components", Label: "구성종목", Reason: "미장 조회 원천 미제공"},
			{Key: "lp_holding_rate", Label: "LP 보유비율", Reason: "미장 조회 원천 미제공"},
		} {
			info.UnsupportedFields = append(info.UnsupportedFields, field)
		}
		return info, true
	}

	switch productType {
	case "domestic_bond":
		cacheable := fillKISBondProductInfo(ctx, d, &info)
		return info, cacheable
	case "domestic_fo":
		cacheable := fillKISDomesticFOProductInfo(ctx, d, &info)
		return info, cacheable
	case "elw":
		cacheable := fillKISELWProductInfo(ctx, d, &info)
		return info, cacheable
	}

	info.SourceLabel = "한국투자증권 조회"
	if d == nil || d.ProductMarketData == nil {
		info.SupportStatus = "unsupported"
		info.SnapshotNature = "none"
		info.Notice = "한국투자증권 연결 후 조회할 수 있습니다"
		return info, false
	}
	switch productType {
	case "etf":
		cacheable := fillKISDeskProductInfo(ctx, d, &info, "etf", true)
		return info, cacheable
	case "etn":
		cacheable := fillKISDeskProductInfo(ctx, d, &info, "etn", false)
		return info, cacheable
	default:
		info.SupportStatus = "unsupported"
		info.SnapshotNature = "none"
		info.Notice = "상품 정보를 조회하지 못했습니다"
		return info, false
	}
}

const (
	productGuardELW         = "ELW 상품은 국내 주식 주문으로 전송할 수 없습니다"
	productGuardBond        = "국내 채권 상품은 국내 주식 주문으로 전송할 수 없습니다"
	productGuardFO          = "국내 선물·옵션 상품은 국내 주식 주문으로 전송할 수 없습니다"
	productGuardOverseasFO  = "해외 선물·옵션 상품은 해외 주식 주문으로 전송할 수 없습니다"
	productGuardELWBlind    = "ELW 마스터가 확인되지 않아 ELW 형식 종목의 주문을 차단했습니다"
	productGuardELWUnlisted = "ELW 형식 종목이 상장 주식 마스터에서 확인되지 않아 주문을 차단했습니다"
)

// isLikelyKRELWCode matches the KRX ELW short code shape: 6 chars, leading 5-8,
// remaining [0-9A-Z], at least one letter (e.g. 57JBHH, 58J297, 52K577).
func isLikelyKRELWCode(code string) bool {
	if len(code) != 6 || code[0] < '5' || code[0] > '8' {
		return false
	}
	letter := false
	for i := 1; i < len(code); i++ {
		c := code[i]
		switch {
		case c >= 'A' && c <= 'Z':
			letter = true
		case c >= '0' && c <= '9':
		default:
			return false
		}
	}
	return letter
}

// rejectUnsupportedDomesticOrderProduct stops ELW / bond / futures-options codes
// before any ledger registration or broker transmission on the domestic stock
// order paths. Without the ELW master, ELW-shaped codes not confirmed as listed
// stock/ETF/ETN fail closed.
func rejectUnsupportedDomesticOrderProduct(d *Deps, rawCode string) error {
	return rejectUnsupportedOrderProduct(d, "kr", rawCode)
}

// rejectUnsupportedOrderProduct is the single server-side product guard for the
// stock order paths of both markets. "us" rejects overseas-futures master codes.
func rejectUnsupportedOrderProduct(d *Deps, market, rawCode string) error {
	if market == "us" {
		lookup := strings.ToUpper(strings.TrimSpace(rawCode))
		if lookup == "" {
			return nil
		}
		if _, ok := sharedCatalogStores(dataRootOf(d)).usFO.find(lookup); ok {
			return fiber.NewError(fiber.StatusUnprocessableEntity, productGuardOverseasFO)
		}
		return nil
	}
	lookup := strings.ToUpper(strings.TrimSpace(rawCode))
	if lookup == "" {
		return nil
	}
	if len(lookup) == 7 && lookup[0] == 'A' && validELWSymbol(lookup[1:]) {
		lookup = lookup[1:]
	}
	stores := sharedCatalogStores(dataRootOf(d))
	if _, ok := stores.krELW.find(lookup); ok {
		return fiber.NewError(fiber.StatusUnprocessableEntity, productGuardELW)
	}
	if _, ok := stores.krBonds.find(lookup); ok || (validBondSecuritySymbol(lookup) && strings.HasPrefix(lookup, "KR")) {
		return fiber.NewError(fiber.StatusUnprocessableEntity, productGuardBond)
	}
	if _, ok := stores.krFO.find(lookup); ok {
		return fiber.NewError(fiber.StatusUnprocessableEntity, productGuardFO)
	}
	if isLikelyKRELWCode(lookup) {
		if list, err := stores.kr.loadCurrent(); err == nil {
			for _, row := range list {
				if strings.EqualFold(strings.TrimSpace(row.Code), lookup) {
					return nil
				}
			}
		}
		// ELW-shaped but not a listed stock/ETF/ETN: block whether the ELW master
		// is missing or merely stale (newly listed ELW not yet collected).
		if _, collected := stores.krELW.load(); !collected {
			return fiber.NewError(fiber.StatusUnprocessableEntity, productGuardELWBlind)
		}
		return fiber.NewError(fiber.StatusUnprocessableEntity, productGuardELWUnlisted)
	}
	return nil
}

func dataRootOf(d *Deps) string {
	return stringField(d, func(p *Deps) string { return p.DataRoot })
}

func fillKISDeskProductInfo(ctx context.Context, d *Deps, info *DeskProductInfoResponse, product string, taxFacts bool) bool {
	productType := product
	ks := marketDataKISContext(ctx)
	request := func(operation string) ProductMarketDataRequest {
		return ProductMarketDataRequest{
			Broker: "kis", Product: productType, Operation: operation, Symbol: info.Symbol,
			Profile: "prod", UserID: "default",
		}
	}
	snapshot, snapshotErr := d.ProductMarketData.Fetch(ks, request("snapshot"))
	var (
		components    ProductMarketDataEnvelope
		componentsErr error
	)
	if productType == "etf" {
		components, componentsErr = d.ProductMarketData.Fetch(ks, request("components"))
	}
	if snapshotErr != nil && (productType == "etn" || componentsErr != nil) {
		info.SupportStatus = "unsupported"
		info.SnapshotNature = "none"
		if errors.Is(snapshotErr, errProductMarketDataUnavailable) || errors.Is(componentsErr, errProductMarketDataUnavailable) {
			info.Notice = "한국투자증권 연결 후 조회할 수 있습니다"
		} else {
			info.Notice = "상품 정보를 조회하지 못했습니다"
		}
		return false
	}
	info.SupportStatus = "supported"
	info.SnapshotNature = "rest_snapshot"
	if snapshotErr != nil || componentsErr != nil {
		info.SupportStatus = "partial"
	}
	if snapshotErr == nil {
		fillDeskProductFacts(ctx, d, info, productType, snapshot, taxFacts)
	}
	info.Components = deskComponentsFromPayload(productType, components, componentsErr)
	// A snapshot read failure is transient: keep the response out of the 60s
	// cache so the user's immediate retry reaches the provider.
	return snapshotErr == nil
}

func fillDeskProductFacts(ctx context.Context, d *Deps, info *DeskProductInfoResponse, productType string, snapshot ProductMarketDataEnvelope, taxFacts bool) {
	s := snapshot.Payload.Snapshot
	f := snapshot.Payload.Fund
	if s != nil {
		if info.Name == "" && strings.TrimSpace(s.Name) != "" {
			info.Name = strings.TrimSpace(s.Name)
		}
		addDeskFact(info, "last_price", "현재가", s.LastPrice, "")
		addDeskFact(info, "change", "전일 대비", s.Change, "")
		addDeskFact(info, "change_rate", "등락률", s.ChangeRate, "%")
		addDeskFact(info, "volume", "거래량", s.Volume, "")
	}
	if f != nil {
		addDeskFact(info, "nav", "NAV", f.NAV, "")
		addDeskFact(info, "previous_nav", "전일 NAV", f.PreviousNAV, "")
		addDeskFact(info, "nav_change", "NAV 전일 대비", f.NAVChange, "")
		addDeskFact(info, "nav_change_rate", "NAV 등락률", f.NAVChangeRate, "%")
		addDeskFact(info, "disparity", "괴리율", f.Disparity, "%")
		addDeskFact(info, "tracking_error", "추적오차율", f.TrackingError, "%")
		addDeskFact(info, "net_assets", "순자산총액", f.NetAssets, "")
		addDeskFact(info, "leverage", "추적배수", f.Leverage, "")
		addDeskFact(info, "listed_shares", "상장주수", f.ListedShares, "")
		addDeskFact(info, "circulating_shares", "유통주수", f.CirculatingShares, "")
		if productType == "etf" {
			addDeskFact(info, "cu_unit_count", "CU 단위", f.CUUnitCount, "")
			addDeskFact(info, "component_count", "구성종목수", f.ComponentCount, "")
			addDeskFact(info, "dividend_cycle", "배당주기", f.DividendCycle, "")
		}
		addDeskFact(info, "category", "분류", f.CategoryName, "")
		addDeskFact(info, "sector", "대표 업종", f.SectorName, "")
		addDeskFact(info, "target_index", "기초지수 코드", f.TargetIndexCode, "")
		addDeskLPOrderableFact(info, f.LPOrderable)
		addDeskFact(info, "lp_holding_rate", "LP 보유비율", f.LPHoldingRate, "%")
		if productType == "etn" || strings.TrimSpace(f.LPHoldingVolume) != "" {
			addDeskFact(info, "lp_holding_volume", "LP 보유량", f.LPHoldingVolume, "")
		}
	}
	if i := snapshot.Payload.Instrument; i != nil {
		addDeskFact(info, "listed_date", "상장일", formatDeskDate(i.ListedDate), "")
		addDeskFact(info, "maturity_date", "만기일", formatDeskDate(i.MaturityDate), "")
	}
	if taxFacts {
		if source := sharedETFTaxSource(d); source != nil {
			tax := source.TaxTypeOnly(ctx, info.Symbol, true)
			switch tax.TaxType {
			case "exempt":
				info.Facts = append(info.Facts, DeskProductFact{Key: "tax_type", Label: "과세유형", Value: "비과세", Status: "available"})
			case "holding_period":
				info.Facts = append(info.Facts, DeskProductFact{Key: "tax_type", Label: "과세유형", Value: "보유기간 과세", Status: "available"})
			default:
				info.Facts = append(info.Facts, DeskProductFact{Key: "tax_type", Label: "과세유형", Value: "—", Status: "unavailable", Note: "과세 유형 미확인"})
			}
		} else {
			info.Facts = append(info.Facts, DeskProductFact{Key: "tax_type", Label: "과세유형", Value: "—", Status: "unavailable", Note: "과세 유형 미확인"})
		}
	} else {
		info.Facts = append(info.Facts, DeskProductFact{Key: "tax_type", Label: "과세유형", Value: "—", Status: "unavailable", Note: "ETN 과세 유형 미확인"})
	}
}

func addDeskLPOrderableFact(info *DeskProductInfoResponse, value string) {
	switch strings.ToUpper(strings.TrimSpace(value)) {
	case "":
		addDeskFact(info, "lp_orderable", "LP 주문가능", "", "")
	case "Y", "1":
		info.Facts = append(info.Facts, DeskProductFact{Key: "lp_orderable", Label: "LP 주문가능", Value: "가능", Status: "available"})
	case "N", "0":
		info.Facts = append(info.Facts, DeskProductFact{Key: "lp_orderable", Label: "LP 주문가능", Value: "불가", Status: "available"})
	default:
		info.Facts = append(info.Facts, DeskProductFact{Key: "lp_orderable", Label: "LP 주문가능", Value: "—", Status: "unavailable", Note: "LP 주문가능 여부 미확인"})
	}
}

func addDeskFact(info *DeskProductInfoResponse, key, label, value, unit string) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		info.Facts = append(info.Facts, DeskProductFact{Key: key, Label: label, Value: "—", Status: "unavailable"})
		return
	}
	if unit != "" && !strings.HasSuffix(trimmed, unit) {
		trimmed += unit
	}
	info.Facts = append(info.Facts, DeskProductFact{Key: key, Label: label, Value: trimmed, Status: "available"})
}

func isASCIIDigits(s string, expectedLen int) bool {
	return len(s) == expectedLen && strings.IndexFunc(s, func(r rune) bool { return r < '0' || r > '9' }) == -1
}

func formatDeskDigits(value string, expectedLen int, render func(string) string) string {
	trimmed := strings.TrimSpace(value)
	if !isASCIIDigits(trimmed, expectedLen) {
		return trimmed
	}
	return render(trimmed)
}

func formatDeskDate(value string) string {
	return formatDeskDigits(value, 8, func(s string) string { return s[:4] + "-" + s[4:6] + "-" + s[6:] })
}

func deskComponentsFromPayload(productType string, envelope ProductMarketDataEnvelope, err error) DeskProductComponents {
	if productType == "etn" {
		return DeskProductComponents{Status: "unsupported", Items: []DeskProductComponent{}, Note: "ETN은 구성종목 정보를 제공하지 않습니다"}
	}
	if err != nil {
		return DeskProductComponents{Status: "unavailable", Items: []DeskProductComponent{}, Note: "구성종목을 불러오지 못했습니다"}
	}
	items := make([]DeskProductComponent, 0, len(envelope.Payload.Components))
	for _, component := range envelope.Payload.Components {
		code := strings.TrimSpace(component.Symbol)
		name := strings.TrimSpace(component.Name)
		if code == "" && name == "" {
			continue
		}
		items = append(items, DeskProductComponent{
			Code:       code,
			Name:       name,
			WeightPct:  component.Weight,
			Price:      component.Price,
			EvalAmount: component.EvalAmount,
			ChangePct:  component.ChangeRate,
		})
	}
	if len(items) == 0 {
		return DeskProductComponents{Status: "empty", Items: []DeskProductComponent{}}
	}
	return DeskProductComponents{Status: "available", Items: items}
}

func fillKISBondProductInfo(ctx context.Context, d *Deps, info *DeskProductInfoResponse) bool {
	info.Components = DeskProductComponents{Status: "unsupported", Items: []DeskProductComponent{}, Note: "채권은 구성종목이 없습니다"}
	bondMaster, hasMaster := sharedCatalogStores(dataRootOf(d)).krBonds.find(info.Symbol)
	if hasMaster && info.Name == "" {
		info.Name = bondMaster.Name
	}

	fillMasterOnly := func(notice string) {
		if hasMaster {
			info.SupportStatus = "partial"
			info.SnapshotNature = "catalog_only"
			info.SourceLabel = "종목 마스터"
			info.Notice = notice
			addDeskFact(info, "issue_date", "발행일", formatDeskDate(bondMaster.IssueDate), "")
			addDeskFact(info, "listed_date", "상장일", formatDeskDate(bondMaster.ListedDate), "")
			addDeskFact(info, "maturity_date", "만기일", formatDeskDate(bondMaster.MaturityDate), "")
			return
		}
		info.SupportStatus = "unsupported"
		info.SnapshotNature = "none"
		info.SourceLabel = "종목 마스터"
		info.Notice = notice
	}

	if !validBondSecuritySymbol(info.Symbol) {
		fillMasterOnly("채권 종목 코드를 확인해 주세요")
		return false
	}
	if d == nil || d.ProductMarketData == nil {
		fillMasterOnly("한국투자증권 연결 후 시세·발행 상세를 조회할 수 있습니다")
		return false
	}

	ks := marketDataKISContext(ctx)
	req := func(operation string) ProductMarketDataRequest {
		return ProductMarketDataRequest{
			Broker: "kis", Product: "bond_security", Operation: operation, Symbol: info.Symbol,
			Profile: "prod", UserID: "default",
		}
	}

	waitInvestorFlowCallSlot()
	snapshot, snapshotErr := d.ProductMarketData.Fetch(ks, req("snapshot"))
	waitInvestorFlowCallSlot()
	detail, detailErr := d.ProductMarketData.Fetch(ks, req("instrument_detail"))
	waitInvestorFlowCallSlot()
	metrics, metricsErr := d.ProductMarketData.Fetch(ks, req("bond_metrics"))

	if snapshotErr != nil && detailErr != nil && metricsErr != nil {
		if errors.Is(snapshotErr, errProductMarketDataUnavailable) ||
			errors.Is(detailErr, errProductMarketDataUnavailable) ||
			errors.Is(metricsErr, errProductMarketDataUnavailable) {
			fillMasterOnly("한국투자증권 연결 후 시세·발행 상세를 조회할 수 있습니다")
		} else {
			fillMasterOnly("상품 정보를 조회하지 못했습니다")
		}
		return false
	}

	allOK := snapshotErr == nil && detailErr == nil && metricsErr == nil
	if allOK {
		info.SupportStatus = "supported"
	} else {
		info.SupportStatus = "partial"
	}
	info.SnapshotNature = "rest_snapshot"
	info.SourceLabel = "한국투자증권 조회"

	var snap *NormalizedSnapshot
	var snapBond *NormalizedBondMetrics
	if snapshotErr == nil {
		snap = snapshot.Payload.Snapshot
		snapBond = snapshot.Payload.Bond
	}
	var detailInst *NormalizedInstrument
	var detailBond *NormalizedBondMetrics
	if detailErr == nil {
		detailInst = detail.Payload.Instrument
		detailBond = detail.Payload.Bond
	}
	var metricsBond *NormalizedBondMetrics
	if metricsErr == nil {
		metricsBond = metrics.Payload.Bond
	}

	info.Name = firstNonEmptyString(
		instrumentName(detailInst),
		snapshotName(snap),
		bondMaster.Name,
		info.Name,
	)

	addDeskFact(info, "last_price", "현재가", snapshotLastPrice(snap), "")
	addDeskFact(info, "change", "전일 대비", snapshotChange(snap), "")
	addDeskFact(info, "change_rate", "등락률", snapshotChangeRate(snap), "%")
	addDeskFact(info, "current_yield", "현재수익률", bondYield(snapBond), "%")
	addDeskFact(info, "coupon_rate", "표면이율", firstNonEmptyString(bondCouponRate(metricsBond), bondCouponRate(detailBond)), "%")
	addDeskFact(info, "maturity_yield", "만기보장수익률", bondYield(metricsBond), "%")
	addDeskFact(info, "category", "채권분류", firstNonEmptyString(bondCategoryName(detailBond), bondCategoryName(metricsBond)), "")
	addDeskFact(info, "issuer", "발행기관", instrumentIssuer(detailInst), "")
	addDeskFact(info, "face_value", "액면가", firstNonEmptyString(bondFaceValue(detailBond), bondFaceValue(metricsBond)), "")
	addDeskFact(info, "issue_date", "발행일", formatDeskDate(firstNonEmptyString(bondIssueDate(detailBond), bondIssueDate(metricsBond), bondMaster.IssueDate)), "")
	addDeskFact(info, "listed_date", "상장일", formatDeskDate(firstNonEmptyString(instrumentListedDate(detailInst), bondMaster.ListedDate)), "")
	addDeskFact(info, "maturity_date", "만기일", formatDeskDate(firstNonEmptyString(instrumentMaturityDate(detailInst), bondMaster.MaturityDate)), "")
	addDeskFact(info, "interest_payment_method", "이자지급방식", mapBondInterestPaymentMethod(firstNonEmptyString(bondInterestMethod(metricsBond), bondInterestMethod(detailBond))), "")
	addDeskFact(info, "redemption_method", "원금상환방식", mapBondRedemptionMethod(bondRedemptionMethod(metricsBond)), "")
	addDeskFact(info, "trading_status", "거래상태", mapBondTradingStatus(instrumentStatus(detailInst)), "")

	// Never cache partial responses when any of the 3 KIS calls transiently failed.
	return allOK
}

func mapBondInterestPaymentMethod(code string) string {
	switch strings.TrimSpace(code) {
	case "01":
		return "할인채"
	case "02":
		return "복리채"
	case "03":
		return "이표채(확정금리)"
	case "04":
		return "이표채(금리연동)"
	case "05":
		return "이표채(변동금리)"
	case "06":
		return "단리채"
	case "07":
		return "분할채"
	case "09":
		return "복5단2"
	case "19":
		return "기타(고정금리)"
	case "29":
		return "기타(변동금리)"
	default:
		return ""
	}
}

func mapBondRedemptionMethod(code string) string {
	switch strings.TrimSpace(code) {
	case "11", "01":
		return "만기일시상환"
	case "12", "13", "14", "02":
		return "분할상환"
	case "15":
		return "수시상환"
	case "19":
		return "기타상환"
	default:
		return ""
	}
}

func mapBondTradingStatus(code string) string {
	switch strings.ToUpper(strings.TrimSpace(code)) {
	case "N", "0", "00":
		return "정상"
	case "Y", "1", "01":
		return "거래정지"
	default:
		return ""
	}
}

func validDomesticFOSymbol(symbol string) bool {
	return symnorm.ValidDomesticFOSymbol(symbol)
}

func inferDomesticFOSubtypeFromCode(symbol string) string {
	upper := strings.ToUpper(strings.TrimSpace(symbol))
	if len(upper) >= 6 && len(upper) <= 8 {
		for _, prefix := range []string{"101", "105", "106"} {
			if strings.HasPrefix(upper, prefix) {
				return "domestic_index_future"
			}
		}
	}
	if len(upper) >= 8 && len(upper) <= 9 {
		for _, prefix := range []string{"201", "301", "205", "305", "206", "306", "209", "309"} {
			if strings.HasPrefix(upper, prefix) {
				return "domestic_index_option"
			}
		}
	}
	return ""
}

func foSubtypeLabel(subtype string) string {
	switch subtype {
	case "domestic_index_future":
		return "지수선물"
	case "domestic_index_option":
		return "지수옵션"
	case "domestic_stock_future":
		return "주식선물"
	case "domestic_stock_option":
		return "주식옵션"
	case "domestic_commodity_future":
		return "상품선물"
	default:
		return "선물·옵션"
	}
}

func foContractMonthLabel(code string) string {
	switch strings.TrimSpace(code) {
	case "0":
		return "연결선물"
	case "1":
		return "최근월물"
	case "2":
		return "차근월물"
	case "3":
		return "차차근월물"
	case "4":
		return "차차차근월물"
	default:
		return ""
	}
}

func foOptionTypeLabel(optType, subtype, symbol string) string {
	switch strings.ToLower(strings.TrimSpace(optType)) {
	case "call", "c", "2":
		return "콜옵션"
	case "put", "p", "3":
		return "풋옵션"
	}
	if strings.HasSuffix(subtype, "_option") {
		if strings.HasPrefix(symbol, "2") {
			return "콜옵션"
		}
		if strings.HasPrefix(symbol, "3") {
			return "풋옵션"
		}
	}
	return ""
}

func nonZeroDecimalString(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	allZero := true
	for _, r := range trimmed {
		if r >= '1' && r <= '9' {
			allZero = false
			break
		}
	}
	if allZero {
		return ""
	}
	return trimmed
}

func fillDomesticFOMasterFacts(info *DeskProductInfoResponse, foSubtype string, foMaster DomesticFOMaster, hasMaster bool) {
	addDeskFact(info, "product_subtype", "상품구분", foSubtypeLabel(foSubtype), "")
	if hasMaster {
		addDeskFact(info, "underlying", "기초자산", foMaster.UnderlyingName, "")
		if strings.HasSuffix(foSubtype, "_option") || strings.TrimSpace(foMaster.OptionType) != "" {
			addDeskFact(info, "option_type", "콜/풋", foOptionTypeLabel(foMaster.OptionType, foSubtype, info.Symbol), "")
			addDeskFact(info, "strike_price", "행사가", nonZeroDecimalString(foMaster.StrikePrice), "")
		}
		addDeskFact(info, "contract_month", "월물구분", foContractMonthLabel(foMaster.ContractMonthCode), "")
	}
}

func fillKISDomesticFOProductInfo(ctx context.Context, d *Deps, info *DeskProductInfoResponse) bool {
	info.Components = DeskProductComponents{Status: "unsupported", Items: []DeskProductComponent{}, Note: "선물·옵션은 구성종목이 없습니다"}
	foMaster, hasMaster := sharedCatalogStores(dataRootOf(d)).krFO.find(info.Symbol)

	var foSubtype, querySymbol string
	if hasMaster {
		foSubtype = foMaster.FOSubtype
		querySymbol = foMaster.Code
		if info.Name == "" {
			info.Name = foMaster.Name
		}
	} else {
		if !validDomesticFOSymbol(info.Symbol) {
			info.SupportStatus = "unsupported"
			info.SnapshotNature = "none"
			info.SourceLabel = "종목 마스터"
			info.Notice = "선물·옵션 종목 코드를 확인해 주세요"
			return false
		}
		foSubtype = inferDomesticFOSubtypeFromCode(info.Symbol)
		if foSubtype == "" {
			// Ambiguous new alphanumeric KRX codes or uncollected stock/commodity contracts:
			// never guess FID_COND_MRKT_DIV_CODE; return catalog_only safely without calling KIS.
			info.SupportStatus = "partial"
			info.SnapshotNature = "catalog_only"
			info.SourceLabel = "종목 마스터"
			info.Notice = "선물·옵션 마스터 수집 후 상세 시세를 조회할 수 있습니다"
			return false
		}
		querySymbol = info.Symbol
	}

	switch foSubtype {
	case "domestic_stock_option", "domestic_commodity_future":
		info.SupportStatus = "partial"
		info.SnapshotNature = "catalog_only"
		info.SourceLabel = "종목 마스터"
		fillDomesticFOMasterFacts(info, foSubtype, foMaster, hasMaster)
		info.UnsupportedFields = append(info.UnsupportedFields,
			DeskProductUnsupportedField{Key: "live_quote", Label: "단건 시세", Reason: "한국투자증권 단건 시세 미지원 상품군"},
			DeskProductUnsupportedField{Key: "theoretical_price", Label: "이론가", Reason: "한국투자증권 단건 시세 미지원 상품군"},
			DeskProductUnsupportedField{Key: "open_interest", Label: "미결제약정", Reason: "한국투자증권 단건 시세 미지원 상품군"},
		)
		info.Notice = foSubtypeLabel(foSubtype) + "은 마스터 기본 정보만 제공합니다"
		return true

	case "domestic_index_future", "domestic_index_option":
		if d == nil || d.ProductMarketData == nil {
			if hasMaster {
				info.SupportStatus = "partial"
				info.SnapshotNature = "catalog_only"
				info.SourceLabel = "종목 마스터"
				fillDomesticFOMasterFacts(info, foSubtype, foMaster, hasMaster)
			} else {
				info.SupportStatus = "unsupported"
				info.SnapshotNature = "none"
				info.SourceLabel = "한국투자증권 조회"
			}
			info.Notice = "한국투자증권 연결 후 조회할 수 있습니다"
			return false
		}
		ks := marketDataKISContext(ctx)
		waitInvestorFlowCallSlot()
		env, err := d.ProductMarketData.Fetch(ks, ProductMarketDataRequest{
			Broker: "kis", Product: foSubtype, Operation: "derivative_metrics", Symbol: querySymbol,
			Profile: "prod", UserID: "default",
		})
		if err != nil {
			notice := "선물·옵션 시세를 조회하지 못했습니다"
			if errors.Is(err, errProductMarketDataUnavailable) {
				notice = "한국투자증권 연결 후 조회할 수 있습니다"
			}
			if hasMaster {
				info.SupportStatus = "partial"
				info.SnapshotNature = "catalog_only"
				info.SourceLabel = "종목 마스터"
				fillDomesticFOMasterFacts(info, foSubtype, foMaster, hasMaster)
			} else {
				info.SupportStatus = "unsupported"
				info.SnapshotNature = "none"
				info.SourceLabel = "한국투자증권 조회"
			}
			info.Notice = notice
			return false
		}
		info.SupportStatus = "supported"
		info.SnapshotNature = "rest_snapshot"
		info.SourceLabel = "한국투자증권 조회"
		s := env.Payload.Snapshot
		c := env.Payload.Contract
		dm := env.Payload.Derivative
		info.Name = firstNonEmptyString(snapshotName(s), foMaster.Name, info.Name)

		addDeskFact(info, "product_subtype", "상품구분", foSubtypeLabel(foSubtype), "")
		addDeskFact(info, "underlying", "기초자산", firstNonEmptyString(foMaster.UnderlyingName, contractUnderlying(c), derivativeUnderlying(dm)), "")
		addDeskFact(info, "contract_month", "월물구분", foContractMonthLabel(foMaster.ContractMonthCode), "")
		if foSubtype == "domestic_index_option" {
			addDeskFact(info, "option_type", "콜/풋", foOptionTypeLabel(firstNonEmptyString(foMaster.OptionType, contractOptionType(c)), foSubtype, info.Symbol), "")
			addDeskFact(info, "strike_price", "행사가", firstNonEmptyString(contractStrike(c), nonZeroDecimalString(foMaster.StrikePrice)), "")
		}
		addDeskFact(info, "last_price", "현재가", snapshotLastPrice(s), "")
		addDeskFact(info, "change", "전일 대비", snapshotChange(s), "")
		addDeskFact(info, "change_rate", "등락률", snapshotChangeRate(s), "%")
		addDeskFact(info, "prev_close", "기준가", snapshotPrevClose(s), "")
		addDeskFact(info, "volume", "거래량", snapshotVolume(s), "")
		addDeskFact(info, "theoretical_price", "이론가", derivativeTheoreticalPrice(dm), "")
		addDeskFact(info, "basis", "베이시스", snapshotBasis(s), "")
		addDeskFact(info, "open_interest", "미결제약정", snapshotOpenInterest(s), "")
		if lastTrade := formatDeskDate(contractLastTrade(c)); lastTrade != "" {
			addDeskFact(info, "last_trade_date", "최종거래일", lastTrade, "")
		}
		if foSubtype == "domestic_index_option" {
			addDeskFact(info, "implied_volatility", "내재변동성(IV)", derivativeIV(dm), "%")
			addDeskFact(info, "delta", "델타", derivativeDelta(dm), "")
			addDeskFact(info, "gamma", "감마", derivativeGamma(dm), "")
			addDeskFact(info, "theta", "세타", derivativeTheta(dm), "")
			addDeskFact(info, "vega", "베가", derivativeVega(dm), "")
			addDeskFact(info, "rho", "로", derivativeRho(dm), "")
		}
		// Never fabricate fields absent from FHMIF10000000: surface real values only,
		// otherwise report them honestly in unsupported_fields.
		if v := contractMultiplier(c); v != "" {
			addDeskFact(info, "multiplier", "거래승수", v, "")
		} else {
			info.UnsupportedFields = append(info.UnsupportedFields, DeskProductUnsupportedField{Key: "multiplier", Label: "거래승수", Reason: "KIS 단건 시세 원천 미제공"})
		}
		if v := contractTickSize(c); v != "" {
			addDeskFact(info, "tick_size", "틱사이즈", v, "")
		} else {
			info.UnsupportedFields = append(info.UnsupportedFields, DeskProductUnsupportedField{Key: "tick_size", Label: "틱사이즈", Reason: "KIS 단건 시세 원천 미제공"})
		}
		if v := snapshotSettlementPrice(s); v != "" {
			addDeskFact(info, "settlement_price", "결제가", v, "")
		} else {
			info.UnsupportedFields = append(info.UnsupportedFields, DeskProductUnsupportedField{Key: "settlement_price", Label: "결제가", Reason: "KIS 단건 시세 원천 미제공"})
		}
		return true

	case "domestic_stock_future":
		if d == nil || d.ProductMarketData == nil {
			if hasMaster {
				info.SupportStatus = "partial"
				info.SnapshotNature = "catalog_only"
				info.SourceLabel = "종목 마스터"
				fillDomesticFOMasterFacts(info, foSubtype, foMaster, hasMaster)
			} else {
				info.SupportStatus = "unsupported"
				info.SnapshotNature = "none"
				info.SourceLabel = "한국투자증권 조회"
			}
			info.Notice = "한국투자증권 연결 후 조회할 수 있습니다"
			return false
		}
		ks := marketDataKISContext(ctx)
		waitInvestorFlowCallSlot()
		env, err := d.ProductMarketData.Fetch(ks, ProductMarketDataRequest{
			Broker: "kis", Product: "domestic_stock_future", Operation: "snapshot", Symbol: querySymbol,
			Profile: "prod", UserID: "default",
		})
		if err != nil {
			notice := "선물·옵션 시세를 조회하지 못했습니다"
			if errors.Is(err, errProductMarketDataUnavailable) {
				notice = "한국투자증권 연결 후 조회할 수 있습니다"
			}
			if hasMaster {
				info.SupportStatus = "partial"
				info.SnapshotNature = "catalog_only"
				info.SourceLabel = "종목 마스터"
				fillDomesticFOMasterFacts(info, foSubtype, foMaster, hasMaster)
			} else {
				info.SupportStatus = "unsupported"
				info.SnapshotNature = "none"
				info.SourceLabel = "한국투자증권 조회"
			}
			info.Notice = notice
			return false
		}
		info.SupportStatus = "partial"
		info.SnapshotNature = "rest_snapshot"
		info.SourceLabel = "한국투자증권 조회"
		s := env.Payload.Snapshot
		info.Name = firstNonEmptyString(snapshotName(s), foMaster.Name, info.Name)

		addDeskFact(info, "product_subtype", "상품구분", foSubtypeLabel(foSubtype), "")
		addDeskFact(info, "underlying", "기초자산", foMaster.UnderlyingName, "")
		addDeskFact(info, "contract_month", "월물구분", foContractMonthLabel(foMaster.ContractMonthCode), "")
		addDeskFact(info, "last_price", "현재가", snapshotLastPrice(s), "")
		addDeskFact(info, "change", "전일 대비", snapshotChange(s), "")
		addDeskFact(info, "change_rate", "등락률", snapshotChangeRate(s), "%")
		addDeskFact(info, "volume", "거래량", snapshotVolume(s), "")
		info.UnsupportedFields = append(info.UnsupportedFields,
			DeskProductUnsupportedField{Key: "theoretical_price", Label: "이론가", Reason: "주식선물 단건 조회 원천 미제공"},
			DeskProductUnsupportedField{Key: "basis", Label: "베이시스", Reason: "주식선물 단건 조회 원천 미제공"},
			DeskProductUnsupportedField{Key: "open_interest", Label: "미결제약정", Reason: "주식선물 단건 조회 원천 미제공"},
			DeskProductUnsupportedField{Key: "greeks", Label: "민감도", Reason: "주식선물 단건 조회 원천 미제공"},
		)
		return true

	default:
		info.SupportStatus = "partial"
		info.SnapshotNature = "catalog_only"
		info.SourceLabel = "종목 마스터"
		fillDomesticFOMasterFacts(info, foSubtype, foMaster, hasMaster)
		info.Notice = "선물·옵션 마스터 기본 정보만 제공합니다"
		return false
	}
}

func snapshotName(s *NormalizedSnapshot) string {
	return stringField(s, func(p *NormalizedSnapshot) string { return p.Name })
}

func snapshotLastPrice(s *NormalizedSnapshot) string {
	return stringField(s, func(p *NormalizedSnapshot) string { return p.LastPrice })
}

func snapshotChange(s *NormalizedSnapshot) string {
	return stringField(s, func(p *NormalizedSnapshot) string { return p.Change })
}

func snapshotChangeRate(s *NormalizedSnapshot) string {
	return stringField(s, func(p *NormalizedSnapshot) string { return p.ChangeRate })
}

func snapshotPrevClose(s *NormalizedSnapshot) string {
	return stringField(s, func(p *NormalizedSnapshot) string { return p.PrevClose })
}

func snapshotVolume(s *NormalizedSnapshot) string {
	return stringField(s, func(p *NormalizedSnapshot) string { return p.Volume })
}

func snapshotBasis(s *NormalizedSnapshot) string {
	return stringField(s, func(p *NormalizedSnapshot) string { return p.Basis })
}

func snapshotOpenInterest(s *NormalizedSnapshot) string {
	return stringField(s, func(p *NormalizedSnapshot) string { return p.OpenInterest })
}

func snapshotSettlementPrice(s *NormalizedSnapshot) string {
	return stringField(s, func(p *NormalizedSnapshot) string { return p.SettlementPrice })
}

func instrumentName(i *NormalizedInstrument) string {
	return stringField(i, func(p *NormalizedInstrument) string { return p.Name })
}

func instrumentIssuer(i *NormalizedInstrument) string {
	return stringField(i, func(p *NormalizedInstrument) string { return p.Issuer })
}

func instrumentListedDate(i *NormalizedInstrument) string {
	return stringField(i, func(p *NormalizedInstrument) string { return p.ListedDate })
}

func instrumentMaturityDate(i *NormalizedInstrument) string {
	return stringField(i, func(p *NormalizedInstrument) string { return p.MaturityDate })
}

func instrumentStatus(i *NormalizedInstrument) string {
	return stringField(i, func(p *NormalizedInstrument) string { return p.Status })
}

func bondYield(b *NormalizedBondMetrics) string {
	return stringField(b, func(p *NormalizedBondMetrics) string { return p.Yield })
}

func bondCouponRate(b *NormalizedBondMetrics) string {
	return stringField(b, func(p *NormalizedBondMetrics) string { return p.CouponRate })
}

func bondFaceValue(b *NormalizedBondMetrics) string {
	return stringField(b, func(p *NormalizedBondMetrics) string { return p.FaceValue })
}

func bondIssueDate(b *NormalizedBondMetrics) string {
	return stringField(b, func(p *NormalizedBondMetrics) string { return p.IssueDate })
}

func bondCategoryName(b *NormalizedBondMetrics) string {
	return stringField(b, func(p *NormalizedBondMetrics) string { return p.CategoryName })
}

func bondInterestMethod(b *NormalizedBondMetrics) string {
	return stringField(b, func(p *NormalizedBondMetrics) string { return p.InterestPaymentMethod })
}

func bondRedemptionMethod(b *NormalizedBondMetrics) string {
	return stringField(b, func(p *NormalizedBondMetrics) string { return p.RedemptionMethod })
}

func contractUnderlying(c *NormalizedDerivativeContract) string {
	return stringField(c, func(p *NormalizedDerivativeContract) string { return p.Underlying })
}

func contractOptionType(c *NormalizedDerivativeContract) string {
	return stringField(c, func(p *NormalizedDerivativeContract) string { return p.OptionType })
}

func contractStrike(c *NormalizedDerivativeContract) string {
	return stringField(c, func(p *NormalizedDerivativeContract) string { return p.Strike })
}

func contractLastTrade(c *NormalizedDerivativeContract) string {
	return stringField(c, func(p *NormalizedDerivativeContract) string { return p.LastTrade })
}

func contractMultiplier(c *NormalizedDerivativeContract) string {
	return stringField(c, func(p *NormalizedDerivativeContract) string { return p.Multiplier })
}

func contractTickSize(c *NormalizedDerivativeContract) string {
	return stringField(c, func(p *NormalizedDerivativeContract) string { return p.TickSize })
}

func derivativeUnderlying(dm *NormalizedDerivativeMetrics) string {
	return stringField(dm, func(p *NormalizedDerivativeMetrics) string { return p.Underlying })
}

func derivativeTheoreticalPrice(dm *NormalizedDerivativeMetrics) string {
	return stringField(dm, func(p *NormalizedDerivativeMetrics) string { return p.TheoreticalPrice })
}

func derivativeIV(dm *NormalizedDerivativeMetrics) string {
	return stringField(dm, func(p *NormalizedDerivativeMetrics) string { return p.ImpliedVolatility })
}

func derivativeDelta(dm *NormalizedDerivativeMetrics) string {
	return stringField(dm, func(p *NormalizedDerivativeMetrics) string { return p.Delta })
}

func derivativeGamma(dm *NormalizedDerivativeMetrics) string {
	return stringField(dm, func(p *NormalizedDerivativeMetrics) string { return p.Gamma })
}

func derivativeTheta(dm *NormalizedDerivativeMetrics) string {
	return stringField(dm, func(p *NormalizedDerivativeMetrics) string { return p.Theta })
}

func derivativeVega(dm *NormalizedDerivativeMetrics) string {
	return stringField(dm, func(p *NormalizedDerivativeMetrics) string { return p.Vega })
}

func derivativeRho(dm *NormalizedDerivativeMetrics) string {
	return stringField(dm, func(p *NormalizedDerivativeMetrics) string { return p.Rho })
}

// deskProductNow is the clock for ELW remaining-day math; tests replace it.
var deskProductNow = time.Now

var deskELWKST = kstpkg.Location()

func elwRightTypeLabel(code string) string {
	switch strings.ToUpper(strings.TrimSpace(code)) {
	case "C":
		return "콜"
	case "P":
		return "풋"
	case "E":
		return "기타"
	default:
		return ""
	}
}

func elwOptionClassLabel(code string) string {
	switch strings.TrimSpace(code) {
	case "0":
		return "표준"
	case "1":
		return "디지털"
	case "2":
		return "조기종료(KOBA)"
	default:
		return ""
	}
}

// elwDaysRemainingLabel counts calendar days from today (Asia/Seoul) to the last
// trade date. The 4-byte master snapshot is only a fallback when no date exists.
func elwDaysRemainingLabel(lastTrade, masterDays string, now time.Time) string {
	if date, err := time.ParseInLocation("20060102", strings.TrimSpace(lastTrade), deskELWKST); err == nil {
		kst := now.In(deskELWKST)
		today := time.Date(kst.Year(), kst.Month(), kst.Day(), 0, 0, 0, 0, deskELWKST)
		days := int(date.Sub(today).Hours() / 24)
		switch {
		case days > 0:
			return strconv.Itoa(days) + "일"
		case days == 0:
			return "당일 만기"
		default:
			return "만기 경과"
		}
	}
	if n, err := strconv.Atoi(strings.TrimSpace(masterDays)); err == nil && n > 0 {
		return strconv.Itoa(n) + "일"
	}
	return ""
}

func addDeskFactNote(info *DeskProductInfoResponse, key, label, value, unit, note string) {
	addDeskFact(info, key, label, value, unit)
	if note != "" && strings.TrimSpace(value) != "" {
		info.Facts[len(info.Facts)-1].Note = note
	}
}

func deskObservedDateNote(date string) string {
	if formatted := formatDeskDate(date); formatted != "" && formatted != strings.TrimSpace(date) {
		return formatted + " 기준"
	}
	return ""
}

func elwKOBarrierValue(master DomesticELWMaster, hasMaster bool, lp *NormalizedDerivativeMetrics) (string, bool) {
	value := nonZeroDecimalString(derivativeKOBarrier(lp))
	if value == "" && hasMaster {
		value = nonZeroDecimalString(master.KOBarrier)
	}
	isKOBA := hasMaster && strings.TrimSpace(master.OptionClassCode) == "2"
	return value, isKOBA || value != ""
}

func fillELWMasterFacts(info *DeskProductInfoResponse, master DomesticELWMaster, now time.Time) {
	addDeskFact(info, "right_type", "권리유형", elwRightTypeLabel(master.RightType), "")
	addDeskFact(info, "option_class", "옵션유형", elwOptionClassLabel(master.OptionClassCode), "")
	addDeskFact(info, "underlying", "기초자산", strings.Join(master.UnderlyingCodes, ", "), "")
	addDeskFact(info, "strike_price", "행사가", nonZeroDecimalString(master.StrikePrice), "")
	addDeskFact(info, "last_trade_date", "최종거래일", formatDeskDate(master.LastTradeDate), "")
	addDeskFact(info, "payment_date", "만기지급일", formatDeskDate(master.PaymentDate), "")
	addDeskFact(info, "days_remaining", "잔존일수", elwDaysRemainingLabel(master.LastTradeDate, master.DaysRemaining, now), "")
	if value, show := elwKOBarrierValue(master, true, nil); show {
		addDeskFact(info, "ko_barrier", "조기종료 기준가", value, "")
	}
	addDeskFact(info, "issuer", "발행사", master.IssuerName, "")
}

func fillKISELWProductInfo(ctx context.Context, d *Deps, info *DeskProductInfoResponse) bool {
	info.Components = DeskProductComponents{Status: "unsupported", Items: []DeskProductComponent{}, Note: "ELW는 구성종목이 없습니다"}
	master, hasMaster := sharedCatalogStores(dataRootOf(d)).krELW.find(info.Symbol)
	now := deskProductNow()

	// The master may match by 12-char standard code; KIS selectors take the 6-char short code.
	querySymbol := info.Symbol
	if hasMaster && master.Code != "" {
		querySymbol = master.Code
		if info.Name == "" {
			info.Name = master.Name
		}
	}
	info.UnsupportedFields = append(info.UnsupportedFields,
		DeskProductUnsupportedField{Key: "lp_spread_obligation", Label: "LP 호가 의무 스프레드", Reason: "KIS 단건 조회 원천 미제공"})

	fillMasterOnly := func(notice string) {
		if hasMaster {
			info.SupportStatus = "partial"
			info.SnapshotNature = "catalog_only"
			info.SourceLabel = "종목 마스터"
			fillELWMasterFacts(info, master, now)
		} else {
			info.SupportStatus = "unsupported"
			info.SnapshotNature = "none"
			info.SourceLabel = "한국투자증권 조회"
		}
		info.Notice = notice
	}

	if !validELWSymbol(querySymbol) {
		fillMasterOnly("ELW 종목코드를 확인해 주세요")
		return false
	}
	if d == nil || d.ProductMarketData == nil {
		fillMasterOnly("한국투자증권 연결 후 조회할 수 있습니다")
		return false
	}

	ks := marketDataKISContext(ctx)
	req := func(operation string) ProductMarketDataRequest {
		return ProductMarketDataRequest{
			Broker: "kis", Product: "elw", Operation: operation, Symbol: querySymbol,
			Profile: "prod", UserID: "default",
		}
	}

	waitInvestorFlowCallSlot()
	snapshot, snapshotErr := d.ProductMarketData.Fetch(ks, req("snapshot"))
	if snapshotErr != nil {
		notice := "ELW 시세를 조회하지 못했습니다"
		if errors.Is(snapshotErr, errProductMarketDataUnavailable) {
			notice = "한국투자증권 연결 후 조회할 수 있습니다"
		}
		fillMasterOnly(notice)
		return false
	}
	var failed []string
	waitInvestorFlowCallSlot()
	lpEnv, lpErr := d.ProductMarketData.Fetch(ks, req("lp_metrics"))
	if lpErr != nil {
		failed = append(failed, "전환비율·LP 보유비율")
	}
	waitInvestorFlowCallSlot()
	sensEnv, sensErr := d.ProductMarketData.Fetch(ks, req("derivative_metrics"))
	if sensErr != nil {
		failed = append(failed, "민감도(Greeks)")
	}
	var detailEnv ProductMarketDataEnvelope
	if !hasMaster {
		waitInvestorFlowCallSlot()
		var detailErr error
		detailEnv, detailErr = d.ProductMarketData.Fetch(ks, req("instrument_detail"))
		if detailErr != nil {
			failed = append(failed, "발행·상품 정보")
			detailEnv = ProductMarketDataEnvelope{}
		}
	}

	s := snapshot.Payload.Snapshot
	sd := snapshot.Payload.Derivative
	lp := lpEnv.Payload.Derivative
	sens := sensEnv.Payload.Derivative
	detail := detailEnv.Payload.Instrument

	info.SnapshotNature = "rest_snapshot"
	info.SourceLabel = "한국투자증권 조회"
	info.SupportStatus = "supported"
	if len(failed) > 0 {
		info.SupportStatus = "partial"
		info.Notice = "일부 항목을 조회하지 못했습니다: " + strings.Join(failed, ", ")
	}
	info.Name = firstNonEmptyString(snapshotName(s), master.Name, instrumentName(detail), info.Name)

	if hasMaster {
		addDeskFact(info, "right_type", "권리유형", elwRightTypeLabel(master.RightType), "")
		addDeskFact(info, "option_class", "옵션유형", elwOptionClassLabel(master.OptionClassCode), "")
	} else {
		info.UnsupportedFields = append(info.UnsupportedFields,
			DeskProductUnsupportedField{Key: "right_type", Label: "권리유형(콜/풋)", Reason: "ELW 마스터 미수집"})
	}

	underlying := firstNonEmptyString(derivativeUnderlying(sd), strings.Join(master.UnderlyingCodes, ", "))
	var underlyingNotes []string
	if master.IsBasket && len(master.UnderlyingCodes) > 0 {
		underlyingNotes = append(underlyingNotes, "바스켓: "+strings.Join(master.UnderlyingCodes, ", "))
	} else if price := derivativeUnderlyingPrice(sd); price != "" {
		note := "현재가 " + price
		if rate := derivativeUnderlyingChangeRate(sd); rate != "" {
			note += " · " + rate + "%"
		}
		underlyingNotes = append(underlyingNotes, note)
	}
	addDeskFactNote(info, "underlying", "기초자산", underlying, "", strings.Join(underlyingNotes, " · "))

	addDeskFact(info, "last_price", "현재가", snapshotLastPrice(s), "")
	addDeskFact(info, "change", "전일 대비", snapshotChange(s), "")
	addDeskFact(info, "change_rate", "등락률", snapshotChangeRate(s), "%")
	addDeskFact(info, "prev_close", "기준가", snapshotPrevClose(s), "")
	addDeskFact(info, "volume", "거래량", snapshotVolume(s), "")
	addDeskFact(info, "strike_price", "행사가", firstNonEmptyString(nonZeroDecimalString(derivativeStrike(sd)), nonZeroDecimalString(derivativeStrike(lp)), nonZeroDecimalString(master.StrikePrice)), "")
	addDeskFact(info, "conversion_rate", "전환비율", derivativeConversionRate(lp), "")

	if hasMaster {
		addDeskFact(info, "last_trade_date", "최종거래일", formatDeskDate(master.LastTradeDate), "")
		addDeskFact(info, "payment_date", "만기지급일", formatDeskDate(master.PaymentDate), "")
	}
	addDeskFact(info, "days_remaining", "잔존일수", elwDaysRemainingLabel(master.LastTradeDate, master.DaysRemaining, now), "")
	if value, show := elwKOBarrierValue(master, hasMaster, lp); show {
		addDeskFact(info, "ko_barrier", "조기종료 기준가", value, "")
	}

	addDeskFact(info, "theoretical_price", "이론가", firstNonEmptyString(derivativeTheoreticalPrice(sd), derivativeTheoreticalPrice(sens)), "")
	addDeskFact(info, "disparity", "괴리율", derivativeDisparity(sd), "%")
	addDeskFact(info, "atm_class", "ATM 구분", derivativeATMClass(sd), "")
	addDeskFact(info, "implied_volatility", "내재변동성(IV)", derivativeIV(sd), "%")
	addDeskFact(info, "parity", "패리티", derivativeParity(lp), "")
	addDeskFact(info, "leverage", "레버리지", derivativeLeverage(lp), "")
	addDeskFact(info, "gearing", "기어링", derivativeGearing(lp), "")
	addDeskFact(info, "approach_rate", "접근도", derivativeApproachRate(sd), "%")
	addDeskFact(info, "breakeven_rate", "손익분기비율", derivativeBreakevenRate(lp), "%")
	addDeskFact(info, "capital_support_point", "자본지지점", derivativeCapitalSupport(lp), "")
	addDeskFact(info, "intrinsic_value", "내재가치", derivativeIntrinsicValue(lp), "")
	addDeskFact(info, "time_value", "시간가치", derivativeTimeValue(lp), "")
	addDeskFact(info, "tick_conversion_price", "틱환산가", derivativeTickConversion(sd), "")
	addDeskFactNote(info, "lp_holding_rate", "LP 보유비율", derivativeLPHoldingRate(lp), "%", deskObservedDateNote(derivativeObservedDate(lp)))

	sensNote := deskObservedDateNote(derivativeObservedDate(sens))
	addDeskFactNote(info, "delta", "델타", derivativeDelta(sens), "", sensNote)
	addDeskFact(info, "gamma", "감마", derivativeGamma(sens), "")
	addDeskFact(info, "theta", "세타", derivativeTheta(sens), "")
	addDeskFact(info, "vega", "베가", derivativeVega(sens), "")
	addDeskFact(info, "rho", "로", derivativeRho(sens), "")

	addDeskFact(info, "issuer", "발행사", firstNonEmptyString(master.IssuerName, instrumentIssuer(detail)), "")
	if warning := derivativeWarningNote(sd); warning != "" {
		addDeskFact(info, "warning_note", "투자유의", warning, "")
	}
	return len(failed) == 0
}

func stringField[T any](value *T, pick func(*T) string) string {
	if value == nil {
		return ""
	}
	return pick(value)
}

func derivativeField(dm *NormalizedDerivativeMetrics, pick func(*NormalizedDerivativeMetrics) string) string {
	return stringField(dm, pick)
}

func derivativeUnderlyingPrice(dm *NormalizedDerivativeMetrics) string {
	return derivativeField(dm, func(m *NormalizedDerivativeMetrics) string { return m.UnderlyingPrice })
}
func derivativeUnderlyingChangeRate(dm *NormalizedDerivativeMetrics) string {
	return derivativeField(dm, func(m *NormalizedDerivativeMetrics) string { return m.UnderlyingChangeRate })
}
func derivativeStrike(dm *NormalizedDerivativeMetrics) string {
	return derivativeField(dm, func(m *NormalizedDerivativeMetrics) string { return m.StrikePrice })
}
func derivativeConversionRate(dm *NormalizedDerivativeMetrics) string {
	return derivativeField(dm, func(m *NormalizedDerivativeMetrics) string { return m.ConversionRate })
}
func derivativeDisparity(dm *NormalizedDerivativeMetrics) string {
	return derivativeField(dm, func(m *NormalizedDerivativeMetrics) string { return m.Disparity })
}
func derivativeATMClass(dm *NormalizedDerivativeMetrics) string {
	return derivativeField(dm, func(m *NormalizedDerivativeMetrics) string { return m.ATMClass })
}
func derivativeParity(dm *NormalizedDerivativeMetrics) string {
	return derivativeField(dm, func(m *NormalizedDerivativeMetrics) string { return m.Parity })
}
func derivativeLeverage(dm *NormalizedDerivativeMetrics) string {
	return derivativeField(dm, func(m *NormalizedDerivativeMetrics) string { return m.Leverage })
}
func derivativeGearing(dm *NormalizedDerivativeMetrics) string {
	return derivativeField(dm, func(m *NormalizedDerivativeMetrics) string { return m.Gearing })
}
func derivativeApproachRate(dm *NormalizedDerivativeMetrics) string {
	return derivativeField(dm, func(m *NormalizedDerivativeMetrics) string { return m.ApproachRate })
}
func derivativeBreakevenRate(dm *NormalizedDerivativeMetrics) string {
	return derivativeField(dm, func(m *NormalizedDerivativeMetrics) string { return m.BreakevenRate })
}
func derivativeCapitalSupport(dm *NormalizedDerivativeMetrics) string {
	return derivativeField(dm, func(m *NormalizedDerivativeMetrics) string { return m.CapitalSupportPoint })
}
func derivativeIntrinsicValue(dm *NormalizedDerivativeMetrics) string {
	return derivativeField(dm, func(m *NormalizedDerivativeMetrics) string { return m.IntrinsicValue })
}
func derivativeTimeValue(dm *NormalizedDerivativeMetrics) string {
	return derivativeField(dm, func(m *NormalizedDerivativeMetrics) string { return m.TimeValue })
}
func derivativeTickConversion(dm *NormalizedDerivativeMetrics) string {
	return derivativeField(dm, func(m *NormalizedDerivativeMetrics) string { return m.TickConversionPrice })
}
func derivativeWarningNote(dm *NormalizedDerivativeMetrics) string {
	return derivativeField(dm, func(m *NormalizedDerivativeMetrics) string { return m.WarningNote })
}
func derivativeKOBarrier(dm *NormalizedDerivativeMetrics) string {
	return derivativeField(dm, func(m *NormalizedDerivativeMetrics) string { return m.KOBarrier })
}
func derivativeLPHoldingRate(dm *NormalizedDerivativeMetrics) string {
	return derivativeField(dm, func(m *NormalizedDerivativeMetrics) string { return m.LPHoldingRate })
}
func derivativeObservedDate(dm *NormalizedDerivativeMetrics) string {
	return derivativeField(dm, func(m *NormalizedDerivativeMetrics) string { return m.ObservedDate })
}

func validOverseasFutureSymbol(symbol string) bool {
	if len(symbol) < 2 || len(symbol) > 16 {
		return false
	}
	for i := 0; i < len(symbol); i++ {
		c := symbol[i]
		if (c < '0' || c > '9') && (c < 'A' || c > 'Z') && c != '.' && c != '-' {
			return false
		}
	}
	return true
}

// formatDeskClock turns an LS HHMMSS time into HH:MM; other shapes pass through.
func formatDeskClock(value string) string {
	return formatDeskDigits(value, 6, func(s string) string { return s[:2] + ":" + s[2:4] })
}

func formatDeskClockRange(start, end string) string {
	s, e := formatDeskClock(start), formatDeskClock(end)
	if s == "" || e == "" {
		return ""
	}
	return s + " ~ " + e
}

func withDeskCode(name, code string) string {
	name, code = strings.TrimSpace(name), strings.TrimSpace(code)
	switch {
	case name != "" && code != "" && !strings.EqualFold(name, code):
		return name + " (" + code + ")"
	case name != "":
		return name
	default:
		return code
	}
}

func fillOverseasFutureMasterFacts(info *DeskProductInfoResponse, m OverseasFOMaster) {
	addDeskFact(info, "product_subtype", "상품구분", "해외선물", "")
	addDeskFact(info, "underlying", "기초상품", withDeskCode(m.UnderlyingName, m.UnderlyingCode), "")
	addDeskFact(info, "exchange", "거래소", withDeskCode(m.ExchangeName, m.Exchange), "")
	addDeskFact(info, "currency", "기준통화", m.Currency, "")
	addDeskFact(info, "contract_month", "월물", m.ContractYear+m.ContractMonth, "")
	addDeskFact(info, "settlement_price", "정산가격", m.SettlementPrice, "")
	addDeskFact(info, "tick_size", "호가단위(틱사이즈)", m.TickSize, "")
	addDeskFact(info, "tick_value", "틱가치", m.TickValue, "")
	addDeskFact(info, "multiplier", "계약당금액", m.Multiplier, "")
	addDeskFact(info, "initial_margin", "개시증거금", m.InitialMargin, "")
	addDeskFact(info, "maintenance_margin", "유지증거금", m.MaintenanceMargin, "")
	addDeskFact(info, "trade_hours_kst", "거래시간(한국)", formatDeskClockRange(m.TradeStartKST, m.TradeEndKST), "")
}

// fillLSOverseasFutureProductInfo serves overseas futures from LS o3105 (one
// call) plus the us/overseas-fo.json master. No KIS call is ever made (U5).
func fillLSOverseasFutureProductInfo(ctx context.Context, d *Deps, info *DeskProductInfoResponse) bool {
	info.OrderSupported = false
	info.ProductLabel = "해외선물"
	info.Components = DeskProductComponents{Status: "unsupported", Items: []DeskProductComponent{}, Note: "해외선물은 구성종목 개념이 없습니다"}
	const greeksReason = "LS증권 해외선물 단건 조회 원천 미제공 — 해외옵션 Greeks 미지원"
	info.UnsupportedFields = append(info.UnsupportedFields,
		DeskProductUnsupportedField{Key: "implied_volatility", Label: "내재변동성(IV)", Reason: greeksReason},
		DeskProductUnsupportedField{Key: "delta", Label: "델타", Reason: greeksReason},
		DeskProductUnsupportedField{Key: "gamma", Label: "감마", Reason: greeksReason},
		DeskProductUnsupportedField{Key: "theta", Label: "세타", Reason: greeksReason},
		DeskProductUnsupportedField{Key: "vega", Label: "베가", Reason: greeksReason},
		DeskProductUnsupportedField{Key: "rho", Label: "로", Reason: greeksReason},
		DeskProductUnsupportedField{Key: "open_interest", Label: "미결제약정", Reason: "LS증권 해외선물 단건 시세 원천 미제공"},
	)
	if !validOverseasFutureSymbol(info.Symbol) {
		info.SupportStatus = "unsupported"
		info.SnapshotNature = "none"
		info.SourceLabel = "종목 마스터"
		info.Notice = "해외선물 종목 코드를 확인해 주세요"
		return true
	}
	foMaster, hasMaster := sharedCatalogStores(dataRootOf(d)).usFO.find(info.Symbol)
	var env ProductMarketDataEnvelope
	var err error
	if d == nil || d.ProductMarketData == nil {
		err = errProductMarketDataUnavailable
	} else {
		env, err = d.ProductMarketData.Fetch(ctx, ProductMarketDataRequest{
			Broker: "ls", Product: "overseas_future", Operation: "snapshot", Symbol: info.Symbol,
			Profile: "prod", UserID: "default",
		})
	}
	if err != nil {
		if hasMaster {
			info.SupportStatus = "partial"
			info.SnapshotNature = "catalog_only"
			info.SourceLabel = "종목 마스터"
			info.Name = firstNonEmptyString(info.Name, foMaster.Name)
			fillOverseasFutureMasterFacts(info, foMaster)
		} else {
			info.SupportStatus = "unsupported"
			info.SnapshotNature = "none"
			info.SourceLabel = "LS증권 조회"
		}
		info.Notice = "해외선물 시세를 조회하지 못했습니다"
		if errors.Is(err, errProductMarketDataUnavailable) {
			info.Notice = "LS증권 연결 후 실시간 시세를 조회할 수 있습니다"
		}
		return false
	}
	info.SupportStatus = "supported"
	info.SnapshotNature = "rest_snapshot"
	info.SourceLabel = "LS증권 조회"
	s, c, inst := env.Payload.Snapshot, env.Payload.Contract, env.Payload.Instrument
	if c == nil {
		c = &NormalizedDerivativeContract{}
	}
	info.Name = firstNonEmptyString(snapshotName(s), instrumentName(inst), foMaster.Name, info.Name)
	currency := ""
	if s != nil {
		currency = s.Currency
	}
	addDeskFact(info, "product_subtype", "상품구분", "해외선물", "")
	addDeskFact(info, "underlying", "기초상품", withDeskCode(firstNonEmptyString(c.UnderlyingName, foMaster.UnderlyingName), firstNonEmptyString(c.Underlying, foMaster.UnderlyingCode)), "")
	addDeskFact(info, "exchange", "거래소", withDeskCode(firstNonEmptyString(c.ExchangeName, foMaster.ExchangeName), firstNonEmptyString(c.Exchange, foMaster.Exchange)), "")
	addDeskFact(info, "currency", "기준통화", firstNonEmptyString(currency, foMaster.Currency), "")
	addDeskFact(info, "contract_month", "월물", firstNonEmptyString(c.ContractMonth, foMaster.ContractYear+foMaster.ContractMonth), "")
	addDeskFact(info, "last_price", "현재가", snapshotLastPrice(s), "")
	addDeskFact(info, "change", "전일 대비", snapshotChange(s), "")
	addDeskFact(info, "change_rate", "등락률", snapshotChangeRate(s), "%")
	addDeskFact(info, "prev_close", "전일종가", snapshotPrevClose(s), "")
	addDeskFact(info, "settlement_price", "정산가격", firstNonEmptyString(snapshotSettlementPrice(s), foMaster.SettlementPrice), "")
	if s != nil {
		addDeskFact(info, "open", "시가", s.Open, "")
		addDeskFact(info, "high", "고가", s.High, "")
		addDeskFact(info, "low", "저가", s.Low, "")
	}
	addDeskFact(info, "volume", "누적거래량", snapshotVolume(s), "")
	addDeskFact(info, "tick_size", "호가단위(틱사이즈)", firstNonEmptyString(c.TickSize, foMaster.TickSize), "")
	addDeskFact(info, "tick_value", "틱가치", firstNonEmptyString(c.TickValue, foMaster.TickValue), "")
	addDeskFact(info, "multiplier", "계약당금액", firstNonEmptyString(c.Multiplier, foMaster.Multiplier), "")
	addDeskFact(info, "initial_margin", "개시증거금", firstNonEmptyString(c.InitialMargin, foMaster.InitialMargin), "")
	addDeskFact(info, "maintenance_margin", "유지증거금", firstNonEmptyString(c.MaintenanceMargin, foMaster.MaintenanceMargin), "")
	addDeskFact(info, "listed_date", "상장일", formatDeskDate(instrumentListedDate(inst)), "")
	addDeskFact(info, "maturity_date", "만기일", formatDeskDate(firstNonEmptyString(instrumentMaturityDate(inst), c.Expiry)), "")
	addDeskFact(info, "last_trade_date", "최종거래일", formatDeskDate(contractLastTrade(c)), "")
	addDeskFact(info, "trade_hours_kst", "거래시간(한국)", formatDeskClockRange(firstNonEmptyString(c.TradeStartKST, foMaster.TradeStartKST), firstNonEmptyString(c.TradeEndKST, foMaster.TradeEndKST)), "")
	addDeskFact(info, "trade_hours_local", "거래시간(현지)", formatDeskClockRange(c.TradeStartLocal, c.TradeEndLocal), "")
	return true
}
