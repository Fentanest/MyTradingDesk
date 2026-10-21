package handlers

// SPLIT-P3K: current values remain KIS root quotes; historical chart points
// come from the core-owned §6 cache, using KIS industry-index keys. Unhealthy
// history stays unavailable with its reason; no stored-candle fallback.

import (
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
)

const domesticIndexTimepriceTRID = "FHPUP02110200"

const (
	indexMinuteChartCacheTTL   = 15 * time.Second
	indexMinuteChartCacheStale = 60 * time.Second
)

func marketIndexTimeprice(d *Deps) fiber.Handler {
	return func(c *fiber.Ctx) error {
		params := map[string]string{
			"FID_INPUT_HOUR_1":       strings.TrimSpace(c.Query("FID_INPUT_HOUR_1", c.Query("fid_input_hour_1"))),
			"FID_INPUT_ISCD":         strings.TrimSpace(c.Query("FID_INPUT_ISCD", c.Query("fid_input_iscd"))),
			"FID_COND_MRKT_DIV_CODE": strings.TrimSpace(c.Query("FID_COND_MRKT_DIV_CODE", c.Query("fid_cond_mrkt_div_code"))),
		}
		for key, value := range params {
			if value == "" {
				return errJSON(c, fiber.StatusBadRequest, "missing required query parameter: "+key)
			}
		}

		upcode := lsUpcodeForKISIndexCode(params["FID_INPUT_ISCD"])
		seconds, secondsErr := strconv.Atoi(params["FID_INPUT_HOUR_1"])
		if upcode == "" || secondsErr != nil || seconds <= 0 || seconds%60 != 0 {
			return indexUnavailable(c, "output", "index code or interval is not supported by the history-cache contract", nil)
		}
		ncnt := seconds / 60
		if ncnt != 1 && ncnt != 3 && ncnt != 5 && ncnt != 10 && ncnt != 15 && ncnt != 30 && ncnt != 60 {
			return indexUnavailable(c, "output", "index interval is not supported by the history-cache contract", nil)
		}
		cacheKey := marketCacheKey("index-root-live", upcode, strconv.Itoa(ncnt))
		if entry, ok := loadFreshMarketCache(cacheKey); ok {
			payload := cloneMarketPayload(entry.payload)
			if payload["chart_data_as_of"] != time.Now().In(kstZone).Format("20060102") {
				isolateIndexDisplayBars(payload)
				payload["chart_intraday_verified"] = false
			}
			return c.JSON(payload)
		}

		now := time.Now()
		quote, quoteErr := fetchCoreLSPayload(d, c, "/api/ls/index-quote/"+url.PathEscape(upcode))
		liveRow := indexRootQuoteToKISOutput(quote, upcode, now)
		if quoteErr != nil || liveRow == nil {
			if entry, ok := loadStaleMarketCache(cacheKey); ok {
				stale := cloneMarketPayload(entry.payload)
				isolateIndexDisplayBars(stale)
				stale["chart_freshness"] = "stale"
				stale["freshness"] = "stale"
				stale["chart_intraday_verified"] = false
				stale["stale"] = true
				stale["stale_reason"] = "KIS index representative index quote is unavailable"
				return c.JSON(stale)
			}
			return indexRootQuoteUnavailable(c, "KIS index representative index quote is unavailable")
		}

		result := fiber.Map{
			"rt_cd":        "0",
			"msg_cd":       "LS1511_LIVE",
			"msg1":         "kis-representative-index-live-with-cache-chart",
			"source":       "kis-FHPUP02100000",
			"freshness":    "fresh",
			"quote_as_of":  now.In(kstZone).Format(time.RFC3339),
			"live_quote":   liveRow,
			"chart_source": "history-cache:KIS",
			"output":       []any{},
		}

		boundary, calendarErr := indexMinuteBoundary(c, d, now)
		if calendarErr != nil {
			result["chart_freshness"] = "unavailable"
			result["chart_stale_reason"] = calendarErr.Error()
		} else {
			cache, cacheErr := fetchIndexChartCache(d, params["FID_INPUT_ISCD"], strconv.Itoa(ncnt)+"m", boundary.Date, boundary.Date, now)
			result["chart_cache_health"] = cache.Health
			result["chart_cache_verified"] = cache.Verified
			result["chart_cache_reason"] = cache.Reason
			result["chart_continuity"] = cache.Continuity
			reason := cacheErr
			if reason == "" {
				reason = chartCacheNote(cache.chartCacheResponse)
			}
			if reason == "" && len(cache.Bars) == 0 {
				reason = "시세 캐시 지수 구간이 비어 있습니다"
			}
			bars := cache.Bars
			if reason != "" {
				bars = cache.DisplayBars
				result["chart_freshness"] = "unavailable"
				result["chart_stale_reason"] = reason
			}
			if cacheErr == "" && len(bars) > 0 {
				candles := make([]any, 0, len(bars))
				for _, bar := range bars {
					c := bar.Candle
					candles = append(candles, fiber.Map{"ts": c.Ts, "open": c.Open, "high": c.High, "low": c.Low, "close": c.Close, "volume": c.Volume})
				}
				rows := indexMinuteCandlesToKISOutput(candles)
				chartMeta := addIndexFreshness(fiber.Map{}, rows, boundary)
				if reason == "" {
					result["output"] = rows
				} else {
					result["display_bars"] = rows
				}
				result["chart_data_as_of"] = chartMeta["data_as_of"]
				result["chart_expected_data_as_of"] = chartMeta["expected_data_as_of"]
				result["chart_freshness"] = chartMeta["freshness"]
				if reason != "" {
					result["chart_freshness"] = "stale"
				}
				// Core healthy covers every elapsed calendar slot in this one day.
				// A holiday/previous-day cache is never promoted to today.
				result["chart_intraday_verified"] = reason == "" && boundary.Date == now.In(kstZone).Format("20060102") && chartMeta["data_as_of"] == boundary.Date
				if reason, ok := chartMeta["stale_reason"]; ok {
					result["chart_stale_reason"] = reason
				}
			}
		}
		storeMarketCache(cacheKey, domesticIndexTimepriceTRID, result, indexMinuteChartCacheTTL, indexMinuteChartCacheStale)
		return c.JSON(cloneMarketPayload(result))
	}
}

