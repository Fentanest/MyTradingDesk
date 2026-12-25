package handlers

// include_stale=true is display-only; US selects the latest observation across sessions. The legacy
// Redis response remains untouched when the option is absent or false.

import (
	"context"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	svcket "github.com/fentanest/mytradingdesk/pkg/svckit/et"
	svckst "github.com/fentanest/mytradingdesk/pkg/svckit/kst"
	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
	portfoliomodel "github.com/koreainvestment/open-trading-api/api-gateway-go/portfolio"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/ussession"
)

type lastKnownPriceDTO struct {
	RequestedAxisStart          *string `json:"requested_axis_start_at,omitempty"`
	RequestedAxisIncomplete     bool    `json:"requested_axis_incomplete,omitempty"`
	RequestedAxisEnd            *string `json:"requested_axis_end_at,omitempty"`
	RequestedAxisFallbackBefore *string `json:"requested_axis_fallback_before,omitempty"`
	ReferenceTradingDate        string  `json:"reference_trading_date,omitempty"`
	RequestedAxis               string  `json:"requested_axis,omitempty"`
	RequestedAxisDate           string  `json:"requested_axis_date,omitempty"`
	RequestedAxisOpen           *bool   `json:"requested_axis_open,omitempty"`
	PollIntervalMs              int64   `json:"poll_interval_ms,omitempty"`
	CacheObservedAt             *string `json:"cache_observed_at,omitempty"`
	regularBars                 []chartCacheBar
	dailyAfterFinality          bool     // Display eligibility only; never an order/receipt certificate.
	dailyPreviousChecked        bool     // The daily rows already supplied the prior-close candidate set.
	previousBasisResolved       bool     // A same-axis confirmed prior close was established.
	Kind                        string   `json:"kind"`
	BasisStart                  *string  `json:"basis_start,omitempty"`
	BasisEnd                    *string  `json:"basis_end,omitempty"`
	BasisSession                string   `json:"basis_session,omitempty"`
	Market                      string   `json:"market"`
	Symbol                      string   `json:"symbol"`
	QuoteAxis                   string   `json:"quote_axis"`
	Price                       *float64 `json:"price"`
	Source                      string   `json:"source"`
	PriceDate                   string   `json:"price_date"`
	QuotedAt                    *string  `json:"quoted_at"`
	ObservedAt                  *string  `json:"observed_at"`
	StaleReason                 string   `json:"stale_reason"`
	DurableAt                   *string  `json:"durable_at"`
	DailyCloseReason            string   `json:"daily_close_reason,omitempty"`
	Change                      *float64 `json:"change,omitempty"`
	ChangePct                   *float64 `json:"change_pct,omitempty"`
	PreviousClose               *float64 `json:"previous_close,omitempty"`
	PreviousCloseDate           string   `json:"previous_close_date,omitempty"`
	Strength                    *float64 `json:"strength,omitempty"`
	Open                        *float64 `json:"open,omitempty"`
	High                        *float64 `json:"high,omitempty"`
	Low                         *float64 `json:"low,omitempty"`
	Volume                      *float64 `json:"volume,omitempty"`
	DisplayOnly                 bool     `json:"display_only"`
	QueryFailed                 bool     `json:"query_failed"`
	// Display-only US after-hours companion to a regular daily close. Omitted
	// for KR and while the requested axis is live, so existing bytes stay.
	SecondaryObservation *lastKnownSecondaryObservationDTO `json:"secondary_observation,omitempty"`
}

func marketRedisLastKnownPrices(c *fiber.Ctx, d *Deps) error {
	c.Set(fiber.HeaderCacheControl, "no-store")
	codes := parseRealtimeRequestCodes(c)
	if len(codes) == 0 {
		return errJSON(c, fiber.StatusBadRequest, "codes query required")
	}
	market, axis, ok := lastKnownRequestAxis(c)
	if !ok {
		return errJSON(c, fiber.StatusBadRequest, "include_stale requires one explicit supported market axis")
	}
	storedOnly := c.Query("stored_only") == "true"
	quotes := map[string]marketdata.Quote{}
	route := realtimeRead{market: market, venue: axis, session: lastKnownUSSession(market, axis), busVenue: axis}
	readError := false
	if !storedOnly && d != nil && d.MarketData != nil {
		var err error
		route, err = realtimeRoute(c.Context(), d, market, axis, lastKnownUSSession(market, axis), codes)
		if err == nil {
			quotes, err = route.quotes(c.Context(), d.MarketData)
		}
		readError = err != nil
	}
	stored, storeErr := lastKnownRequestRecords(d, market, codes, lastKnownPriceAxes(market), "trade")
	lookupContext, cancel := context.WithTimeout(c.Context(), 8*time.Second)
	defer cancel()
	lookupContext = context.WithValue(lookupContext, lastKnownClosingReadsKey{}, &lastKnownClosingReads{codes: codes, records: map[int64]map[string]map[string]marketdata.LastKnownRecord{}, errors: map[int64]error{}})
	now := lastKnownNow(d)
	// Existing source cadences are display metadata, never order settings.
	if poll := c.QueryInt("display_poll_ms"); poll > 0 && poll <= int(time.Hour/time.Millisecond) {
		lookupContext = context.WithValue(lookupContext, lastKnownSnapshotPollKey{}, time.Duration(poll)*time.Millisecond)
		lookupContext = context.WithValue(lookupContext, lastKnownPollKey{}, time.Duration(poll)*time.Millisecond)
	}
	if poll := c.QueryInt("chart_poll_ms"); poll > 0 && poll <= int(time.Hour/time.Millisecond) {
		lookupContext = context.WithValue(lookupContext, lastKnownPollKey{}, time.Duration(poll)*time.Millisecond)
	}
	collectRegularClose := false
	if market == "kr" && axis == "krx" && !storedOnly {
		_, collectRegularClose = lastKnownClosedSessionAt(d, market, axis, now)
	}
	out := make([]lastKnownPriceDTO, len(codes))
	// Each reader owns its selection state and result slot. Shared records
	// are read-only; closing finds and projection cache entries have locks.
	var readers sync.WaitGroup
	for i, code := range codes {
		readers.Add(1)
		go func(i int, code string) {
			defer readers.Done()
			out[i] = selectLastKnownPriceFromRecords(lookupContext, d, market, axis, code, quotes[code], now, stored[strings.ToUpper(code)], storeErr, !storedOnly)
		}(i, code)
	}
	readers.Wait()

	redisFailed := readError
	batchFailed := redisFailed || storeErr != nil
	available := false
	states := make(map[string]realtimeState, len(codes))
	for i := range out {
		value := &out[i]
		states[codes[i]] = route.state(d, codes[i], "trade", value.Price != nil, value.Kind == "live_tick", now)
		value.QueryFailed = redisFailed || value.QueryFailed
		readError = readError || value.QueryFailed
		available = available || value.Price != nil
		// A closing-print query failure is reported on its own card even
		// when none of the requested symbols has a price.
		if value.QueryFailed && (!collectRegularClose || value.DailyCloseReason != "regular_close_query_failed") {
			batchFailed = true
		}
	}

	if batchFailed && !available {
		c.Status(fiber.StatusBadGateway)
	}
	result := fiber.Map{"source": "ls-last-known", "market": market, "quote_axis": axis, "quotes": out, "query_failed": readError}
	addRealtimeStates(result, codes, states)
	return c.JSON(result)
}

