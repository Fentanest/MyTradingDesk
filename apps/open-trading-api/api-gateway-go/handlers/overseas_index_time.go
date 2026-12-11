package handlers

// SPLIT-P3D: overseas indices use bounded LS queries through core-engine.

import (
	"log"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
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
		session := strings.ToLower(strings.TrimSpace(c.Query("session")))
		if session != "" && !validRealtimeUSSession(session) {
			return errJSON(c, fiber.StatusBadRequest, "valid session query required")
		}
		// The legacy hero route is a thin wrapper over the same v2 coordinate
		// router as the desk SSE. It keeps the no-session response shape for
		// context-service, and never falls back to the listing-less legacy key.
		route, routeErr := realtimeRoute(c.UserContext(), d, "us", "us", session, []string{symbol})
		if routeErr != nil {
			return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{
				"status": "error", "source": "ls-gsc-gsh", "unavailable": true,
				"message": "LS GSC/GSH snapshot is unavailable",
			})
		}
		quotes, quoteErr := route.quotes(c.UserContext(), d.MarketData)
		books, bookErr := route.books(c.UserContext(), d.MarketData)
		quote := quotes[symbol]
		book := books[symbol]
		now := lastKnownNow(d)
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
		return overseasIndexBoardFirstScreen(c, d, code, timeframe, count, cacheKey)
	}
}

// overseasIndexBoardFirstScreen serves the board's first screen from the shared
// stored history (core history-cache), on the interactive lane with a 3-page cap.
// Lookback is calendar days from the New York date so holidays and half days
// still yield the requested bar count. The observation key carries no from/to,
// so a date change never hides the previous day's last observation.
func overseasIndexBoardFirstScreen(c *fiber.Ctx, d *Deps, code, timeframe string, count int, cacheKey string) error {
	symbol := map[string]string{"SPX": "SPI@SPX", "COMP": "NAS@IXIC", "IXIC": "NAS@IXIC", "DJI": "DJI@DJI", "SOXX": "USI@SOXX"}[code]
	zone, err := time.LoadLocation("America/New_York")
	if err != nil {
		return errJSON(c, fiber.StatusServiceUnavailable, "index timezone unavailable")
	}
	now := time.Now()
	minute := strings.HasSuffix(timeframe, "m")
	period := map[string]string{"1d": "D", "1w": "W", "1mo": "M"}[timeframe]
	var calDays int
	switch {
	case minute:
		minutes, _ := strconv.Atoi(strings.TrimSuffix(timeframe, "m"))
		perDay := 390 / minutes
		if perDay < 1 {
			perDay = 1
		}
		calDays = ((count+perDay-1)/perDay)*7/5 + 14
		period = timeframe
	case timeframe == "1d":
		calDays = count*7/5 + 21
	case timeframe == "1w":
		calDays = count*7 + 35
	default:
		calDays = count*32 + 65
	}
	nyNow := now.In(zone)
	to := nyNow.Format("20060102")
	from := nyNow.AddDate(0, 0, -calDays).Format("20060102")
	cached, note := fetchIndexChartCacheWithOptions(c.UserContext(), d, symbol, period, from, to, now,
		indexCacheOptions{CallLane: "interactive-market-data", MaxPages: 3})
	bars, displayOnly := selectIndexHistoryBars(cached)
	if note != "" || cached.Health == "query_failed" || len(bars) == 0 {
		status := "no_data"
		if note != "" || cached.Health == "query_failed" ||
			strings.HasPrefix(cached.Reason, "provider_response_invalid") ||
			strings.HasPrefix(cached.Reason, "provider_query_failed") ||
			strings.HasPrefix(cached.Reason, "history_consumer_expired") {
			status = "query_failed"
		}
		failure := fiber.Map{
			"source": "history-cache:LS", "candles": []any{}, "unavailable": true,
			"unavailable_reason": "LS index series is unavailable",
			"diagnostic":         note, "series_status": status,
			"cache_health": cached.Health, "cache_reason": cached.Reason,
		}
		if kept, ok := withLastIndexObservation(cacheKey, failure); ok {
			return c.JSON(kept)
		}
		if status == "no_data" {
			return c.JSON(failure)
		}
		return c.Status(fiber.StatusServiceUnavailable).JSON(failure)
	}
	if len(bars) > count {
		bars = bars[len(bars)-count:]
	}
	candles := make([]any, 0, len(bars))
	var forming any
	formingBars := []any{}
	for _, bar := range bars {
		candles = append(candles, bar.Candle)
		if bar.State == "Forming" {
			formingBars = append(formingBars, bar.Candle)
		}
	}
	if !minute {
		forming = formingBars
	}
	last := time.Unix(bars[len(bars)-1].Candle.Ts, 0).UTC()
	if minute {
		last = last.In(zone)
	}
	result := fiber.Map{
		"source": "history-cache:LS", "code": code, "timeframe": timeframe,
		"candles": candles, "count": len(candles), "pages": cached.ProviderCalls,
		"truncated":    cached.Reason == "history_backfill_in_progress",
		"cache_health": cached.Health, "cache_verified": cached.Verified,
		"display_only": true, "cache_reason": cached.Reason,
		"data_as_of": last.Format("20060102"),
	}
	if forming != nil {
		result["forming_bars"] = forming
	}
	if displayOnly {
		result["candles"] = []any{}
		result["display_bars"] = candles
		result["stale"] = true
		result["stale_reason"] = chartCacheNote(cached.chartCacheResponse)
	}
	latestCandle := bars[len(bars)-1].Candle
	snapshot := indexSnapshot{candles: candles, forming: forming, latest: indexCandle{Ts: latestCandle.Ts,
		Open: latestCandle.Open, High: latestCandle.High, Low: latestCandle.Low, Close: latestCandle.Close, Volume: latestCandle.Volume}}
	// Adoption of the snapshot and publication to the 60 s cache are one decision
	// (lock order marketDataCache.mu -> indexObservations.Mutex): a delayed older
	// response never overwrites a newer cached correction, and a replay of stored
	// bars (no receipt in this call) is shown but never cached.
	marketDataCache.mu.Lock()
	outcome := recordHistoryIndexObservation(cacheKey, historyObservationInput{
		snapshot: snapshot, bars: bars, displayOnly: displayOnly,
		rawLatestReceived: cached.LatestReceived, rawRevision: cached.ObservationRevision,
	})
	if outcome.observedAt != "" {
		result["observed_at"] = outcome.observedAt
	}
	if outcome.wrote && !displayOnly {
		now := time.Now()
		marketDataCache.items[cacheKey] = marketCacheEntry{trID: "LS-index", payload: cloneMarketPayload(result),
			expiresAt: now.Add(overseasIndexSeriesCacheTTL), staleUntil: now.Add(overseasIndexSeriesCacheStaleTTL)}
	}
	marketDataCache.mu.Unlock()
	return c.JSON(cloneMarketPayload(result))
}

