package handlers

// The secondary observation is a display-only companion to a US regular-session
// daily close. It never changes the selected price, the order path, or a KR
// answer; it only reports the last trusted after-hours observation that belongs
// to the same trading day.

import (
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/ussession"
)

const (
	lastKnownSecondaryObserved = "observed"
	lastKnownSecondaryAbsent   = "absent"
	lastKnownSecondaryStale    = "stale"
	lastKnownSecondaryAfter    = "after"
)

// lastKnownSecondaryObservationDTO is shared by every market; callers only
// attach it when the US regular axis is closed, so `omitempty` keeps the KR and
// live-session wire bytes exactly as before.
type lastKnownSecondaryObservationDTO struct {
	Session   string   `json:"session"`
	Price     *float64 `json:"price"`
	PriceDate string   `json:"price_date,omitempty"`
	QuotedAt  *string  `json:"quoted_at"`
	Source    string   `json:"source,omitempty"`
	Status    string   `json:"status"`
}

// lastKnownAttachSecondaryObservation runs after the final price selection (and
// after request metadata) but before the closed-display cache write, so a value
// restored from that cache is always paired with a freshly evaluated after
// observation. That is what keeps stored_only, the full lookup, and later cache
// hits byte-identical instead of appearing/disappearing between stages.
func lastKnownAttachSecondaryObservation(
	d *Deps,
	selected *lastKnownPriceDTO,
	records map[string]marketdata.LastKnownRecord,
	liveValue *lastKnownPriceDTO,
	market, axis string,
	now time.Time,
) {
	if selected == nil {
		return
	}
	// A value restored from a cache may carry an earlier companion; clear it
	// first so no path can leak a stale observation into a new answer.
	selected.SecondaryObservation = nil
	if market != "us" || axis != "regular" {
		return
	}
	if selected.Price == nil || selected.PriceDate == "" {
		return
	}
	// Only an official/daily close carries the companion line; live ticks,
	// stored snapshots and unavailable cards keep the existing rendering.
	if selected.Source != "daily_close" && selected.Source != "daily_close_full" {
		return
	}
	closed := lastKnownEvaluationClosed(d, market, axis, now) ||
		(selected.RequestedAxisOpen != nil && !*selected.RequestedAxisOpen)
	if !closed {
		return
	}
	candidates := make([]lastKnownPriceDTO, 0, 2)
	if record, found := records[lastKnownSecondaryAfter]; found {
		if value, valid := lastKnownRecordDTO(record); valid {
			candidates = append(candidates, value)
		}
	}
	if liveValue != nil {
		candidates = append(candidates, *liveValue)
	}
	var best *lastKnownPriceDTO
	var bestAt time.Time
	for i := range candidates {
		candidate := &candidates[i]
		if candidate.QuoteAxis != lastKnownSecondaryAfter || candidate.Price == nil ||
			!finiteQuoteNumber(*candidate.Price) || *candidate.Price <= 0 ||
			candidate.QuotedAt == nil || candidate.PriceDate == "" {
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, *candidate.QuotedAt)
		// A future clock cannot prove an observation happened; drop it rather
		// than showing a made-up value.
		if err != nil || at.After(now) {
			continue
		}
		if best == nil || at.After(bestAt) {
			best, bestAt = candidate, at
		}
	}
	observation := &lastKnownSecondaryObservationDTO{Session: lastKnownSecondaryAfter, Status: lastKnownSecondaryAbsent}
	if best != nil {
		switch {
		case best.PriceDate < selected.PriceDate:
			// Yesterday's after-hours print is not this close's companion.
			observation.Status = lastKnownSecondaryStale
		case !lastKnownAfterWindowContains(d, best.PriceDate, bestAt):
			// A timestamp outside the day's after-hours window (including an
			// early-close 13:00~17:00 ET day) is not trustworthy evidence.
			observation.Status = lastKnownSecondaryStale
		default:
			price, quoted := *best.Price, *best.QuotedAt
			observation.Price, observation.PriceDate = &price, best.PriceDate
			observation.QuotedAt, observation.Source = &quoted, best.Source
			observation.Status = lastKnownSecondaryObserved
		}
	}
	selected.SecondaryObservation = observation
}

// lastKnownAfterWindowContains uses the same dated calendar windows as the rest
// of the display contract, so an early close needs no extra table. Without a
// calendar window the shared session timetable decides.
func lastKnownAfterWindowContains(d *Deps, date string, at time.Time) bool {
	if date == "" {
		return false
	}
	bounds, _ := lastKnownSessionWindows(d, "us", date)
	found := false
	for _, window := range bounds {
		if window.axis != lastKnownSecondaryAfter {
			continue
		}
		found = true
		if !at.Before(window.start) && !at.After(window.end) {
			return true
		}
	}
	if found {
		return false
	}
	state := ussession.At(at)
	return state.Code == ussession.After && state.TradingDate == date
}
