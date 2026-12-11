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
	envelopes  map[string]ProductMarketDataEnvelope // keyed by product+"|"+operation
	errs       map[string]error                     // keyed by product+"|"+operation
	snapErr    map[string]error
	compErr    map[string]error
}

func (a *deskProductTestAdapter) Fetch(_ context.Context, request ProductMarketDataRequest) (ProductMarketDataEnvelope, error) {
	a.calls = append(a.calls, request)
	key := request.Product + "|" + request.Operation
	if err, ok := a.errs[key]; ok && err != nil {
		return ProductMarketDataEnvelope{}, err
	}
	if env, ok := a.envelopes[key]; ok {
		return env, nil
	}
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

// A stale elw.json must not let an unlisted ELW-shaped code classify as "stock".
func TestDeskProductInfoStaleELWMasterNeverClassifiesUnlistedELWAsStock(t *testing.T) {
	deskProductInfoCacheStore = newDeskProductInfoCache()
	adapter := &deskProductTestAdapter{snapErr: map[string]error{}, compErr: map[string]error{}}
	deps := deskProductTestDeps(t, "kr", adapter, false)
	writeDeskMasters(t, deps.DataRoot, []Symbol{
		{Code: "005930", Name: "삼성전자", Market: "KOSPI", ETFGubun: "0", SecurityGroup: "01"},
		{Code: "58X001", Name: "오륙팔주식", Market: "KOSPI", ETFGubun: "0", SecurityGroup: "01"},
	}, nil)
	writeELWCatalog(t, deps.DataRoot, []DomesticELWMaster{{Code: "57JBHH", Name: "테스트ELW"}})

	elw := getDeskProductInfo(t, deps, "market=kr&symbol=58J999")
	if elw.ProductType != "elw" || elw.OrderSupported {
		t.Fatalf("unlisted ELW-shaped code must be elw/unsupported: %#v", elw)
	}
	for _, symbol := range []string{"005930", "58X001"} {
		info := getDeskProductInfo(t, deps, "market=kr&symbol="+symbol)
		if info.ProductType != "stock" || !info.OrderSupported {
			t.Fatalf("%s must stay stock/order-supported: %#v", symbol, info)
		}
	}
}

func TestDeskProductInfoExplicitUnsupportedFamilies(t *testing.T) {
	deskProductInfoCacheStore = newDeskProductInfoCache()
	adapter := &deskProductTestAdapter{snapErr: map[string]error{}, compErr: map[string]error{}}
	deps := deskProductTestDeps(t, "kr", adapter, false)

	for productType, label := range map[string]string{
		"overseas_fo": "해외 선물·옵션",
	} {
		info := getDeskProductInfo(t, deps, "market=kr&symbol=005930&product_type="+productType)
		if info.ProductType != productType || info.ProductLabel != label || info.OrderSupported || info.SupportStatus != "unsupported" || info.SnapshotNature != "none" || info.Notice != "해외 선물·옵션은 미장(해외) 시장에서만 조회할 수 있습니다" {
			t.Fatalf("%s=%#v", productType, info)
		}
	}
	if len(adapter.calls) != 0 {
		t.Fatalf("unsupported families called adapter: %#v", adapter.calls)
	}
}

func stubFastInvestorFlowSlot(t *testing.T) *int {
	t.Helper()
	origSleep := investorFlowSleep
	investorFlowRateLimiter.mu.Lock()
	origNext := investorFlowRateLimiter.nextRun
	investorFlowRateLimiter.nextRun = time.Now().Add(time.Millisecond)
	investorFlowRateLimiter.mu.Unlock()
	sleepCalls := 0
	investorFlowSleep = func(time.Duration) {
		sleepCalls++
	}
	t.Cleanup(func() {
		investorFlowSleep = origSleep
		investorFlowRateLimiter.mu.Lock()
		investorFlowRateLimiter.nextRun = origNext
		investorFlowRateLimiter.mu.Unlock()
	})
	return &sleepCalls
}

func writeStage2KRCatalogs(t *testing.T, root string, bonds []DomesticBondMaster, fos []DomesticFOMaster) {
	t.Helper()
	krDir := filepath.Join(root, "shared", "catalog", "kr")
	if err := os.MkdirAll(krDir, 0o750); err != nil {
		t.Fatal(err)
	}
	if bonds != nil {
		raw, _ := json.Marshal(bonds)
		if err := os.WriteFile(filepath.Join(krDir, "bonds.json"), raw, 0o640); err != nil {
			t.Fatal(err)
		}
	}
	if fos != nil {
		raw, _ := json.Marshal(fos)
		if err := os.WriteFile(filepath.Join(krDir, "domestic-fo.json"), raw, 0o640); err != nil {
			t.Fatal(err)
		}
	}
}

func loadFixtureDoc(t *testing.T, relPath string) map[string]any {
	t.Helper()
	root := filepath.Clean(filepath.Join("..", "..", "..", ".."))
	raw, err := os.ReadFile(filepath.Join(root, relPath))
	if err != nil {
		t.Fatal(err)
	}
	doc, err := decodeProductMarketDocument(raw)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func TestDeskProductInfoKRBondReplayCodeTablesThrottleAndNoPartialCache(t *testing.T) {
	deskProductInfoCacheStore = newDeskProductInfoCache()
	sleepCalls := stubFastInvestorFlowSlot(t)

	quotePayload, err := normalizeKISProductMarket(
		ProductMarketDataRequest{Broker: "kis", Product: "bond_security", Operation: "snapshot", Symbol: "KR2033022D33"},
		loadFixtureDoc(t, "apps/open-trading-api/tests/fixtures/product-market-data/kis/bond-security-quote.json"),
	)
	if err != nil {
		t.Fatal(err)
	}
	issuePayload, err := normalizeKISProductMarket(
		ProductMarketDataRequest{Broker: "kis", Product: "bond_security", Operation: "instrument_detail", Symbol: "KR2033022D33"},
		loadFixtureDoc(t, "apps/open-trading-api/tests/fixtures/product-market-data/kis/bond-security-issue-info.json"),
	)
	if err != nil {
		t.Fatal(err)
	}
	basicPayload, err := normalizeKISProductMarket(
		ProductMarketDataRequest{Broker: "kis", Product: "bond_security", Operation: "bond_metrics", Symbol: "KR2033022D33"},
		loadFixtureDoc(t, "apps/open-trading-api/tests/fixtures/product-market-data/kis/bond-security-basic-info.json"),
	)
	if err != nil {
		t.Fatal(err)
	}

	adapter := &deskProductTestAdapter{
		envelopes: map[string]ProductMarketDataEnvelope{
			"bond_security|snapshot":          deskTestEnvelope("bond_security", "snapshot", quotePayload),
			"bond_security|instrument_detail": deskTestEnvelope("bond_security", "instrument_detail", issuePayload),
			"bond_security|bond_metrics":      deskTestEnvelope("bond_security", "bond_metrics", basicPayload),
		},
		errs: map[string]error{
			"bond_security|bond_metrics": errors.New("temporary metrics error"),
		},
	}
	deps := deskProductTestDeps(t, "kr", adapter, false)
	writeStage2KRCatalogs(t, deps.DataRoot, []DomesticBondMaster{
		{Code: "KR2033022D33", Name: "국고01125-3909(19-6)", ListedDate: "20190910", IssueDate: "20190910", MaturityDate: "20390910"},
	}, nil)

	// First call: 1 of 3 TRs fails -> partial response returned, MUST NOT be cached.
	partial := getDeskProductInfo(t, deps, "market=kr&symbol=KR2033022D33")
	if partial.ProductType != "domestic_bond" || partial.OrderSupported || partial.SupportStatus != "partial" || partial.SnapshotNature != "rest_snapshot" {
		t.Fatalf("partial bond=%#v", partial)
	}
	if partial.Name != "국고01125-3909(19-6)" {
		t.Fatalf("bond name=%q", partial.Name)
	}
	if fact := deskFact(t, partial, "face_value"); fact.Value != "10000" || fact.Status != "available" {
		t.Fatalf("CTPF1101R papr lost: %#v", fact)
	}
	if len(adapter.calls) != 3 {
		t.Fatalf("expected 3 bond TR calls, got %d", len(adapter.calls))
	}
	if *sleepCalls < 2 {
		t.Fatalf("expected investorFlow rate limiter wait on bond calls, got %d", *sleepCalls)
	}

	// Recover third TR: since partial failure was not cached, immediate next call hits provider.
	delete(adapter.errs, "bond_security|bond_metrics")
	full := getDeskProductInfo(t, deps, "market=kr&symbol=KR2033022D33")
	if full.SupportStatus != "supported" || full.OrderSupported || full.Components.Status != "unsupported" {
		t.Fatalf("full bond=%#v", full)
	}
	if len(adapter.calls) != 6 {
		t.Fatalf("partial bond failure was incorrectly cached: calls=%d", len(adapter.calls))
	}
	if fact := deskFact(t, full, "face_value"); fact.Value != "10000" {
		t.Fatalf("face_value=%#v", fact)
	}
	if fact := deskFact(t, full, "category"); fact.Value != "국채" {
		t.Fatalf("category=%#v", fact)
	}
	if fact := deskFact(t, full, "issuer"); fact.Value != "대한민국정부" {
		t.Fatalf("issuer=%#v", fact)
	}
	if fact := deskFact(t, full, "issue_date"); fact.Value != "2019-09-10" {
		t.Fatalf("issue_date=%#v", fact)
	}
	if fact := deskFact(t, full, "interest_payment_method"); fact.Value != "할인채" {
		t.Fatalf("interest_payment_method=%#v", fact)
	}
	if fact := deskFact(t, full, "redemption_method"); fact.Value != "만기일시상환" {
		t.Fatalf("redemption_method=%#v", fact)
	}
	if fact := deskFact(t, full, "trading_status"); fact.Value != "정상" {
		t.Fatalf("trading_status=%#v", fact)
	}

	// Verify official KIS bond code tables directly.
	if got := mapBondInterestPaymentMethod("03"); got != "이표채(확정금리)" {
		t.Fatalf("03=%q", got)
	}
	if got := mapBondInterestPaymentMethod("29"); got != "기타(변동금리)" {
		t.Fatalf("29=%q", got)
	}
	if got := mapBondInterestPaymentMethod("99"); got != "" {
		t.Fatalf("unknown interest code must not leak raw value: %q", got)
	}
	if got := mapBondRedemptionMethod("11"); got != "만기일시상환" {
		t.Fatalf("11=%q", got)
	}
	if got := mapBondRedemptionMethod("12"); got != "분할상환" {
		t.Fatalf("12=%q", got)
	}
	if got := mapBondTradingStatus("N"); got != "정상" {
		t.Fatalf("N=%q", got)
	}
	if got := mapBondTradingStatus("Y"); got != "거래정지" {
		t.Fatalf("Y=%q", got)
	}
}

func TestDeskProductInfoKRBondUnconnectedMasterFallback(t *testing.T) {
	deskProductInfoCacheStore = newDeskProductInfoCache()
	deps := deskProductTestDeps(t, "kr", nil, false)
	writeStage2KRCatalogs(t, deps.DataRoot, []DomesticBondMaster{
		{Code: "KR2033022D33", Name: "국고01125-3909(19-6)", ListedDate: "20190910", IssueDate: "20190910", MaturityDate: "20390910"},
	}, nil)

	withMaster := getDeskProductInfo(t, deps, "market=kr&symbol=KR2033022D33")
	if withMaster.SupportStatus != "partial" || withMaster.SnapshotNature != "catalog_only" || withMaster.OrderSupported {
		t.Fatalf("withMaster=%#v", withMaster)
	}
	if fact := deskFact(t, withMaster, "maturity_date"); fact.Value != "2039-09-10" {
		t.Fatalf("maturity=%#v", fact)
	}

	withoutMaster := getDeskProductInfo(t, deps, "market=kr&symbol=KR9999999999")
	if withoutMaster.SupportStatus != "unsupported" || withoutMaster.SnapshotNature != "none" || withoutMaster.OrderSupported {
		t.Fatalf("withoutMaster=%#v", withoutMaster)
	}
}

func TestDeskProductInfoKRDomesticFOIndexStockCommodityAndAmbiguousCodes(t *testing.T) {
	deskProductInfoCacheStore = newDeskProductInfoCache()
	stubFastInvestorFlowSlot(t)

	// Normalize FHMIF10000000 with output2 fallback for underlying and futs_sdpr fallback for prev_close,
	// omitting multiplier/tick_size/settlement_price to verify zero fabrication.
	optDoc := map[string]any{
		"rt_cd": "0",
		"output1": map[string]any{
			"hts_kor_isnm":      "코스피200 C 202609 440.0",
			"futs_prpr":         "12.50",
			"futs_prdy_vrss":    "0.80",
			"futs_prdy_ctrt":    "6.84",
			"futs_sdpr":         "11.70",
			"acml_vol":          "4500",
			"hts_thpr":          "12.42",
			"basis":             "0.15",
			"hts_otst_stpl_qty": "18200",
			"acpr":              "440.00",
			"hts_ints_vltl":     "18.25",
			"delta_val":         "0.51",
			"gama":              "0.02",
			"theta":             "-0.11",
			"vega":              "0.08",
			"rho":               "0.01",
		},
		"output2": map[string]any{
			"hts_kor_isnm": "코스피200",
		},
	}
	optPayload, err := normalizeKISProductMarket(
		ProductMarketDataRequest{Broker: "kis", Product: "domestic_index_option", Operation: "derivative_metrics", Symbol: "201W09440"},
		optDoc,
	)
	if err != nil {
		t.Fatal(err)
	}
	if optPayload.Contract.Underlying != "코스피200" || optPayload.Snapshot.PrevClose != "11.70" {
		t.Fatalf("output2/futs_sdpr fallback failed: contract=%#v snapshot=%#v", optPayload.Contract, optPayload.Snapshot)
	}

	stockFutPayload := ProductMarketDataPayload{
		Snapshot: &NormalizedSnapshot{Name: "삼성전자 F 202609", LastPrice: "72500", Change: "500", ChangeRate: "0.69", Volume: "12000"},
	}

	adapter := &deskProductTestAdapter{
		envelopes: map[string]ProductMarketDataEnvelope{
			"domestic_index_option|derivative_metrics": deskTestEnvelope("domestic_index_option", "derivative_metrics", optPayload),
			"domestic_stock_future|snapshot":           deskTestEnvelope("domestic_stock_future", "snapshot", stockFutPayload),
		},
		errs: map[string]error{},
	}
	deps := deskProductTestDeps(t, "kr", adapter, false)
	writeStage2KRCatalogs(t, deps.DataRoot, nil, []DomesticFOMaster{
		{Code: "201W09440", StandardCode: "KR4201W94401", Name: "코스피200 C 202609 440.0", FOSubtype: "domestic_index_option", OptionType: "call", StrikePrice: "440.00", ContractMonthCode: "1", UnderlyingName: "코스피200"},
		{Code: "111W09", StandardCode: "KR4111W90001", Name: "삼성전자 F 202609", FOSubtype: "domestic_stock_future", ContractMonthCode: "1", UnderlyingName: "삼성전자"},
		{Code: "211W09700", StandardCode: "KR4211W97001", Name: "삼성전자 콜", FOSubtype: "domestic_stock_option", OptionType: "call", StrikePrice: "70000", ContractMonthCode: "1", UnderlyingName: "삼성전자"},
		{Code: "175W09", StandardCode: "KR4175W90001", Name: "미국달러선물최근월물테스트", FOSubtype: "domestic_commodity_future", ContractMonthCode: "1", UnderlyingName: "미국달러"},
	})

	// 1) 9-char domestic index option with FHMIF10000000 + master metadata + honest unsupported_fields.
	opt := getDeskProductInfo(t, deps, "market=kr&symbol=201W09440")
	if opt.ProductType != "domestic_fo" || opt.OrderSupported || opt.SupportStatus != "supported" || opt.SnapshotNature != "rest_snapshot" {
		t.Fatalf("index option=%#v", opt)
	}
	if deskFact(t, opt, "underlying").Value != "코스피200" || deskFact(t, opt, "option_type").Value != "콜옵션" || deskFact(t, opt, "contract_month").Value != "최근월물" {
		t.Fatalf("option master facts=%#v", opt.Facts)
	}
	if deskFact(t, opt, "delta").Value != "0.51" || deskFact(t, opt, "implied_volatility").Value != "18.25%" {
		t.Fatalf("option greeks=%#v", opt.Facts)
	}
	// Missing multiplier/tick_size/settlement_price must be in unsupported_fields, not fabricated in facts.
	for _, absentKey := range []string{"multiplier", "tick_size", "settlement_price"} {
		deskFactAbsent(t, opt, absentKey)
	}
	if len(opt.UnsupportedFields) != 3 {
		t.Fatalf("expected 3 unsupported fields for absent multiplier/tick_size/settlement_price, got %#v", opt.UnsupportedFields)
	}

	// 2) Domestic stock future -> FHMIF10010000 snapshot + unsupported_fields.
	sf := getDeskProductInfo(t, deps, "market=kr&symbol=111W09")
	if sf.ProductType != "domestic_fo" || sf.OrderSupported || sf.SupportStatus != "partial" || sf.SnapshotNature != "rest_snapshot" {
		t.Fatalf("stock future=%#v", sf)
	}
	if deskFact(t, sf, "last_price").Value != "72500" || len(sf.UnsupportedFields) != 4 {
		t.Fatalf("stock future facts=%#v unsupported=%#v", sf.Facts, sf.UnsupportedFields)
	}

	callsBeforeCatalogOnly := len(adapter.calls)

	// 3) Domestic stock option & commodity future -> 0 KIS calls + catalog_only.
	so := getDeskProductInfo(t, deps, "market=kr&symbol=211W09700")
	com := getDeskProductInfo(t, deps, "market=kr&symbol=175W09")
	if so.SupportStatus != "partial" || so.SnapshotNature != "catalog_only" || so.OrderSupported {
		t.Fatalf("stock option=%#v", so)
	}
	if com.SupportStatus != "partial" || com.SnapshotNature != "catalog_only" || com.OrderSupported {
		t.Fatalf("commodity future=%#v", com)
	}

	// 4) Ambiguous new KRX alphanumeric code without master -> 0 KIS calls + safe catalog_only.
	ambiguous := getDeskProductInfo(t, deps, "market=kr&symbol=A0169000&product_type=domestic_fo")
	if ambiguous.SupportStatus != "partial" || ambiguous.SnapshotNature != "catalog_only" || ambiguous.OrderSupported {
		t.Fatalf("ambiguous=%#v", ambiguous)
	}
	if len(adapter.calls) != callsBeforeCatalogOnly {
		t.Fatalf("catalog_only FO paths must make 0 KIS calls: before=%d after=%d", callsBeforeCatalogOnly, len(adapter.calls))
	}
}

func TestDeskProductInfoOrderSupportedForEquityAndETF(t *testing.T) {
	deskProductInfoCacheStore = newDeskProductInfoCache()
	adapter := deskTestETFAdapter()
	deps := deskProductTestDeps(t, "kr", adapter, false)
	etfTaxSources.Delete(deps.DataRoot)

	stock := getDeskProductInfo(t, deps, "market=kr&symbol=005930")
	if !stock.OrderSupported || stock.Name != "삼성전자" {
		t.Fatalf("stock=%#v", stock)
	}
	etf := getDeskProductInfo(t, deps, "market=kr&symbol=069500")
	if !etf.OrderSupported || etf.Name != "KODEX 200" {
		t.Fatalf("etf=%#v", etf)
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

func writeELWCatalog(t *testing.T, root string, rows []DomesticELWMaster) {
	t.Helper()
	dir := filepath.Join(root, "shared", "catalog", "kr")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(rows)
	if err := os.WriteFile(filepath.Join(dir, "elw.json"), raw, 0o640); err != nil {
		t.Fatal(err)
	}
}

func pinDeskProductNow(t *testing.T, now time.Time) {
	t.Helper()
	orig := deskProductNow
	deskProductNow = func() time.Time { return now }
	t.Cleanup(func() { deskProductNow = orig })
}

func deskELWTestAdapter(t *testing.T) *deskProductTestAdapter {
	t.Helper()
	const base = "apps/open-trading-api/tests/fixtures/product-market-data/kis/"
	norm := func(op, file string) ProductMarketDataEnvelope {
		payload, err := normalizeKISProductMarket(
			ProductMarketDataRequest{Broker: "kis", Product: "elw", Operation: op, Symbol: "57JBHH"}, loadFixtureDoc(t, base+file))
		if err != nil {
			t.Fatal(err)
		}
		return deskTestEnvelope("elw", op, payload)
	}
	return &deskProductTestAdapter{
		envelopes: map[string]ProductMarketDataEnvelope{
			"elw|snapshot":           norm("snapshot", "elw-snapshot.json"),
			"elw|lp_metrics":         norm("lp_metrics", "elw-lp-metrics.json"),
			"elw|derivative_metrics": norm("derivative_metrics", "elw-sensitivity-daily.json"),
			// CTPF1002R real responses can omit issuer and maturity (blank allowed).
			"elw|instrument_detail": deskTestEnvelope("elw", "instrument_detail", ProductMarketDataPayload{Instrument: &NormalizedInstrument{Name: "마스터 미수집 종목"}}),
		},
	}
}

var deskELWKOBAMaster = DomesticELWMaster{
	Code: "57JBHH", StandardCode: "KRA57JBHH000", Name: "샘플증권 삼성전자 콜 ELW 제1호", OptionClassCode: "2", KOBarrier: "70000.00",
	UnderlyingCodes: []string{"005930"}, IssuerName: "샘플증권", IssuerCode: "00003", StrikePrice: "75000", LastTradeDate: "20261218",
	DaysRemaining: "7", RightType: "C", PaymentDate: "20261221",
}

func elwCallOps(adapter *deskProductTestAdapter) []string {
	ops := make([]string, 0, len(adapter.calls))
	for _, call := range adapter.calls {
		ops = append(ops, call.Operation+"@"+call.Symbol)
	}
	return ops
}

func TestDeskProductInfoELWMasterThreeCallsThrottleAndCache(t *testing.T) {
	deskProductInfoCacheStore = newDeskProductInfoCache()
	sleepCalls := stubFastInvestorFlowSlot(t)
	pinDeskProductNow(t, time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC))
	adapter := deskELWTestAdapter(t)
	deps := deskProductTestDeps(t, "kr", adapter, false)
	writeELWCatalog(t, deps.DataRoot, []DomesticELWMaster{deskELWKOBAMaster})

	info := getDeskProductInfo(t, deps, "market=kr&symbol=57jbhh")
	if info.ProductType != "elw" || info.ProductLabel != "ELW" || info.OrderSupported || info.SupportStatus != "supported" || info.SnapshotNature != "rest_snapshot" {
		t.Fatalf("info=%#v", info)
	}
	if got := elwCallOps(adapter); len(got) != 3 || got[0] != "snapshot@57JBHH" || got[1] != "lp_metrics@57JBHH" || got[2] != "derivative_metrics@57JBHH" {
		t.Fatalf("calls=%v want snapshot, lp_metrics, derivative_metrics (no instrument_detail)", got)
	}
	if *sleepCalls < 2 {
		t.Fatalf("each ELW call must take a rate-limit slot, sleeps=%d", *sleepCalls)
	}
	if info.Components.Status != "unsupported" || info.Components.Note != "ELW는 구성종목이 없습니다" || len(info.Components.Items) != 0 {
		t.Fatalf("components=%#v", info.Components)
	}
	for key, want := range map[string]string{
		"right_type": "콜", "option_class": "조기종료(KOBA)", "last_price": "120", "change_rate": "-4.00%",
		"strike_price": "75000.00", "conversion_rate": "0.010000", "parity": "95.20", "implied_volatility": "31.25%",
		"disparity": "1.35%", "lp_holding_rate": "99.99%", "delta": "0.4034", "theta": "-0.5843",
		"last_trade_date": "2026-12-18", "payment_date": "2026-12-21", "days_remaining": "7일", "issuer": "샘플증권",
	} {
		if fact := deskFact(t, info, key); fact.Value != want || fact.Status != "available" {
			t.Fatalf("fact %s=%#v want %q", key, fact, want)
		}
	}
	if fact := deskFact(t, info, "lp_holding_rate"); fact.Note != "2026-12-10 기준" {
		t.Fatalf("lp note=%q", fact.Note)
	}
	if fact := deskFact(t, info, "delta"); fact.Note != "2026-12-10 기준" {
		t.Fatalf("delta note=%q", fact.Note)
	}
	if fact := deskFact(t, info, "underlying"); fact.Value != "삼성전자" || fact.Note != "현재가 71200 · -0.42%" {
		t.Fatalf("underlying=%#v", fact)
	}
	// KOBA: the LP response reports a zero barrier, so the shown value is the master barrier, never a forged zero.
	if fact := deskFact(t, info, "ko_barrier"); fact.Value != "70000.00" {
		t.Fatalf("ko_barrier falls back to the master value: %#v", fact)
	}
	keys := map[string]bool{}
	for _, field := range info.UnsupportedFields {
		keys[field.Key] = true
	}
	if !keys["lp_spread_obligation"] || keys["right_type"] {
		t.Fatalf("unsupported fields=%#v", info.UnsupportedFields)
	}

	getDeskProductInfo(t, deps, "market=kr&symbol=57JBHH")
	if len(adapter.calls) != 3 {
		t.Fatalf("complete ELW info must be cached (calls=%d)", len(adapter.calls))
	}
}

func TestDeskProductInfoELWStandardCodeIsReplacedByShortCodeAndAutoClassified(t *testing.T) {
	deskProductInfoCacheStore = newDeskProductInfoCache()
	stubFastInvestorFlowSlot(t)
	pinDeskProductNow(t, time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC))
	adapter := deskELWTestAdapter(t)
	deps := deskProductTestDeps(t, "kr", adapter, false)
	writeELWCatalog(t, deps.DataRoot, []DomesticELWMaster{deskELWKOBAMaster})

	// No product_type: the ELW master classifies the 12-char standard code.
	info := getDeskProductInfo(t, deps, "market=kr&symbol=KRA57JBHH000")
	if info.ProductType != "elw" || info.SupportStatus != "supported" {
		t.Fatalf("info=%#v", info)
	}
	for _, call := range adapter.calls {
		if call.Symbol != "57JBHH" {
			t.Fatalf("KIS must be queried with the short code, got %q", call.Symbol)
		}
	}
}

func TestDeskProductInfoELWStandardOptionNeverForgesZeroKOBarrier(t *testing.T) {
	deskProductInfoCacheStore = newDeskProductInfoCache()
	stubFastInvestorFlowSlot(t)
	pinDeskProductNow(t, time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC))
	adapter := deskELWTestAdapter(t)
	deps := deskProductTestDeps(t, "kr", adapter, false)
	standard := deskELWKOBAMaster
	standard.OptionClassCode, standard.KOBarrier = "0", "0"
	writeELWCatalog(t, deps.DataRoot, []DomesticELWMaster{standard})

	info := getDeskProductInfo(t, deps, "market=kr&symbol=57JBHH&product_type=elw")
	deskFactAbsent(t, info, "ko_barrier")
	if fact := deskFact(t, info, "option_class"); fact.Value != "표준" {
		t.Fatalf("option_class=%#v", fact)
	}
}

func TestDeskProductInfoELWPartialFailureKeepsSuccessAndIsNotCached(t *testing.T) {
	deskProductInfoCacheStore = newDeskProductInfoCache()
	stubFastInvestorFlowSlot(t)
	pinDeskProductNow(t, time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC))
	adapter := deskELWTestAdapter(t)
	adapter.errs = map[string]error{"elw|lp_metrics": errors.New("temporary lp error")}
	deps := deskProductTestDeps(t, "kr", adapter, false)
	writeELWCatalog(t, deps.DataRoot, []DomesticELWMaster{deskELWKOBAMaster})

	info := getDeskProductInfo(t, deps, "market=kr&symbol=57JBHH")
	if info.SupportStatus != "partial" || info.SnapshotNature != "rest_snapshot" || info.Notice == "" {
		t.Fatalf("info=%#v", info)
	}
	if fact := deskFact(t, info, "last_price"); fact.Value != "120" {
		t.Fatalf("snapshot success must survive: %#v", fact)
	}
	if fact := deskFact(t, info, "delta"); fact.Value != "0.4034" {
		t.Fatalf("sensitivity success must survive: %#v", fact)
	}
	if fact := deskFact(t, info, "lp_holding_rate"); fact.Value != "—" || fact.Status != "unavailable" {
		t.Fatalf("failed LP call must read as unavailable, not a value: %#v", fact)
	}
	before := len(adapter.calls)
	getDeskProductInfo(t, deps, "market=kr&symbol=57JBHH")
	if len(adapter.calls) != before+3 {
		t.Fatalf("partial ELW info must not be cached: calls %d -> %d", before, len(adapter.calls))
	}
}

