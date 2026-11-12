package handlers

import (
	"github.com/koreainvestment/open-trading-api/api-gateway-go/ussession"
	"time"
)

// A positive daily volume cannot start a session early. Reuse date overrides
// first; the contract fallback only rejects pre-open rows, never grants trading.
func lastKnownDailySessionStart(d *Deps, market, axis, date string) (time.Time, bool) {
	bounds, _ := lastKnownSessionWindows(d, market, date)
	var first time.Time
	for _, w := range bounds {
		if w.axis == axis || market == "kr" && axis == "unified" {
			if first.IsZero() || w.start.Before(first) {
				first = w.start
			}
		}
	}
	if !first.IsZero() {
		return first, true
	}
	zone := kstZone
	if market == "us" {
		zone = ussession.Location()
	}
	day, err := time.ParseInLocation("2006-01-02", date, zone)
	if err != nil {
		return time.Time{}, false
	}
	if market == "kr" {
		declaration, ok := projectionDomesticDeclaration()
		if !ok {
			return time.Time{}, false
		}
		name := map[string]string{"krx": "J", "nxt": "NX", "unified": "UN"}[axis]
		window, ok := declaration.Projections.EvaluationSessions[name]
		if !ok {
			return time.Time{}, false
		}
		second, ok := declaration.Boundaries[window.OpenBoundary]
		if !ok {
			return time.Time{}, false
		}
		return day.Add(time.Duration(second) * time.Second), true
	}
	if market == "us" {
		for _, w := range ussession.Windows {
			if string(w.Code) != axis {
				continue
			}
			start := day.Add(time.Duration(w.StartMin) * time.Minute)
			if axis == string(ussession.Daytime) {
				if w.StartMin == 0 {
					continue
				}
				start = start.AddDate(0, 0, -1)
			}
			return start, true
		}
	}
	return time.Time{}, false
}
func lastKnownDailyDateLimit(d *Deps, market, axis, date string, now time.Time) string {
	start, ok := lastKnownDailySessionStart(d, market, axis, date)
	if !ok || !now.Before(start) {
		return date
	}
	day, err := time.Parse("2006-01-02", date)
	if err != nil {
		return date
	}
	return day.AddDate(0, 0, -1).Format("2006-01-02")
}

func lastKnownDailySessionEnd(d *Deps, market, axis, date string, now time.Time) (time.Time, bool) {
	bounds, _ := lastKnownSessionWindows(d, market, date)
	var end time.Time
	for _, w := range bounds {
		if w.axis == axis && !w.end.After(now) && w.end.After(end) {
			end = w.end
		}
	}
	return end, !end.IsZero()
}

// An actual tick before the close cannot displace that session's confirmed D
// close. Timed after-hours observations keep their original existing priority.
func lastKnownConfirmedClosePreference(d *Deps, market, axis string, candidate, current lastKnownPriceDTO, now time.Time) (bool, bool) {
	// Unified is the last actual observation, not a regular-close series.
	if market == "kr" && axis == "unified" {
		return false, false
	}
	daily, other := current, candidate
	candidateDaily := candidate.Source == "daily_close"
	if candidateDaily {
		daily, other = candidate, current
	}
	if daily.Source != "daily_close" || other.Source == "daily_close" || daily.QuoteAxis != axis || other.QuoteAxis != axis || daily.PriceDate != other.PriceDate {
		return false, false
	}
	end, ok := lastKnownDailySessionEnd(d, market, axis, daily.PriceDate, now)
	if !ok {
		return false, false
	}
	stamp := other.QuotedAt
	if stamp == nil {
		stamp = other.BasisStart
	}
	if stamp == nil {
		return false, false
	}
	at, err := time.Parse(time.RFC3339Nano, *stamp)
	return candidateDaily, err == nil && at.Before(end)
}
