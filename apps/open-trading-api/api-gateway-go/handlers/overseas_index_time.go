package handlers

// SPLIT-P3D: overseas indices use bounded LS queries through core-engine.

import (
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
)

const (
	overseasIndexSeriesCacheTTL      = 60 * time.Second
	overseasIndexSeriesCacheStaleTTL = 12 * time.Hour
	overseasQuoteDetailCacheTTL      = 15 * time.Minute
	overseasQuoteDetailStaleTTL      = 24 * time.Hour
)

func RegisterOverseasQuoteCustom(g fiber.Router, d *Deps) {
	// generated KIS index routes stay available to the explicit API explorer.
	// Automatic UI consumers use the LS route.
	g.Get("/index-series/:code", marketOverseasIndexSeries(d))
	g.Get("/index-quote/:code", marketOverseasIndexQuote(d))
	// generated KIS /price-detail과 별도인 LS-only normalized hero 경로.
	g.Get("/ls-detail/:symbol", marketOverseasQuoteDetailLS(d))
	g.Get("/orderbook/:symbol", marketOverseasOrderbookLS(d))
	g.Get("/community-media", marketCommunityMedia())
}

func marketOverseasQuoteDetailLS(d *Deps) fiber.Handler {
	return func(c *fiber.Ctx) error {
		symbol := strings.ToUpper(strings.TrimSpace(c.Params("symbol")))
		if symbol == "" || len(symbol) > 16 {
			return errJSON(c, fiber.StatusBadRequest, "overseas symbol required")
		}
		// The exchange is never defaulted: an unknown venue would quote the wrong market.
		exchange := strings.ToUpper(strings.TrimSpace(c.Query("exchange")))
		if exchange == "" {
			return errJSON(c, fiber.StatusBadRequest, "exchange required")
		}
		cacheKey := marketCacheKey("overseas-quote-detail-ls", symbol, exchange)
		if entry, ok := loadFreshMarketCache(cacheKey); ok {
			return c.JSON(cloneMarketPayload(entry.payload))
		}
		path := "/api/ls/overseas-quote/" + url.PathEscape(symbol) +
			"?exchange=" + url.QueryEscape(exchange)
		payload, err := fetchCoreLSPayload(d, c, path)
		if err != nil {
			if entry, ok := loadStaleMarketCache(cacheKey); ok {
				stale := cloneMarketPayload(entry.payload)
				stale["stale"] = true
				stale["stale_reason"] = err.Error()
				return c.JSON(stale)
			}
			return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{
				"source": "ls-g3101", "tr": "g3101", "symbol": symbol,
				"unavailable": true, "unavailable_reason": err.Error(),
			})
		}
		result := fiber.Map(payload)
		storeMarketCache(
			cacheKey,
			"LS-g3101",
			result,
			overseasQuoteDetailCacheTTL,
			overseasQuoteDetailStaleTTL,
		)
		return c.JSON(cloneMarketPayload(result))
	}
}

func marketOverseasOrderbookLS(d *Deps) fiber.Handler {
	return func(c *fiber.Ctx) error {
		symbol := strings.ToUpper(strings.TrimSpace(c.Params("symbol")))
		if symbol == "" || len(symbol) > 20 {
			return errJSON(c, fiber.StatusBadRequest, "overseas symbol required")
		}
		if d.MarketData == nil {
			return errJSON(c, fiber.StatusServiceUnavailable, "LS market-data bus is unavailable")
		}
		quotes, quoteErr := d.MarketData.BatchLast(c.Context(), []string{symbol})
		books, bookErr := d.MarketData.BatchOrderbook(c.Context(), []string{symbol})
		quote := quotes[symbol]
		book := books[symbol]
		now := time.Now()
		if quoteErr != nil || bookErr != nil || !quote.FromTradingDay(now) || !book.FromTradingDay(now) {
			return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{
				"status": "error", "source": "ls-gsc-gsh", "unavailable": true,
				"message": "same-trading-day LS GSC/GSH snapshot is unavailable",
			})
		}
		return c.JSON(fiber.Map{
			"status": "success",
			"data": fiber.Map{
				"stock_code": symbol, "stock_name": symbol, "source": "ls-gsc-gsh",
				"current_price": quote.Price, "open_price": quote.Open,
				"high_price": quote.High, "low_price": quote.Low,
				"ask_prices": book.AskPrices, "ask_volumes": book.AskVolumes,
				"bid_prices": book.BidPrices, "bid_volumes": book.BidVolumes,
				"total_ask_volume": book.TotalAskVolume, "total_bid_volume": book.TotalBidVolume,
				"trade_date": quote.Date, "trade_time": quote.TradeTime,
				"session": quote.Session, "session_code": quote.SessionCode,
				"tz": quote.TZ, "recv_ts": quote.RecvTs,
				"quote_model": "ls_realtime_gsc_gsh_10_level",
			},
		})
	}
}