// Every overseas index route keeps its last observation in one place: a refresh
// that fails (503, rate limit, empty answer) never empties the chart. A snapshot
// holds the bars to show and ONE confirmation time whose subject is the newest shown
// bar: when the provider response page carrying that bar's current value was received
// (the core states it as latest_received). Rules, decided atomically under one lock:
//   - history route: only responses with explicit per-bar provider_received booleans,
//     at least one kept true row, a valid core-issued observation_revision (core_epoch,
//     serial), and non-contradictory evidence may write to the snapshot. Pure replays
//     (display-only or all kept rows false) and legacy/contradictory responses are
//     strictly read-only on both cold and warm snapshots. A lower epoch starts a
//     new snapshot after a core data root replacement. An older serial in the same
//     epoch can only update the confirmation time of an identical newest bar.
//   - direct t3518 route: every non-empty response is freshly fetched from the provider;
//     snapshot adoption and 60s TTL cache publication share one atomic decision under
//     lock order marketDataCache.mu -> indexObservations.Mutex.
//
// Internal comparison state never appears in a public payload. The entry outlives the
// cache stale limit because it is display-only.
type indexCandle struct {
	Ts                             int64
	Open, High, Low, Close, Volume float64
}

type indexEvidence struct {
	Ts int64
	At time.Time
}