func TestDeskProductInfoELWSnapshotFailureAndUnconnectedFallbacks(t *testing.T) {
	deskProductInfoCacheStore = newDeskProductInfoCache()
	stubFastInvestorFlowSlot(t)
	pinDeskProductNow(t, time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC))

	for name, tc := range map[string]struct {
		err    error
		notice string
	}{
		"unavailable": {errProductMarketDataUnavailable, "한국투자증권 연결 후 조회할 수 있습니다"},
		"upstream":    {errors.New("kis 500"), "ELW 시세를 조회하지 못했습니다"},
	} {
		t.Run(name, func(t *testing.T) {
			deskProductInfoCacheStore = newDeskProductInfoCache()
			adapter := deskELWTestAdapter(t)
			adapter.errs = map[string]error{"elw|snapshot": tc.err}
			deps := deskProductTestDeps(t, "kr", adapter, false)
			writeELWCatalog(t, deps.DataRoot, []DomesticELWMaster{deskELWKOBAMaster})

			withMaster := getDeskProductInfo(t, deps, "market=kr&symbol=57JBHH")
			if withMaster.SupportStatus != "partial" || withMaster.SnapshotNature != "catalog_only" || withMaster.Notice != tc.notice {
				t.Fatalf("withMaster=%#v", withMaster)
			}
			if fact := deskFact(t, withMaster, "right_type"); fact.Value != "콜" {
				t.Fatalf("master facts must stay: %#v", fact)
			}
			withoutMaster := getDeskProductInfo(t, deps, "market=kr&symbol=57ZZZZ&product_type=elw")
			if withoutMaster.SupportStatus != "unsupported" || withoutMaster.SnapshotNature != "none" || withoutMaster.Notice != tc.notice {
				t.Fatalf("withoutMaster=%#v", withoutMaster)
			}
			if len(adapter.calls) != 2 {
				t.Fatalf("snapshot failure must stop after the first call per request: %v", elwCallOps(adapter))
			}
			getDeskProductInfo(t, deps, "market=kr&symbol=57JBHH")
			if len(adapter.calls) != 3 {
				t.Fatalf("failed ELW info must not be cached: %v", elwCallOps(adapter))
			}
		})
	}

	deskProductInfoCacheStore = newDeskProductInfoCache()
	deps := deskProductTestDeps(t, "kr", nil, false)
	writeELWCatalog(t, deps.DataRoot, []DomesticELWMaster{deskELWKOBAMaster})
	if info := getDeskProductInfo(t, deps, "market=kr&symbol=57JBHH"); info.SupportStatus != "partial" || info.SnapshotNature != "catalog_only" || info.Notice != "한국투자증권 연결 후 조회할 수 있습니다" {
		t.Fatalf("unconnected with master=%#v", info)
	}
	if info := getDeskProductInfo(t, deps, "market=kr&symbol=57ZZZZ&product_type=elw"); info.SupportStatus != "unsupported" || info.SnapshotNature != "none" {
		t.Fatalf("unconnected without master=%#v", info)
	}
}

