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
func lastKnownDisplayAfter(candidate, current lastKnownPriceDTO, axis string, now time.Time, poll time.Duration) bool {
	a, b := lastKnownDisplayFresh(candidate, now, poll), lastKnownDisplayFresh(current, now, poll)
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
	rows, ok := lastKnownTradedSnapshot(ctx, d, market, axis, code, "D", "", now)
	if !ok {
		return lastKnownPriceDTO{}, false
	}
	var latest *chartCacheBar
	for i := range rows.Bars {
		b := &rows.Bars[i]
		if !dailyDisplayTradeEvidence(*b, market, now) || !finiteQuoteNumber(b.Candle.Close) || b.Candle.Close <= 0 {
			continue
		}
		date := time.Unix(b.Candle.Ts, 0).UTC().Format("2006-01-02")
		_, end, _, valid := lastKnownDailySource(d, market, axis, code, "", now)
		if !valid || date > end {
			continue
		}
		if latest == nil || b.Candle.Ts > latest.Candle.Ts {
			latest = b
		}
	}
	if latest == nil {
		return lastKnownPriceDTO{}, false
	}
	price := latest.Candle.Close
	q := lastKnownPriceDTO{Kind: "snapshot", Market: market, Symbol: code, QuoteAxis: axis, Price: &price, PriceDate: time.Unix(latest.Candle.Ts, 0).UTC().Format("2006-01-02"), Source: "daily_close", DisplayOnly: true}
	if latest.CurrentBar {
		q.Source = "daily_observation"
		q.CacheObservedAt = rows.CacheObservedAt
		q.PollIntervalMs = int64(lastKnownPollInterval(ctx) / time.Millisecond)
	}
	lastKnownDailySummary(&q, rows.Bars)
	return q, true
}