func marketOverseasIndexSeries(d *Deps) fiber.Handler {
	return func(c *fiber.Ctx) error {
		code := strings.Clone(strings.ToUpper(strings.TrimPrefix(strings.TrimSpace(c.Params("code")), ".")))
		switch code {
		case "SPX", "COMP", "IXIC", "DJI", "SOXX":
		default:
			return errJSON(c, fiber.StatusBadRequest, "unsupported LS index code")
		}
		timeframe := strings.Clone(strings.ToLower(strings.TrimSpace(c.Query("timeframe", "1m"))))
		switch timeframe {
		case "1m", "3m", "5m", "10m", "15m", "30m", "60m", "1d", "1w", "1mo", "1y":
		default:
			return errJSON(c, fiber.StatusBadRequest, "unsupported LS index timeframe")
		}
		count, err := strconv.Atoi(strings.TrimSpace(c.Query("count", "500")))
		if err != nil {
			return errJSON(c, fiber.StatusBadRequest, "count must be an integer")
		}
		count = clampInt(count, 2, 500)
		// Explicit older windows and U35 annual consumption use the existing
		// core history API. The ordinary bounded t3518 path remains unchanged.
		if timeframe == "1y" || c.Query("from") != "" || c.Query("to") != "" {
			return overseasIndexHistory(c, d, code, timeframe, count)
		}
		cacheKey := marketCacheKey("overseas-index-ls", code, timeframe, strconv.Itoa(count))
		if entry, ok := loadFreshMarketCache(cacheKey); ok {
			return c.JSON(cloneMarketPayload(entry.payload))
		}
		path := "/api/ls/overseas-index-series/" + url.PathEscape(code) +
			"?timeframe=" + url.QueryEscape(timeframe) + "&count=" + strconv.Itoa(count)
		payload, err := fetchCoreLSPayload(d, c, path)
		if err != nil || len(asArray(payload["candles"])) == 0 {
			diagnostic := "empty_series"
			if err != nil {
				diagnostic = err.Error()
			}
			status := "query_failed"
			if strings.Contains(diagnostic, "t3518 no_data:") {
				status = "no_data"
			}
			result := fiber.Map{
				"source": "ls-t3518", "candles": []any{}, "unavailable": true,
				"unavailable_reason": "LS index series is unavailable",
				"diagnostic":         diagnostic, "series_status": status,
			}
			// Display clients receive the last observation, while automatic readers
			// still see unavailable + an empty candles input.
			if kept, ok := withLastIndexObservation(cacheKey, result); ok {
				return c.JSON(kept)
			}
			// A provider "no data" answer (e.g. no intraday bars for SPX/DJI) is an
			// expected empty series, not a service outage: 200 keeps the browser
			// console clean while unavailable + empty candles still tell readers.
			if status == "no_data" {
				return c.JSON(result)
			}
			return c.Status(fiber.StatusServiceUnavailable).JSON(result)
		}
		result := fiber.Map{
			"source": "ls-t3518", "code": code, "timeframe": timeframe,
			"candles": payload["candles"], "count": len(asArray(payload["candles"])),
			"pages": payload["pages"], "truncated": payload["truncated"],
		}
		candles := asArray(payload["candles"])
		latest := indexCandleFromMap(asMap(candles[len(candles)-1]))
		evidenceAt := ""
		if received := asMap(payload["latest_received"]); received != nil && int64(parseFloat64Loose(received["ts"])) == latest.Ts {
			evidenceAt = normalizeObservedAt(asString(received["at"]))
		}
		recordIndexObservation(cacheKey, result, latest, evidenceAt, overseasIndexSeriesCacheTTL)
		return c.JSON(cloneMarketPayload(result))
	}
}

// Every overseas index route keeps its last observation in one place: a refresh
// that fails (503, rate limit, empty answer) never empties the chart. The snapshot
// holds the bars to show and ONE confirmation time, whose subject is the newest
// shown bar: it is the time the provider response carrying that bar's current value
// was received (the core states it in latest_received). Re-receiving only earlier
// bars corrects them in the snapshot but does not renew the newest bar's time; a
// newest bar whose label or values changed without receipt evidence has no known
// time; and a replay never creates a snapshot of its own. Nothing is made up.
// The entry outlives the cache stale limit because it is display-only.
type indexCandle struct {
	Ts                             int64
	Open, High, Low, Close, Volume float64
}

