package handlers

import (
	"context"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/ussession"
	"log"
	"time"
)

type lastKnownReadStateKey struct{}
type lastKnownReadState struct {
	failed              bool
	storedOnly          bool
	retainedFailed      bool
	dailyFinalityReason string
	pendingDailyReads   map[projectionCloseKey]chartCacheResponse
}

func lastKnownFinalityOutcome(state *lastKnownReadState, reason string) {
	if state != nil && (state.dailyFinalityReason == "" || lastKnownDailyLookupFailed(reason)) {
		state.dailyFinalityReason = reason
		state.failed = state.failed || lastKnownDailyLookupFailed(reason)
	}
}

func lastKnownEvaluationClosed(d *Deps, market, axis string, now time.Time) bool {
	name := axis
	if market == "kr" {
		name = map[string]string{"krx": "J", "nxt": "NX", "unified": "UN"}[axis]
	}
	open, known := projectionAxisStateAt(projectionCalendarReader(d), market, name, now)
	return known && !open
}

type lastKnownClosedSession struct{ start, end, cutoff, expires time.Time }

func lastKnownClosedSessionAt(d *Deps, market, axis string, now time.Time) (lastKnownClosedSession, bool) {
	if !lastKnownEvaluationClosed(d, market, axis, now) {
		return lastKnownClosedSession{}, false
	}
	zone := kstZone
	if market == "us" {
		zone = ussession.Location()
	}
	lower := now.In(zone).AddDate(0, 0, -projectionCalendarSearchDays).Format("2006-01-02")
	start, end, cutoff, ok := lastKnownClosedWindowBounds(d, market, axis, lower, now)
	if !ok {
		return lastKnownClosedSession{}, false
	}
	name := axis
	if market == "kr" {
		name = map[string]string{"krx": "J", "nxt": "NX", "unified": "UN"}[axis]
	}
	expires, reason := nextProjectionAxisTransition(projectionCalendarReader(d), market, name, now)
	local := now.In(zone)
	dayEnd := time.Date(local.Year(), local.Month(), local.Day()+1, 0, 0, 0, 0, zone)
	if reason != "" || expires == nil || dayEnd.Before(*expires) {
		expires = &dayEnd
	}
	return lastKnownClosedSession{start, end, cutoff, *expires}, true
}

// Admission is local to the returned rows; never change the cache's To/From
// coordinate to implement a display session-start rule.
func lastKnownAdmitDailyRows(d *Deps, market, axis, end, date string, price float64, bars []chartCacheBar, now time.Time, includeCurrent bool) (string, float64, bool) {
	limit := lastKnownDailyDateLimit(d, market, axis, end, now)
	if date <= limit {
		return date, price, true
	}
	best := ""
	value := 0.0
	for _, bar := range bars {
		day := time.Unix(bar.Candle.Ts, 0).UTC().Format("2006-01-02")
		eligible := !bar.CurrentBar
		if includeCurrent {
			eligible = dailyDisplayTradeEvidence(bar, market, now)
		}
		if eligible && day <= limit && day > best && finiteQuoteNumber(bar.Candle.Close) && bar.Candle.Close > 0 {
			best, value = day, bar.Candle.Close
		}
	}
	return best, value, best != ""
}
func lastKnownOwnClosedValue(q lastKnownPriceDTO, market, axis string, s lastKnownClosedSession) bool {
	if q.Price == nil || q.QuoteAxis != axis {
		return false
	}
	if q.PriceDate != s.end.In(lastKnownMarketLocation(market)).Format("2006-01-02") {
		return false
	}
	if q.Source == "daily_close" {
		return true
	}
	stamp := q.QuotedAt
	if q.BasisStart != nil {
		stamp = q.BasisStart
	}
	if stamp != nil {
		at, e := time.Parse(time.RFC3339Nano, *stamp)
		if e != nil || at.Before(s.start) || !at.Before(s.cutoff) {
			return false
		}
		if market == "kr" && axis == "krx" && at.After(s.end) {
			return false
		}
		if q.BasisEnd != nil {
			end, e := time.Parse(time.RFC3339Nano, *q.BasisEnd)
			if e != nil || end.After(s.cutoff) {
				return false
			}
		}
		return true
	}
	if market == "kr" && axis == "krx" {
		if q.Source == "daily_close" || q.dailyAfterFinality {
			return true
		}
		if q.CacheObservedAt == nil {
			return false
		}
		at, e := time.Parse(time.RFC3339Nano, *q.CacheObservedAt)
		return e == nil && !at.Before(s.start) && at.Before(s.cutoff)
	}
	return true
}

func lastKnownMarketLocation(market string) *time.Location {
	if market == "us" {
		return ussession.Location()
	}
	return kstZone
}