func lastKnownNow(d *Deps) time.Time {
	if d != nil && d.OrderAuthority != nil {
		return d.OrderAuthority.now()
	}
	return time.Now().UTC()
}

type lastKnownDomesticSessionContract struct {
	Timezone    string         `json:"timezone"`
	Boundaries  map[string]int `json:"boundaries"`
	Projections struct {
		EvaluationSessions map[string]struct {
			OpenBoundary  string `json:"open_boundary"`
			CloseBoundary string `json:"close_boundary"`
		} `json:"evaluation_sessions"`
	} `json:"projections"`
}

// The display close policy uses the shared axis projection. A close retains its
// actual date; calendar state never changes its value into a current order price.
func lastKnownDailyClosePolicy(d *Deps, market, axis string, now time.Time) (eligible bool, requireDate string, ok bool) {
	var reader LiveCalendarReader
	if d != nil && d.OrderAuthority != nil {
		reader = d.OrderAuthority.Calendar
	} else if d != nil {
		reader = d.MarketCalendar
	}
	projectionAxis := axis
	if mapped, exists := map[string]string{"krx": "J", "nxt": "NX", "unified": "UN"}[axis]; exists {
		projectionAxis = mapped
	}
	open, known := projectionAxisStateAt(reader, market, projectionAxis, now)
	return !open, "", known
}

func lastKnownDailyCloseDTO(d *Deps, market, axis, code, exchange, requireDate string, now time.Time) (lastKnownPriceDTO, bool, string) {
	return lastKnownDailyCloseDTOContext(context.Background(), d, market, axis, code, exchange, requireDate, now)
}

func lastKnownDailyCloseDTOContext(ctx context.Context, d *Deps, market, axis, code, exchange, requireDate string, now time.Time) (lastKnownPriceDTO, bool, string) {
	cacheAxis, end, exchange, valid := lastKnownDailySource(d, market, axis, code, exchange, now)
	if !valid {
		return lastKnownPriceDTO{}, false, "history_cache_unavailable"
	}
	var cache *projectionCloseCache
	if d != nil {
		cache = d.projectionCloses
	}
	date, price, bars, _, reason, providerFailed := cache.dailyObserved(ctx, d, portfoliomodel.Holding{Market: market, Symbol: code, Exchange: exchange}, cacheAxis, end, requireDate, false, now, true)
	if reason != "" {
		return lastKnownPriceDTO{}, false, reason
	}
	out, ok, reason := lastKnownDailyCloseFromRows(ctx, d, market, axis, code, end, requireDate, date, price, bars, now)
	if providerFailed {
		// Rows a provider-failure answer carried keep the existing value rules,
		// but the lookup is reported as failed rather than as a normal answer.
		reason = "history_provider_query_failed"
	}
	return out, ok, reason
}

func lastKnownDailyCloseFromRows(ctx context.Context, d *Deps, market, axis, code, end, requireDate, date string, price float64, bars []chartCacheBar, now time.Time) (lastKnownPriceDTO, bool, string) {
	if filtered, value, ok := lastKnownAdmitDailyRows(d, market, axis, end, date, price, bars, now, true); ok {
		date, price = filtered, value
	} else {
		return lastKnownPriceDTO{}, false, "session_daily_close_unavailable"
	}
	if requireDate != "" && date != requireDate {
		return lastKnownPriceDTO{}, false, "required_daily_close_unavailable"
	}
	source, stale := "daily_close", "official_daily_close"
	var quoted, observed *string
	day, _ := time.Parse("2006-01-02", date)
	previousDate, previousKnown := lastKnownPreviousConfirmedDate(d, market, axis, date)
	if !previousKnown {
		previousDate, previousKnown = lastKnownPreviousBusinessDate(date)
	}
	var previousTs int64
	var previous float64
	for _, bar := range bars {
		if bar.Candle.Ts == day.Unix() {
			if bar.CurrentBar || bar.State != "Closed" {
				source, stale = "daily_observation", "last_reported_daily"
				if bar.CurrentBar {
					observed = bar.observedAt
				}
			}
			if bar.QuotedAt != nil {
				if at, err := time.Parse(time.RFC3339Nano, *bar.QuotedAt); err == nil && !at.After(now) {
					quoted = bar.QuotedAt
				}
			}
		}
		if bar.State == "Closed" && bar.Settlement > 0 && bar.Settlement <= now.Unix() && bar.Candle.Ts%86400 == 0 && bar.Candle.Ts < day.Unix() && bar.Candle.Ts > previousTs && finiteQuoteNumber(bar.Candle.Close) && bar.Candle.Close > 0 {
			if previousKnown && time.Unix(bar.Candle.Ts, 0).UTC().Format("2006-01-02") != previousDate {
				continue
			}
			previousTs, previous = bar.Candle.Ts, bar.Candle.Close
		}
	}
	out := lastKnownPriceDTO{Kind: "snapshot", Market: market, Symbol: code, QuoteAxis: axis, Price: &price, Source: source, PriceDate: date, QuotedAt: quoted, CacheObservedAt: observed, StaleReason: stale, DisplayOnly: true, dailyPreviousChecked: true}
	if previous > 0 && (d == nil || d.RetainedHistory == nil) {
		change := price - previous
		rate := change / previous * 100
		out.Change, out.ChangePct, out.PreviousClose = &change, &rate, &previous
		out.PreviousCloseDate = time.Unix(previousTs, 0).UTC().Format("2006-01-02")
	}
	if observed != nil {
		poll, _ := ctx.Value(lastKnownSnapshotPollKey{}).(time.Duration)
		if poll <= 0 {
			poll = lastKnownPollInterval(ctx)
		}
		out.PollIntervalMs = int64(poll / time.Millisecond)
	}
	lastKnownDailySummary(&out, bars)
	if market == "us" || axis == "krx" {
		out.regularBars = bars
	}
	return out, true, ""
}

// A daily lookup that was sent and did not come back (transport/HTTP error or
// the shared deadline), or that the core answered with provider-failure health,
// is a failed query; an empty or unusable healthy answer is not.
func lastKnownDailyLookupFailed(reason string) bool {
	return reason == "history_cache_query_failed" || reason == "history_search_time_budget_exhausted" ||
		reason == "history_provider_query_failed" || reason == "regular_close_query_failed"
}