// The benchmark reader consumes output without inspecting freshness metadata.
// A cached failure/day rollover therefore keeps rows exclusively for display.
func isolateIndexDisplayBars(payload fiber.Map) {
	if rows := asArray(payload["output"]); len(rows) > 0 {
		payload["display_bars"] = rows
	}
	payload["output"] = []any{}
}

// Minute charts may use today's confirmed open day before daily finality.
// The core still owns session windows, settlement and complete-prefix checks.
func indexMinuteBoundary(c *fiber.Ctx, d *Deps, now time.Time) (indexCalendarBoundary, error) {
	if d != nil {
		date := now.In(kstZone).Format("20060102")
		entry, err := NewWTSCalendar(d.DataRoot).MarketLiveEntry("kr", "krx", date)
		if err == nil && entry.State == calendarConfirmedOpen {
			declaration, ok := projectionDomesticDeclaration()
			open, known := declaration.Boundaries[declaration.Projections.EvaluationSessions["J"].OpenBoundary]
			if officialTagged(entry) {
				known = false
				for _, value := range oa(entry.Proof.Official.Entry["windows"]) {
					window := oo(value)
					if window["window_code"] == "regular" {
						var e error
						open, e = boundaryClock(osText(window["start"]))
						known = e == nil && officialAdmitted(entry)
					}
				}
			} else if entry.BoundaryOverrides != nil {
				known = false
				for _, window := range entry.BoundaryOverrides.Windows {
					if window.WindowCode == "regular" {
						var e error
						open, e = boundaryClock(window.Start)
						known = e == nil
					}
				}
			}
			local := now.In(kstZone)
			if ok && known && local.Hour()*3600+local.Minute()*60+local.Second() >= open {
				return indexCalendarBoundary{Date: date, Source: entry.Source, CheckedAt: now}, nil
			}
		}
	}
	return latestConfirmedKRXTradingDay(c.UserContext(), d, now)
}

