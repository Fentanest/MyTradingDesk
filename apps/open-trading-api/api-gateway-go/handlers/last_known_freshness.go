package handlers

import (
	"context"
	"time"
)

type lastKnownPollKey struct{}
type lastKnownSnapshotPollKey struct{}

func lastKnownPollInterval(ctx context.Context) time.Duration {
	poll, _ := ctx.Value(lastKnownPollKey{}).(time.Duration)
	return poll
}

// Reuse the existing session projection; no second timetable belongs here.
// KRX after-hours is a last-value source, not continuous regular trading.
func lastKnownAxisContinuousState(d *Deps, market, axis string, now time.Time) (bool, bool) {
	reader := projectionCalendarReader(d)
	if source, ok := reader.(interface {
		sessionSnapshot() (LiveCalendarReader, error)
	}); ok {
		snapshot, err := source.sessionSnapshot()
		if err != nil {
			return false, false
		}
		reader = snapshot
	}
	p := ProjectMarketSession(reader, market, now)
	venue := func(name string) (SessionVenueProjection, bool) {
		v, ok := p.Venues[name]
		return v, ok && (v.State == "KnownOpen" || v.State == "KnownClosed") && v.Phase != "unknown"
	}
	continuous := func(name string) (bool, bool) {
		v, known := venue(name)
		if !known {
			return false, false
		}
		if v.State != "KnownOpen" {
			return false, true
		}
		if name == "krx" {
			return v.Phase == "regular", true
		}
		if v.Phase == "after" {
			entry, err := reader.MarketLiveEntry("kr", "nxt", p.MarketTradingDate)
			if err != nil {
				return false, false
			}
			at := now.In(kstZone)
			second := at.Hour()*3600 + at.Minute()*60 + at.Second()
			if entry.BoundaryOverrides != nil {
				for _, window := range entry.BoundaryOverrides.Windows {
					start, a := boundaryClock(window.Start)
					end, b := boundaryClock(window.End)
					if a != nil || b != nil {
						return false, false
					}
					if start <= second && second < end {
						return window.WindowCode == "after_execution", window.WindowCode == "after_execution" || window.WindowCode == "after_order_entry"
					}
				}
				return false, false
			}
			declaration, ok := projectionDomesticDeclaration()
			if !ok {
				return false, false
			}
			start, ok := declaration.Boundaries["nxt_after_execution_open"]
			if !ok {
				return false, false
			}
			return second >= start, true
		}
		return v.Phase == "pre" || v.Phase == "main", true
	}
	if market == "us" {
		v, known := venue("regular")
		if !known {
			return false, false
		}
		phase := v.Phase
		if phase == "pre" {
			phase = "premarket"
		}
		return v.State == "KnownOpen" && phase == axis, true
	}
	switch axis {
	case "krx":
		return continuous("krx")
	case "nxt":
		return continuous("nxt")
	case "unified":
		a, ak := continuous("krx")
		b, bk := continuous("nxt")
		return a || b, (a && ak) || (b && bk) || (ak && bk)
	}
	return false, false
}