// The prior regular close once the per-poll daily observation is skipped. Its
// two real sources compete by one rule: the stored canonical regular daily read
// in this poll (adjusted, the same read lastKnownRegularBasis falls back to) and
// the confirmed lookup made once per symbol per trading day (the per-poll
// observation's provider answer, without asking again every poll). Only closed,
// settled, traded rows are candidates. The newer trading date wins; on the same
// date the later-obtained data wins: the store's write time against the lookup
// time; a stored answer without a write time counts from when it was read (a
// cached reuse keeps its original read time). The store is read after the
// lookup, so an equal clock means the store read came later.
// A new trading date has its own confirmed lookup, so yesterday's is not held.
func lastKnownSkippedPriorRegular(ctx context.Context, d *Deps, market, axis, code, referenceDate string, now time.Time) ([]chartCacheBar, string) {
	var confirmed *chartCacheBar
	var obtained time.Time
	reason := "history_cache_unavailable"
	if cacheAxis, end, exchange, valid := lastKnownDailySource(d, market, axis, code, "", now); valid {
		var cache *projectionCloseCache
		if d != nil {
			cache = d.projectionCloses
		}
		var bars []chartCacheBar
		var providerFailed bool
		_, _, bars, obtained, reason, providerFailed = cache.dailyObserved(ctx, d, portfoliomodel.Holding{Market: market, Symbol: code, Exchange: exchange}, cacheAxis, end, "", false, now, false)
		if reason == "" {
			confirmed = lastKnownPriorRegularBar(bars, referenceDate, now)
		}
		if providerFailed {
			reason = "history_provider_query_failed" // rows it carried stay candidates; the lookup still failed
		}
	}
	regular := "regular"
	if market == "kr" {
		regular = "krx"
	}
	var stored *chartCacheBar
	var storedAt time.Time
	if response, acquired, ok := lastKnownTradedSnapshotAcquired(ctx, d, market, regular, code, "D", referenceDate, now, true); ok {
		stored, storedAt = lastKnownPriorRegularBar(response.Bars, referenceDate, now), acquired
		if response.CacheObservedAt != nil {
			if at, err := time.Parse(time.RFC3339Nano, *response.CacheObservedAt); err == nil {
				storedAt = at
			}
		}
	}
	chosen := confirmed
	if stored != nil && (confirmed == nil || stored.Candle.Ts > confirmed.Candle.Ts || stored.Candle.Ts == confirmed.Candle.Ts && !storedAt.Before(obtained)) {
		chosen = stored
	}
	if chosen == nil {
		return nil, reason
	}
	return []chartCacheBar{*chosen}, reason
}

func lastKnownDailySource(d *Deps, market, axis, code, exchange string, now time.Time) (string, string, string, bool) {
	cacheAxis := axis
	end := now.In(kstZone).Format("2006-01-02")
	if market == "kr" {
		cacheAxis = map[string]string{"krx": "J", "nxt": "NX", "unified": "UN"}[axis]
		// Daily-close reads need the most recent confirmed daily row, not the
		// live gate's current/upcoming session. After midnight, on weekends and
		// on holidays that is the previous verified trading day.
		if day, ok := lastConfirmedKRTradingDay(d, now); ok {
			end = day
		}
	} else if market == "us" {
		if _, known := ussession.Parse(axis); !known {
			return "", "", "", false
		}
		cacheAxis = "regular"
		end = ussession.TradingDateAt(now)
		if exchange == "" && d != nil {
			for _, symbol := range sharedCatalogStores(d.DataRoot).us.load() {
				if strings.EqualFold(symbol.Symbol, code) {
					exchange = symbol.Exchange
					break
				}
			}
		}
	} else {
		return "", "", "", false
	}
	return cacheAxis, end, exchange, true
}

func cachedLastKnownDailyCloseDTO(ctx context.Context, d *Deps, cache *projectionCloseCache, market, axis, code, exchange, requireDate string, now time.Time) (lastKnownPriceDTO, bool, string) {
	cacheAxis, end, exchange, valid := lastKnownDailySource(d, market, axis, code, exchange, now)
	if !valid {
		return lastKnownPriceDTO{}, false, "history_cache_unavailable"
	}
	date, price, bars, reason, providerFailed := cache.confirmed(ctx, d, portfoliomodel.Holding{Market: market, Symbol: code, Exchange: exchange}, cacheAxis, end, requireDate, false, now)
	if reason != "" {
		return lastKnownPriceDTO{}, false, reason
	}
	if providerFailed {
		reason = "history_provider_query_failed"
	}
	if filtered, value, ok := lastKnownAdmitDailyRows(d, market, axis, end, date, price, bars, now, false); ok {
		date, price = filtered, value
	} else {
		if providerFailed {
			return lastKnownPriceDTO{}, false, reason
		}
		return lastKnownPriceDTO{}, false, "session_daily_close_unavailable"
	}
	if requireDate != "" && date != requireDate {
		if providerFailed {
			return lastKnownPriceDTO{}, false, reason
		}
		return lastKnownPriceDTO{}, false, "required_daily_close_unavailable"
	}

	var quoted *string
	source, staleReason, dailyReason := "daily_close", "official_daily_close", ""
	if market == "kr" && axis == "krx" {
		regular, at, failure := lastKnownRegularClose(ctx, d, cache, code, date, now)
		if failure == "" {
			price, quoted = *regular, at
		} else {
			// The verified KRX daily close (regular-session price, 2026-10-22)
			// remains a valid display value when the 15:30 minute label is missing.
			source, staleReason, dailyReason = "daily_close_full", "regular_close_unavailable", failure
			for _, bar := range bars {
				if time.Unix(bar.Candle.Ts, 0).UTC().Format("2006-01-02") == date && bar.QuotedAt != nil {
					trade, err := time.Parse(time.RFC3339Nano, *bar.QuotedAt)
					if err == nil && trade.In(kstZone).Format("2006-01-02") == date && !trade.After(now) {
						quoted = bar.QuotedAt
					}
				}
			}
		}
	}
	result := lastKnownPriceDTO{
		Kind: "snapshot", Market: market, Symbol: code, QuoteAxis: axis,
		Price: &price, Source: source, PriceDate: date, QuotedAt: quoted,
		ObservedAt: nil, StaleReason: staleReason, DurableAt: nil,
		DailyCloseReason: dailyReason, DisplayOnly: true,
	}
	// D4: US closed-market display only. Use the same adjusted regular-history
	// response for both closes; never query again or attach a current/daytime
	// tick's change when the previous confirmed close is absent.
	result.dailyPreviousChecked = true
	if market == "us" || market == "kr" {
		day, _ := time.Parse("2006-01-02", date)
		previousDate, previousKnown := lastKnownPreviousConfirmedDate(d, market, axis, date)
		if !previousKnown {
			previousDate, previousKnown = lastKnownPreviousBusinessDate(date)
		}
		var previousTs int64
		var previousClose float64
		for _, bar := range bars {
			if bar.State == "Closed" && bar.Settlement > 0 && bar.Settlement <= now.Unix() && bar.Candle.Ts%86400 == 0 && bar.Candle.Ts < day.Unix() && bar.Candle.Ts > previousTs && bar.Candle.Close > 0 {
				if previousKnown && time.Unix(bar.Candle.Ts, 0).UTC().Format("2006-01-02") != previousDate {
					continue
				}
				previousTs, previousClose = bar.Candle.Ts, bar.Candle.Close
			}
		}
		if previousClose > 0 {
			change := price - previousClose
			rate := change / previousClose * 100
			result.Change, result.ChangePct, result.PreviousClose = &change, &rate, &previousClose
			result.PreviousCloseDate = time.Unix(previousTs, 0).UTC().Format("2006-01-02")
			result.previousBasisResolved = true
		}
	}
	if providerFailed {
		result.QueryFailed = true
		result.DailyCloseReason = reason
		dailyReason = reason
	}
	lastKnownDailySummary(&result, bars)
	return result, true, dailyReason
}