func indexCandleFromMap(m fiber.Map) indexCandle {
	return indexCandle{Ts: int64(parseFloat64Loose(m["ts"])), Open: parseFloat64Loose(m["open"]), High: parseFloat64Loose(m["high"]),
		Low: parseFloat64Loose(m["low"]), Close: parseFloat64Loose(m["close"]), Volume: parseFloat64Loose(m["volume"])}
}

// normalizeObservedAt renders a core-supplied receipt time as UTC RFC3339 seconds.
func normalizeObservedAt(raw string) string {
	at, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return ""
	}
	return at.UTC().Format(time.RFC3339)
}

// recordIndexObservation replaces the snapshot of key under the cache lock, so a
// late response of an older call cannot roll back newer confirmation evidence.
func recordIndexObservation(key string, kept fiber.Map, latest indexCandle, evidenceAt string, freshTTL time.Duration) {
	marketDataCache.mu.Lock()
	defer marketDataCache.mu.Unlock()
	previous, had := marketDataCache.items[key]
	previousAt, previousLatest := "", indexCandle{}
	if had {
		previousAt = asString(previous.payload["observed_at"])
		if value, ok := previous.payload["latest"].(indexCandle); ok {
			previousLatest = value
		}
	}
	observedAt := evidenceAt
	if observedAt == "" && had && previousLatest == latest {
		observedAt = previousAt
	}
	if had && previousLatest == latest && previousAt > observedAt {
		observedAt = previousAt
	}
	if observedAt == "" && !had && freshTTL <= 0 {
		return // a replay without evidence does not start a snapshot
	}
	if observedAt != "" {
		kept["observed_at"] = observedAt
	}
	kept["latest"] = latest
	now := time.Now()
	marketDataCache.items[key] = marketCacheEntry{trID: "LS-index", payload: cloneMarketPayload(kept),
		expiresAt: now.Add(freshTTL), staleUntil: now.Add(overseasIndexSeriesCacheStaleTTL)}
}

func indexObservedAt(key string) string {
	if entry, ok := loadLastObservedMarketCache(key); ok {
		return asString(entry.payload["observed_at"])
	}
	return ""
}

func withLastIndexObservation(key string, failure fiber.Map) (fiber.Map, bool) {
	entry, ok := loadLastObservedMarketCache(key)
	if !ok || len(asArray(entry.payload["candles"])) == 0 {
		return failure, false
	}
	observedAt := asString(entry.payload["observed_at"])
	failure["display_bars"] = entry.payload["candles"]
	if forming := entry.payload["forming_bars"]; forming != nil {
		failure["forming_bars"] = forming
	}
	if partial := entry.payload["partial_periods"]; partial != nil {
		failure["partial_periods"] = partial
	}
	failure["stale"] = true
	if observedAt == "" {
		failure["stale_reason"] = "조회 실패 · 마지막 확인 시각 미상"
	} else {
		failure["observed_at"] = observedAt
		failure["stale_reason"] = "조회 실패 · 마지막 확인 " + observedAt
	}
	return failure, true
}

