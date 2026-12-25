package handlers

// V1c 결론: t8424는 코드·이름 catalog일 뿐 가격 목록이 아니며, t1511은 사용자가
// 고른 업종 한 건의 quote다. 시장 root 001/101/301을 t1511로 조회해 업종 행처럼
// 복제하던 계약은 대표지수와 중복되므로 폐기했다. 업종 가격 목록은 core가 함께
// 돌려주는 KIS FHPUP02140000 행(output2)에서 대표 root 행을 뺀 것만 쓰고,
// 행이 없으면 detail_price_status=unavailable 이다(종전 「미구현」 상태는 없다).
// 2026-09-03 t8424 252행 실측 범위(002..030, 111..122,
// 303..346)를 쓰며 catalog 실제 포함 여부도 함께 확인한다. KIS식 4자리 범위
// (1000..1999/2000..2999)를 재사용하는 안은 LS upcode가 3자리라 기각했다.

import (
	"net/url"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
)

const domesticIndexCategoryPriceTRID = "FHPUP02140000"

const (
	indexCategoryCacheTTL      = 60 * time.Second
	indexCategoryCacheStaleTTL = 12 * time.Hour
)

// marketIndexCategoryPrice exposes the t8424 catalog for one representative
// market group. output2 intentionally stays empty: it is a price-list field and
// must not be populated with representative root quotes.
func marketIndexCategoryPrice(d *Deps) fiber.Handler {
	return func(c *fiber.Ctx) error {
		params := map[string]string{
			"FID_COND_MRKT_DIV_CODE": strings.TrimSpace(c.Query("FID_COND_MRKT_DIV_CODE", c.Query("fid_cond_mrkt_div_code"))),
			"FID_INPUT_ISCD":         strings.TrimSpace(c.Query("FID_INPUT_ISCD", c.Query("fid_input_iscd"))),
			"FID_COND_SCR_DIV_CODE":  strings.TrimSpace(c.Query("FID_COND_SCR_DIV_CODE", c.Query("fid_cond_scr_div_code"))),
			"FID_MRKT_CLS_CODE":      strings.TrimSpace(c.Query("FID_MRKT_CLS_CODE", c.Query("fid_mrkt_cls_code"))),
			"FID_BLNG_CLS_CODE":      strings.TrimSpace(c.Query("FID_BLNG_CLS_CODE", c.Query("fid_blng_cls_code"))),
		}
		for key, value := range params {
			if value == "" {
				return errJSON(c, fiber.StatusBadRequest, "missing required query parameter: "+key)
			}
		}

		requestedCode := params["FID_INPUT_ISCD"]
		root := lsUpcodeForKISIndexCode(requestedCode)
		if root == "" {
			return indexCategoryUnavailable(c, "only catalog-confirmed KOSPI, KOSDAQ, and KOSPI200 roots are supported")
		}

		expectedMarket := map[string]string{"001": "K", "301": "Q", "101": "K2"}[root]
		if params["FID_COND_MRKT_DIV_CODE"] != "U" || params["FID_COND_SCR_DIV_CODE"] != "20214" || params["FID_MRKT_CLS_CODE"] != expectedMarket {
			return errJSON(c, fiber.StatusBadRequest, "category query does not match the official KIS market group")
		}
		cacheKey := marketCacheKey("index-category-catalog-kis", root, params["FID_BLNG_CLS_CODE"])
		if entry, ok := loadFreshMarketCache(cacheKey); ok {
			return c.JSON(cloneMarketPayload(entry.payload))
		}

		payload, err := fetchCoreLSPayload(d, c, "/api/ls/index-category?root="+url.QueryEscape(root)+"&division="+url.QueryEscape(params["FID_BLNG_CLS_CODE"]))
		if err != nil || !lsIndexCatalogContains(asArray(payload["categories"]), root) {
			if entry, ok := loadStaleMarketCache(cacheKey); ok {
				stale := cloneMarketPayload(entry.payload)
				stale["stale"] = true
				stale["stale_reason"] = "KIS category catalog is unavailable or does not contain the requested root"
				return c.JSON(stale)
			}
			return indexCategoryUnavailable(c, "KIS category catalog is unavailable or does not contain the requested root")
		}

		prices := kisCategoryPricesForRoot(asArray(payload["output2"]), root)
		priceStatus := "available"
		priceReason := ""
		if len(prices) == 0 {
			priceStatus = "unavailable"
			priceReason = "KIS returned no category price rows"
		}
		catalog := lsIndexCatalogForRoot(asArray(payload["categories"]), root)
		result := fiber.Map{
			"rt_cd":               "0",
			"msg_cd":              "KIS_CATEGORY",
			"msg1":                "한투 업종 카탈로그 및 시세",
			"source":              "kis-FHPUP02140000",
			"catalog":             catalog,
			"catalog_count":       len(catalog),
			"output2":             prices,
			"detail_price_status": priceStatus,
			"detail_price_reason": priceReason,
		}
		storeMarketCache(cacheKey, domesticIndexCategoryPriceTRID, result, indexCategoryCacheTTL, indexCategoryCacheStaleTTL)
		return c.JSON(cloneMarketPayload(result))
	}
}

