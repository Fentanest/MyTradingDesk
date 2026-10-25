package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/gofiber/fiber/v2"
)

func TestKISIndexCatalogPreservesOfficialCodes(t *testing.T) {
	categories := []any{map[string]any{"upcode": "0002", "name": "대형주", "root": "001"}}
	if !lsIndexCatalogContains(categories, "0002") || lsIndexCatalogContains(categories, "002") {
		t.Fatal("do not infer LS category aliases")
	}
	if len(lsIndexCatalogForRoot(categories, "001")) != 1 || len(lsIndexCatalogForRoot(categories, "301")) != 0 {
		t.Fatal("keep provider market grouping")
	}
}

func TestMarketIndexCategoryCatalogNeverTurnsRootIntoPriceRow(t *testing.T) {
	var catalogCalls atomic.Int32
	var quoteCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/ls/index-category":
			catalogCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"output2": []any{map[string]any{"bstp_cls_code": "0002", "bstp_nmix_prpr": 3000, "root": "001"}},
				"categories": []any{
					map[string]any{"upcode": "001", "name": "종합"},
					map[string]any{"upcode": "0002", "name": "대형주", "root": "001"},
					map[string]any{"upcode": "0003", "name": "중형주", "root": "001"},
					map[string]any{"upcode": "101", "name": "KOSPI200"},
				},
			})
		default:
			quoteCalls.Add(1)
			http.Error(w, "t1511 must not be called by catalog", http.StatusInternalServerError)
		}
	}))
	defer server.Close()

	cacheKey := marketCacheKey("index-category-catalog-v1c", "001")
	marketDataCache.mu.Lock()
	delete(marketDataCache.items, cacheKey)
	marketDataCache.mu.Unlock()

	app := fiber.New()
	app.Get("/catalog", marketIndexCategoryPrice(&Deps{RustEngine: server.URL}))
	request := httptest.NewRequest(http.MethodGet,
		"/catalog?FID_COND_MRKT_DIV_CODE=U&FID_INPUT_ISCD=0001&FID_COND_SCR_DIV_CODE=20214&FID_MRKT_CLS_CODE=K&FID_BLNG_CLS_CODE=3", nil)
	response, err := app.Test(request, testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var body map[string]any
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK || body["detail_price_status"] != "available" || body["source"] != "kis-FHPUP02140000" {
		t.Fatalf("unexpected catalog response: status=%d body=%#v", response.StatusCode, body)
	}
	if rows := asArray(body["output2"]); len(rows) != 1 || asString(asMap(rows[0])["bstp_cls_code"]) != "0002" {
		t.Fatalf("root must not appear in price output: %#v", rows)
	}
	catalog := asArray(body["catalog"])
	if len(catalog) != 2 || asString(asMap(catalog[0])["upcode"]) != "0002" {
		t.Fatalf("unexpected non-root catalog: %#v", catalog)
	}
	if catalogCalls.Load() != 1 || quoteCalls.Load() != 0 {
		t.Fatalf("catalog calls=%d quote calls=%d", catalogCalls.Load(), quoteCalls.Load())
	}
}

func TestMarketIndexCategoryQuoteFetchesOneSelectedNonRoot(t *testing.T) {
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		switch r.URL.Path {
		case "/api/ls/index-category":
			_ = json.NewEncoder(w).Encode(map[string]any{"categories": []any{
				map[string]any{"upcode": "001", "name": "종합"},
				map[string]any{"upcode": "0002", "name": "대형주", "root": "001"},
			}})
		case "/api/ls/index-quote/0002":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name": "대형주", "root": "001", "index_value": 3200.5, "change": 2.5, "diff_pct": 0.08,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	cacheKey := marketCacheKey("index-category-quote-v1c", "0002")
	marketDataCache.mu.Lock()
	delete(marketDataCache.items, cacheKey)
	marketDataCache.mu.Unlock()

	app := fiber.New()
	app.Get("/quote/:upcode", marketIndexCategoryQuote(&Deps{RustEngine: server.URL}))
	response, err := app.Test(httptest.NewRequest(http.MethodGet, "/quote/0002", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var body map[string]any
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	rows := asArray(body["output2"])
	if response.StatusCode != http.StatusOK || body["source"] != "kis-FHPUP02100000" || len(rows) != 1 || asString(asMap(rows[0])["bstp_cls_code"]) != "0002" {
		t.Fatalf("unexpected selected quote: status=%d body=%#v", response.StatusCode, body)
	}
	if len(paths) != 2 || paths[0] != "/api/ls/index-category" || paths[1] != "/api/ls/index-quote/0002" {
		t.Fatalf("unexpected calls: %#v", paths)
	}

	rootResponse, err := app.Test(httptest.NewRequest(http.MethodGet, "/quote/001", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer rootResponse.Body.Close()
	if rootResponse.StatusCode != http.StatusServiceUnavailable || len(paths) != 2 {
		t.Fatalf("root quote status=%d calls=%#v", rootResponse.StatusCode, paths)
	}
}