func lastKnownDTOAfter(candidate, current lastKnownPriceDTO) bool {
	if after, handled := lastKnownBarAfter(candidate, current); handled {
		return after
	}
	if candidate.QuotedAt != nil && current.QuotedAt != nil {
		candidateTime, candidateErr := time.Parse(time.RFC3339Nano, *candidate.QuotedAt)
		currentTime, currentErr := time.Parse(time.RFC3339Nano, *current.QuotedAt)
		if candidateErr == nil && currentErr == nil {
			if candidateTime.Equal(currentTime) {
				return candidate.Kind == "live_tick"
			}
			return candidateTime.After(currentTime)
		}
	}
	if candidate.PriceDate != current.PriceDate {
		return candidate.PriceDate > current.PriceDate
	}
	// On the same US trading date, an actual timed trade (including after-hours)
	// wins over a date-only daily close. Do not discard the last observed price.
	if candidate.Market == current.Market && (candidate.QuotedAt == nil) != (current.QuotedAt == nil) {
		return candidate.QuotedAt != nil
	}
	if candidate.Source == "daily_close" || current.Source == "daily_close" {
		return candidate.Source == "daily_close" && current.Source != "daily_close"
	}
	if candidate.QuotedAt != nil && current.QuotedAt == nil {
		return true
	}
	if candidate.QuotedAt == nil && current.QuotedAt != nil {
		return false
	}
	return candidate.Kind == "live_tick" && current.Kind != "live_tick"
}

func lastKnownRequestAxis(c *fiber.Ctx) (string, string, bool) {
	market := strings.ToLower(strings.TrimSpace(c.Query("market")))
	venue := strings.ToLower(strings.TrimSpace(c.Query("venue")))
	session := strings.ToLower(strings.TrimSpace(c.Query("session")))
	switch market {
	case "j", "krx":
		return "kr", "krx", venue == "" && session == ""
	case "nx", "nxt":
		return "kr", "nxt", venue == "" && session == ""
	case "un", "unified":
		return "kr", "unified", venue == "" && session == ""
	case "kr":
		if session != "" {
			return "", "", false
		}
		if venue == "krx" || venue == "nxt" || venue == "unified" {
			return "kr", strings.Clone(venue), true
		}
	case "us":
		if venue != "" {
			return "", "", false
		}
		if session == "daytime" || session == "premarket" || session == "regular" || session == "after" {
			return "us", strings.Clone(session), true
		}
	}
	return "", "", false
}

func lastKnownUSSession(market, axis string) string {
	if market == "us" {
		return axis
	}
	return ""
}

func lastKnownQuoteMatches(q marketdata.Quote, market, axis string) bool {
	actualMarket := "kr"
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(q.Market)), "us") {
		actualMarket = "us"
	}
	actualAxis := strings.ToLower(strings.TrimSpace(q.FeedMode))
	if actualMarket == "us" {
		actualAxis = strings.ToLower(strings.TrimSpace(q.SessionCode))
	}
	return actualMarket == market && actualAxis == axis
}

func lastKnownLiveDTO(q marketdata.Quote, market, axis string) lastKnownPriceDTO {
	price := q.Price
	var observed *string
	if q.RecvTs > 0 {
		value := time.UnixMilli(q.RecvTs).UTC().Format(time.RFC3339Nano)
		observed = &value
	}
	date := formatLastKnownDate(q.Date)
	quoted := quoteTimestamp(q.Date, q.TradeTime, q.TZ, q.KorDate, q.KorTime)
	out := lastKnownPriceDTO{Kind: "live_tick", Market: market, Symbol: q.Code, QuoteAxis: axis, Price: &price, Source: "ls-redis", PriceDate: date, QuotedAt: quoted, ObservedAt: observed, StaleReason: "", DurableAt: nil}
	if finiteQuoteNumber(q.Open) && q.Open > 0 {
		out.Open = &q.Open
	}
	if finiteQuoteNumber(q.High) && q.High > 0 {
		out.High = &q.High
	}
	if finiteQuoteNumber(q.Low) && q.Low > 0 {
		out.Low = &q.Low
	}
	if finiteQuoteNumber(q.AccVolume) && q.AccVolume > 0 {
		out.Volume = &q.AccVolume
	}
	if q.Strength != nil && finiteQuoteNumber(*q.Strength) {
		out.Strength = q.Strength
	}
	change := normalizedLSChange(q)
	if finiteQuoteNumber(change) && finiteQuoteNumber(q.ChangePct) && price-change > 0 {
		previous := price - change
		out.Change, out.ChangePct, out.PreviousClose = &change, &q.ChangePct, &previous
	}
	return out
}

func lastKnownRecordDTO(record marketdata.LastKnownRecord) (lastKnownPriceDTO, bool) {
	price, err := strconv.ParseFloat(strings.TrimSpace(record.Payload["price"]), 64)
	if err != nil || !finiteQuoteNumber(price) || price <= 0 {
		return lastKnownPriceDTO{}, false
	}
	observed := record.ObservedAt
	durable := record.DurableAt
	out := lastKnownPriceDTO{Kind: "snapshot", Market: record.Market, Symbol: record.Symbol, QuoteAxis: record.QuoteAxis, Price: &price, Source: "feed_snapshot", PriceDate: record.PriceDate, QuotedAt: record.QuotedAt, ObservedAt: &observed, StaleReason: "last_known_snapshot", DurableAt: &durable}
	// The recorded session summary is display-only and keeps its own trading date.
	out.Open = lastKnownSummaryNumber(record.Payload["open"], false)
	out.High = lastKnownSummaryNumber(record.Payload["high"], false)
	out.Low = lastKnownSummaryNumber(record.Payload["low"], false)
	out.Volume = lastKnownSummaryNumber(record.Payload["acc_volume"], true)
	q := lastKnownLiveDTO(marketdata.ParseSnapshot(record.Symbol, record.Payload), record.Market, record.QuoteAxis)
	out.Strength = q.Strength
	// Only carry the change belonging to this observation; missing is not zero.
	if _, err := strconv.ParseFloat(record.Payload["change"], 64); err == nil {
		if _, err := strconv.ParseFloat(record.Payload["change_pct"], 64); err == nil {
			out.Change, out.ChangePct, out.PreviousClose = q.Change, q.ChangePct, q.PreviousClose
		}
	}
	return out, true
}

func lastKnownUnavailableDTO(market, symbol, axis, reason string) lastKnownPriceDTO {
	return lastKnownPriceDTO{Kind: "snapshot", Market: market, Symbol: symbol, QuoteAxis: axis, Price: nil, Source: "unavailable", QuotedAt: nil, ObservedAt: nil, StaleReason: reason, DurableAt: nil}
}

func formatLastKnownDate(value string) string {
	value = strings.ReplaceAll(strings.TrimSpace(value), "-", "")
	if date, err := time.Parse("20060102", value); err == nil && date.Format("20060102") == value {
		return date.Format("2006-01-02")
	}
	return ""
}

