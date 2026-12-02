package handlers

// N14-I/J display projections are server-owned reads. The client supplies the
// selected axes, but it does not replay a price snapshot when a server deadline
// expires. Calendar evidence decides whether an axis is open; the server then
// applies daily_close -> feed_snapshot -> holding_snapshot on a closed axis and
// derives the day direction from received provider closes in the core history cache.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	portfoliomodel "github.com/koreainvestment/open-trading-api/api-gateway-go/portfolio"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/ussession"
)

const projectionCalendarSearchDays = 370

type projectionClockWindow struct {
	start int
	end   int
}

func projectionCalendarReader(deps *Deps) LiveCalendarReader {
	if deps != nil && deps.OrderAuthority != nil && deps.OrderAuthority.Calendar != nil {
		return deps.OrderAuthority.Calendar
	}
	if deps != nil && deps.MarketCalendar != nil {
		return deps.MarketCalendar
	}
	return nil
}

func normalizeProjectionAxisStates(rows []projectionAxisStateRequest, venue string) (map[string]projectionAxisStateRequest, error) {
	out := make(map[string]projectionAxisStateRequest, len(rows))
	for _, row := range rows {
		row.Market = strings.ToLower(strings.TrimSpace(row.Market))
		row.Axis = projectionPriceAxis(row.Market, venue, row.Axis)
		row.State = strings.ToLower(strings.TrimSpace(row.State))
		if row.Market != "kr" && row.Market != "us" || row.State != "open" && row.State != "closed" && row.State != "unknown" {
			return nil, fmt.Errorf("projection axis state is invalid")
		}
		if row.Market == "kr" {
			if row.Axis != projectionPriceAxis("kr", venue, venue) {
				return nil, fmt.Errorf("projection KR axis differs from venue_axis")
			}
		} else if _, ok := ussession.Parse(row.Axis); !ok || row.Axis == string(ussession.Closed) {
			return nil, fmt.Errorf("projection US axis is invalid")
		}
		if _, duplicate := out[row.Market]; duplicate {
			return nil, fmt.Errorf("duplicate projection axis state")
		}
		out[row.Market] = row
	}
	return out, nil
}

func projectionAxisForHolding(states map[string]projectionAxisStateRequest, holding portfoliomodel.Holding, venue string) (projectionAxisStateRequest, bool) {
	row, ok := states[strings.ToLower(holding.Market)]
	if ok {
		return row, true
	}
	if strings.EqualFold(holding.Market, "kr") {
		return projectionAxisStateRequest{Market: "kr", Axis: projectionPriceAxis("kr", venue, ""), State: "unknown"}, false
	}
	return projectionAxisStateRequest{Market: "us", Axis: "unknown", State: "unknown"}, false
}

func projectionEntryOpen(entry marketCalendarLedgerEntry) (bool, bool) {
	switch entry.State {
	case calendarConfirmedOpen, calendarRuleOpen:
		return true, true
	case calendarConfirmedClosed, calendarRuleClosed:
		return false, true
	default:
		return false, false
	}
}

func projectionDomesticDeclaration() (lastKnownDomesticSessionContract, bool) {
	var declaration lastKnownDomesticSessionContract
	contract, err := loadSlotContract()
	if err != nil {
		return declaration, false
	}
	raw, err := os.ReadFile(filepath.Join(slotContractDir(), contract.Sources["kr"].File))
	if err != nil || json.Unmarshal(raw, &declaration) != nil || declaration.Timezone != "Asia/Seoul" {
		return declaration, false
	}
	return declaration, true
}

func projectionDomesticWindows(axis string, entry marketCalendarLedgerEntry, declaration lastKnownDomesticSessionContract) ([]projectionClockWindow, bool) {
	if entry.BoundaryOverrides != nil {
		windows := make([]projectionClockWindow, 0, len(entry.BoundaryOverrides.Windows))
		for _, window := range entry.BoundaryOverrides.Windows {
			start, startErr := boundaryClock(window.Start)
			end, endErr := boundaryClock(window.End)
			if startErr != nil || endErr != nil || start >= end {
				return nil, false
			}
			windows = append(windows, projectionClockWindow{start: start, end: end})
		}
		return windows, len(windows) > 0
	}
	session, ok := declaration.Projections.EvaluationSessions[axis]
	if !ok {
		return nil, false
	}
	start, startOK := declaration.Boundaries[session.OpenBoundary]
	end, endOK := declaration.Boundaries[session.CloseBoundary]
	if !startOK || !endOK || start >= end {
		return nil, false
	}
	return []projectionClockWindow{{start: start, end: end}}, true
}

