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

func searchSymbolsDoc(t *testing.T, app *fiber.App, query string) map[string]any {
	t.Helper()
	resp, err := app.Test(httptest.NewRequest("GET", "/api/symbols/search?"+query, nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var doc map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

func TestSymbolsSearchKRELWFilterRankingAndExactUncollectedWarning(t *testing.T) {
	root := t.TempDir()
	writeDeskMasters(t, root, []Symbol{
		{Code: "005930", Name: "삼성전자", Market: "KOSPI", ETFGubun: "0", SecurityGroup: "01"},
		{Code: "069500", Name: "KODEX 200", Market: "KOSPI", ETFGubun: "1", SecurityGroup: "08"},
	}, nil)
	app := fiber.New()
	RegisterSymbols(app.Group("/api/symbols"), &Deps{DataRoot: root})

	// Only the ELW master is missing: the warning names exactly it.
	writeStage2KRCatalogs(t, root,
		[]DomesticBondMaster{{Code: "KR2033022D33", Name: "국고채"}},
		[]DomesticFOMaster{{Code: "101W09", Name: "코스피200 F", FOSubtype: "domestic_index_future"}})
	for _, query := range []string{"market=kr&q=삼성&product_type=elw", "market=kr&q=삼성&product_type=all"} {
		doc := searchSymbolsDoc(t, app, query)
		if doc["partial"] != true || doc["partial_reason"] != "catalog_uncollected" || asString(doc["warning"]) != "ELW 마스터 미수집 — 설정에서 마스터 수집 후 검색 가능" {
			t.Fatalf("%s: ELW-only uncollected metadata=%#v", query, doc)
		}
	}
	// An ELW-less filter never warns about ELW.
	if doc := searchSymbolsDoc(t, app, "market=kr&q=삼성&product_type=etf,etn"); doc["partial"] == true {
		t.Fatalf("etf,etn must not warn about uncollected ELW: %#v", doc)
	}

	writeELWCatalog(t, root, []DomesticELWMaster{
		{Code: "57JBHH", StandardCode: "KRA57JBHH000", Name: "샘플증권 삼성전자 콜 ELW 1호", IssuerName: "샘플증권", UnderlyingCodes: []string{"005930"}},
		{Code: "58J297", StandardCode: "KRA58J297000", Name: "샘플증권 바스켓 풋 ELW 2호", IssuerName: "다른증권", IsBasket: true, UnderlyingCodes: []string{"000660", "035420"}},
	})
	all := searchSymbolsDoc(t, app, "market=kr&q=삼성&product_type=all")
	if all["partial"] == true {
		t.Fatalf("all masters collected must not be partial: %#v", all)
	}
	// 삼성전자(stock) ranks above the ELW whose name merely contains it.
	items := asArray(all["items"])
	if len(items) != 2 || asString(asMap(items[0])["product_type"]) != "stock" || asString(asMap(items[1])["product_type"]) != "elw" {
		t.Fatalf("all ranking=%#v", all)
	}
	elw := asMap(items[1])
	if elw["code"] != "57JBHH" || elw["product_label"] != "ELW" || elw["exchange"] != "krx" || elw["exchange_name"] != "KRX" {
		t.Fatalf("ELW row=%#v", elw)
	}
	for query, wantCode := range map[string]string{
		"q=57JBHH":       "57JBHH", // short code
		"q=KRA58J297000": "58J297", // standard code (extra)
		"q=다른증권":         "58J297", // issuer (extra)
		"q=035420":       "58J297", // basket underlying code (extra)
	} {
		doc := searchSymbolsDoc(t, app, "market=kr&product_type=elw&"+query)
		rows := asArray(doc["items"])
		if len(rows) != 1 || asString(asMap(rows[0])["code"]) != wantCode || asString(asMap(rows[0])["product_type"]) != "elw" {
			t.Fatalf("%s=%#v", query, doc)
		}
	}
	// A stock-only filter returns no ELW rows, and a non-KRX exchange excludes ELW.
	if doc := searchSymbolsDoc(t, app, "market=kr&q=ELW&product_type=stock"); len(asArray(doc["items"])) != 0 {
		t.Fatalf("stock filter leaked ELW: %#v", doc)
	}
	if doc := searchSymbolsDoc(t, app, "market=kr&q=57JBHH&product_type=elw&exchange=kospi"); len(asArray(doc["items"])) != 0 {
		t.Fatalf("exchange=kospi must exclude KRX ELW: %#v", doc)
	}
}

func TestSymbolsSearchKRStockMasterLoadingKeepsRetryReasonOverUncollectedCatalogs(t *testing.T) {
	// No KR stock master -> seed list (partial=true) while bonds, FO and ELW are all uncollected too.
	root := t.TempDir()
	app := fiber.New()
	RegisterSymbols(app.Group("/api/symbols"), &Deps{DataRoot: root})

	doc := searchSymbolsDoc(t, app, "market=kr&q=삼성&product_type=all")
	if doc["partial"] != true {
		t.Fatalf("seed master must stay partial: %#v", doc)
	}
	if _, has := doc["partial_reason"]; has {
		t.Fatalf("uncollected bond/FO/ELW must not overwrite the loading state's retry reason: %#v", doc)
	}
}

func TestSymbolsSearchUSUnconfirmedVenueWarningKeepsMissingCatalogNotice(t *testing.T) {
	root := t.TempDir()
	lsCacheRaw, _ := json.Marshal(lsOverseasSymbolCacheFile{
		Source: lsOverseasCacheSource, Natcode: "US", Exgubun: "0", FetchedAt: time.Now().UTC().Format(time.RFC3339),
		Items: []lsOverseasSymbol{
			{KeySymbol: "ZZZZ9", Symbol: "ZZZZ9", Exchange: "", EnglishName: "Unconfirmed Venue Corp", Currency: "USD"},
		},
	})
	if err := os.WriteFile(filepath.Join(root, "ls_overseas_symbols_US_0.json"), lsCacheRaw, 0o640); err != nil {
		t.Fatal(err)
	}
	app := fiber.New()
	RegisterSymbols(app.Group("/api/symbols"), &Deps{DataRoot: root})

	doc := searchSymbolsDoc(t, app, "market=us&q=ZZZZ9&product_type=all")
	want := "거래소 미확인 1건 — 티커로 검색하면 거래소를 확인합니다 · 미국 ETF·ETN 분류 카탈로그 미수집"
	if doc["partial"] != true || asString(doc["warning"]) != want {
		t.Fatalf("unconfirmed venue + missing catalog must keep both notices: %#v", doc)
	}
}

func TestSymbolsSearchUSIgnoresELWProductType(t *testing.T) {
	root := t.TempDir()
	writeELWCatalog(t, root, []DomesticELWMaster{{Code: "57JBHH", Name: "샘플 ELW"}})
	app := fiber.New()
	RegisterSymbols(app.Group("/api/symbols"), &Deps{DataRoot: root})
	doc := searchSymbolsDoc(t, app, "market=us&q=57JBHH&product_type=elw")
	for _, raw := range asArray(doc["items"]) {
		if asString(asMap(raw)["product_type"]) == "elw" {
			t.Fatalf("US search must never return ELW rows: %#v", doc)
		}
	}
}

func writeSymbolsFOMaster(t *testing.T, root string) {
	t.Helper()
	writeOverseasFOMaster(t, root, []OverseasFOMaster{
		{Symbol: "NQZ26", Name: "E-mini NASDAQ-100 Dec26", UnderlyingCode: "NQ", UnderlyingName: "E-mini NASDAQ-100", Exchange: "CME", ExchangeName: "시카고상업거래소", Currency: "USD"},
		{Symbol: "HSIZ26", Name: "Hang Seng Dec26", UnderlyingCode: "HSI", Exchange: "HKEX", ExchangeName: "홍콩거래소", Currency: "HKD"},
	})
}

func searchUSDoc(t *testing.T, app *fiber.App, query string) map[string]any {
	t.Helper()
	resp, err := app.Test(httptest.NewRequest("GET", "/api/symbols/search?"+query, nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var doc map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&doc)
	return doc
}

func TestSymbolsSearchUSOverseasFOChipSkipsEquityProbesAndReportsUncollected(t *testing.T) {
	root := t.TempDir()
	app := fiber.New()
	RegisterSymbols(app.Group("/api/symbols"), &Deps{DataRoot: root})

	doc := searchUSDoc(t, app, "market=us&q=NQ&product_type=overseas_fo")
	if doc["partial"] != true || doc["partial_reason"] != "catalog_uncollected" || asString(doc["warning"]) != "해외선물 마스터 미수집 — 설정에서 미장 마스터 수집 후 검색 가능" || len(asArray(doc["items"])) != 0 {
		t.Fatalf("uncollected doc=%#v", doc)
	}
	writeSymbolsFOMaster(t, root)
	doc = searchUSDoc(t, app, "market=us&q=NQ&product_type=overseas_fo")
	items := asArray(doc["items"])
	if len(items) != 1 || doc["partial"] != nil {
		t.Fatalf("doc=%#v", doc)
	}
	row := asMap(items[0])
	if asString(row["code"]) != "NQZ26" || asString(row["exchange"]) != "CME" || asString(row["product_type"]) != "overseas_fo" || asString(row["product_label"]) != "해외선물" {
		t.Fatalf("row=%#v", row)
	}
	hk := asArray(searchUSDoc(t, app, "market=us&q=%ED%99%8D%EC%BD%A9&product_type=overseas_fo")["items"])
	if len(hk) != 1 || asString(asMap(hk[0])["exchange"]) != "HKEX" {
		t.Fatalf("exchange name search=%#v", hk)
	}
}

func TestSymbolsSearchUSAllMergesFuturesAndFutureOutageNeverBreaksEquities(t *testing.T) {
	root := t.TempDir()
	usDir := filepath.Join(root, "shared", "catalog", "us")
	if err := os.MkdirAll(usDir, 0o750); err != nil {
		t.Fatal(err)
	}
	lsCacheRaw, _ := json.Marshal(lsOverseasSymbolCacheFile{
		Source: lsOverseasCacheSource, Natcode: "US", Exgubun: "0", FetchedAt: time.Now().UTC().Format(time.RFC3339),
		Items: []lsOverseasSymbol{{KeySymbol: "82NQAA", Symbol: "NQAA", Exchange: "NAS", ExchangeName: "NASDAQ", ExchCD: "82", EnglishName: "Nq Corp", Currency: "USD"}},
	})
	if err := os.WriteFile(filepath.Join(root, "ls_overseas_symbols_US_0.json"), lsCacheRaw, 0o640); err != nil {
		t.Fatal(err)
	}
	usRaw, _ := json.Marshal([]usSymbol{{Symbol: "NQAA", Exchange: "NASD", NameEn: "Nq Corp", SecurityType: "2"}})
	if err := os.WriteFile(filepath.Join(usDir, "symbols.json"), usRaw, 0o640); err != nil {
		t.Fatal(err)
	}
	app := fiber.New()
	RegisterSymbols(app.Group("/api/symbols"), &Deps{DataRoot: root})

	// Futures master not collected: equities are unaffected.
	doc := searchUSDoc(t, app, "market=us&q=NQ&product_type=all")
	items := asArray(doc["items"])
	if len(items) != 1 || asString(asMap(items[0])["code"]) != "NQAA" {
		t.Fatalf("equities must be unaffected: %#v", doc)
	}
	writeSymbolsFOMaster(t, root)
	doc = searchUSDoc(t, app, "market=us&q=NQ&product_type=all")
	items = asArray(doc["items"])
	if len(items) != 2 {
		t.Fatalf("merged=%#v", doc)
	}
	types := map[string]string{}
	for _, item := range items {
		types[asString(asMap(item)["code"])] = asString(asMap(item)["product_type"])
	}
	if types["NQAA"] != "stock" || types["NQZ26"] != "overseas_fo" {
		t.Fatalf("types=%#v", types)
	}
	// Without product_type the response never includes futures.
	plain := searchUSDoc(t, app, "market=us&q=NQ")
	for _, item := range asArray(plain["items"]) {
		if asString(asMap(item)["product_type"]) == "overseas_fo" {
			t.Fatalf("futures leaked into untyped search: %#v", plain)
		}
	}
}