func overseasIndexHistory(c *fiber.Ctx, d *Deps, code, timeframe string, count int) error {
	symbol := map[string]string{"SPX": "SPI@SPX", "COMP": "NAS@IXIC", "IXIC": "NAS@IXIC", "DJI": "DJI@DJI", "SOXX": "USI@SOXX"}[code]
	now := time.Now()
	from, to := c.Query("from"), c.Query("to")
	period := map[string]string{"1d": "D", "1w": "W", "1mo": "M", "1y": "Y"}[timeframe]
	if period == "" {
		period = timeframe
	}
	if timeframe == "1y" && from == "" && to == "" {
		zone, err := time.LoadLocation("America/New_York")
		if err != nil {
			return errJSON(c, fiber.StatusServiceUnavailable, "index timezone unavailable")
		}
		year := now.In(zone).Year()
		from, to = strconv.Itoa(year-19)+"0101", strconv.Itoa(year)+"1231"
	}
	if !validYYYYMMDD(from) || !validYYYYMMDD(to) || from > to {
		return errJSON(c, fiber.StatusBadRequest, "from/to must be YYYYMMDD")
	}
	cached, note := fetchIndexChartCache(d, symbol, period, from, to, now)
	observationKey := marketCacheKey("overseas-index-history", code, timeframe, from, to, strconv.Itoa(count))
	if note != "" || (len(cached.Bars) == 0 && len(cached.DisplayBars) == 0) {
		failure := fiber.Map{
			"source": "history-cache:LS", "unavailable": true, "candles": []any{},
			"cache_health": cached.Health, "diagnostic": note, "cache_reason": cached.Reason,
		}
		// A failed request, or a core answer that reports the query itself failed
		// (health query_failed, the real Year failure form), keeps the last observation.
		// A genuine empty answer (gap, no data) is not replayed from gateway memory:
		// missing data is never fabricated.
		if note != "" || cached.Health == "query_failed" {
			if kept, ok := withLastIndexObservation(observationKey, failure); ok {
				return c.JSON(kept)
			}
		}
		return c.Status(fiber.StatusServiceUnavailable).JSON(failure)
	}
	bars := cached.Bars
	displayOnly := len(bars) == 0 && len(cached.DisplayBars) > 0
	if displayOnly {
		bars = cached.DisplayBars
	}
	truncated := len(bars) > count
	if truncated {
		bars = bars[len(bars)-count:]
	}
	candles := make([]any, 0, len(bars))
	forming := []any{}
	for _, bar := range bars {
		candles = append(candles, bar.Candle)
		if bar.State == "Forming" {
			forming = append(forming, bar.Candle)
		}
	}
	result := fiber.Map{
		"source": "history-cache:LS", "code": code, "timeframe": timeframe,
		"from": from, "to": to, "candles": candles, "count": len(candles),
		"truncated": truncated, "cache_health": cached.Health, "cache_verified": cached.Verified,
		"display_only": true, "forming_bars": forming, "cache_reason": cached.Reason, "cache_note": chartCacheDisplayNote(cached.chartCacheResponse),
		"data_as_of": time.Unix(bars[len(bars)-1].Candle.Ts, 0).UTC().Format("20060102"),
	}
	if displayOnly {
		result["candles"] = []any{}
		result["display_bars"] = candles
	}
	// A yearly bar built from fewer months than expected keeps its received values
	// but is labeled a partial value; core marks such a year's continuity slot.
	var partial []string
	if timeframe == "1y" {
		for _, slot := range cached.Continuity {
			if slot.State != "healthy" {
				partial = append(partial, time.Unix(slot.Ts, 0).UTC().Format("2006"))
			}
		}
	}
	// The confirmation time belongs to the newest shown bar and only comes from the
	// core's statement that this bar was delivered in this call (latest_received).
	// A retained (display-only) read replays older values: it records nothing.
	if !displayOnly {
		latest := bars[len(bars)-1].Candle
		evidenceAt := ""
		if received := cached.LatestReceived; received != nil && received.Ts == latest.Ts {
			evidenceAt = normalizeObservedAt(received.At)
		}
		kept := fiber.Map{"candles": candles, "forming_bars": forming}
		if len(partial) > 0 {
			kept["partial_periods"] = partial
		}
		recordIndexObservation(observationKey, kept, indexCandle{Ts: latest.Ts, Open: latest.Open, High: latest.High,
			Low: latest.Low, Close: latest.Close, Volume: latest.Volume}, evidenceAt, -time.Second)
	}
	if displayOnly || !cached.Verified || cached.Health != "healthy" {
		result["stale"] = true
		result["stale_reason"] = chartCacheNote(cached.chartCacheResponse)
	}
	if !displayOnly && cached.Health == "query_failed" {
		// Valid bars shown next to a failed refresh: same structured time as the
		// later 503 replay (unknown time is stated as such, never filled in).
		if at := indexObservedAt(observationKey); at != "" {
			result["observed_at"] = at
			result["stale_reason"] = "조회 실패 · 마지막 확인 " + at
		} else {
			result["stale_reason"] = "조회 실패 · 마지막 확인 시각 미상"
		}
	}
	if len(partial) > 0 {
		result["partial_periods"] = partial
		if result["stale"] != true {
			result["stale"] = true
			result["stale_reason"] = "연봉 " + strings.Join(partial, "·") + " 은(는) 받은 월봉만으로 만든 부분값입니다(일부 월 누락)"
		}
	}
	return c.JSON(result)
}

func marketOverseasIndexQuote(d *Deps) fiber.Handler {
	return func(c *fiber.Ctx) error {
		code := strings.Clone(strings.ToUpper(strings.TrimPrefix(strings.TrimSpace(c.Params("code")), ".")))
		switch code {
		case "SPX", "COMP", "IXIC", "DJI", "SOXX":
		default:
			return errJSON(c, fiber.StatusBadRequest, "unsupported LS index code")
		}
		payload, err := fetchCoreLSPayload(d, c, "/api/ls/overseas-index-quote/"+url.PathEscape(code))
		if err != nil {
			return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{
				"source": "ls-t3521", "unavailable": true, "unavailable_reason": "LS index quote is unavailable",
			})
		}
		return c.JSON(payload)
	}
}
