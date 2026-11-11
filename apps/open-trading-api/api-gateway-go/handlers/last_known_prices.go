package handlers

// include_stale=true is display-only; US selects the latest observation across sessions. The legacy
// Redis response remains untouched when the option is absent or false.

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
	portfoliomodel "github.com/koreainvestment/open-trading-api/api-gateway-go/portfolio"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/ussession"
)

type lastKnownPriceDTO struct {
	Kind             string   `json:"kind"`
	Market           string   `json:"market"`
	Symbol           string   `json:"symbol"`
	QuoteAxis        string   `json:"quote_axis"`
	Price            *float64 `json:"price"`
	Source           string   `json:"source"`
	PriceDate        string   `json:"price_date"`
	QuotedAt         *string  `json:"quoted_at"`
	ObservedAt       *string  `json:"observed_at"`
	StaleReason      string   `json:"stale_reason"`
	DurableAt        *string  `json:"durable_at"`
	DailyCloseReason string   `json:"daily_close_reason,omitempty"`
	Change           *float64 `json:"change,omitempty"`
	ChangePct        *float64 `json:"change_pct,omitempty"`
	PreviousClose    *float64 `json:"previous_close,omitempty"`
	Open             *float64 `json:"open,omitempty"`
	High             *float64 `json:"high,omitempty"`
	Low              *float64 `json:"low,omitempty"`
	Volume           *float64 `json:"volume,omitempty"`
	DisplayOnly      bool     `json:"display_only"`
	QueryFailed      bool     `json:"query_failed"`
}