func lastKnownDisplayStamp(q lastKnownPriceDTO) time.Time {
	parse := func(s *string) time.Time {
		if s != nil {
			at, _ := time.Parse(time.RFC3339Nano, *s)
			return at
		}
		return time.Time{}
	}
	if q.BasisStart != nil {
		if q.CacheObservedAt != nil {
			return parse(q.CacheObservedAt)
		}
		return parse(q.BasisStart)
	}
	if q.QuotedAt != nil {
		return parse(q.QuotedAt)
	}
	if q.Source == "daily_observation" {
		return parse(q.CacheObservedAt)
	}
	return time.Time{}
}
func lastKnownDisplayFresh(q lastKnownPriceDTO, now time.Time, poll time.Duration) bool {
	stamp := lastKnownDisplayStamp(q)
	window := domesticFeedStatusFreshness
	if q.BasisStart != nil || q.Source == "daily_observation" {
		if q.PollIntervalMs > 0 {
			poll = time.Duration(q.PollIntervalMs) * time.Millisecond
		}
		window += poll
		observed := time.Time{}
		if q.CacheObservedAt != nil {
			observed, _ = time.Parse(time.RFC3339Nano, *q.CacheObservedAt)
		}
		if !observed.IsZero() {
			stamp = observed

		}
	}
	return !stamp.IsZero() && !stamp.After(now.Add(5*time.Second)) && now.Sub(stamp) <= window
}
func lastKnownDisplayAfter(candidate, current lastKnownPriceDTO, axis string, now time.Time, poll time.Duration, continuous ...bool) bool {
	if len(continuous) == 0 || !continuous[0] {
		if (candidate.QuoteAxis == axis) != (current.QuoteAxis == axis) {
			return candidate.QuoteAxis == axis
		}
		return lastKnownDTOAfter(candidate, current)
	}
	a, b := lastKnownDisplayFresh(candidate, now, poll), lastKnownDisplayFresh(current, now, poll)
	if candidate.QuoteAxis == current.QuoteAxis && candidate.PriceDate == current.PriceDate &&
		(candidate.QuotedAt != nil) != (current.QuotedAt != nil) {
		trade, other := candidate, current
		candidateIsTrade := candidate.QuotedAt != nil
		if !candidateIsTrade {
			trade, other = current, candidate
		}
		tradedAt, tradedErr := time.Parse(time.RFC3339Nano, *trade.QuotedAt)
		if other.BasisStart != nil && tradedErr == nil {
			if other.BasisEnd != nil {
				if end, err := time.Parse(time.RFC3339Nano, *other.BasisEnd); err == nil && !end.After(tradedAt) {
					return candidateIsTrade
				}
			}
			if a && b {
				if start, err := time.Parse(time.RFC3339Nano, *other.BasisStart); err == nil {
					return start.After(tradedAt) != candidateIsTrade
				}
			}
		}
		if a && b && tradedErr == nil && other.Source == "daily_observation" && other.CacheObservedAt != nil {
			observedAt := lastKnownDisplayStamp(other)
			if !observedAt.Equal(tradedAt) {
				return observedAt.After(tradedAt) != candidateIsTrade
			}
		}
	}
	if a != b {
		return a
	}
	if a && b && candidate.PriceDate != current.PriceDate {
		return candidate.PriceDate > current.PriceDate
	}
	if (candidate.QuoteAxis == axis) != (current.QuoteAxis == axis) {
		return candidate.QuoteAxis == axis
	}
	if a && b && candidate.QuoteAxis == current.QuoteAxis && (candidate.QuotedAt != nil) != (current.QuotedAt != nil) {
		return candidate.QuotedAt != nil
	}
	// Actual acquisition time ranks a current D observation against minute/native
	// records. A source without that evidence never borrows the request clock.
	if candidate.PriceDate == current.PriceDate && (candidate.CacheObservedAt != nil && candidate.Source == "daily_observation" || current.CacheObservedAt != nil && current.Source == "daily_observation" || a && b && candidate.BasisStart != nil && current.BasisStart != nil) {
		at, bt := lastKnownDisplayStamp(candidate), lastKnownDisplayStamp(current)
		if !at.Equal(bt) {
			return at.After(bt)
		}
	}
	return lastKnownDTOAfter(candidate, current)
}

func lastKnownTradedDaily(ctx context.Context, d *Deps, market, axis, code string, now time.Time) (lastKnownPriceDTO, bool) {
	_, end, _, valid := lastKnownDailySource(d, market, axis, code, "", now)
	if !valid {
		return lastKnownPriceDTO{}, false
	}
	scope, closed := lastKnownClosedSessionAt(d, market, axis, now)
	var latest *lastKnownPriceDTO
	for _, adjusted := range []bool{false, true} {
		rows, ok := lastKnownTradedSnapshotAdjusted(ctx, d, market, axis, code, "D", "", now, adjusted)
		if !ok {
			continue
		}
		acquired := now
		if rows.CacheObservedAt != nil {
			if at, e := time.Parse(time.RFC3339Nano, *rows.CacheObservedAt); e == nil && at.Before(acquired) {
				acquired = at
			}
		}
		limit := lastKnownDailyDateLimit(d, market, axis, end, acquired)
		for _, bar := range rows.Bars {
			date := time.Unix(bar.Candle.Ts, 0).UTC().Format("2006-01-02")
			if date > limit || !dailyDisplayTradeEvidence(bar, market, now) || !finiteQuoteNumber(bar.Candle.Close) || bar.Candle.Close <= 0 {
				continue
			}
			price := bar.Candle.Close
			q := lastKnownPriceDTO{Kind: "snapshot", Market: market, Symbol: code, QuoteAxis: axis, Price: &price, PriceDate: date, Source: "daily_close", CacheObservedAt: rows.CacheObservedAt, DisplayOnly: true}
			forming := bar.CurrentBar || market == "kr" && bar.State != "Closed"
			if closed && rows.CacheObservedAt != nil && bar.Settlement > 0 {
				forming = forming || acquired.Unix() < bar.Settlement
			}
			if forming {
				q.Source = "daily_observation"
				q.PollIntervalMs = int64(lastKnownPollInterval(ctx) / time.Millisecond)
			}
			q.dailyAfterFinality = market == "kr" && bar.Settlement > 0 && bar.Settlement <= now.Unix()
			if closed && market == "kr" && axis == "krx" && !lastKnownOwnClosedValue(q, market, axis, scope) {
				continue
			}
			lastKnownDailySummary(&q, rows.Bars)
			if latest == nil || q.PriceDate > latest.PriceDate || q.PriceDate == latest.PriceDate && lastKnownDisplayStamp(q).After(lastKnownDisplayStamp(*latest)) {
				copy := q
				latest = &copy
			}
		}
	}
	if latest == nil {
		return lastKnownPriceDTO{}, false
	}
	return *latest, true
}
