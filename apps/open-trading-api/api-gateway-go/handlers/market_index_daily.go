package handlers

// SPLIT-P3K2: official KIS index D/W/M/Y via the core-owned §6 cache.
// Keep KIS output2/date labels. No candle-store read or period synthesis.

import (
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
)

// lsUpcodeForKISIndexCode: KIS 지수코드 → LS 업종코드 (core-engine
// ls_upcode_for_kis_index_code와 동일 매핑). 매핑 없으면 "" → unavailable.
func lsUpcodeForKISIndexCode(code string) string {
	switch strings.TrimSpace(code) {
	case "0001":
		return "001"
	case "1001":
		return "301"
	case "2001":
		return "101"
	}
	return ""
}

// Official sheet: 국내주식업종기간별시세(일_주_월_년), rows 30 and 34: U, D/W/M/Y.
func marketIndexDailyChart(d *Deps) fiber.Handler {
	return func(c *fiber.Ctx) error {
		params := map[string]string{
			"FID_COND_MRKT_DIV_CODE": strings.TrimSpace(c.Query("FID_COND_MRKT_DIV_CODE", c.Query("fid_cond_mrkt_div_code"))),
			"FID_INPUT_ISCD":         strings.TrimSpace(c.Query("FID_INPUT_ISCD", c.Query("fid_input_iscd"))),
			"FID_INPUT_DATE_1":       strings.TrimSpace(c.Query("FID_INPUT_DATE_1", c.Query("fid_input_date_1"))),
			"FID_INPUT_DATE_2":       strings.TrimSpace(c.Query("FID_INPUT_DATE_2", c.Query("fid_input_date_2"))),
			"FID_PERIOD_DIV_CODE":    strings.TrimSpace(c.Query("FID_PERIOD_DIV_CODE", c.Query("fid_period_div_code"))),
		}
		for key, value := range params {
			if value == "" {
				return errJSON(c, fiber.StatusBadRequest, "missing required query parameter: "+key)
			}
		}

		code := params["FID_INPUT_ISCD"]
		period := strings.ToUpper(params["FID_PERIOD_DIV_CODE"])
		upcode := lsUpcodeForKISIndexCode(code)
		periodSupported := period == "D" || period == "W" || period == "M" || period == "Y"
		if upcode == "" || !periodSupported || params["FID_COND_MRKT_DIV_CODE"] != "U" {
			return indexCacheUnavailable(c, "KIS index code, market or period is unsupported; no stored or synthesized replacement", nil)
		}

		from := params["FID_INPUT_DATE_1"]
		to := params["FID_INPUT_DATE_2"]
		boundary, err := latestConfirmedKRXTradingDay(c.UserContext(), d, time.Now())
		if err != nil {
			return indexCacheUnavailable(c, err.Error(), nil)
		}
		boundary.Date = completionDate(to, boundary)
		cached, note := fetchChartCache(d, code, "krx", period, from, to, true, time.Now())
		if note != "" {
			return indexCacheUnavailable(c, note, &boundary)
		}
		// Continuity contains only calendar-closed periods in this requested
		// range. Monday's forming week must not replace Friday's expected label.
		// Preserve cache_health: missing older supply is separate from freshness.
		if period != "D" && len(cached.Continuity) > 0 {
			boundary.Date = time.Unix(cached.Continuity[len(cached.Continuity)-1].Ts, 0).UTC().Format("20060102")
		}
		rows := indexCacheCandlesToKISOutput2(cached.Bars, period, from, boundary.Date)
		if len(rows) == 0 {
			reason := chartCacheNote(cached)
			if reason == "" {
				reason = "KIS index cache has no closed provider bars"
			}
			return indexCacheUnavailable(c, reason, &boundary)
		}
		result := fiber.Map{
			"rt_cd": "0", "msg_cd": "CACHE000", "msg1": "KIS-index-history-cache",
			"source": "history-cache:KIS", "output2": rows,
			"cache_health": cached.Health, "cache_verified": cached.Verified,
			"cache_note":      chartCacheNote(cached),
			"history_partial": indexHistoryPrefixMissing(cached),
		}
		result = addIndexFreshness(result, rows, boundary)
		if !cached.Verified || (cached.Health != "healthy" && cached.Health != "provider_not_provided") {
			result["freshness"] = "stale"
			result["stale"] = true
			result["stale_reason"] = chartCacheNote(cached)
		}
		// W/M/Y dates label the last trading day of a period. Core settlement/coverage,
		// not equality with the latest daily date, determines their freshness.
		if cached.Verified && cached.Health == "healthy" {
			result["freshness"] = "fresh"
			delete(result, "stale")
			delete(result, "stale_reason")
		}
		return c.JSON(cloneMarketPayload(result))
	}
}

// A missing oldest supply prefix does not make the latest week stale. An inner
// gap or missing tail must never take this display-only partial-history path.
func indexHistoryPrefixMissing(cached chartCacheResponse) bool {
	if !cached.Verified || cached.Health != "provider_not_provided" || len(cached.Bars) == 0 || len(cached.Continuity) == 0 {
		return false
	}
	missing := false
	for _, slot := range cached.Continuity {
		if slot.State == "healthy" {
			continue
		}
		if slot.State != "provider_not_provided" || slot.Ts >= cached.Bars[0].Candle.Ts {
			return false
		}
		missing = true
	}
	return missing
}

// Provider D/W/M/Y are already period bars. Only closed rows are exposed here.
func indexCacheCandlesToKISOutput2(bars []chartCacheBar, period, from, to string) []any {
	start, startErr := chartDate(from, time.Time{})
	end, endErr := chartDate(to, time.Time{})
	if startErr != nil || endErr != nil {
		return nil
	}
	firstPeriod, lastPeriod := chartPeriodDate(start, period), chartPeriodDate(end, period)
	output := make([]any, 0, len(bars))
	for i := len(bars) - 1; i >= 0; i-- {
		bar := bars[i]
		day := time.Unix(bar.Candle.Ts, 0).UTC()
		date := day.Format("20060102")
		periodDate := chartPeriodDate(day, period)
		if bar.State != "Closed" || periodDate < firstPeriod || periodDate > lastPeriod {
			continue
		}
		c := bar.Candle
		output = append(output, map[string]any{
			"stck_bsop_date": date, "bstp_nmix_prpr": c.Close,
			"bstp_nmix_oprc": c.Open, "bstp_nmix_hgpr": c.High,
			"bstp_nmix_lwpr": c.Low, "acml_vol": c.Volume,
			// §6 OHLCV does not carry turnover. Leave it unavailable.
			"acml_tr_pbmn": nil,
		})
	}
	return output
}

// Keep cache failure provenance accurate without changing the intraday helper.
func indexCacheUnavailable(c *fiber.Ctx, reason string, boundary *indexCalendarBoundary) error {
	payload := fiber.Map{
		"rt_cd": "1", "msg_cd": "CACHE_UNAVAILABLE", "msg1": reason,
		"source": "history-cache:KIS", "output2": []any{}, "unavailable": true,
		"unavailable_reason": reason, "data_as_of": "", "freshness": "unavailable", "stale_reason": reason,
	}
	if boundary != nil {
		payload["calendar_source"] = boundary.Source
		payload["expected_data_as_of"] = boundary.Date
	}
	return c.Status(fiber.StatusServiceUnavailable).JSON(payload)
}