type indexSnapshot struct {
	candles, forming, partial any
	latest                    indexCandle
	observedAt                string
	observedTime              time.Time
	seriesEvidenceTime        time.Time                // direct t3518 route only
	generation                uint64                   // direct t3518 route only
	revision                  chartObservationRevision // history route only (core-issued)
}

var (
	indexObservations = struct {
		sync.Mutex
		items map[string]indexSnapshot
	}{items: map[string]indexSnapshot{}}
	// indexGeneration orders concurrent direct t3518 requests on a timestamp tie.
	// History responses never use indexGeneration: they use core observation_revision.
	indexGeneration atomic.Uint64
)

func indexCandleFromMap(m fiber.Map) indexCandle {
	return indexCandle{Ts: int64(parseFloat64Loose(m["ts"])), Open: parseFloat64Loose(m["open"]), High: parseFloat64Loose(m["high"]),
		Low: parseFloat64Loose(m["low"]), Close: parseFloat64Loose(m["close"]), Volume: parseFloat64Loose(m["volume"])}
}

func parseIndexEvidence(ts int64, at string) *indexEvidence {
	parsed, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		return nil
	}
	return &indexEvidence{Ts: ts, At: parsed.UTC()}
}

func formatObservedAt(at time.Time) string {
	if at.IsZero() {
		return ""
	}
	return at.UTC().Format(time.RFC3339)
}

// applyIndexObservationLocked decides under indexObservations.Mutex whether next
// replaces the stored snapshot for key. Returns:
//   - thisAt: confirmation time belonging to THIS response's newest bar ("" = unknown)
//   - accepted: whether next replaced the snapshot's bar series
//   - recoveredAt: non-empty only when next was rejected as an older bar series, yet
//     proved a newer confirmation time for the identical newest bar kept in the snapshot.
func applyIndexObservationLocked(key string, next indexSnapshot, evidence *indexEvidence, receivedAny bool) (thisAt string, accepted bool, recoveredAt string) {
	previous, had := indexObservations.items[key]
	var latestEvidenceAt time.Time
	if evidence != nil && evidence.Ts == next.latest.Ts {
		latestEvidenceAt = evidence.At
	}
	thisTime := latestEvidenceAt
	if thisTime.IsZero() && had && previous.latest == next.latest {
		thisTime = previous.observedTime
	}
	if !had {
		if latestEvidenceAt.IsZero() && !receivedAny {
			return "", false, "" // a replay does not start a snapshot
		}
		next.observedTime, next.observedAt = latestEvidenceAt, formatObservedAt(latestEvidenceAt)
		next.seriesEvidenceTime = latestEvidenceAt
		indexObservations.items[key] = next
		return next.observedAt, true, ""
	}
	older := false
	if !latestEvidenceAt.IsZero() && !previous.observedTime.IsZero() && latestEvidenceAt.Before(previous.observedTime) {
		older = true
	} else if !latestEvidenceAt.IsZero() && !previous.seriesEvidenceTime.IsZero() {
		if latestEvidenceAt.Equal(previous.seriesEvidenceTime) && next.generation < previous.generation {
			older = true
		}
	} else if next.generation < previous.generation {
		older = true
	}
	if older {
		if !latestEvidenceAt.IsZero() && previous.latest == next.latest && latestEvidenceAt.After(previous.observedTime) {
			previous.observedTime = latestEvidenceAt
			previous.observedAt = formatObservedAt(latestEvidenceAt)
			indexObservations.items[key] = previous
			recoveredAt = previous.observedAt
		}
		return formatObservedAt(thisTime), false, recoveredAt
	}
	if previous.generation > next.generation {
		next.generation = previous.generation
	}
	snapshotTime := thisTime
	if previous.latest == next.latest && previous.observedTime.After(snapshotTime) {
		snapshotTime = previous.observedTime
	}
	next.observedTime, next.observedAt = snapshotTime, formatObservedAt(snapshotTime)
	next.seriesEvidenceTime = latestEvidenceAt
	indexObservations.items[key] = next
	return formatObservedAt(thisTime), true, ""
}

// recordIndexObservation applies one response to the snapshot of key and returns the
// confirmation time that belongs to THIS response's newest bar ("" = unknown).
// receivedAny: the response carried at least one bar the provider delivered in this call.
func recordIndexObservation(key string, next indexSnapshot, evidence *indexEvidence, receivedAny bool) string {
	indexObservations.Lock()
	defer indexObservations.Unlock()
	at, _, _ := applyIndexObservationLocked(key, next, evidence, receivedAny)
	return at
}

