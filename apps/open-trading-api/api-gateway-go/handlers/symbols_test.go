package handlers

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
)

func sortedMapKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func TestSymbolsSearchByteIdenticalWhenProductTypeOmittedKRAndUS(t *testing.T) {
	root := t.TempDir()
	writeDeskMasters(t, root, []Symbol{
		{Code: "005930", Name: "삼성전자", Market: "KOSPI", ETFGubun: "0", SecurityGroup: "01"},
		{Code: "069500", Name: "KODEX 200", Market: "KOSPI", ETFGubun: "1", SecurityGroup: "08"},
	}, []usSymbol{
		{Symbol: "TSLA", Exchange: "NASD", NameEn: "TESLA INC", NameKo: "테슬라", SecurityType: "2"},
		{Symbol: "SPY", Exchange: "AMEX", NameEn: "SPDR S&P 500 ETF Trust", NameKo: "SPDR S&P 500", SecurityType: "3", Classification: "005"},
	})
	writeStage2KRCatalogs(t, root, []DomesticBondMaster{
		{Code: "KR2033022D33", Name: "국고01125-3909(19-6)"},
	}, []DomesticFOMaster{
		{Code: "101W09", StandardCode: "KR4101W90001", Name: "코스피200 F 202609", FOSubtype: "domestic_index_future"},
	})

	// Seed LS overseas cache file so US search works offline without calling LS.
	lsCachePath := filepath.Join(root, "ls_overseas_symbols_US_0.json")
	lsCacheRaw, _ := json.Marshal(lsOverseasSymbolCacheFile{
		Source:    lsOverseasCacheSource,
		Natcode:   "US",
		Exgubun:   "0",
		FetchedAt: time.Now().UTC().Format(time.RFC3339),
		Items: []lsOverseasSymbol{
			{
				KeySymbol:    "82TSLA",
				Symbol:       "TSLA",
				Exchange:     "NAS",
				ExchangeName: "NASDAQ",
				ExchCD:       "82",
				KoreanName:   "테슬라",
				EnglishName:  "Tesla Inc",
				Currency:     "USD",
				Industry:     "자동차/전기차",
				Aliases:      []string{"Tesla"},
			},
		},
	})
	if err := os.WriteFile(lsCachePath, lsCacheRaw, 0o640); err != nil {
		t.Fatal(err)
	}

	app := fiber.New()
	RegisterSymbols(app.Group("/api/symbols"), &Deps{DataRoot: root})

	// 1) KR search without product_type: exact 4 keys per item, exact byte-for-byte match with legacy shape.
	krResp, err := app.Test(httptest.NewRequest("GET", "/api/symbols/search?market=kr&q=005930", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	krRaw, _ := io.ReadAll(krResp.Body)
	krResp.Body.Close()
	if krResp.StatusCode != 200 {
		t.Fatalf("kr status=%d body=%s", krResp.StatusCode, string(krRaw))
	}

	var krDoc map[string]any
	if err := json.Unmarshal(krRaw, &krDoc); err != nil {
		t.Fatal(err)
	}
	krItems := asArray(krDoc["items"])
	if len(krItems) != 1 {
		t.Fatalf("kr items=%#v", krDoc)
	}
	krItem := asMap(krItems[0])
	wantKRKeys := []string{"code", "exchange", "exchange_name", "name"}
	if got := sortedMapKeys(krItem); len(got) != 4 || got[0] != wantKRKeys[0] || got[1] != wantKRKeys[1] || got[2] != wantKRKeys[2] || got[3] != wantKRKeys[3] {
		t.Fatalf("kr omitted product_type keys drifted: got=%v want=%v", got, wantKRKeys)
	}
	// Verify byte-for-byte equality with legacy marshal of normalizeSymbols + searchState.
	expectedKRMap := sharedCatalogStores(root).kr.searchState()
	expectedKRMap["query"] = "005930"
	expectedKRMap["total"] = 1
	expectedKRMap["items"] = normalizeSymbols([]Symbol{{Code: "005930", Name: "삼성전자", Market: "KOSPI"}})
	expectedKRRaw, _ := json.Marshal(expectedKRMap)
	if !bytes.Equal(krRaw, expectedKRRaw) {
		t.Fatalf("kr omitted product_type bytes drifted:\ngot:  %s\nwant: %s", string(krRaw), string(expectedKRRaw))
	}

	// 2) GET /api/symbols/:code remains exact 4 keys.
	codeResp, err := app.Test(httptest.NewRequest("GET", "/api/symbols/005930", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	codeRaw, _ := io.ReadAll(codeResp.Body)
	codeResp.Body.Close()
	var codeDoc map[string]any
	if err := json.Unmarshal(codeRaw, &codeDoc); err != nil {
		t.Fatal(err)
	}
	if got := sortedMapKeys(asMap(codeDoc["data"])); len(got) != 4 {
		t.Fatalf("GET /api/symbols/:code keys drifted: %v", got)
	}

	// 3) US search without product_type: exact 18 keys of normalizeLSOverseasSymbol, no product_type/product_label.
	usResp, err := app.Test(httptest.NewRequest("GET", "/api/symbols/search?market=us&q=TSLA", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	usRaw, _ := io.ReadAll(usResp.Body)
	usResp.Body.Close()
	if usResp.StatusCode != 200 {
		t.Fatalf("us status=%d body=%s", usResp.StatusCode, string(usRaw))
	}
	var usDoc map[string]any
	if err := json.Unmarshal(usRaw, &usDoc); err != nil {
		t.Fatal(err)
	}
	usItems := asArray(usDoc["items"])
	if len(usItems) != 1 {
		t.Fatalf("us items=%#v", usDoc)
	}
	usItem := asMap(usItems[0])
	if _, hasPT := usItem["product_type"]; hasPT {
		t.Fatalf("us omitted product_type must not include product_type: %#v", usItem)
	}
	if _, hasPL := usItem["product_label"]; hasPL {
		t.Fatalf("us omitted product_type must not include product_label: %#v", usItem)
	}
	if len(usItem) != 18 {
		t.Fatalf("us omitted product_type item keys=%d want 18: %v", len(usItem), sortedMapKeys(usItem))
	}
}

func TestSymbolsSearchKRWithProductTypeFiltersRankingAndUncollected(t *testing.T) {
	root := t.TempDir()
	writeDeskMasters(t, root, []Symbol{
		{Code: "005930", Name: "삼성전자", Market: "KOSPI", ETFGubun: "0", SecurityGroup: "01"},
		{Code: "069500", Name: "KODEX 200", Market: "KOSPI", ETFGubun: "1", SecurityGroup: "08"},
		{Code: "500067", Name: "삼성 ETN", Market: "KOSPI", ETFGubun: "2", SecurityGroup: "15"},
	}, nil)

	app := fiber.New()
	RegisterSymbols(app.Group("/api/symbols"), &Deps{DataRoot: root})

	// Before bonds/domestic-fo are collected: requesting product_type=all returns partial + catalog_uncollected.
	uncollectedResp, err := app.Test(httptest.NewRequest("GET", "/api/symbols/search?market=kr&q=삼성&product_type=all", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	var uncollectedDoc map[string]any
	_ = json.NewDecoder(uncollectedResp.Body).Decode(&uncollectedDoc)
	uncollectedResp.Body.Close()
	if uncollectedDoc["partial"] != true || uncollectedDoc["partial_reason"] != "catalog_uncollected" || asString(uncollectedDoc["warning"]) == "" {
		t.Fatalf("expected catalog_uncollected metadata: %#v", uncollectedDoc)
	}

	// Now write bonds.json and domestic-fo.json.
	writeStage2KRCatalogs(t, root, []DomesticBondMaster{
		{Code: "KR2033022D33", Name: "국고01125-3909(19-6)"},
		{Code: "KR6005931D31", Name: "삼성전자회사채100"},
	}, []DomesticFOMaster{
		{Code: "101W09", StandardCode: "KR4101W90001", Name: "코스피200 F 202609", FOSubtype: "domestic_index_future", UnderlyingName: "코스피200"},
		{Code: "201W09440", StandardCode: "KR4201W94401", Name: "코스피200 C 202609 440.0", FOSubtype: "domestic_index_option", OptionType: "call", UnderlyingName: "코스피200"},
	})

	// 1) etf,etn filter returns ETF & ETN only with product_type/product_label.
	etpResp, err := app.Test(httptest.NewRequest("GET", "/api/symbols/search?market=kr&q=0&product_type=etf,etn", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	var etpDoc map[string]any
	_ = json.NewDecoder(etpResp.Body).Decode(&etpDoc)
	etpResp.Body.Close()
	etpItems := asArray(etpDoc["items"])
	if len(etpItems) != 2 {
		t.Fatalf("etf,etn items=%#v", etpDoc)
	}
	for _, rawItem := range etpItems {
		item := asMap(rawItem)
		pt := asString(item["product_type"])
		if pt != "etf" && pt != "etn" {
			t.Fatalf("unexpected non-ETP item: %#v", item)
		}
	}

	// 2) domestic_bond filter returns bond with product_label="채권".
	bondResp, err := app.Test(httptest.NewRequest("GET", "/api/symbols/search?market=kr&q=KR2033&product_type=domestic_bond", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	var bondDoc map[string]any
	_ = json.NewDecoder(bondResp.Body).Decode(&bondDoc)
	bondResp.Body.Close()
	bondItems := asArray(bondDoc["items"])
	if len(bondItems) != 1 || asString(asMap(bondItems[0])["product_type"]) != "domestic_bond" || asString(asMap(bondItems[0])["product_label"]) != "채권" {
		t.Fatalf("bond search=%#v", bondDoc)
	}

	// 3) domestic_fo filter distinguishes 선물 / 옵션 labels and ranks exact code first.
	foResp, err := app.Test(httptest.NewRequest("GET", "/api/symbols/search?market=kr&q=201W09440&product_type=domestic_fo", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	var foDoc map[string]any
	_ = json.NewDecoder(foResp.Body).Decode(&foDoc)
	foResp.Body.Close()
	foItems := asArray(foDoc["items"])
	if len(foItems) != 1 || asString(asMap(foItems[0])["product_label"]) != "옵션" {
		t.Fatalf("fo option search=%#v", foDoc)
	}

	foAllResp, err := app.Test(httptest.NewRequest("GET", "/api/symbols/search?market=kr&q=코스피200&product_type=domestic_fo", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	var foAllDoc map[string]any
	_ = json.NewDecoder(foAllResp.Body).Decode(&foAllDoc)
	foAllResp.Body.Close()
	if len(asArray(foAllDoc["items"])) != 2 {
		t.Fatalf("fo all search=%#v", foAllDoc)
	}
}

func TestSymbolsSearchUSWithProductTypeMergesLSAndCatalogAndUncollected(t *testing.T) {
	root := t.TempDir()
	usDir := filepath.Join(root, "shared", "catalog", "us")
	if err := os.MkdirAll(usDir, 0o750); err != nil {
		t.Fatal(err)
	}
	// LS g3190 cache has AAPL and GOOGL, but omits SPY/VOO/VXX (realistic g3190 behavior).
	lsCacheRaw, _ := json.Marshal(lsOverseasSymbolCacheFile{
		Source:    lsOverseasCacheSource,
		Natcode:   "US",
		Exgubun:   "0",
		FetchedAt: time.Now().UTC().Format(time.RFC3339),
		Items: []lsOverseasSymbol{
			{KeySymbol: "82AAPL", Symbol: "AAPL", Exchange: "NAS", ExchangeName: "NASDAQ", ExchCD: "82", KoreanName: "애플", EnglishName: "Apple Inc", Currency: "USD"},
			{KeySymbol: "82GOOGL", Symbol: "GOOGL", Exchange: "NAS", ExchangeName: "NASDAQ", ExchCD: "82", KoreanName: "알파벳", EnglishName: "Alphabet Inc Class A", Currency: "USD", Aliases: []string{"구글", "Google"}},
		},
	})
	if err := os.WriteFile(filepath.Join(root, "ls_overseas_symbols_US_0.json"), lsCacheRaw, 0o640); err != nil {
		t.Fatal(err)
	}

	app := fiber.New()
	RegisterSymbols(app.Group("/api/symbols"), &Deps{DataRoot: root})

	// 1) When us/symbols.json is missing, returns LS results + catalog_uncollected metadata.
	missingResp, err := app.Test(httptest.NewRequest("GET", "/api/symbols/search?market=us&q=구글&product_type=all", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	var missingDoc map[string]any
	_ = json.NewDecoder(missingResp.Body).Decode(&missingDoc)
	missingResp.Body.Close()
	if missingDoc["partial"] != true || missingDoc["partial_reason"] != "catalog_uncollected" || asString(missingDoc["warning"]) != "미국 ETF·ETN 분류 카탈로그 미수집" {
		t.Fatalf("missing US catalog metadata=%#v", missingDoc)
	}
	if len(asArray(missingDoc["items"])) != 1 || asString(asMap(asArray(missingDoc["items"])[0])["code"]) != "GOOGL" {
		t.Fatalf("Korean alias search must remain preserved: %#v", missingDoc)
	}

	// 2) Write shared/catalog/us/symbols.json with NASD/NYSE/AMEX codes + SPY/VOO/VXX.
	usRaw, _ := json.Marshal([]usSymbol{
		{Symbol: "AAPL", Exchange: "NASD", NameEn: "APPLE INC", NameKo: "애플-카탈로그", SecurityType: "2"},
		{Symbol: "SPY", Exchange: "AMEX", NameEn: "SPDR S&P 500 ETF Trust", NameKo: "SPDR S&P 500 ETF", SecurityType: "3", Classification: "005"},
		{Symbol: "VOO", Exchange: "NYSE", NameEn: "Vanguard S&P 500 ETF", NameKo: "뱅가드 S&P 500 ETF", SecurityType: "3", Classification: "001"},
		{Symbol: "VXX", Exchange: "AMEX", NameEn: "iPath Series B S&P 500 VIX ETN", NameKo: "VIX ETN", SecurityType: "3", Classification: "006"},
	})
	if err := os.WriteFile(filepath.Join(usDir, "symbols.json"), usRaw, 0o640); err != nil {
		t.Fatal(err)
	}

	// ETF/ETN search finds VOO (NYSE->NYS) and SPY (AMEX->AMS) from catalog.
	vooResp, err := app.Test(httptest.NewRequest("GET", "/api/symbols/search?market=us&q=VOO&product_type=etf,etn", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	var vooDoc map[string]any
	_ = json.NewDecoder(vooResp.Body).Decode(&vooDoc)
	vooResp.Body.Close()
	vooItems := asArray(vooDoc["items"])
	if len(vooItems) != 1 {
		t.Fatalf("VOO search=%#v", vooDoc)
	}
	voo := asMap(vooItems[0])
	if asString(voo["exchange"]) != "NYS" || asString(voo["exchange_name"]) != "NYSE" || asString(voo["product_type"]) != "etf" || asString(voo["product_label"]) != "ETF" {
		t.Fatalf("VOO normalized row=%#v", voo)
	}

	// Duplicate (AAPL, NAS) keeps LS row priority ("애플" over catalog "애플-카탈로그").
	aaplResp, err := app.Test(httptest.NewRequest("GET", "/api/symbols/search?market=us&q=AAPL&product_type=all", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	var aaplDoc map[string]any
	_ = json.NewDecoder(aaplResp.Body).Decode(&aaplDoc)
	aaplResp.Body.Close()
	aaplItems := asArray(aaplDoc["items"])
	if len(aaplItems) != 1 || asString(asMap(aaplItems[0])["korean_name"]) != "애플" || asString(asMap(aaplItems[0])["product_type"]) != "stock" {
		t.Fatalf("AAPL LS priority/dedup=%#v", aaplDoc)
	}
}

func TestSymbolsSearchUSPreservesRetryWhenPrimaryLSMasterStillLoading(t *testing.T) {
	// Neither LS disk cache nor us/symbols.json exists -> primary LS master is still loading.
	// partial_reason must NOT be set to catalog_uncollected so searchWithPartialRetry still retries.
	root := t.TempDir()
	app := fiber.New()
	RegisterSymbols(app.Group("/api/symbols"), &Deps{DataRoot: root})

	resp, err := app.Test(httptest.NewRequest("GET", "/api/symbols/search?market=us&q=구글&product_type=all", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&doc)
	resp.Body.Close()

	if doc["partial"] != true {
		t.Fatalf("expected partial=true while LS master loading, got=%#v", doc)
	}
	if _, hasReason := doc["partial_reason"]; hasReason {
		t.Fatalf("partial_reason must be omitted while primary LS master is loading: %#v", doc)
	}
}