func projectionKRVenueStateAt(reader LiveCalendarReader, venue, axis string, at time.Time, declaration lastKnownDomesticSessionContract) (bool, bool) {
	date := at.In(kstZone).Format("20060102")
	entry, err := reader.MarketLiveEntry("kr", venue, date)
	if err != nil {
		return false, false
	}
	dateOpen, known := projectionEntryOpen(entry)
	if !known || !dateOpen {
		return false, known
	}
	windows, ok := projectionDomesticWindows(axis, entry, declaration)
	if !ok {
		return false, false
	}
	local := at.In(kstZone)
	second := local.Hour()*3600 + local.Minute()*60 + local.Second()
	for _, window := range windows {
		if window.start <= second && second < window.end {
			return true, true
		}
	}
	return false, true
}

func projectionUSStateAt(reader LiveCalendarReader, axis string, at time.Time) (bool, bool) {
	date := strings.ReplaceAll(ussession.TradingDateAt(at), "-", "")
	entry, err := reader.MarketLiveEntry("us", "regular", date)
	if err != nil {
		return false, false
	}
	dateOpen, known := projectionEntryOpen(entry)
	if !known || !dateOpen {
		return false, known
	}
	state := ussession.At(at)
	if entry.BoundaryOverrides == nil {
		return state.Open && string(state.Code) == axis, true
	}
	local := at.In(ussession.Location())
	second := local.Hour()*3600 + local.Minute()*60 + local.Second()
	for _, window := range entry.BoundaryOverrides.Windows {
		code := strings.ToLower(strings.TrimSpace(window.WindowCode))
		if code == "pre" {
			code = string(ussession.Premarket)
		}
		if code != axis {
			continue
		}
		start, startErr := boundaryClock(window.Start)
		end, endErr := boundaryClock(window.End)
		if startErr != nil || endErr != nil {
			return false, false
		}
		return start <= second && second < end, true
	}
	return false, true
}

func projectionAxisStateAt(reader LiveCalendarReader, market, axis string, at time.Time) (bool, bool) {
	if reader == nil {
		return false, false
	}
	if strings.EqualFold(market, "us") {
		return projectionUSStateAt(reader, strings.ToLower(axis), at)
	}
	if !strings.EqualFold(market, "kr") {
		return false, false
	}
	declaration, ok := projectionDomesticDeclaration()
	if !ok {
		return false, false
	}
	switch strings.ToUpper(axis) {
	case "J":
		return projectionKRVenueStateAt(reader, "krx", "J", at, declaration)
	case "NX":
		return projectionKRVenueStateAt(reader, "nxt", "NX", at, declaration)
	case "UN":
		krxOpen, krxKnown := projectionKRVenueStateAt(reader, "krx", "J", at, declaration)
		nxtOpen, nxtKnown := projectionKRVenueStateAt(reader, "nxt", "NX", at, declaration)
		if krxOpen && krxKnown || nxtOpen && nxtKnown {
			return true, true
		}
		return false, krxKnown && nxtKnown
	default:
		return false, false
	}
}