func marketRedisLastKnownPrices(c *fiber.Ctx, d *Deps) error {
	c.Set(fiber.HeaderCacheControl, "no-store")
	codes := parseRealtimeCodes(c.Query("codes"))
	if len(codes) == 0 {
		return errJSON(c, fiber.StatusBadRequest, "codes query required")
	}
	market, axis, ok := lastKnownRequestAxis(c)
	if !ok {
		return errJSON(c, fiber.StatusBadRequest, "include_stale requires one explicit supported market axis")
	}
	quotes := map[string]marketdata.Quote{}
	readError := false
	if d != nil && d.MarketData != nil {
		if loaded, err := d.MarketData.BatchLast(c.Context(), codes); err == nil {
			quotes = loaded
		} else {
			readError = true
		}
	}
	now := lastKnownNow(d)
	redisFailed := readError
	available := false
	out := make([]lastKnownPriceDTO, 0, len(codes))
	for _, code := range codes {
		value := selectLastKnownPrice(c.Context(), d, market, axis, code, quotes[code], now)
		value.QueryFailed = redisFailed || value.QueryFailed
		readError = readError || value.QueryFailed
		available = available || value.Price != nil
		out = append(out, value)
	}

	if readError && !available {
		c.Status(fiber.StatusBadGateway)
	}
	return c.JSON(fiber.Map{"source": "ls-last-known", "market": market, "quote_axis": axis, "quotes": out, "query_failed": readError})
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

// lastKnownDailyClosePolicy answers only from the shared session declarations
// and the N1 calendar projection. Unknown calendar state does not authorize a
// daily-close seed: the feed snapshot remains available without pretending the
// requested axis is closed. US daily close is deliberately limited to the
// regular axis; daytime/premarket/after cards must never inherit it.
func lastKnownDailyClosePolicy(d *Deps, market, axis string, now time.Time) (eligible bool, requireDate string, ok bool) {
	var reader LiveCalendarReader
	if d != nil && d.OrderAuthority != nil {
		reader = d.OrderAuthority.Calendar
	} else if d != nil && d.MarketCalendar != nil {
		reader = d.MarketCalendar
	}
	projection := ProjectMarketSession(reader, market, now)
	if projection.CalendarState == "Unknown" {
		return false, "", false
	}

	if market == "us" {
		if axis != string(ussession.Regular) {
			return false, "", true
		}
		state := ussession.At(now)
		if projection.CalendarState == "KnownClosed" {
			return true, "", true
		}
		if state.Open && state.Code == ussession.Regular {
			return false, "", true
		}
		if state.Code == ussession.After {
			return true, state.TradingDate, true
		}
		return true, "", true
	}

	if market != "kr" {
		return false, "", false
	}
	dateState := "Unknown"
	switch axis {
	case "krx", "nxt":
		dateState = projection.Venues[axis].State
	case "unified":
		krxState, nxtState := projection.Venues["krx"].State, projection.Venues["nxt"].State
		if krxState == "KnownOpen" || nxtState == "KnownOpen" {
			dateState = "KnownOpen"
		} else if krxState == "KnownClosed" && nxtState == "KnownClosed" {
			dateState = "KnownClosed"
		}
	}
	if dateState == "Unknown" {
		return false, "", false
	}
	if dateState == "KnownClosed" {
		return true, "", true
	}

	contract, err := loadSlotContract()
	if err != nil {
		return false, "", false
	}
	source := contract.Sources["kr"]
	raw, err := os.ReadFile(filepath.Join(slotContractDir(), source.File))
	if err != nil {
		return false, "", false
	}
	var declaration lastKnownDomesticSessionContract
	if json.Unmarshal(raw, &declaration) != nil || declaration.Timezone != "Asia/Seoul" {
		return false, "", false
	}
	key := map[string]string{"krx": "J", "nxt": "NX", "unified": "UN"}[axis]
	session, exists := declaration.Projections.EvaluationSessions[key]
	open, openOK := declaration.Boundaries[session.OpenBoundary]
	close, closeOK := declaration.Boundaries[session.CloseBoundary]
	if !exists || !openOK || !closeOK || open >= close {
		return false, "", false
	}
	local := now.In(kstZone)
	seconds := local.Hour()*3600 + local.Minute()*60 + local.Second()
	if open <= seconds && seconds < close {
		return false, "", true
	}
	if seconds >= close {
		return true, local.Format("2006-01-02"), true
	}
	return true, "", true
}

func lastKnownDailyCloseDTO(d *Deps, market, axis, code, exchange, requireDate string, now time.Time) (lastKnownPriceDTO, bool, string) {
	return lastKnownDailyCloseDTOContext(context.Background(), d, market, axis, code, exchange, requireDate, now)
}

func lastKnownDailyCloseDTOContext(ctx context.Context, d *Deps, market, axis, code, exchange, requireDate string, now time.Time) (lastKnownPriceDTO, bool, string) {
	var cache *projectionCloseCache
	if market == "kr" && d != nil {
		cache = d.projectionCloses
	}
	if market != "kr" || axis != "krx" {
		return cachedLastKnownDailyCloseDTO(ctx, d, cache, market, axis, code, exchange, requireDate, now)
	}
	// Bootstrap only: the verified official J daily close is already the display price.
	// Portfolio callers retain the cached assembly and its separate minute evidence below.
	date, price, bars, reason := cache.confirmed(ctx, d,
		portfoliomodel.Holding{Market: market, Symbol: code, Exchange: exchange}, "J",
		now.In(kstZone).Format("2006-01-02"), requireDate, false, now)
	if reason != "" {
		return lastKnownPriceDTO{}, false, reason
	}
	if requireDate != "" && date != requireDate {
		return lastKnownPriceDTO{}, false, "required_daily_close_unavailable"
	}
	result := lastKnownPriceDTO{Kind: "snapshot", Market: market, Symbol: code, QuoteAxis: axis,
		Price: &price, Source: "daily_close", PriceDate: date, StaleReason: "official_daily_close", DisplayOnly: true}
	day, _ := time.Parse("2006-01-02", date)
	var previousTs int64
	var previousClose float64
	for _, bar := range bars {
		if bar.State != "Closed" || bar.Settlement <= 0 || bar.Settlement > now.Unix() || bar.Candle.Ts%86400 != 0 {
			continue
		}
		if bar.Candle.Ts == day.Unix() && bar.QuotedAt != nil {
			trade, err := time.Parse(time.RFC3339Nano, *bar.QuotedAt)
			if err == nil && trade.In(kstZone).Format("2006-01-02") == date && !trade.After(now) {
				result.QuotedAt = bar.QuotedAt
			}
		}
		if bar.Candle.Ts < day.Unix() && bar.Candle.Ts > previousTs && bar.Candle.Close > 0 {
			previousTs, previousClose = bar.Candle.Ts, bar.Candle.Close
		}
	}
	if previousClose > 0 {
		change := price - previousClose
		rate := change / previousClose * 100
		result.Change, result.ChangePct, result.PreviousClose = &change, &rate, &previousClose
	}
	return result, true, ""
}

func cachedLastKnownDailyCloseDTO(ctx context.Context, d *Deps, cache *projectionCloseCache, market, axis, code, exchange, requireDate string, now time.Time) (lastKnownPriceDTO, bool, string) {
	cacheAxis := axis
	end := now.In(kstZone).Format("2006-01-02")
	if market == "kr" {
		cacheAxis = map[string]string{"krx": "J", "nxt": "NX", "unified": "UN"}[axis]
	} else if market == "us" && axis == string(ussession.Regular) {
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
		return lastKnownPriceDTO{}, false, "history_cache_unavailable"
	}
	date, price, bars, reason := cache.confirmed(ctx, d, portfoliomodel.Holding{Market: market, Symbol: code, Exchange: exchange}, cacheAxis, end, requireDate, false, now)
	if reason != "" {
		return lastKnownPriceDTO{}, false, reason
	}
	if requireDate != "" && date != requireDate {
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
	if market == "us" || market == "kr" {
		day, _ := time.Parse("2006-01-02", date)
		var previousTs int64
		var previousClose float64
		for _, bar := range bars {
			if bar.State == "Closed" && bar.Settlement > 0 && bar.Settlement <= now.Unix() && bar.Candle.Ts%86400 == 0 && bar.Candle.Ts < day.Unix() && bar.Candle.Ts > previousTs && bar.Candle.Close > 0 {
				previousTs, previousClose = bar.Candle.Ts, bar.Candle.Close
			}
		}
		if previousClose > 0 {
			change := price - previousClose
			rate := change / previousClose * 100
			result.Change, result.ChangePct, result.PreviousClose = &change, &rate, &previousClose
		}
	}
	return result, true, dailyReason
}

func lastKnownDTOAfter(candidate, current lastKnownPriceDTO) bool {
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
			return "kr", venue, true
		}
	case "us":
		if venue != "" {
			return "", "", false
		}
		if session == "daytime" || session == "premarket" || session == "regular" || session == "after" {
			return "us", session, true
		}
	}
	return "", "", false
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
	// Only carry the change belonging to this observation; missing is not zero.
	if _, err := strconv.ParseFloat(record.Payload["change"], 64); err == nil {
		if _, err := strconv.ParseFloat(record.Payload["change_pct"], 64); err == nil {
			q := lastKnownLiveDTO(marketdata.ParseSnapshot(record.Symbol, record.Payload), record.Market, record.QuoteAxis)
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
	location, err := time.LoadLocation(strings.TrimSpace(zone))
	if err != nil {
		return nil
	}
	parsed, err := time.ParseInLocation("20060102150405", date+clock, location)
	if err != nil {
		return nil
	}
	value := parsed.UTC().Format(time.RFC3339Nano)
	return &value
}

func finiteQuoteNumber(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

// Display DTOs never enter the legacy live quote/orderbook or candle routes.
// The persisted key is the requested symbol AND axis; timestamps survive reload.
type lastKnownOrderbookDTO struct {
	marketdata.Orderbook
	Kind        string  `json:"kind"`
	QuoteAxis   string  `json:"quote_axis"`
	PriceDate   string  `json:"price_date"`
	QuotedAt    *string `json:"quoted_at"`
	ObservedAt  *string `json:"observed_at"`
	DurableAt   *string `json:"durable_at"`
	Source      string  `json:"source"`
	StaleReason string  `json:"stale_reason"`
	DisplayOnly bool    `json:"display_only"`
	QueryFailed bool    `json:"query_failed"`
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
	out := lastKnownOrderbookDTO{
		Orderbook: marketdata.Orderbook{Code: code, Market: market, Axis: axis},
		Kind:      "snapshot", QuoteAxis: axis, Source: "unavailable",
		StaleReason: "last_known_absent", DisplayOnly: true,
	}
	if view, ok := lastKnownBookView(live, market, axis); ok && live.Code == code && validLastKnownBook(view) {
		observed := time.UnixMilli(view.RecvTs).UTC().Format(time.RFC3339Nano)
		if view.RecvTs > 0 && formatLastKnownDate(view.Date) != "" {
			out.Orderbook, out.Source, out.PriceDate = view, "feed_snapshot", formatLastKnownDate(view.Date)
			out.QuotedAt = quoteTimestamp(view.Date, view.Hotime, view.TZ, "", "")
			out.ObservedAt, out.StaleReason = &observed, "last_observation"
			now := lastKnownNow(d)
			received := time.UnixMilli(view.RecvTs)
			if view.FromTradingDay(now) && now.Sub(received) <= domesticFeedStatusFreshness && !received.After(now.Add(5*time.Second)) {
				out.Kind, out.Source, out.StaleReason = "live_tick", "ls-redis", ""
			}
		}
	}
	if d == nil || d.LastKnownQuotes == nil {
		return out
	}
	record, found, err := d.LastKnownQuotes.Read("equity", market, code, axis, "orderbook")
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

func marketRedisLastKnownOrderbooks(c *fiber.Ctx, d *Deps) error {
	c.Set(fiber.HeaderCacheControl, "no-store")
	codes := parseRealtimeCodes(c.Query("codes"))
	market, axis, ok := lastKnownRequestAxis(c)
	if len(codes) == 0 || !ok {
		return errJSON(c, fiber.StatusBadRequest, "codes and one explicit supported market axis required")
	}
	books := map[string]marketdata.Orderbook{}
	failed := false
	if d != nil && d.MarketData != nil {
		var err error
		books, err = d.MarketData.BatchOrderbook(c.Context(), codes)
		failed = err != nil
	}
	redisFailed := failed
	available := false
	out := make([]lastKnownOrderbookDTO, 0, len(codes))
	for _, code := range codes {
		value := selectLastKnownBook(d, market, axis, code, books[code])
		value.QueryFailed = redisFailed || value.QueryFailed
		failed = failed || value.QueryFailed
		available = available || value.Present
		out = append(out, value)
	}
	if failed && !available {
		c.Status(fiber.StatusBadGateway)
	}
	return c.JSON(fiber.Map{"market": market, "quote_axis": axis, "orderbooks": out, "query_failed": failed})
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

func selectLastKnownPrice(ctx context.Context, d *Deps, market, axis, code string, live marketdata.Quote, now time.Time) lastKnownPriceDTO {
	// Display reads always accept the latest received close, independent of the current session.
	dailyAxis := map[string]string{"kr": axis, "us": "regular"}[market]
	var selected *lastKnownPriceDTO
	after := lastKnownDTOAfter
	dailyCloseReason := ""
	if dailyAxis != "" {
		value, ok, reason := lastKnownDailyCloseDTOContext(ctx, d, market, dailyAxis, code, "", "", now)
		dailyCloseReason = reason
		if ok {
			selected = &value
		}
	}
	liveAxis := map[string]string{"kr": live.FeedMode, "us": live.SessionCode}[market]
	if live.Code == code && live.Present && finiteQuoteNumber(live.Price) && live.Price > 0 && formatLastKnownDate(live.Date) != "" && lastKnownQuoteMatches(live, market, liveAxis) {
		value := lastKnownLiveDTO(live, market, liveAxis)
		if !live.FromTradingDay(now) || live.RecvTs <= 0 || now.Sub(time.UnixMilli(live.RecvTs)) > domesticFeedStatusFreshness || time.UnixMilli(live.RecvTs).After(now.Add(5*time.Second)) {
			value.Kind = "snapshot"
			value.Source = "feed_snapshot"
			value.StaleReason = "last_observation"
		}
		if selected == nil || after(value, *selected) {
			selected = &value
		}
	}
	storeUnavailable := d == nil || d.LastKnownQuotes == nil
	readFailed := false
	if !storeUnavailable {
		axes := map[string][]string{
			"kr": {"krx", "nxt", "unified"},
			"us": {"daytime", "premarket", "regular", "after"},
		}[market]
		for _, storedAxis := range axes {
			record, found, readErr := d.LastKnownQuotes.Read("equity", market, code, storedAxis, "trade")
			readFailed = readFailed || readErr != nil
			if found {
				durable, valid := lastKnownRecordDTO(record)
				if valid && (selected == nil || after(durable, *selected)) {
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
	selected.QueryFailed = readFailed
	selected.DisplayOnly = true
	selected.DailyCloseReason = dailyCloseReason
	return *selected
}

// Reuse the display projection's existing bounded cache and request deadline.
// The minute-evidence key is separate from current/previous daily-bar keys.
func lastKnownRegularClose(ctx context.Context, d *Deps, cache *projectionCloseCache, code, date string, now time.Time) (*float64, *string, string) {
	local := now.In(kstZone)
	key := projectionCloseKey{market: "kr", symbol: code, axis: "J:regular-close", priceDate: date, day: local.Format("2006-01-02")}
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
	negativeKey := marketCacheKey("regular-close-missing", engine, code, date, key.day)
	if minutes.Bars == nil {
		if entry, hit := loadFreshMarketCache(negativeKey); hit {
			return nil, nil, entry.payload["reason"].(string)
		}
		var failure string
		minutes, failure = fetchChartCacheContext(ctx, d, code, "krx", "30m", date, date, false, now)
		if failure != "" {
			if ctx.Err() == nil {
				storeMarketCache(negativeKey, "", fiber.Map{"reason": "regular_close_query_failed"}, 20*time.Second, 20*time.Second)
			}
			return nil, nil, "regular_close_query_failed"
		}
	}
	price, quoted := regularCloseFromMinutes(strings.ReplaceAll(date, "-", ""), minutes)
	if price == nil {
		if ctx.Err() == nil {
			storeMarketCache(negativeKey, "", fiber.Map{"reason": "regular_close_unavailable"}, 20*time.Second, 20*time.Second)
		}
		return nil, nil, "regular_close_unavailable"
	}
	if cache != nil && ctx.Err() == nil {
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