// recordIndexObservationAndCache applies one default-path response to both the display
// snapshot and the short-lived TTL cache under one lock order (marketDataCache.mu ->
// indexObservations.Mutex), so the adoption decision and TTL cache update are atomic.
func recordIndexObservationAndCache(key, trID string, next indexSnapshot, evidence *indexEvidence, receivedAny bool, result fiber.Map, ttl, staleTTL time.Duration) string {
	now := time.Now()
	marketDataCache.mu.Lock()
	defer marketDataCache.mu.Unlock()
	indexObservations.Lock()
	defer indexObservations.Unlock()
	at, accepted, recoveredAt := applyIndexObservationLocked(key, next, evidence, receivedAny)
	if at != "" {
		result["observed_at"] = at
	}
	if accepted {
		marketDataCache.items[key] = marketCacheEntry{
			trID:       trID,
			payload:    cloneMarketPayload(result),
			expiresAt:  now.Add(ttl),
			staleUntil: now.Add(staleTTL),
		}
	} else if recoveredAt != "" {
		if entry, ok := marketDataCache.items[key]; ok {
			updated := cloneMarketPayload(entry.payload)
			updated["observed_at"] = recoveredAt
			entry.payload = updated
			marketDataCache.items[key] = entry
		}
	}
	return at
}

type historyObservationKind int

const (
	historyObsPureReplay historyObservationKind = iota
	historyObsLegacyOrInvalid
	historyObsPartialReceipt
	historyObsConfirmedNewest
)

type historyObservationInput struct {
	snapshot          indexSnapshot
	bars              []chartCacheBar
	displayOnly       bool
	rawLatestReceived *struct {
		Ts int64  `json:"ts"`
		At string `json:"at"`
	}
	rawRevision *chartObservationRevision
}

type historyObservationOutcome struct {
	observedAt string
	kind       historyObservationKind
	canWrite   bool
	wrote      bool
	enriched   bool
	revision   chartObservationRevision
}

func cmpObservationRevision(a, b chartObservationRevision) int {
	if a.CoreEpoch != b.CoreEpoch {
		if a.CoreEpoch < b.CoreEpoch {
			return -1
		}
		return 1
	}
	if a.Serial != b.Serial {
		if a.Serial < b.Serial {
			return -1
		}
		return 1
	}
	return 0
}

