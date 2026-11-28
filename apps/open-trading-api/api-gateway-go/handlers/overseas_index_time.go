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
		rememberIndexObservation(cacheKey, result, overseasIndexSeriesCacheTTL)
		return c.JSON(cloneMarketPayload(result))
	}
}

// Every overseas index route keeps its last observation in one place: a refresh
// that fails (503, rate limit, empty answer) never empties the chart. The kept bars
// carry their real observation time and the fixed failure notice; nothing is made up.
// The entry outlives the cache stale limit because it is display-only.
func rememberIndexObservation(key string, result fiber.Map, freshTTL time.Duration) {
	result["observed_at"] = time.Now().UTC().Format(time.RFC3339)
	storeMarketCache(key, "LS-index", result, freshTTL, overseasIndexSeriesCacheStaleTTL)
}

func withLastIndexObservation(key string, failure fiber.Map) (fiber.Map, bool) {
	entry, ok := loadLastObservedMarketCache(key)
	if !ok || len(asArray(entry.payload["candles"])) == 0 {
		return failure, false
	}
	observedAt := asString(entry.payload["observed_at"])
	if observedAt == "" {
		observedAt = "시각 미상"
	}
	failure["display_bars"] = entry.payload["candles"]
	if forming := entry.payload["forming_bars"]; forming != nil {
		failure["forming_bars"] = forming
	}
	if partial := entry.payload["partial_periods"]; partial != nil {
		failure["partial_periods"] = partial
	}
	failure["observed_at"] = entry.payload["observed_at"]
	failure["stale"] = true
	failure["stale_reason"] = "조회 실패 · 마지막 확인 " + observedAt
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
	// A new observation means the provider delivered one of the bars kept here in
	// this call. A retained (display-only) read, or stored bars the core serves back
	// after a failed refresh or after a receipt outside the returned window, replay an
	// older value and must not move the observed time. An older core that does not
	// flag bars is judged by health.
	freshObservation, flagged := cached.Health != "query_failed", false
	received := false
	for _, bar := range bars {
		if bar.ProviderReceived != nil {
			flagged = true
			received = received || *bar.ProviderReceived
		}
	}
	if flagged {
		freshObservation = received
	}
	if !displayOnly && freshObservation {
		kept := fiber.Map{"candles": candles, "forming_bars": forming}
		if len(partial) > 0 {
			kept["partial_periods"] = partial
		}
		rememberIndexObservation(observationKey, kept, -time.Second)
	}
	if displayOnly || !cached.Verified || cached.Health != "healthy" {
		result["stale"] = true
		result["stale_reason"] = chartCacheNote(cached.chartCacheResponse)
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
