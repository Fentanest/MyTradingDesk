package handlers

// Desk product info is one common catalogue/read path for KR and US desks.
// Stocks keep the existing four-panel route; only listed ETF/ETN reads use the
// existing ProductMarketData adapter, so MVP WTS #57 adds no second broker
// adapter and no direct KIS transport here. Unsupported product families and
// US ETF/ETN answer without any external call (U5).

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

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
	ProductType       string                        `json:"product_type"`
	ProductLabel      string                        `json:"product_label"`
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

func classifyDeskProduct(market, symbol, dataRoot string) string {
	stores := sharedCatalogStores(dataRoot)
	switch market {
	case "kr":
		list, err := stores.kr.loadCurrent()
		if err != nil {
			return "stock"
		}
		for _, row := range list {
			if !strings.EqualFold(strings.TrimSpace(row.Code), symbol) {
				continue
			}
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
		return "stock"
	case "us":
		for _, row := range stores.us.loadCurrent() {
			if !strings.EqualFold(strings.TrimSpace(row.Symbol), symbol) {
				continue
			}
			switch {
			case row.SecurityType == "3" && (row.Classification == "001" || row.Classification == "005"):
				return "etf"
			case row.SecurityType == "3" && (row.Classification == "002" || row.Classification == "006"):
				return "etn"
			default:
				return "stock"
			}
		}
		return "stock"
	default:
		return "stock"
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
	switch explicit {
	case "elw", "domestic_fo", "overseas_fo", "domestic_bond":
		info.ProductType = explicit
		info.ProductLabel = deskProductLabel(explicit)
		info.SupportStatus = "unsupported"
		info.SnapshotNature = "none"
		info.SourceLabel = "종목 마스터"
		info.Notice = info.ProductLabel + " 정보는 아직 표시할 수 없습니다"
		return info, true
	}

	productType := explicit
	if productType == "" {
		productType = classifyDeskProduct(market, symbol, dataRootOf(d))
	}
	info.ProductType = productType
	info.ProductLabel = deskProductLabel(productType)
	switch {
	case productType == "stock":
		info.SupportStatus = "supported"
		info.SnapshotNature = "none"
		info.SourceLabel = "종목 마스터"
		return info, true
	case market == "us":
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

func dataRootOf(d *Deps) string {
	if d == nil {
		return ""
	}
	return d.DataRoot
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

func formatDeskDate(value string) string {
	trimmed := strings.TrimSpace(value)
	if len(trimmed) != 8 {
		return trimmed
	}
	for _, character := range trimmed {
		if character < '0' || character > '9' {
			return trimmed
		}
	}
	return trimmed[:4] + "-" + trimmed[4:6] + "-" + trimmed[6:]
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