func lastKnownReportAxisStop(d *Deps, market, axis, code string, own lastKnownPriceDTO, end time.Time, stopped bool) {
	state := ""
	if stopped {
		state = end.UTC().Format(time.RFC3339Nano)
	}
	if d == nil || d.LastKnownQuotes == nil || !d.LastKnownQuotes.DisplayStateChanged(market, code, axis, state) || !stopped {
		return
	}
	stamp := own.QuotedAt
	kind := "trade"
	if stamp == nil {
		stamp = own.BasisStart
		kind = "bar_start"
	}
	if stamp == nil {
		stamp = own.CacheObservedAt
		kind = "source_observation"
	}
	clock := "unknown"
	if stamp != nil {
		clock = *stamp
	}
	observed := "unknown"
	if own.CacheObservedAt != nil {
		observed = *own.CacheObservedAt
	}
	log.Printf("last-known state=axis_source_stopped_before_close market=%s symbol=%s axis=%s last_axis_at=%s clock_kind=%s source_observed_at=%s session_end_at=%s", market, code, axis, clock, kind, observed, end.UTC().Format(time.RFC3339Nano))
}
func lastKnownApplyRequestMetadata(d *Deps, q *lastKnownPriceDTO, market, axis string, now time.Time) {
	open, known := lastKnownAxisContinuousState(d, market, axis, now)
	if q.Source == "daily_close" && q.QuoteAxis == axis && known && !open {
		if end, valid := lastKnownDailySessionEnd(d, market, axis, q.PriceDate, now); valid {
			value := end.UTC().Format(time.RFC3339Nano)
			q.RequestedAxisEnd = &value
		}
	}
	q.RequestedAxis = axis
	q.RequestedAxisDate = now.In(lastKnownMarketLocation(market)).Format("2006-01-02")
	if market == "us" {
		q.RequestedAxisDate = ussession.TradingDateAt(now)
	}
	q.RequestedAxisOpen = nil
	if known {
		q.RequestedAxisOpen = &open
	}
	q.RequestedAxisStart = nil
	if start, valid := lastKnownDailySessionStart(d, market, axis, q.RequestedAxisDate); valid {
		value := start.UTC().Format(time.RFC3339Nano)
		q.RequestedAxisStart = &value
	}
}
func lastKnownClosedCacheKey(market, axis, code string, scope lastKnownClosedSession) projectionCloseKey {
	return projectionCloseKey{market: market, symbol: code, axis: "last-known-closed:" + axis, priceDate: scope.end.UTC().Format(time.RFC3339Nano)}
}
func lastKnownCachedClosed(d *Deps, market, axis, code string, records map[string]marketdata.LastKnownRecord, now time.Time) (lastKnownPriceDTO, bool) {
	if d == nil || d.projectionCloses == nil {
		return lastKnownPriceDTO{}, false
	}
	cache := d.projectionCloses
	candidate := false
	cache.mu.Lock()
	for key, entry := range cache.entries {
		if entry.lastKnown != nil && !now.Before(entry.expires) {
			delete(cache.entries, key)
			continue
		}
		if entry.lastKnown != nil && key.market == market && key.symbol == code && key.axis == "last-known-closed:"+axis {
			candidate = true
		}
	}
	cache.mu.Unlock()
	if !candidate {
		return lastKnownPriceDTO{}, false
	}
	scope, closed := lastKnownClosedSessionAt(d, market, axis, now)
	if !closed {
		return lastKnownPriceDTO{}, false
	}
	key := lastKnownClosedCacheKey(market, axis, code, scope)
	cache.mu.Lock()
	for k, entry := range cache.entries {
		if entry.lastKnown != nil && !now.Before(entry.expires) {
			delete(cache.entries, k)
		}
	}
	entry, ok := cache.entries[key]
	cache.mu.Unlock()
	if !ok || entry.lastKnown == nil || now.Before(entry.observed) || !now.Before(entry.expires) {
		return lastKnownPriceDTO{}, false
	}
	value := *entry.lastKnown
	// New actual frames are new stored facts, not a reason to repeat history.
	for _, record := range records {
		q, valid := lastKnownRecordDTO(record)
		if !valid || q.Price == nil || q.QuotedAt == nil {
			continue
		}
		at, e := time.Parse(time.RFC3339Nano, *q.QuotedAt)
		if e != nil || at.Before(scope.start) || !at.Before(scope.cutoff) {
			continue
		}
		if q.QuoteAxis == axis || value.RequestedAxisIncomplete && q.QuoteAxis == value.QuoteAxis {
			// A dated regular close may have no trade clock. An earlier
			// native trade cannot invalidate that already established close.
			if prefer, handled := lastKnownConfirmedClosePreference(d, market, axis, q, value, now); handled && !prefer {
				continue
			}
			old := lastKnownDisplayStamp(value)
			if at.After(old) || at.Equal(old) && value.Price != nil && *q.Price != *value.Price {
				return lastKnownPriceDTO{}, false
			}
		}
	}
	return value, true
}
func lastKnownCacheClosed(ctx context.Context, d *Deps, market, axis, code string, q lastKnownPriceDTO, now time.Time) {
	if d == nil || d.projectionCloses == nil || d.LastKnownQuotes == nil && d.RetainedHistory == nil {
		return
	}
	scope, closed := lastKnownClosedSessionAt(d, market, axis, now)
	if !closed || scope.expires.IsZero() || q.Price == nil || q.QueryFailed || !lastKnownFollowedClose(q, scope.end, lastKnownPollInterval(ctx)) {
		return
	}
	cache := d.projectionCloses
	key := lastKnownClosedCacheKey(market, axis, code, scope)
	copy := q
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.entries == nil {
		cache.entries = map[projectionCloseKey]projectionCloseEntry{}
	}
	cache.entries[key] = projectionCloseEntry{lastKnown: &copy, observed: now, expires: scope.expires}
}
