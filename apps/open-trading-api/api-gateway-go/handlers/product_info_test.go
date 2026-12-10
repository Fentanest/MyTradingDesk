package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
)

type deskProductTestAdapter struct {
	calls      []ProductMarketDataRequest
	snapshots  map[string]ProductMarketDataEnvelope
	components map[string]ProductMarketDataEnvelope
	snapErr    map[string]error
	compErr    map[string]error
}

func (a *deskProductTestAdapter) Fetch(_ context.Context, request ProductMarketDataRequest) (ProductMarketDataEnvelope, error) {
	a.calls = append(a.calls, request)
	if request.Operation == "snapshot" {
		if err := a.snapErr[request.Product]; err != nil {
			return ProductMarketDataEnvelope{}, err
		}
		return a.snapshots[request.Product], nil
	}
	if err := a.compErr[request.Product]; err != nil {
		return ProductMarketDataEnvelope{}, err
	}
	return a.components[request.Product], nil
}

func writeDeskMasters(t *testing.T, root string, kr []Symbol, us []usSymbol) {
	t.Helper()
	krPath := filepath.Join(root, "shared", "catalog", "kr", "symbols.json")
	usPath := filepath.Join(root, "shared", "catalog", "us", "symbols.json")
	if err := os.MkdirAll(filepath.Dir(krPath), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(usPath), 0o750); err != nil {
		t.Fatal(err)
	}
	krRaw, _ := json.Marshal(kr)
	usRaw, _ := json.Marshal(us)
	if err := os.WriteFile(krPath, krRaw, 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(usPath, usRaw, 0o640); err != nil {
		t.Fatal(err)
	}
}

func deskProductTestDeps(t *testing.T, market string, adapter ProductMarketDataAdapter, withTax bool) *Deps {
	t.Helper()
	root := t.TempDir()
	if market == "kr" {
		writeDeskMasters(t, root, []Symbol{
			{Code: "069500", Name: "KODEX 200", Market: "KOSPI", ETFGubun: "1", SecurityGroup: "08"},
			{Code: "Q500067", Name: "ETN A", Market: "KOSPI", ETFGubun: "2", SecurityGroup: "15"},
			{Code: "500068", Name: "ETN B", Market: "KOSPI", ETFGubun: "8", SecurityGroup: "EF"},
			{Code: "500069", Name: "ETN C", Market: "KOSPI", ETFGubun: "9", SecurityGroup: "EN"},
			{Code: "005930", Name: "삼성전자", Market: "KOSPI", ETFGubun: "0", SecurityGroup: "01"},
			{Code: "330590", Name: "리츠", Market: "KOSPI", ETFGubun: "0", SecurityGroup: "RT"},
			{Code: "123456", Name: "인프라펀드", Market: "KOSPI", ETFGubun: "0", SecurityGroup: "IF"},
			{Code: "654321", Name: "DR", Market: "KOSPI", ETFGubun: "0", SecurityGroup: "DR"},
		}, nil)
	} else {
		writeDeskMasters(t, root, nil, []usSymbol{
			{Symbol: "SPY", SecurityType: "3", Classification: "005"},
			{Symbol: "QQQ", SecurityType: "3", Classification: "001"},
			{Symbol: "VXX", SecurityType: "3", Classification: "006"},
			{Symbol: "AAPL", SecurityType: "2"},
		})
	}
	deps := &Deps{DataRoot: root, ProductMarketData: adapter}
	if withTax {
		source := newETFTaxSource(root, "../../contracts/kr-etf-tax-type-codes.json", func(_ context.Context, symbol string) (etfSymbolInfo, error) {
			return etfSymbolInfo{TaxCode: "01", NameKey: etfNameKey(symbol)}, nil
		}, func(context.Context, []byte) ([]byte, error) {
			t.Fatal("TaxTypeOnly must not call KOFIA")
			return nil, nil
		})
		etfTaxSources.Store(root, source)
	}
	return deps
}

func getDeskProductInfo(t *testing.T, deps *Deps, query string) DeskProductInfoResponse {
	t.Helper()
	app := fiber.New()
	RegisterDeskProductInfo(app.Group("/api/markets"), deps)
	response, err := app.Test(httptest.NewRequest("GET", "/api/markets/product-info?"+query, nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		t.Fatalf("status=%d", response.StatusCode)
	}
	var info DeskProductInfoResponse
	if err := json.NewDecoder(response.Body).Decode(&info); err != nil {
		t.Fatal(err)
	}
	return info
}

func deskFact(t *testing.T, info DeskProductInfoResponse, key string) DeskProductFact {
	t.Helper()
	for _, fact := range info.Facts {
		if fact.Key == key {
			return fact
		}
	}
	t.Fatalf("fact %q missing: %#v", key, info.Facts)
	return DeskProductFact{}
}

func deskFactAbsent(t *testing.T, info DeskProductInfoResponse, key string) {
	t.Helper()
	for _, fact := range info.Facts {
		if fact.Key == key {
			t.Fatalf("fact %q must be omitted: %#v", key, fact)
		}
	}
}

func deskTestEnvelope(product, operation string, payload ProductMarketDataPayload) ProductMarketDataEnvelope {
	return ProductMarketDataEnvelope{SchemaVersion: productMarketDataSchemaVersion, Broker: "kis", Product: product, Operation: operation, Payload: payload}
}

func deskTestETFAdapter() *deskProductTestAdapter {
	return &deskProductTestAdapter{
		snapshots: map[string]ProductMarketDataEnvelope{
			"etf": deskTestEnvelope("etf", "snapshot", ProductMarketDataPayload{
				Snapshot: &NormalizedSnapshot{LastPrice: "35210", Change: "-120", ChangeRate: "-0.34", Volume: "1234567"},
				Fund: &NormalizedFundMetrics{
					NAV: "35202.31", PreviousNAV: "35320.10", NAVChange: "-117.79", NAVChangeRate: "-0.33",
					Disparity: "0.00", TrackingError: "0.08", NetAssets: "12000000000000", Leverage: "1.00",
					CategoryName: "국내주식형", SectorName: "종합", TargetIndexCode: "KOSPI200",
					LPOrderable: "Y", LPHoldingRate: "0.00", LPHoldingVolume: "1200",
					ListedShares: "10000000", CirculatingShares: "9000000", CUUnitCount: "50000",
					ComponentCount: "200", DividendCycle: "분기",
				},
				Instrument: &NormalizedInstrument{ListedDate: "20021014"},
			}),
			"etn": deskTestEnvelope("etn", "snapshot", ProductMarketDataPayload{
				Snapshot:   &NormalizedSnapshot{LastPrice: "10000", ChangeRate: "0.00"},
				Fund:       &NormalizedFundMetrics{NAV: "10001.50", Disparity: "0.00", TrackingError: "", Leverage: "1.00", LPHoldingVolume: "300", LPHoldingRate: "0.50"},
				Instrument: &NormalizedInstrument{MaturityDate: "20261231"},
			}),
		},
		components: map[string]ProductMarketDataEnvelope{
			"etf": deskTestEnvelope("etf", "components", ProductMarketDataPayload{Components: []NormalizedComponent{
				{Symbol: "005930", Name: "삼성전자", Weight: "22.50", Price: "72000", EvalAmount: "1200000", ChangeRate: "-0.50"},
				{Symbol: "000660", Name: "SK하이닉스", Weight: "10.00", Price: "180000", EvalAmount: "500000", ChangeRate: "0.00"},
			}}),
		},
		snapErr: map[string]error{},
		compErr: map[string]error{},
	}
}

func TestDeskProductInfoKREtfFactsComponentsAndTax(t *testing.T) {
	deskProductInfoCacheStore = newDeskProductInfoCache()
	adapter := deskTestETFAdapter()
	deps := deskProductTestDeps(t, "kr", adapter, true)
	defer etfTaxSources.Delete(deps.DataRoot)

	info := getDeskProductInfo(t, deps, "market=kr&symbol=069500")
	if info.ProductType != "etf" || info.ProductLabel != "ETF" || info.SupportStatus != "supported" || info.SnapshotNature != "rest_snapshot" || info.SourceLabel != "한국투자증권 조회" {
		t.Fatalf("envelope=%#v", info)
	}
	if fact := deskFact(t, info, "disparity"); fact.Value != "0.00%" || fact.Status != "available" {
		t.Fatalf("G1 zero disparity=%#v", fact)
	}
	if fact := deskFact(t, info, "nav"); fact.Value != "35202.31" || fact.Status != "available" {
		t.Fatalf("nav=%#v", fact)
	}
	if fact := deskFact(t, info, "listed_date"); fact.Value != "2002-10-14" {
		t.Fatalf("listed date=%#v", fact)
	}
	if fact := deskFact(t, info, "tax_type"); fact.Value != "비과세" || fact.Status != "available" {
		t.Fatalf("tax=%#v", fact)
	}
	if fact := deskFact(t, info, "lp_orderable"); fact.Value != "가능" || fact.Status != "available" {
		t.Fatalf("LP orderable must be Korean, not the raw code: %#v", fact)
	}
	if info.Components.Status != "available" || len(info.Components.Items) != 2 || info.Components.Items[0].EvalAmount != "1200000" || info.Components.Items[0].ChangePct != "-0.50" {
		t.Fatalf("components=%#v", info.Components)
	}
	if len(adapter.calls) != 2 {
		t.Fatalf("calls=%#v", adapter.calls)
	}
	for _, call := range adapter.calls {
		if call.Profile != "prod" || call.UserID != "default" {
			t.Fatalf("KIS request must carry prod/default: %#v", call)
		}
	}
}

func TestDeskProductInfoPartialKeepsSnapshotFacts(t *testing.T) {
	deskProductInfoCacheStore = newDeskProductInfoCache()
	adapter := deskTestETFAdapter()
	adapter.compErr["etf"] = errProductMarketDataUnavailable
	deps := deskProductTestDeps(t, "kr", adapter, false)
	etfTaxSources.Delete(deps.DataRoot)

	info := getDeskProductInfo(t, deps, "market=kr&symbol=069500")
	if info.SupportStatus != "partial" {
		t.Fatalf("support=%q", info.SupportStatus)
	}
	if info.Components.Status != "unavailable" || info.Components.Note == "" {
		t.Fatalf("components=%#v", info.Components)
	}
	if deskFact(t, info, "nav").Status != "available" {
		t.Fatalf("snapshot facts lost: %#v", info.Facts)
	}
	if fact := deskFact(t, info, "tax_type"); fact.Status != "unavailable" || fact.Value != "—" {
		t.Fatalf("tax without source=%#v", fact)
	}
}

func TestDeskProductInfoCacheKeyIncludesDataRoot(t *testing.T) {
	deskProductInfoCacheStore = newDeskProductInfoCache()
	firstAdapter := deskTestETFAdapter()
	firstDeps := deskProductTestDeps(t, "kr", firstAdapter, false)
	etfTaxSources.Delete(firstDeps.DataRoot)
	if info := getDeskProductInfo(t, firstDeps, "market=kr&symbol=069500"); deskFact(t, info, "nav").Value != "35202.31" {
		t.Fatalf("first root nav=%#v", info.Facts)
	}

	secondAdapter := deskTestETFAdapter()
	snapshot := secondAdapter.snapshots["etf"]
	fund := *snapshot.Payload.Fund
	fund.NAV = "999.99"
	snapshot.Payload.Fund = &fund
	secondAdapter.snapshots["etf"] = snapshot
	secondDeps := deskProductTestDeps(t, "kr", secondAdapter, false)
	etfTaxSources.Delete(secondDeps.DataRoot)
	if info := getDeskProductInfo(t, secondDeps, "market=kr&symbol=069500"); deskFact(t, info, "nav").Value != "999.99" {
		t.Fatalf("cache crossed data roots: nav=%#v", info.Facts)
	}
}

func TestDeskProductInfoTransientSnapshotFailureIsNotCached(t *testing.T) {
	deskProductInfoCacheStore = newDeskProductInfoCache()
	adapter := deskTestETFAdapter()
	adapter.snapErr["etf"] = errors.New("temporary provider failure")
	deps := deskProductTestDeps(t, "kr", adapter, false)
	etfTaxSources.Delete(deps.DataRoot)

	first := getDeskProductInfo(t, deps, "market=kr&symbol=069500")
	if first.SupportStatus != "partial" {
		t.Fatalf("first support=%q", first.SupportStatus)
	}
	if len(adapter.calls) != 2 {
		t.Fatalf("first calls=%d", len(adapter.calls))
	}
	delete(adapter.snapErr, "etf")
	second := getDeskProductInfo(t, deps, "market=kr&symbol=069500")
	if second.SupportStatus != "supported" || deskFact(t, second, "nav").Status != "available" {
		t.Fatalf("retry did not reach provider: %#v", second)
	}
	if len(adapter.calls) != 4 {
		t.Fatalf("transient failure stayed cached: calls=%d", len(adapter.calls))
	}
}

func TestDeskProductInfoCacheKeepsFirstFetchedAt(t *testing.T) {
	deskProductInfoCacheStore = newDeskProductInfoCache()
	adapter := deskTestETFAdapter()
	deps := deskProductTestDeps(t, "kr", adapter, false)
	etfTaxSources.Delete(deps.DataRoot)

	first := getDeskProductInfo(t, deps, "market=kr&symbol=069500")
	second := getDeskProductInfo(t, deps, "market=kr&symbol=069500")
	refreshed := getDeskProductInfo(t, deps, "market=kr&symbol=069500&refresh=1")
	if first.FetchedAt == "" || first.FetchedAt != second.FetchedAt || first.FetchedAt != refreshed.FetchedAt {
		t.Fatalf("fetched_at changed: %q %q %q", first.FetchedAt, second.FetchedAt, refreshed.FetchedAt)
	}
	if len(adapter.calls) != 2 {
		t.Fatalf("cache miss repeated adapter calls: %d", len(adapter.calls))
	}
}

func TestDeskProductInfoKISUnconnectedIsUnsupported(t *testing.T) {
	deskProductInfoCacheStore = newDeskProductInfoCache()
	adapter := &deskProductTestAdapter{
		snapErr: map[string]error{"etf": errProductMarketDataUnavailable},
		compErr: map[string]error{"etf": errProductMarketDataUnavailable},
	}
	deps := deskProductTestDeps(t, "kr", adapter, false)
	etfTaxSources.Delete(deps.DataRoot)

	info := getDeskProductInfo(t, deps, "market=kr&symbol=069500")
	if info.SupportStatus != "unsupported" || info.Notice != "한국투자증권 연결 후 조회할 수 있습니다" || len(info.Facts) != 0 {
		t.Fatalf("unconnected=%#v", info)
	}
}

func TestDeskProductInfoKRETNClassificationAndUnsupportedComponents(t *testing.T) {
	deskProductInfoCacheStore = newDeskProductInfoCache()
	adapter := deskTestETFAdapter()
	deps := deskProductTestDeps(t, "kr", adapter, false)
	etfTaxSources.Delete(deps.DataRoot)

	for symbol, wantType := range map[string]string{"Q500067": "etn", "500068": "etf", "500069": "etn"} {
		info := getDeskProductInfo(t, deps, "market=kr&symbol="+symbol)
		if info.ProductType != wantType || info.SupportStatus != "supported" {
			t.Fatalf("%s envelope=%#v", symbol, info)
		}
		if wantType != "etn" {
			continue
		}
		if info.Components.Status != "unsupported" || info.Components.Note != "ETN은 구성종목 정보를 제공하지 않습니다" {
			t.Fatalf("%s components=%#v", symbol, info.Components)
		}
		if fact := deskFact(t, info, "maturity_date"); fact.Value != "2026-12-31" {
			t.Fatalf("%s maturity=%#v", symbol, fact)
		}
		if fact := deskFact(t, info, "tax_type"); fact.Status != "unavailable" || fact.Note != "ETN 과세 유형 미확인" {
			t.Fatalf("%s tax=%#v", symbol, fact)
		}
		for _, key := range []string{"cu_unit_count", "component_count", "dividend_cycle"} {
			deskFactAbsent(t, info, key)
		}
		if fact := deskFact(t, info, "lp_holding_volume"); fact.Value != "300" || fact.Status != "available" {
			t.Fatalf("%s LP holding volume=%#v", symbol, fact)
		}
	}
	for _, call := range adapter.calls {
		if call.Product == "etn" && call.Operation == "components" {
			t.Fatal("ETN component lookup must not be issued in stage 1")
		}
	}
}

func TestDeskProductInfoUSCatalogOnlyAndStockFamiliesNeverCallAdapter(t *testing.T) {
	deskProductInfoCacheStore = newDeskProductInfoCache()
	adapter := &deskProductTestAdapter{snapErr: map[string]error{}, compErr: map[string]error{}}
	deps := deskProductTestDeps(t, "us", adapter, false)

	for symbol, wantType := range map[string]string{"SPY": "etf", "QQQ": "etf", "VXX": "etn"} {
		info := getDeskProductInfo(t, deps, "market=us&symbol="+symbol)
		if info.ProductType != wantType || info.SupportStatus != "partial" || info.SnapshotNature != "catalog_only" {
			t.Fatalf("%s envelope=%#v", symbol, info)
		}
		if len(info.UnsupportedFields) != 5 || info.Components.Status != "unsupported" {
			t.Fatalf("%s unsupported=%#v components=%#v", symbol, info.UnsupportedFields, info.Components)
		}
	}
	stock := getDeskProductInfo(t, deps, "market=us&symbol=AAPL")
	if stock.ProductType != "stock" || stock.SupportStatus != "supported" || stock.SnapshotNature != "none" {
		t.Fatalf("stock=%#v", stock)
	}
	if len(adapter.calls) != 0 {
		t.Fatalf("US catalogue path called adapter: %#v", adapter.calls)
	}
}

func TestDeskProductInfoKRStockAndOtherListedFamilies(t *testing.T) {
	deskProductInfoCacheStore = newDeskProductInfoCache()
	adapter := &deskProductTestAdapter{snapErr: map[string]error{}, compErr: map[string]error{}}
	deps := deskProductTestDeps(t, "kr", adapter, false)

	for _, symbol := range []string{"005930", "330590", "123456", "654321"} {
		info := getDeskProductInfo(t, deps, "market=kr&symbol="+symbol)
		if info.ProductType != "stock" || info.SupportStatus != "supported" || info.SnapshotNature != "none" {
			t.Fatalf("%s=%#v", symbol, info)
		}
	}
	if len(adapter.calls) != 0 {
		t.Fatalf("stock path called adapter: %#v", adapter.calls)
	}
}

func TestDeskProductInfoExplicitUnsupportedFamilies(t *testing.T) {
	deskProductInfoCacheStore = newDeskProductInfoCache()
	adapter := &deskProductTestAdapter{snapErr: map[string]error{}, compErr: map[string]error{}}
	deps := deskProductTestDeps(t, "kr", adapter, false)

	for productType, label := range map[string]string{
		"elw": "ELW", "domestic_fo": "국내 선물·옵션", "overseas_fo": "해외 선물·옵션", "domestic_bond": "국내 채권",
	} {
		info := getDeskProductInfo(t, deps, "market=kr&symbol=005930&product_type="+productType)
		if info.ProductType != productType || info.ProductLabel != label || info.SupportStatus != "unsupported" || info.Notice != label+" 정보는 아직 표시할 수 없습니다" {
			t.Fatalf("%s=%#v", productType, info)
		}
	}
	if len(adapter.calls) != 0 {
		t.Fatalf("unsupported families called adapter: %#v", adapter.calls)
	}
}

func TestETFTaxTypeOnlyUsesKISDailyCacheWithoutKOFIA(t *testing.T) {
	calls := 0
	kofiaCalls := 0
	source := newETFTaxSource(t.TempDir(), "../../contracts/kr-etf-tax-type-codes.json", func(_ context.Context, symbol string) (etfSymbolInfo, error) {
		calls++
		return etfSymbolInfo{TaxCode: "02", NameKey: etfNameKey(symbol)}, nil
	}, func(context.Context, []byte) ([]byte, error) {
		kofiaCalls++
		return nil, nil
	})
	now := time.Date(2026, 12, 10, 3, 0, 0, 0, time.UTC)
	source.now = func() time.Time { return now }

	first := source.TaxTypeOnly(context.Background(), "379800", true)
	second := source.TaxTypeOnly(context.Background(), "379800", true)
	if first.TaxType != "holding_period" || second.TaxType != "holding_period" || first.Code != "02" {
		t.Fatalf("tax facts=%#v %#v", first, second)
	}
	if calls != 1 || kofiaCalls != 0 {
		t.Fatalf("kis calls=%d kofia calls=%d", calls, kofiaCalls)
	}
}