// indexRootQuoteToKISOutput maps the official KIS root quote to the existing
// KIS-shaped frontend vocabulary. Change is derived from current/previous index
// values instead of guessing a sign from a separate change field.
func indexRootQuoteToKISOutput(payload map[string]any, expectedUpcode string, now time.Time) map[string]any {
	if asString(payload["upcode"]) != expectedUpcode {
		return nil
	}
	price := parseFloat64Loose(payload["index_value"])
	if price <= 0 {
		return nil
	}
	previous := parseFloat64Loose(payload["prev_index"])
	var change any = payload["change"]
	var changePct any = payload["diff_pct"]
	if previous > 0 {
		change = price - previous
		changePct = (price - previous) / previous * 100
	}
	clock := now.In(kstZone)
	return map[string]any{
		"stck_bsop_date":      clock.Format("20060102"),
		"bsop_hour":           clock.Format("150405"),
		"bstp_nmix_prpr":      price,
		"bstp_nmix_oprc":      payload["open"],
		"bstp_nmix_hgpr":      payload["high"],
		"bstp_nmix_lwpr":      payload["low"],
		"bstp_nmix_prdy_vrss": change,
		"bstp_nmix_prdy_ctrt": changePct,
		"acml_vol":            payload["volume"],
		"provider_asof":       nil,
		"asof_basis":          "gateway observation time; provider as-of unknown",
		"unavailable_reason":  payload["unavailable_reason"],
	}
}

func indexRootQuoteUnavailable(c *fiber.Ctx, reason string) error {
	return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{
		"rt_cd": "1", "msg_cd": "LS_UNAVAILABLE", "msg1": reason,
		"source": "kis-FHPUP02100000", "output": []any{}, "live_quote": nil,
		"unavailable": true, "unavailable_reason": reason,
		"freshness": "unavailable", "stale_reason": reason,
	})
}

// indexMinuteCandlesToKISOutput converts the bounded history-cache window into
// FHPUP02110200's output shape. Previous-day bars are used only to derive
// previous-close change; the response itself contains the latest KST date so the
// tile never draws several days with duplicate HH:MM labels.
func indexMinuteCandlesToKISOutput(candles []any) []any {
	type bar struct {
		ts                     int64
		open, high, low, close float64
		volume                 any // nil = unknown
	}
	bars := make([]bar, 0, len(candles))
	for _, item := range candles {
		row := asMap(item)
		if row == nil {
			continue
		}
		// A bar needs a known time and OHLC; an unknown price is not drawn as 0.
		ts, tsOK := parseFloat64Optional(row["ts"]).(float64)
		open, openOK := parseFloat64Optional(row["open"]).(float64)
		high, highOK := parseFloat64Optional(row["high"]).(float64)
		low, lowOK := parseFloat64Optional(row["low"]).(float64)
		closeValue, closeOK := parseFloat64Optional(row["close"]).(float64)
		if !tsOK || !openOK || !highOK || !lowOK || !closeOK || ts <= 0 || closeValue == 0 {
			continue
		}
		bars = append(bars, bar{
			ts: int64(math.Round(ts)), open: open, high: high, low: low,
			close: closeValue, volume: parseFloat64Optional(row["volume"]),
		})
	}
	if len(bars) == 0 {
		return nil
	}
	sort.Slice(bars, func(left, right int) bool { return bars[left].ts < bars[right].ts })
	latestDate := time.Unix(bars[len(bars)-1].ts, 0).In(kstZone).Format("20060102")
	previousClose := 0.0
	for index := len(bars) - 1; index >= 0; index -= 1 {
		if time.Unix(bars[index].ts, 0).In(kstZone).Format("20060102") != latestDate {
			previousClose = bars[index].close
			break
		}
	}
	latestClose := bars[len(bars)-1].close
	// Without a previous-day close the change is unknown, not 0.
	var change, changePct any
	if previousClose != 0 {
		change = latestClose - previousClose
		changePct = (latestClose - previousClose) / previousClose * 100
	}
	rows := make([]any, 0, len(bars))
	var cumulativeVolume any = 0.0
	for _, current := range bars {
		clock := time.Unix(current.ts, 0).In(kstZone)
		if clock.Format("20060102") != latestDate {
			continue
		}
		total, totalOK := cumulativeVolume.(float64)
		volume, volumeOK := current.volume.(float64)
		if totalOK && volumeOK {
			cumulativeVolume = total + volume
		} else {
			cumulativeVolume = nil
		}
		rows = append(rows, map[string]any{
			"stck_bsop_date":      latestDate,
			"bsop_hour":           clock.Format("150405"),
			"bstp_nmix_prpr":      current.close,
			"bstp_nmix_oprc":      current.open,
			"bstp_nmix_hgpr":      current.high,
			"bstp_nmix_lwpr":      current.low,
			"bstp_nmix_prdy_vrss": change,
			"bstp_nmix_prdy_ctrt": changePct,
			"cntg_vol":            current.volume,
			"acml_vol":            cumulativeVolume,
		})
	}
	return rows
}