func TestDeskProductInfoELWWithoutMasterUsesInstrumentDetailFallback(t *testing.T) {
	deskProductInfoCacheStore = newDeskProductInfoCache()
	sleepCalls := stubFastInvestorFlowSlot(t)
	pinDeskProductNow(t, time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC))
	adapter := deskELWTestAdapter(t)
	deps := deskProductTestDeps(t, "kr", adapter, false)

	info := getDeskProductInfo(t, deps, "market=kr&symbol=57JBHH&product_type=elw")
	if got := elwCallOps(adapter); len(got) != 4 || got[3] != "instrument_detail@57JBHH" {
		t.Fatalf("calls=%v want fourth call instrument_detail", got)
	}
	if *sleepCalls < 3 {
		t.Fatalf("all four ELW calls must take a rate-limit slot, sleeps=%d", *sleepCalls)
	}
	if info.SupportStatus != "supported" || info.Name == "" {
		t.Fatalf("info=%#v", info)
	}
	if fact := deskFact(t, info, "issuer"); fact.Value != "—" || fact.Status != "unavailable" {
		t.Fatalf("blank CTPF1002R issuer must read as unavailable: %#v", fact)
	}
	deskFactAbsent(t, info, "right_type")
	found := false
	for _, field := range info.UnsupportedFields {
		if field.Key == "right_type" && field.Reason == "ELW 마스터 미수집" {
			found = true
		}
	}
	if !found {
		t.Fatalf("right_type must be listed unsupported without master: %#v", info.UnsupportedFields)
	}

	// When FHKEW15010000 omits hts_kor_isnm and master is uncollected, Name falls back to CTPF1002R prdt_name.
	deskProductInfoCacheStore = newDeskProductInfoCache()
	blankSnap := deskELWTestAdapter(t)
	snapEnv := blankSnap.envelopes["elw|snapshot"]
	snapCopy := *snapEnv.Payload.Snapshot
	snapCopy.Name = ""
	snapEnv.Payload.Snapshot = &snapCopy
	blankSnap.envelopes["elw|snapshot"] = snapEnv
	blankDeps := deskProductTestDeps(t, "kr", blankSnap, false)
	fallbackInfo := getDeskProductInfo(t, blankDeps, "market=kr&symbol=57JBHH&product_type=elw")
	if fallbackInfo.Name != "마스터 미수집 종목" {
		t.Fatalf("fallback Name=%q want CTPF1002R prdt_name", fallbackInfo.Name)
	}
}