// marketIndexCategoryQuote is deliberately separate from the catalog endpoint:
// one explicit non-root upcode produces at most one t1511 quote.
func marketIndexCategoryQuote(d *Deps) fiber.Handler {
	return func(c *fiber.Ctx) error {
		upcode := strings.TrimSpace(c.Params("upcode"))
		root := ""
		if len(upcode) != 4 || upcode == "0001" || upcode == "1001" || upcode == "2001" {
			return indexCategoryQuoteUnavailable(c, "upcode is not a selectable KOSPI, KOSDAQ, or KOSPI200 category")
		}

		cacheKey := marketCacheKey("index-category-quote-v1c", upcode)
		if entry, ok := loadFreshMarketCache(cacheKey); ok {
			return c.JSON(cloneMarketPayload(entry.payload))
		}

		catalog, err := fetchCoreLSPayload(d, c, "/api/ls/index-category")
		if err != nil || !lsIndexCatalogContains(asArray(catalog["categories"]), upcode) {
			return indexCategoryQuoteUnavailable(c, "KIS category catalog does not contain the selected upcode")
		}
		for _, item := range asArray(catalog["categories"]) {
			if row := asMap(item); row != nil && asString(row["upcode"]) == upcode {
				root = asString(row["root"])
				break
			}
		}
		quote, err := fetchCoreLSPayload(d, c, "/api/ls/index-quote/"+url.PathEscape(upcode))
		if err != nil || parseFloat64Loose(quote["index_value"]) == 0 {
			return indexCategoryQuoteUnavailable(c, "KIS index selected category quote is unavailable")
		}

		result := fiber.Map{
			"rt_cd":  "0",
			"msg_cd": "KIS_INDEX_SELECTED",
			"msg1":   "kis-selected-index-category-quote",
			"source": "kis-FHPUP02100000",
			"root":   root,
			"output2": []any{map[string]any{
				"bstp_cls_code":       strings.Clone(upcode),
				"hts_kor_isnm":        asString(quote["name"]),
				"bstp_nmix_prpr":      quote["index_value"],
				"bstp_nmix_prdy_vrss": quote["change"],
				"bstp_nmix_prdy_ctrt": quote["diff_pct"],
				"acml_vol":            quote["volume"],
				"ascn_issu_cnt":       quote["advancing"],
				"down_issu_cnt":       quote["declining"],
				"stnr_issu_cnt":       quote["flat"],
			}},
		}
		storeMarketCache(cacheKey, "FHPUP02100000", result, indexCategoryCacheTTL, indexCategoryCacheStaleTTL)
		return c.JSON(cloneMarketPayload(result))
	}
}

func lsIndexCatalogContains(categories []any, upcode string) bool {
	for _, item := range categories {
		if row := asMap(item); row != nil && asString(row["upcode"]) == upcode {
			return true
		}
	}
	return false
}

func lsIndexCatalogForRoot(categories []any, root string) []any {
	result := make([]any, 0)
	for _, item := range categories {
		row := asMap(item)
		if row == nil {
			continue
		}
		upcode := asString(row["upcode"])
		if asString(row["root"]) != root {
			continue
		}
		result = append(result, map[string]any{
			"upcode": upcode,
			"name":   asString(row["name"]),
		})
	}
	return result
}

func indexCategoryUnavailable(c *fiber.Ctx, reason string) error {
	return writeJSONStatus(c, fiber.StatusServiceUnavailable, fiber.Map{
		"rt_cd":               "1",
		"msg_cd":              "LS_UNAVAILABLE",
		"msg1":                reason,
		"source":              "kis-FHPUP02140000",
		"output2":             []any{},
		"detail_price_status": "unavailable",
		"unavailable":         true,
		"unavailable_reason":  reason,
	})
}

func indexCategoryQuoteUnavailable(c *fiber.Ctx, reason string) error {
	return writeJSONStatus(c, fiber.StatusServiceUnavailable, fiber.Map{
		"rt_cd":              "1",
		"msg_cd":             "LS_UNAVAILABLE",
		"msg1":               reason,
		"source":             "kis-FHPUP02100000",
		"output2":            []any{},
		"unavailable":        true,
		"unavailable_reason": reason,
	})
}

func kisCategoryPricesForRoot(rows []any, root string) []any {
	out := make([]any, 0)
	for _, item := range rows {
		if row := asMap(item); row != nil && asString(row["root"]) == root && asString(row["bstp_cls_code"]) != "0001" && asString(row["bstp_cls_code"]) != "1001" && asString(row["bstp_cls_code"]) != "2001" {
			out = append(out, row)
		}
	}
	return out
}