func classifyHistoryObservation(in historyObservationInput) (kind historyObservationKind, canWrite bool, latestEvidenceAt time.Time, immediateEvidenceAt time.Time, rev chartObservationRevision) {
	if in.displayOnly || len(in.bars) == 0 {
		return historyObsPureReplay, false, time.Time{}, time.Time{}, chartObservationRevision{}
	}
	hasTrue, hasFalse, hasNil := false, false, false
	for _, bar := range in.bars {
		if bar.ProviderReceived == nil {
			hasNil = true
		} else if *bar.ProviderReceived {
			hasTrue = true
		} else {
			hasFalse = true
		}
	}
	latestTs := in.snapshot.latest.Ts
	newestBar := in.bars[len(in.bars)-1]
	newestExplicitTrue := newestBar.ProviderReceived != nil && *newestBar.ProviderReceived

	var parsedEvidence *indexEvidence
	hasRawEvidence := in.rawLatestReceived != nil
	if hasRawEvidence {
		parsedEvidence = parseIndexEvidence(in.rawLatestReceived.Ts, in.rawLatestReceived.At)
	}
	evidenceMatchesLatest := parsedEvidence != nil && parsedEvidence.Ts == latestTs

	validRev := in.rawRevision != nil && in.rawRevision.CoreEpoch > 0 && in.rawRevision.Serial > 0
	if validRev {
		rev = *in.rawRevision
	}

	// Legacy core (all bars omit provider_received): strictly read-only on cold and warm.
	// A transitional core that provides a valid latest_received without booleans/revision
	// may still display that time on its immediate response without writing to the snapshot.
	if hasNil && !hasTrue && !hasFalse {
		if evidenceMatchesLatest {
			immediateEvidenceAt = parsedEvidence.At
		}
		return historyObsLegacyOrInvalid, false, time.Time{}, immediateEvidenceAt, chartObservationRevision{}
	}

	// Mixed nil and explicit boolean contradicts the new-core contract: read-only.
	if hasNil {
		return historyObsLegacyOrInvalid, false, time.Time{}, time.Time{}, chartObservationRevision{}
	}

	// All kept bars explicitly false: pure replay (even if revision is present because
	// received bars were cut off by count). Contradictory latest_received is ignored.
	if !hasTrue {
		if hasRawEvidence {
			return historyObsLegacyOrInvalid, false, time.Time{}, time.Time{}, chartObservationRevision{}
		}
		return historyObsPureReplay, false, time.Time{}, time.Time{}, chartObservationRevision{}
	}

	// At least one kept bar is true and every kept bar stated a boolean.
	if hasRawEvidence {
		if !evidenceMatchesLatest || !newestExplicitTrue {
			return historyObsLegacyOrInvalid, false, time.Time{}, time.Time{}, chartObservationRevision{}
		}
		latestEvidenceAt = parsedEvidence.At
		immediateEvidenceAt = parsedEvidence.At
	}

	// Missing or zero core observation_revision cannot write to the ordered history snapshot.
	if !validRev {
		return historyObsLegacyOrInvalid, false, time.Time{}, immediateEvidenceAt, chartObservationRevision{}
	}

	if !latestEvidenceAt.IsZero() {
		return historyObsConfirmedNewest, true, latestEvidenceAt, immediateEvidenceAt, rev
	}
	return historyObsPartialReceipt, true, time.Time{}, time.Time{}, rev
}

// recordHistoryIndexObservation classifies a history response and atomically decides,
// under indexObservations.Mutex, whether it reads or updates the snapshot for key.
func recordHistoryIndexObservation(key string, in historyObservationInput) historyObservationOutcome {
	kind, canWrite, latestEvidenceAt, immediateEvidenceAt, rev := classifyHistoryObservation(in)

	indexObservations.Lock()
	defer indexObservations.Unlock()
	previous, had := indexObservations.items[key]

	// Read-only responses finish before any revision comparison and never mutate state.
	if !canWrite {
		thisTime := immediateEvidenceAt
		if thisTime.IsZero() && had && previous.latest == in.snapshot.latest {
			thisTime = previous.observedTime
		}
		return historyObservationOutcome{
			observedAt: formatObservedAt(thisTime),
			kind:       kind,
			canWrite:   false,
			revision:   previous.revision,
		}
	}

	if had && rev.CoreEpoch < previous.revision.CoreEpoch {
		log.Printf("overseas index observation core epoch reset: key=%s prev=(%d,%d) next=(%d,%d); discarding stale snapshot",
			key, previous.revision.CoreEpoch, previous.revision.Serial, rev.CoreEpoch, rev.Serial)
		had = false
	}
	if !had {
		next := in.snapshot
		next.revision = rev
		next.observedTime = latestEvidenceAt
		next.observedAt = formatObservedAt(latestEvidenceAt)
		indexObservations.items[key] = next
		return historyObservationOutcome{
			observedAt: next.observedAt,
			kind:       kind,
			canWrite:   true,
			wrote:      true,
			revision:   next.revision,
		}
	}

	cmp := cmpObservationRevision(rev, previous.revision)
	if cmp > 0 {
		next := in.snapshot
		next.revision = rev
		thisTime := latestEvidenceAt
		if thisTime.IsZero() && previous.latest == next.latest {
			thisTime = previous.observedTime
		}
		snapshotTime := thisTime
		if rev.CoreEpoch == previous.revision.CoreEpoch &&
			previous.latest == next.latest &&
			previous.observedTime.After(snapshotTime) {
			snapshotTime = previous.observedTime
		}
		next.observedTime = snapshotTime
		next.observedAt = formatObservedAt(snapshotTime)
		indexObservations.items[key] = next
		return historyObservationOutcome{
			observedAt: formatObservedAt(thisTime),
			kind:       kind,
			canWrite:   true,
			wrote:      true,
			revision:   next.revision,
		}
	}

	if cmp == 0 && (previous.latest != in.snapshot.latest || !reflect.DeepEqual(previous.candles, in.snapshot.candles)) {
		log.Printf("WARNING overseas index observation contract error: duplicate revision (%d,%d) with differing bars for key=%s; keeping existing snapshot",
			rev.CoreEpoch, rev.Serial, key)
	}

	// Equal or older revisions never overwrite bars or revision. An older writer
	// in the same epoch may enrich the confirmation time of the identical newest bar.
	enriched := false
	if cmp < 0 &&
		!latestEvidenceAt.IsZero() &&
		rev.CoreEpoch == previous.revision.CoreEpoch &&
		previous.latest == in.snapshot.latest &&
		latestEvidenceAt.After(previous.observedTime) {
		previous.observedTime = latestEvidenceAt
		previous.observedAt = formatObservedAt(latestEvidenceAt)
		indexObservations.items[key] = previous
		enriched = true
	}
	thisTime := latestEvidenceAt
	if thisTime.IsZero() && previous.latest == in.snapshot.latest {
		thisTime = previous.observedTime
	}
	return historyObservationOutcome{
		observedAt: formatObservedAt(thisTime),
		kind:       kind,
		canWrite:   true,
		wrote:      false,
		enriched:   enriched,
		revision:   previous.revision,
	}
}