func projectionCandidateBoundaries(reader LiveCalendarReader, market, axis string, base time.Time, day int) ([]time.Time, bool) {
	if strings.EqualFold(market, "us") {
		date := base.AddDate(0, 0, day)
		minutes := map[int]struct{}{}
		for _, window := range ussession.Windows {
			minutes[window.StartMin*60] = struct{}{}
			minutes[window.EndMin*60] = struct{}{}
		}
		tradingDate := strings.ReplaceAll(ussession.TradingDateAt(time.Date(date.Year(), date.Month(), date.Day(), 12, 0, 0, 0, date.Location())), "-", "")
		if entry, err := reader.MarketLiveEntry("us", "regular", tradingDate); err == nil && entry.BoundaryOverrides != nil {
			for _, window := range entry.BoundaryOverrides.Windows {
				start, startErr := boundaryClock(window.Start)
				end, endErr := boundaryClock(window.End)
				if startErr != nil || endErr != nil {
					return nil, false
				}
				minutes[start] = struct{}{}
				minutes[end] = struct{}{}
			}
		}
		out := make([]time.Time, 0, len(minutes))
		for second := range minutes {
			if second >= 24*3600 {
				continue
			}
			out = append(out, time.Date(date.Year(), date.Month(), date.Day(), second/3600, second%3600/60, second%60, 0, date.Location()))
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Before(out[j]) })
		return out, true
	}
	declaration, ok := projectionDomesticDeclaration()
	if !ok {
		return nil, false
	}
	date := base.AddDate(0, 0, day)
	seconds := map[int]struct{}{}
	for _, pair := range []struct{ venue, key string }{{"krx", "J"}, {"nxt", "NX"}} {
		if strings.ToUpper(axis) != "UN" && strings.ToUpper(axis) != pair.key {
			continue
		}
		entry, err := reader.MarketLiveEntry("kr", pair.venue, date.Format("20060102"))
		if err != nil {
			return nil, false
		}
		if _, known := projectionEntryOpen(entry); !known {
			return nil, false
		}
		windows, known := projectionDomesticWindows(pair.key, entry, declaration)
		if !known {
			return nil, false
		}
		for _, window := range windows {
			seconds[window.start] = struct{}{}
			seconds[window.end] = struct{}{}
		}
	}
	out := make([]time.Time, 0, len(seconds))
	for second := range seconds {
		out = append(out, time.Date(date.Year(), date.Month(), date.Day(), second/3600, second%3600/60, second%60, 0, date.Location()))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Before(out[j]) })
	return out, true
}

func nextProjectionAxisTransition(reader LiveCalendarReader, market, axis string, now time.Time) (*time.Time, string) {
	if reader == nil {
		return nil, "calendar_unavailable"
	}
	location := kstZone
	if strings.EqualFold(market, "us") {
		location = ussession.Location()
	}
	local := now.In(location)
	base := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, location)
	for day := 0; day < projectionCalendarSearchDays; day++ {
		candidates, ok := projectionCandidateBoundaries(reader, market, axis, base, day)
		if !ok {
			return nil, "calendar_unverified"
		}
		for _, candidate := range candidates {
			if !candidate.After(now) {
				continue
			}
			before, beforeKnown := projectionAxisStateAt(reader, market, axis, candidate.Add(-time.Nanosecond))
			after, afterKnown := projectionAxisStateAt(reader, market, axis, candidate)
			if !beforeKnown || !afterKnown {
				return nil, "calendar_unverified"
			}
			if before != after {
				value := candidate.UTC()
				return &value, ""
			}
		}
	}
	return nil, "calendar_horizon_exhausted"
}

func projectionDTOPrice(dto lastKnownPriceDTO, market, axis string) (validatedProjectionPrice, bool) {
	if dto.Price == nil || *dto.Price <= 0 || math.IsNaN(*dto.Price) || math.IsInf(*dto.Price, 0) {
		return validatedProjectionPrice{}, false
	}
	price := validatedProjectionPrice{
		Price:            strconv.FormatFloat(*dto.Price, 'f', -1, 64),
		PriceDate:        strings.TrimSpace(dto.PriceDate),
		Source:           dto.Source,
		Axis:             projectionPriceAxis(market, axis, axis),
		DailyCloseReason: dto.DailyCloseReason,
	}
	// Preserve the last-known price sources defined by P12, for display only.
	switch price.Source {
	case "daily_close", "daily_close_full", "feed_snapshot", "ls-redis", "unavailable":
	default:
		price.Source = "feed_snapshot"
	}
	if dto.QuotedAt != nil {
		value, err := time.Parse(time.RFC3339Nano, *dto.QuotedAt)
		if err != nil {
			return validatedProjectionPrice{}, false
		}
		price.QuotedAt = value.UTC()
		price.TimeKnown = true
	}
	if dto.ObservedAt != nil {
		if value, err := time.Parse(time.RFC3339Nano, *dto.ObservedAt); err == nil {
			price.ObservedAt = value.UTC()
		}
	}
	if price.PriceDate != "" {
		basis, err := projectionPriceDateBasis(market, price.PriceDate)
		if err != nil {
			return validatedProjectionPrice{}, false
		}
		price.DateBasis = basis
		price.TimeKnown = true
	}
	return price, price.TimeKnown
}