func TestDeskProductInfoELWInvalidSymbolAndUSMarketNeverCallAdapter(t *testing.T) {
	deskProductInfoCacheStore = newDeskProductInfoCache()
	adapter := deskELWTestAdapter(t)
	krDeps := deskProductTestDeps(t, "kr", adapter, false)
	invalid := getDeskProductInfo(t, krDeps, "market=kr&symbol=KRA57JBHH000&product_type=elw")
	if invalid.SupportStatus != "unsupported" || invalid.Notice != "ELW 종목코드를 확인해 주세요" || invalid.OrderSupported {
		t.Fatalf("invalid=%#v", invalid)
	}
	usDeps := deskProductTestDeps(t, "us", adapter, false)
	us := getDeskProductInfo(t, usDeps, "market=us&symbol=SPY&product_type=elw")
	if us.ProductType != "elw" || us.SupportStatus != "unsupported" || us.Notice != "ELW는 국내 시장에서만 조회할 수 있습니다" {
		t.Fatalf("us=%#v", us)
	}
	if len(adapter.calls) != 0 {
		t.Fatalf("invalid/US ELW must not call the adapter: %v", elwCallOps(adapter))
	}
}

func TestELWDaysRemainingUsesExplicitKST(t *testing.T) {
	cases := []struct {
		name, last string
		now        time.Time
		want       string
	}{
		{"future", "20261218", time.Date(2026, 12, 11, 3, 0, 0, 0, time.UTC), "7일"},
		// 2026-12-17 15:30 UTC is already 2026-12-18 00:30 in Seoul.
		{"expiry day after KST midnight", "20261218", time.Date(2026, 12, 17, 15, 30, 0, 0, time.UTC), "당일 만기"},
		{"expired", "20261218", time.Date(2026, 12, 18, 15, 30, 0, 0, time.UTC), "만기 경과"},
		{"no date uses master days", "", time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC), "12일"},
		{"no date no master", "", time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC), ""},
	}
	for _, tc := range cases {
		master := ""
		if tc.name == "no date uses master days" {
			master = "12"
		}
		if got := elwDaysRemainingLabel(tc.last, master, tc.now); got != tc.want {
			t.Fatalf("%s: got %q want %q", tc.name, got, tc.want)
		}
	}
}