func quoteTimestamp(date, clock, zone, korDate, korTime string) *string {
	if korDate != "" && korTime != "" {
		date, clock, zone = korDate, korTime, "Asia/Seoul"
	}
	date = strings.ReplaceAll(strings.TrimSpace(date), "-", "")
	clock = strings.ReplaceAll(strings.TrimSpace(clock), ":", "")
	if len(clock) > 6 {
		clock = clock[:6]
	}
	if len(date) != 8 || len(clock) != 6 {
		return nil
	}
	location := quoteTimestampZone(zone)
	if location == nil {
		return nil
	}
	parsed, err := time.ParseInLocation("20060102150405", date+clock, location)
	if err != nil {
		return nil
	}
	value := parsed.UTC().Format(time.RFC3339Nano)
	return &value
}

func quoteTimestampZone(zone string) *time.Location {
	switch strings.TrimSpace(zone) {
	case "Asia/Seoul":
		return svckst.Location()
	case "America/New_York":
		return svcket.Location()
	default:
		location, err := time.LoadLocation(strings.TrimSpace(zone))
		if err != nil {
			return nil
		}
		return location
	}
}

func finiteQuoteNumber(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

// Display DTOs never enter the legacy live quote/orderbook or candle routes.
// The persisted key is the requested symbol AND axis; timestamps survive reload.
type lastKnownOrderbookDTO struct {
	marketdata.Orderbook
	Kind           string  `json:"kind"`
	QuoteAxis      string  `json:"quote_axis"`
	PriceDate      string  `json:"price_date"`
	QuotedAt       *string `json:"quoted_at"`
	ObservedAt     *string `json:"observed_at"`
	DurableAt      *string `json:"durable_at"`
	Source         string  `json:"source"`
	StaleReason    string  `json:"stale_reason"`
	ClosingSession string  `json:"closing_session,omitempty"`
	DisplayOnly    bool    `json:"display_only"`
	QueryFailed    bool    `json:"query_failed"`
}

func lastKnownBookView(book marketdata.Orderbook, market, axis string) (marketdata.Orderbook, bool) {
	if market == "kr" {
		if strings.HasPrefix(book.Market, "us") {
			return marketdata.Orderbook{}, false
		}
		return book.AxisView(axis)
	}
	// US books have no per-venue ladder. Require their explicit session axis.
	return book, strings.HasPrefix(book.Market, "us") && book.Axis == axis
}

func validLastKnownBook(book marketdata.Orderbook) bool {
	if !book.Present || !lsOrderbookHasLevels(book) || len(book.AskPrices) != len(book.AskVolumes) || len(book.BidPrices) != len(book.BidVolumes) {
		return false
	}
	for _, side := range [][]float64{book.AskPrices, book.BidPrices} {
		for _, price := range side {
			if !finiteQuoteNumber(price) || price < 0 {
				return false
			}
		}
	}
	for _, side := range [][]int64{book.AskVolumes, book.BidVolumes} {
		for _, volume := range side {
			if volume < 0 {
				return false
			}
		}
	}
	return true
}

func selectLastKnownBook(d *Deps, market, axis, code string, live marketdata.Orderbook) lastKnownOrderbookDTO {
	records, err := lastKnownRequestRecords(d, market, []string{code}, []string{axis}, "orderbook")
	record, found := records[strings.ToUpper(code)][axis]
	return selectLastKnownBookFromRecord(d, market, axis, code, live, record, found, err)
}

func selectLastKnownBookFromRecord(d *Deps, market, axis, code string, live marketdata.Orderbook, record marketdata.LastKnownRecord, found bool, err error) lastKnownOrderbookDTO {
	out := lastKnownOrderbookDTO{
		Orderbook: marketdata.Orderbook{Code: code, Market: market, Axis: axis},
		Kind:      "snapshot", QuoteAxis: axis, Source: "unavailable",
		StaleReason: "last_known_absent", DisplayOnly: true,
	}
	if view, ok := lastKnownBookView(live, market, axis); ok && live.Code == code && validLastKnownBook(view) {
		observed := time.UnixMilli(view.RecvTs).UTC().Format(time.RFC3339Nano)
		priceDate := formatLastKnownDate(view.Date)
		now := lastKnownNow(d)
		if view.RecvTs > 0 && priceDate != "" {
			if lastKnownStaleUSOrderbookDate(d, market, priceDate, now) {
				out.StaleReason = "last_known_stale_orderbook"
			} else {
				out.Orderbook, out.Source, out.PriceDate = view, "feed_snapshot", priceDate
				out.QuotedAt = quoteTimestamp(view.Date, view.Hotime, view.TZ, "", "")
				out.ObservedAt, out.StaleReason = &observed, "last_observation"
				received := time.UnixMilli(view.RecvTs)
				if view.FromTradingDay(now) && now.Sub(received) <= domesticFeedStatusFreshness && !received.After(now.Add(5*time.Second)) {
					out.Kind, out.Source, out.StaleReason = "live_tick", "ls-redis", ""
				}
			}
		}
	}
	if d == nil || d.LastKnownQuotes == nil {
		return out
	}
	if err != nil {
		out.QueryFailed = true
	}
	if !found {
		return out
	}
	book := marketdata.ParseOrderbook(code, record.Payload)
	if market == "us" && record.Payload["session_code"] == axis {
		book.Axis = axis
	}
	view, ok := lastKnownBookView(book, market, axis)
	if !ok || !validLastKnownBook(view) {
		return out
	}
	if lastKnownStaleUSOrderbook(d, record, lastKnownNow(d)) {
		if !out.Present {
			out.StaleReason = "last_known_stale_orderbook"
			if err != nil {
				out.QueryFailed = true
			}
		}
		return out
	}
	candidate := lastKnownPriceDTO{PriceDate: record.PriceDate, QuotedAt: record.QuotedAt}
	current := lastKnownPriceDTO{PriceDate: out.PriceDate, QuotedAt: out.QuotedAt}
	newer := !out.Present || lastKnownDTOAfter(candidate, current)
	// A missing quote timestamp is not a license to overwrite a timed record.
	if record.QuotedAt == nil && out.QuotedAt == nil && out.ObservedAt != nil {
		candidateTime, _ := time.Parse(time.RFC3339Nano, record.ObservedAt)
		currentTime, _ := time.Parse(time.RFC3339Nano, *out.ObservedAt)
		newer = candidateTime.After(currentTime)
	}
	if newer {
		out.Orderbook, out.Source, out.PriceDate = view, "feed_snapshot", record.PriceDate
		out.Kind = "snapshot"
		out.QuotedAt, out.ObservedAt, out.DurableAt = record.QuotedAt, &record.ObservedAt, &record.DurableAt
		out.StaleReason = "last_known_snapshot"
		if err != nil {
			out.QueryFailed = true
		}
	}
	return out
}

func marketRedisLastKnownOrderbooks(c *fiber.Ctx, d *Deps, closedBooks *closedBookLookups) error {
	c.Set(fiber.HeaderCacheControl, "no-store")
	codes := parseRealtimeRequestCodes(c)
	market, axis, ok := lastKnownRequestAxis(c)
	if len(codes) == 0 || !ok {
		return errJSON(c, fiber.StatusBadRequest, "codes and one explicit supported market axis required")
	}
	books := map[string]marketdata.Orderbook{}
	route := realtimeRead{market: market, venue: axis, session: lastKnownUSSession(market, axis), busVenue: axis}
	failed := false
	if d != nil && d.MarketData != nil {
		var err error
		route, err = realtimeRoute(c.Context(), d, market, axis, lastKnownUSSession(market, axis), codes)
		if err == nil {
			books, err = route.books(c.Context(), d.MarketData)
		}
		failed = err != nil
	}
	stored, storeErr := lastKnownRequestRecords(d, market, codes, []string{axis}, "orderbook")
	now := lastKnownNow(d)
	var closed lastKnownClosedSession
	if market == "kr" && d != nil {
		closed, _ = lastKnownClosedSessionAt(d, market, axis, now)
	}
	redisFailed := failed
	available := false
	out := make([]lastKnownOrderbookDTO, 0, len(codes))
	states := make(map[string]realtimeState, len(codes))
	for _, code := range codes {
		record, found := stored[strings.ToUpper(code)][axis]
		value := selectLastKnownBookFromRecord(d, market, axis, code, books[code], record, found, storeErr)
		if !closed.end.IsZero() {
			value = lastKnownClosedBook(c.Context(), d, closedBooks, axis, code, value, closed, now)
		}
		value.QueryFailed = redisFailed || value.QueryFailed
		failed = failed || value.QueryFailed
		available = available || value.Present
		states[code] = route.state(d, code, "orderbook", value.Present, value.Kind == "live_tick", now)
		out = append(out, value)
	}
	if failed && !available {
		c.Status(fiber.StatusBadGateway)
	}
	result := fiber.Map{"market": market, "quote_axis": axis, "orderbooks": out, "query_failed": failed, "redis_failed": redisFailed}
	addRealtimeStates(result, codes, states)
	return c.JSON(result)
}

func bootstrapDailyCloseAfter(candidate, current lastKnownPriceDTO) bool {
	if (candidate.Source == "daily_close") != (current.Source == "daily_close") {
		if candidate.PriceDate != current.PriceDate {
			return candidate.PriceDate > current.PriceDate
		}
		return candidate.Source == "daily_close"
	}
	return lastKnownDTOAfter(candidate, current)
}

func lastKnownPriceAxes(market string) []string {
	return map[string][]string{"kr": {"krx", "nxt", "unified"}, "us": {"daytime", "premarket", "regular", "after"}}[market]
}

func lastKnownRequestRecords(d *Deps, market string, codes, axes []string, kind string) (map[string]map[string]marketdata.LastKnownRecord, error) {
	if d == nil || d.LastKnownQuotes == nil {
		return nil, nil
	}
	return d.LastKnownQuotes.ReadMany("equity", market, codes, axes, kind)
}

func selectLastKnownPrice(ctx context.Context, d *Deps, market, axis, code string, live marketdata.Quote, now time.Time) lastKnownPriceDTO {
	records, err := lastKnownRequestRecords(d, market, []string{code}, lastKnownPriceAxes(market), "trade")
	return selectLastKnownPriceFromRecords(ctx, d, market, axis, code, live, now, records[strings.ToUpper(code)], err, true)
}

func selectLastKnownPriceFromRecords(ctx context.Context, d *Deps, market, axis, code string, live marketdata.Quote, now time.Time, records map[string]marketdata.LastKnownRecord, storeErr error, withDaily bool) lastKnownPriceDTO {
	// Read source facts first; optional collection cannot decide their validity.
	state, _ := ctx.Value(lastKnownReadStateKey{}).(*lastKnownReadState)
	if state == nil {
		state = &lastKnownReadState{storedOnly: !withDaily}
		ctx = context.WithValue(ctx, lastKnownReadStateKey{}, state)
	}
	closed := lastKnownEvaluationClosed(d, market, axis, now)
	regularClosed := closed && market == "kr" && axis == "krx"
	var regularScope lastKnownClosedSession
	if regularClosed {
		regularScope, _ = lastKnownClosedSessionAt(d, market, axis, now)
	}
	admitPrice := func(q lastKnownPriceDTO) bool {
		if !regularClosed {
			return true
		}
		if regularScope.end.IsZero() {
			// An incomplete calendar can still leave a timed same-axis
			// observation available. It cannot certify a closing print.
			return q.QuoteAxis == axis && q.QuotedAt != nil
		}
		return lastKnownOwnClosedValue(q, market, axis, regularScope)
	}
	dailyAxis := map[string]string{"kr": axis, "us": "regular"}[market]
	var selected *lastKnownPriceDTO
	open, known := lastKnownAxisContinuousState(d, market, axis, now)
	after := func(candidate, current lastKnownPriceDTO) bool {
		if known && !open {
			if prefer, ok := lastKnownConfirmedClosePreference(d, market, axis, candidate, current, now); ok {
				return prefer
			}
		}
		return lastKnownDisplayAfter(candidate, current, axis, now, lastKnownPollInterval(ctx), open && known)
	}
	var retained *lastKnownPriceDTO
	var regularRows []chartCacheBar
	var staleRegularThrough int64
	regularRowsLoaded := false
	if d != nil && d.RetainedHistory != nil {
		// These bounded reads are cache-only, including the first stored_only stage.
		if value, ok := lastKnownTradedMinute(ctx, d, market, axis, code, now); ok {
			retained = &value
		}
		regular := "regular"
		if market == "kr" {
			regular = "krx"
		}
		if response, ok := lastKnownTradedSnapshot(ctx, d, market, regular, code, "D", "", now); ok {
			regularRows = response.Bars
			staleRegularThrough = response.staleDailyThrough
			regularRowsLoaded = len(response.Bars) > 0 // Empty readonly cache cannot erase canonical regular rows.
		}
		if !regularClosed {
			if value, ok := lastKnownTradedDaily(ctx, d, market, axis, code, now); ok && (retained == nil || after(value, *retained)) {
				retained = &value
			}
		}
	}
	dailyCloseReason := ""
	dailyLookedUp := false
	axes := lastKnownPriceAxes(market)
	liveAxis := map[string]string{"kr": live.FeedMode, "us": live.SessionCode}[market]
	liveAxisKnown := false
	for _, known := range axes {
		liveAxisKnown = liveAxisKnown || known == liveAxis
	}
	var liveValue *lastKnownPriceDTO
	if liveAxisKnown && live.Code == code && live.Present && finiteQuoteNumber(live.Price) && live.Price > 0 && formatLastKnownDate(live.Date) != "" && lastKnownQuoteMatches(live, market, liveAxis) {
		value := lastKnownLiveDTO(live, market, liveAxis)
		if !live.FromTradingDay(now) || live.RecvTs <= 0 || now.Sub(time.UnixMilli(live.RecvTs)) > domesticFeedStatusFreshness || time.UnixMilli(live.RecvTs).After(now.Add(5*time.Second)) {
			value.Kind = "snapshot"
			value.Source = "feed_snapshot"
			value.StaleReason = "last_observation"
		}
		if admitPrice(value) {
			liveValue = &value
		}
	}
	// A fresh requested-axis trade does not trigger a per-poll broker query
	// (US g3204 is throttled to one call/s). Stored observations can still
	// compete and the prior close comes from lastKnownSkippedPriorRegular.
	var skippedBars []chartCacheBar
	skipDaily, useSkipped := false, false
	if withDaily && dailyAxis != "" && liveValue != nil && liveValue.Kind == "live_tick" && liveAxis == axis && !closed && open && known && lastKnownDisplayFresh(*liveValue, now, lastKnownPollInterval(ctx)) {
		if _, end, _, valid := lastKnownDailySource(d, market, dailyAxis, code, "", now); valid && liveValue.PriceDate == end {
			skipDaily = true
		}
	}
	if skipDaily {
		// A stored raw prior regular bar decides, as before, when the newest raw
		// row before the reference date is eligible. Raw rows without one (only
		// the forming current day, an unverified or not-yet-final newest prior) do
		// not: the skipped query's regular rows then come from stored vs confirmed.
		referenceDate := lastKnownReferenceTradingDate(*liveValue)
		if (market == "us" || axis == "krx") && (!regularRowsLoaded || lastKnownNewestPriorRegularBar(regularRows, referenceDate, now) == nil) {
			useSkipped = true
			skippedBars, dailyCloseReason = lastKnownSkippedPriorRegular(ctx, d, market, dailyAxis, code, referenceDate, now)
		}
	} else if regularClosed {
		if !regularScope.end.IsZero() && (retained == nil || retained.Source != "daily_close") && d != nil && d.RustEngine != "" {
			value, ok, reason := lastKnownRegularCloseDTO(ctx, d, code, regularScope.end, now, withDaily)
			dailyCloseReason = reason
			if ok {
				selected = &value
			}
		}
	} else if withDaily && dailyAxis != "" && !(closed && d != nil && d.RetainedHistory != nil) {
		dailyLookedUp = true
		value, ok, reason := lastKnownDailyCloseDTOContext(ctx, d, market, dailyAxis, code, "", "", now)
		dailyCloseReason = reason
		if ok {
			selected = &value
		}
	}
	if closed && state.retainedFailed {
		if value, ok := lastKnownCachedClosed(d, market, axis, code, records, now); ok &&
			(selected == nil || after(value, *selected)) {
			selected = &value
		}
	}
	if retained != nil && (selected == nil || after(*retained, *selected)) {
		if selected != nil && selected.QuoteAxis == retained.QuoteAxis && selected.PriceDate == retained.PriceDate {
			retained.Open, retained.High, retained.Low, retained.Volume = selected.Open, selected.High, selected.Low, selected.Volume
		}
		selected = retained
	}

	if liveValue != nil {
		value := *liveValue
		if selected == nil || after(value, *selected) {
			if selected != nil {
				value.regularBars = selected.regularBars
			}
			selected = &value
		}
	}
	storeUnavailable := d == nil || d.LastKnownQuotes == nil
	readFailed := storeErr != nil
	brokerBases := map[string]float64{}
	// Cross-observation bases require the durable payload presence checks.
	// A parsed live Quote uses numeric zero for both absent and flat changes.
	if !storeUnavailable {
		for _, storedAxis := range axes {
			record, found := records[storedAxis]
			if found {
				durable, valid := lastKnownRecordDTO(record)
				if valid && durable.PreviousClose != nil && finiteQuoteNumber(*durable.PreviousClose) && lastKnownReferenceTradingDate(durable) == durable.PriceDate && !(durable.Market == "us" && durable.QuoteAxis == "daytime") {
					brokerBases[durable.PriceDate] = *durable.PreviousClose
				}
				if valid && admitPrice(durable) &&
					(selected == nil || after(durable, *selected)) {
					if selected != nil {
						durable.regularBars = selected.regularBars
					}
					selected = &durable
				}
			}
		}
	}
	if selected == nil {
		reason := "last_known_absent"
		if storeUnavailable {
			reason = "last_known_store_unavailable"
		}
		value := lastKnownUnavailableDTO(market, code, axis, reason)
		selected = &value
	}
	if useSkipped {
		selected.regularBars = skippedBars
	} else if regularRowsLoaded {
		selected.regularBars = regularRows
	}
	if dailyCloseReason == regularClosePending {
		value := lastKnownUnavailableDTO(market, code, axis, regularClosePending)
		selected = &value
	} else {
		value, _ := lastKnownClosedFallback(ctx, d, market, axis, code, *selected, now)
		value.regularBars = selected.regularBars
		selected = &value
	}
	if withDaily && closed && !regularClosed && dailyAxis != "" && d != nil && d.RetainedHistory != nil &&
		(selected.Price == nil || lastKnownClosedSelectedStale(d, market, dailyAxis, *selected, now)) {
		dailyLookedUp = true
		value, ok, reason := lastKnownDailyCloseDTOContext(ctx, d, market, dailyAxis, code, "", "", now)
		if ok && (selected.Price == nil || value.PriceDate >= selected.PriceDate) {
			selected = &value
			if reason != "" {
				dailyCloseReason = reason
			}
		} else if selected.Price == nil && reason != "" {
			dailyCloseReason = reason
		} else if reason != "" && dailyCloseReason == "" && lastKnownDailyLookupFailed(reason) {
			dailyCloseReason = reason
		}
		if !ok && selected.Price == nil && selected.Source == "unavailable" {
			reason := "last_known_absent"
			if storeUnavailable {
				reason = "last_known_store_unavailable"
			}
			value := lastKnownUnavailableDTO(market, code, axis, reason)
			value.QueryFailed = selected.QueryFailed
			selected = &value
		}
	}
	lastKnownRegularBasis(ctx, d, selected, now, staleRegularThrough)
	if withDaily && selected.Price != nil && !selected.previousBasisResolved && !selected.dailyPreviousChecked && !dailyLookedUp && dailyCloseReason == "" && !state.retainedFailed && !state.failed && state.dailyFinalityReason == "" &&
		(selected.Source != "daily_close" || selected.Market == "kr" && selected.QuoteAxis == "krx") && lastKnownPreviousBasisStrict(d, *selected, now) {
		referenceDate := lastKnownReferenceTradingDate(*selected)
		previousDate, previousKnown := lastKnownPreviousConfirmedDate(d, selected.Market, selected.QuoteAxis, referenceDate)
		if !previousKnown {
			previousDate, previousKnown = lastKnownPreviousBusinessDate(referenceDate)
		}
		if base, baseDate, ok := lastKnownDailyPreviousClose(ctx, d, *selected, referenceDate, previousDate, previousKnown, now); ok {
			change := *selected.Price - base
			rate := change / base * 100
			selected.PreviousClose, selected.Change, selected.ChangePct = &base, &change, &rate
			selected.PreviousCloseDate = baseDate
			selected.previousBasisResolved = true
		}
	}
	if selected.Price != nil && selected.PreviousCloseDate == "" {
		if base := brokerBases[lastKnownReferenceTradingDate(*selected)]; base > 0 && finiteQuoteNumber(base) {
			change := *selected.Price - base
			rate := change / base * 100
			selected.PreviousClose, selected.Change, selected.ChangePct = &base, &change, &rate
		}
	}
	lastKnownApplyRequestMetadata(d, selected, market, axis, now)
	// Recompute from the current stored/live after facts every time, including
	// when the selected close came from the closed-display cache. The cache
	// therefore never freezes an absent/stale companion into a later answer.
	lastKnownAttachSecondaryObservation(d, selected, records, liveValue, market, axis, now)
	if state.dailyFinalityReason != "" && !lastKnownDailyLookupFailed(dailyCloseReason) &&
		(dailyCloseReason != regularClosePending || state.dailyFinalityReason != dailyFinalityPending) {
		dailyCloseReason = state.dailyFinalityReason
	}
	if state.retainedFailed && !lastKnownDailyLookupFailed(dailyCloseReason) {
		dailyCloseReason = "history_cache_query_failed"
	}
	if regularClosed && selected.Source != "daily_close" && dailyCloseReason == "" {
		dailyCloseReason = "regular_close_unavailable"
	}
	selected.QueryFailed = readFailed || selected.QueryFailed || state.failed ||
		(ctx.Err() != nil && dailyCloseReason != regularClosePending && dailyCloseReason != dailyFinalityPending) || lastKnownDailyLookupFailed(dailyCloseReason)
	selected.DisplayOnly = true
	selected.DailyCloseReason = dailyCloseReason
	if dailyCloseReason != dailyFinalityPending {
		lastKnownCacheClosed(ctx, d, market, axis, code, *selected, now)
	}
	return *selected
}

// Reuse the display projection's existing bounded cache and request deadline.
// The minute-evidence key is separate from current/previous daily-bar keys.
func lastKnownRegularClose(ctx context.Context, d *Deps, cache *projectionCloseCache, code, date string, now time.Time) (*float64, *string, string) {
	day, err := time.ParseInLocation("2006-01-02", date, kstZone)
	if err != nil {
		return nil, nil, "regular_close_unavailable"
	}
	return lastKnownRegularCloseAt(ctx, d, cache, code, day.Add(15*time.Hour+30*time.Minute), now, true, true)
}

func lastKnownRegularCloseDTO(ctx context.Context, d *Deps, code string, closeAt, now time.Time, collect bool) (lastKnownPriceDTO, bool, string) {
	price, quoted, reason := awaitRegularClose(ctx, d, code, closeAt, now, collect)
	if price == nil {
		return lastKnownPriceDTO{}, false, reason
	}
	date := closeAt.In(kstZone).Format("2006-01-02")
	out := lastKnownPriceDTO{Kind: "snapshot", Market: "kr", Symbol: code, QuoteAxis: "krx",
		Price: price, QuotedAt: quoted, PriceDate: date, Source: "daily_close", StaleReason: "official_daily_close", DisplayOnly: true}
	if d.RetainedHistory == nil && collect {
		// A D row can contribute the session summary and previous close.
		// It cannot replace the price established by the auction bar.
		daily, ok, lookupReason := lastKnownDailyCloseDTOContext(ctx, d, "kr", "krx", code, "", date, now)
		out.dailyPreviousChecked = true
		if ok {
			out.Open, out.High, out.Low, out.Volume = daily.Open, daily.High, daily.Low, daily.Volume
			if daily.PreviousClose != nil {
				previous := *daily.PreviousClose
				change := *price - previous
				rate := change / previous * 100
				out.PreviousClose, out.Change, out.ChangePct = &previous, &change, &rate
				out.PreviousCloseDate = daily.PreviousCloseDate
				out.previousBasisResolved = true
			}
		}
		if lastKnownDailyLookupFailed(lookupReason) {
			reason = lookupReason
		}
	}
	return out, true, reason
}

func lastKnownRegularCloseAt(ctx context.Context, d *Deps, cache *projectionCloseCache, code string, closeAt, now time.Time, collect, rememberFailure bool) (*float64, *string, string) {
	started := time.Now()
	local := now.In(kstZone)
	date := closeAt.In(kstZone).Format("2006-01-02")
	key := regularCloseKey(code, closeAt, local)
	var minutes chartCacheResponse
	if cache != nil {
		cache.mu.Lock()
		entry, hit := cache.entries[key]
		cache.mu.Unlock()
		if hit && !now.Before(entry.observed) && now.Before(entry.expires) {
			minutes = chartCacheResponse{Key: chartCacheKey{Axis: "J"}, AsOf: now.UTC().Format(time.RFC3339), Verified: true, Health: "healthy", Bars: entry.bars}
		}
	}
	engine := ""
	if d != nil {
		engine = d.RustEngine
	}
	negativeKey := marketCacheKey("regular-close-missing", engine, code, key.priceDate, key.day)
	if minutes.Bars == nil {
		if !collect {
			return nil, nil, "regular_close_unavailable"
		}
		if entry, hit := loadFreshMarketCache(negativeKey); hit {
			reason := entry.payload["reason"].(string)
			if rememberFailure || reason == "regular_close_unavailable" {
				return nil, nil, reason
			}
		}
		var failure string
		minutes, failure = fetchRegularCloseWindow(ctx, d, code, date, now)
		if failure != "" || minutes.Health == "query_failed" {
			if rememberFailure && ctx.Err() == nil {
				storeMarketCache(negativeKey, "", fiber.Map{"reason": "regular_close_query_failed"}, 20*time.Second, 20*time.Second)
			}
			return nil, nil, "regular_close_query_failed"
		}
	}
	price, quoted := regularCloseFromBars(closeAt, minutes)
	if price == nil {
		if ctx.Err() == nil && minutes.Verified && minutes.Health == "healthy" {
			storeMarketCache(negativeKey, "", fiber.Map{"reason": "regular_close_unavailable"}, 20*time.Second, 20*time.Second)
		}
		return nil, nil, "regular_close_unavailable"
	}
	if cache != nil && ctx.Err() == nil {
		local = local.Add(time.Since(started))
		key.day = local.Format("2006-01-02")
		cache.mu.Lock()
		if cache.entries == nil {
			cache.entries = make(map[projectionCloseKey]projectionCloseEntry)
		}
		cache.entries[key] = projectionCloseEntry{date: date, close: *price, bars: minutes.Bars, observed: now, expires: time.Date(local.Year(), local.Month(), local.Day()+1, 0, 0, 0, 0, kstZone)}
		cache.mu.Unlock()
	}
	return price, quoted, ""
}

// Missing provider summary fields remain absent, including unknown volume.
func lastKnownSummaryNumber(raw string, allowZero bool) *float64 {
	value, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || !finiteQuoteNumber(value) || value < 0 || value == 0 && !allowZero {
		return nil
	}
	return &value
}

// A received daily row is also a display summary when no trade snapshot exists.
func lastKnownDailySummary(out *lastKnownPriceDTO, bars []chartCacheBar) {
	for _, bar := range bars {
		if time.Unix(bar.Candle.Ts, 0).UTC().Format("2006-01-02") != out.PriceDate {
			continue
		}
		c := bar.Candle
		if finiteQuoteNumber(c.Open) && c.Open > 0 {
			out.Open = &c.Open
		}
		if finiteQuoteNumber(c.High) && c.High > 0 {
			out.High = &c.High
		}
		if finiteQuoteNumber(c.Low) && c.Low > 0 {
			out.Low = &c.Low
		}
		if finiteQuoteNumber(c.Volume) && c.Volume >= 0 {
			out.Volume = &c.Volume
		}
	}
}