func projectionFeedSnapshot(ctx context.Context, deps *Deps, market, axis, symbol string) (lastKnownPriceDTO, bool) {
	var selected *lastKnownPriceDTO
	if deps != nil && deps.MarketData != nil {
		if quotes, err := realtimeQuotes(ctx, deps, market, axis, []string{symbol}); err == nil {
			if quote := quotes[symbol]; quote.Present && quote.Price > 0 && lastKnownQuoteMatches(quote, market, axis) {
				value := lastKnownLiveDTO(quote, market, axis)
				value.Source = "feed_snapshot"
				selected = &value
			}
		}
	}
	if deps != nil && deps.LastKnownQuotes != nil {
		if record, found, err := deps.LastKnownQuotes.Read("equity", market, symbol, axis, "trade"); err == nil && found {
			if value, valid := lastKnownRecordDTO(record); valid && (selected == nil || lastKnownDTOAfter(value, *selected)) {
				selected = &value
			}
		}
	}
	if selected == nil {
		return lastKnownPriceDTO{}, false
	}
	return *selected, true
}

func projectionDisplayPrice(ctx context.Context, deps *Deps, account portfoliomodel.Account, holding portfoliomodel.Holding, venue string, axis projectionAxisStateRequest, at time.Time) (validatedProjectionPrice, string, string) {
	open, known := projectionAxisStateAt(projectionCalendarReader(deps), holding.Market, axis.Axis, at)
	actualState := "unknown"
	if known {
		actualState = "closed"
	}
	if open {
		actualState = "open"
	}
	lastKnownAxis := strings.ToLower(axis.Axis)
	if strings.EqualFold(holding.Market, "kr") {
		lastKnownAxis = map[string]string{"J": "krx", "NX": "nxt", "UN": "unified"}[strings.ToUpper(axis.Axis)]
	}
	dailyCloseReason := ""
	if known && !open {
		market := strings.ToLower(holding.Market)
		eligible, requireDate, policyKnown := lastKnownDailyClosePolicy(deps, market, lastKnownAxis, at)
		if policyKnown && eligible {
			dto, ok, reason := cachedLastKnownDailyCloseDTO(ctx, deps, deps.projectionCloses, market, lastKnownAxis, holding.Symbol, holding.Exchange, requireDate, at)
			dailyCloseReason = reason
			if ok {
				if price, valid := projectionDTOPrice(dto, holding.Market, axis.Axis); valid {
					// A later recorded day wins over an older close on either market.
					if feed, found := projectionFeedSnapshot(ctx, deps, market, lastKnownAxis, holding.Symbol); found && feed.PriceDate > dto.PriceDate {
						if newer, valid := projectionDTOPrice(feed, holding.Market, axis.Axis); valid {
							newer.DailyCloseReason = dailyCloseReason
							return newer, actualState, ""
						}
					}
					return price, actualState, ""
				}
			}
		}
	}
	if dto, ok := projectionFeedSnapshot(ctx, deps, strings.ToLower(holding.Market), lastKnownAxis, holding.Symbol); ok {
		if price, valid := projectionDTOPrice(dto, holding.Market, axis.Axis); valid {
			price.DailyCloseReason = dailyCloseReason
			return price, actualState, ""
		}
	}
	if holding.CurrentPrice <= 0 || math.IsNaN(holding.CurrentPrice) || math.IsInf(holding.CurrentPrice, 0) {
		if deps != nil && dailyCloseReason == "" {
			dto, ok, reason := cachedLastKnownDailyCloseDTO(ctx, deps, deps.projectionCloses, strings.ToLower(holding.Market), lastKnownAxis, holding.Symbol, holding.Exchange, "", at)
			dailyCloseReason = reason
			if ok {
				if price, valid := projectionDTOPrice(dto, holding.Market, axis.Axis); valid {
					return price, actualState, ""
				}
			}
		}
		return validatedProjectionPrice{DailyCloseReason: dailyCloseReason}, actualState, "price_missing"
	}
	price := holdingSnapshotProjectionPrice(holding, account, venue)
	price.Axis = axis.Axis
	price.DailyCloseReason = dailyCloseReason
	if !price.TimeKnown {
		return price, actualState, "price_time_unknown"
	}
	return price, actualState, ""
}