func withLastIndexObservation(key string, failure fiber.Map) (fiber.Map, bool) {
	indexObservations.Lock()
	snapshot, ok := indexObservations.items[key]
	indexObservations.Unlock()
	var candles, forming, partial any
	observedAt := ""
	if ok {
		candles, forming, partial, observedAt = snapshot.candles, snapshot.forming, snapshot.partial, snapshot.observedAt
	} else if entry, cached := loadLastObservedMarketCache(key); cached {
		candles, forming, partial, observedAt = entry.payload["candles"], entry.payload["forming_bars"], entry.payload["partial_periods"], asString(entry.payload["observed_at"])
	}
	if len(asArray(candles)) == 0 {
		return failure, false
	}
	failure["display_bars"] = candles
	if forming != nil {
		failure["forming_bars"] = forming
	}
	if partial != nil {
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
	cached, note := fetchIndexChartCache(c.UserContext(), d, symbol, period, from, to, now)
	bars, displayOnly := selectIndexHistoryBars(cached)
	observationKey := marketCacheKey("overseas-index-history", code, timeframe, from, to, strconv.Itoa(count))
	if note != "" || len(bars) == 0 {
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
	partial := indexHistoryPartialYears(cached.chartCacheResponse, period)
	// The confirmation time belongs to the newest shown bar and only comes from the
	// core's statement that this bar was delivered in this call (latest_received).
	// History snapshots are written only by responses that actually received at least
	// one kept bar and carry a valid core observation_revision; replays and legacy or
	// contradictory responses stay strictly read-only.
	latestCandle := bars[len(bars)-1].Candle
	latest := indexCandle{Ts: latestCandle.Ts, Open: latestCandle.Open, High: latestCandle.High,
		Low: latestCandle.Low, Close: latestCandle.Close, Volume: latestCandle.Volume}
	snapshot := indexSnapshot{candles: candles, forming: forming, latest: latest}
	if len(partial) > 0 {
		snapshot.partial = partial
	}
	outcome := recordHistoryIndexObservation(observationKey, historyObservationInput{
		snapshot:          snapshot,
		bars:              bars,
		displayOnly:       displayOnly,
		rawLatestReceived: cached.LatestReceived,
		rawRevision:       cached.ObservationRevision,
	})
	observedAt := outcome.observedAt
	if observedAt != "" {
		result["observed_at"] = observedAt
	}
	if indexHistoryIsStale(cached.chartCacheResponse, displayOnly, false) {
		result["stale"] = true
		result["stale_reason"] = chartCacheNote(cached.chartCacheResponse)
	}
	if !displayOnly && cached.Health == "query_failed" {
		// Valid bars shown next to a failed refresh: same structured time as the
		// later 503 replay (unknown time is stated as such, never filled in).
		if observedAt != "" {
			result["stale_reason"] = "조회 실패 · 마지막 확인 " + observedAt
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