func writeOverseasFOMaster(t *testing.T, root string, rows []OverseasFOMaster) {
	t.Helper()
	path := filepath.Join(root, "shared", "catalog", "us", "overseas-fo.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(rows)
	if err := os.WriteFile(path, raw, 0o640); err != nil {
		t.Fatal(err)
	}
}

func overseasFOTestAdapter(t *testing.T) *deskProductTestAdapter {
	t.Helper()
	raw, err := os.ReadFile("../../tests/fixtures/product-market-data/ls/o3105.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	row := doc["o3105OutBlock"].(map[string]any)
	row["DlStrtTm"], row["DlEndTm"] = "090000", "053000"
	payload, err := normalizeLSOverseasDerivative(ProductMarketDataRequest{Broker: "ls", Product: "overseas_future", Operation: "snapshot"}, "o3105", row)
	if err != nil {
		t.Fatal(err)
	}
	return &deskProductTestAdapter{
		envelopes: map[string]ProductMarketDataEnvelope{"overseas_future|snapshot": deskTestEnvelope("overseas_future", "snapshot", payload)},
		snapErr:   map[string]error{}, compErr: map[string]error{},
	}
}

func TestDeskProductInfoOverseasFutureUsesLSOnceAndNeverKIS(t *testing.T) {
	deskProductInfoCacheStore = newDeskProductInfoCache()
	adapter := overseasFOTestAdapter(t)
	deps := deskProductTestDeps(t, "us", adapter, false)
	writeOverseasFOMaster(t, deps.DataRoot, []OverseasFOMaster{{Symbol: "CUSN23", Name: "마스터이름", Exchange: "HKEX", Currency: "CNY"}})

	info := getDeskProductInfo(t, deps, "market=us&symbol=cusn23")
	if info.ProductType != "overseas_fo" || info.OrderSupported || info.SupportStatus != "supported" || info.SnapshotNature != "rest_snapshot" || info.SourceLabel != "LS증권 조회" {
		t.Fatalf("info=%#v", info)
	}
	if len(adapter.calls) != 1 || adapter.calls[0].Broker != "ls" || adapter.calls[0].Product != "overseas_future" || adapter.calls[0].Operation != "snapshot" {
		t.Fatalf("calls=%#v", adapter.calls)
	}
	for _, call := range adapter.calls {
		if call.Broker == "kis" {
			t.Fatalf("KIS must not be called: %#v", call)
		}
	}
	if got := deskFact(t, info, "last_price").Value; got != "7.2011" {
		t.Fatalf("last_price=%q", got)
	}
	if got := deskFact(t, info, "exchange").Value; got != "홍콩거래소 (HKEX)" {
		t.Fatalf("exchange=%q", got)
	}
	if got := deskFact(t, info, "trade_hours_kst").Value; got != "09:00 ~ 05:30" {
		t.Fatalf("hours=%q", got)
	}
	if got := deskFact(t, info, "listed_date").Value; got != "2023-01-16" {
		t.Fatalf("listed=%q", got)
	}
	keys := map[string]string{}
	for _, field := range info.UnsupportedFields {
		keys[field.Key] = field.Reason
	}
	for _, key := range []string{"implied_volatility", "delta", "gamma", "theta", "vega", "rho"} {
		if keys[key] != "LS증권 해외선물 단건 조회 원천 미제공 — 해외옵션 Greeks 미지원" {
			t.Fatalf("%s reason=%q", key, keys[key])
		}
	}
	if keys["open_interest"] != "LS증권 해외선물 단건 시세 원천 미제공" {
		t.Fatalf("open_interest=%q", keys["open_interest"])
	}
	// 60s cache then refresh=1 re-queries.
	getDeskProductInfo(t, deps, "market=us&symbol=CUSN23")
	if len(adapter.calls) != 1 {
		t.Fatalf("cached call count=%d", len(adapter.calls))
	}
	time.Sleep(deskProductInfoRefreshMinimum + 20*time.Millisecond)
	getDeskProductInfo(t, deps, "market=us&symbol=CUSN23&refresh=1")
	if len(adapter.calls) != 2 {
		t.Fatalf("refresh call count=%d", len(adapter.calls))
	}
}

func TestDeskProductInfoOverseasFutureFallbacksAreNotCached(t *testing.T) {
	deskProductInfoCacheStore = newDeskProductInfoCache()
	adapter := &deskProductTestAdapter{errs: map[string]error{"overseas_future|snapshot": errProductMarketDataUnavailable}, snapErr: map[string]error{}, compErr: map[string]error{}}
	deps := deskProductTestDeps(t, "us", adapter, false)
	writeOverseasFOMaster(t, deps.DataRoot, []OverseasFOMaster{{Symbol: "NQZ26", Name: "E-mini NASDAQ", Exchange: "CME", ExchangeName: "CME", TickSize: "0.25"}})

	known := getDeskProductInfo(t, deps, "market=us&symbol=NQZ26")
	if known.ProductType != "overseas_fo" || known.SupportStatus != "partial" || known.SnapshotNature != "catalog_only" || known.SourceLabel != "종목 마스터" || known.Notice != "LS증권 연결 후 실시간 시세를 조회할 수 있습니다" {
		t.Fatalf("known=%#v", known)
	}
	if got := deskFact(t, known, "tick_size").Value; got != "0.25" {
		t.Fatalf("tick=%q", got)
	}
	getDeskProductInfo(t, deps, "market=us&symbol=NQZ26")
	if len(adapter.calls) != 2 {
		t.Fatalf("fallback must not be cached, calls=%d", len(adapter.calls))
	}
	unknown := getDeskProductInfo(t, deps, "market=us&symbol=ZZZ9&product_type=overseas_fo")
	if unknown.SupportStatus != "unsupported" || unknown.SnapshotNature != "none" || unknown.SourceLabel != "LS증권 조회" {
		t.Fatalf("unknown=%#v", unknown)
	}
	bad := getDeskProductInfo(t, deps, "market=us&symbol=A%20B&product_type=overseas_fo")
	if bad.SupportStatus != "unsupported" || bad.SnapshotNature != "none" {
		t.Fatalf("bad=%#v", bad)
	}
	kr := getDeskProductInfo(t, deps, "market=kr&symbol=NQZ26&product_type=overseas_fo")
	if kr.SupportStatus != "unsupported" || kr.Notice != "해외 선물·옵션은 미장(해외) 시장에서만 조회할 수 있습니다" {
		t.Fatalf("kr=%#v", kr)
	}
}