// Both valuation closes use the same axis and adjusted provider basis.
func projectionDailyHistory(ctx context.Context, deps *Deps, holding portfoliomodel.Holding, axis, from, to string, at time.Time) (chartCacheResponse, bool) {
	history, reason := projectionDailyHistoryQuery(ctx, deps, holding, axis, from, to, at)
	return history, reason == ""
}

// reason: "" ok, history_cache_unavailable = nothing can be asked for this
// holding/axis, history_cache_query_failed = the request was sent and failed.
func projectionDailyHistoryQuery(ctx context.Context, deps *Deps, holding portfoliomodel.Holding, axis, from, to string, at time.Time) (chartCacheResponse, string) {
	if deps == nil || deps.RustEngine == "" {
		return chartCacheResponse{}, "history_cache_unavailable"
	}
	key := chartCacheKey{Market: strings.ToLower(holding.Market), Symbol: holding.Symbol, Timeframe: "D", Adjusted: true, Session: axis}
	source := "KIS"
	switch key.Market {
	case "kr":
		if axis != "J" && axis != "NX" && axis != "UN" {
			return chartCacheResponse{}, "history_cache_unavailable"
		}
		key.Axis = axis
	case "us":
		// A listing exchange must be known; never guess NAS for an unknown holding.
		exchange := strings.ToUpper(strings.TrimSpace(holding.Exchange))
		switch exchange {
		case "NASD", "NASDAQ":
			exchange = "NAS"
		case "NYSE":
			exchange = "NYS"
		case "AMEX":
			exchange = "AMS"
		}
		exchange, known := normalizeDeskChartExchange(exchange)
		if _, sessionKnown := ussession.Parse(axis); !known || !sessionKnown {
			return chartCacheResponse{}, "history_cache_unavailable"
		}
		key.Axis = exchange
		key.Session = "regular" // Provider daily prices are regular-session observations on every display axis.
		source = "LS"
	default:
		return chartCacheResponse{}, "history_cache_unavailable"
	}
	input := struct {
		Key     chartCacheKey `json:"key"`
		From    string        `json:"from"`
		To      string        `json:"to"`
		AsOf    string        `json:"as_of"`
		MinBars int           `json:"min_bars"`
	}{key, from, to, at.UTC().Format(time.RFC3339), 1}
	body, err := json.Marshal(input)
	if err != nil {
		return chartCacheResponse{}, "history_cache_query_failed"
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(deps.RustEngine, "/")+"/api/history-cache", bytes.NewReader(body))
	if err != nil {
		return chartCacheResponse{}, "history_cache_query_failed"
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := httpClientFactory(10 * time.Second).Do(request)
	if err != nil {
		return chartCacheResponse{}, "history_cache_query_failed"
	}
	defer response.Body.Close()
	var history chartCacheResponse
	if response.StatusCode != http.StatusOK || json.NewDecoder(response.Body).Decode(&history) != nil || history.Key != key || history.Source != source || history.AsOf != input.AsOf {
		return chartCacheResponse{}, "history_cache_query_failed"
	}
	return history, ""
}

// Search recent daily windows first. KIS uses 90-date pages; reserve at most
// 24 such pages (4.6s of default pacing) and share one 8s deadline across all
// requests, below the existing 10s HTTP limit. Provider-reported calls also
// consume this budget. A halt has no fixed date cutoff: stop only on proof,
// provider failure, or the call/time budget. Windows retain the same end date
// so the core's two overlap bars do not cause repeated expanding tail queries.
// Return the successful response's bars so display changes need no second query.
func projectionConfirmedClose(parent context.Context, deps *Deps, holding portfoliomodel.Holding, axis, end, requireDate string, before bool, at time.Time) (string, float64, []chartCacheBar, string) {
	return projectionDailyValue(parent, deps, holding, axis, end, requireDate, before, at, false)
}

// Display observations may include the received current daily row; valuation closes retain their existing fence.
func projectionDailyValue(parent context.Context, deps *Deps, holding portfoliomodel.Holding, axis, end, requireDate string, before bool, at time.Time, includeCurrent bool) (string, float64, []chartCacheBar, string) {
	date, close, bars, reason, _ := projectionDailySearch(parent, deps, holding, axis, end, requireDate, before, at, includeCurrent)
	return date, close, bars, reason
}

// projectionDailySearch also reports the worst answer health it saw:
// "query_failed" (the core could not ask the provider), "unverified" (an
// incomplete or unverifiable answer), or "" — the same split the chart paths use
// for caching (market_chart_series.go) and failure display (chartCacheFacts).
func projectionDailySearch(parent context.Context, deps *Deps, holding portfoliomodel.Holding, axis, end, requireDate string, before bool, at time.Time, includeCurrent bool) (string, float64, []chartCacheBar, string, string) {
	endDate, err := time.Parse("2006-01-02", end)
	if err != nil {
		return "", 0, nil, "history_date_invalid", ""
	}
	ctx, cancel := context.WithTimeout(parent, 8*time.Second)
	defer cancel()
	const pageDays, maxPages = 90, 24
	used, previousDays, degraded := 0, 0, ""
	// Rows of the last answer: a search that ends without a candidate still
	// passes on what it observed (a first trading day's forming row and its
	// finality boundary), for the cache's boundary rule; callers read rows only
	// when no reason is set.
	var observed []chartCacheBar
	for days := 30; ; days *= 3 {
		if ctx.Err() != nil {
			return "", 0, nil, "history_search_time_budget_exhausted", degraded
		}
		if days > (maxPages-used)*pageDays {
			days = (maxPages - used) * pageDays
		}
		if days <= previousDays {
			return "", 0, observed, "history_search_call_budget_exhausted", degraded
		}
		from := endDate.AddDate(0, 0, 1-days).Format("2006-01-02")
		if requireDate != "" && from < requireDate {
			from = requireDate
		}
		history, failure := projectionDailyHistoryQuery(ctx, deps, holding, axis, from, end, at)
		if failure != "" {
			if ctx.Err() != nil {
				return "", 0, nil, "history_search_time_budget_exhausted", degraded
			}
			return "", 0, nil, failure, degraded
		}
		if includeCurrent && history.ProviderCalls > 0 && history.Health != "query_failed" {
			for i := range history.Bars {
				history.Bars[i].observedAt = &history.AsOf
			}
		}
		if history.Health == "query_failed" || history.Health == "unverified" && degraded == "" {
			degraded = history.Health
		}
		observed = history.Bars
		used += max((days+pageDays-1)/pageDays, history.ProviderCalls)
		var bestDate string
		var bestClose float64
		for _, bar := range history.Bars {
			// Daily ts is a UTC date label, not an observation time.
			date := time.Unix(bar.Candle.Ts, 0).UTC().Format("2006-01-02")
			if ((includeCurrent && dailyDisplayTradeEvidence(bar, holding.Market, at)) || (!includeCurrent && !bar.CurrentBar)) && bar.Candle.Ts%86400 == 0 && date >= from && date <= end && (!before || date < end) && date > bestDate && bar.Candle.Close > 0 && !math.IsNaN(bar.Candle.Close) && !math.IsInf(bar.Candle.Close, 0) {
				bestDate, bestClose = date, bar.Candle.Close
			}
		}
		if bestDate != "" {
			return bestDate, bestClose, history.Bars, "", degraded
		}
		if requireDate != "" {
			return "", 0, nil, "required_daily_close_unavailable", degraded
		}
		previousDays = days
	}
}

// Previous-close history keeps the existing adjusted daily basis. Snapshot
// change fields do not carry dated finality/adjustment proof and are not used.
func projectionPreviousClose(ctx context.Context, deps *Deps, holding portfoliomodel.Holding, axis string, price validatedProjectionPrice, at time.Time) (*string, string, string) {
	if _, err := time.Parse("2006-01-02", price.PriceDate); err != nil || deps == nil || deps.RustEngine == "" || price.Axis != axis {
		return nil, "unknown", "history_cache_unavailable"
	}
	bestClose, reason := deps.projectionCloses.previous(ctx, deps, holding, axis, price.PriceDate, at)
	if reason != "" {
		return nil, "unknown", reason
	}
	value := strconv.FormatFloat(bestClose, 'f', -1, 64)
	current, currentOK := new(big.Rat).SetString(price.Price)
	previous, previousOK := new(big.Rat).SetString(value)
	if !currentOK || !previousOK {
		return nil, "unknown", "price_invalid"
	}
	direction := "flat"
	if current.Cmp(previous) > 0 {
		direction = "up"
	} else if current.Cmp(previous) < 0 {
		direction = "down"
	}
	return &value, direction, ""
}
