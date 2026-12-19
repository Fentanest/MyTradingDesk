package handlers

import (
	"context"
	"strings"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
	portfoliomodel "github.com/koreainvestment/open-trading-api/api-gateway-go/portfolio"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/ussession"
)

// Previous-close evidence must come from the trading day immediately before
// the reference date on the same axis. A retained file can lag several days;
// its newest row is not a substitute for that confirmed trading date.
func lastKnownPreviousConfirmedDate(d *Deps, market, axis, referenceDate string) (string, bool) {
	ref, err := time.Parse("2006-01-02", referenceDate)
	if err != nil {
		return "", false
	}
	reader := projectionCalendarReader(d)
	if reader == nil {
		return "", false
	}
	venue := "regular"
	if market == "kr" {
		venue = "krx"
		switch strings.ToLower(strings.TrimSpace(axis)) {
		case "nxt", "nx":
			venue = "nxt"
		}
	} else if market != "us" {
		return "", false
	}
	for step := 1; step <= 31; step++ {
		date := ref.AddDate(0, 0, -step)
		entry, err := reader.MarketLiveEntry(market, venue, date.Format("20060102"))
		if err != nil {
			return "", false
		}
		open, known := projectionEntryOpen(entry)
		if !known {
			return "", false
		}
		if open {
			return date.Format("2006-01-02"), true
		}
	}
	return "", false
}

func lastKnownPreviousBusinessDate(referenceDate string) (string, bool) {
	ref, err := time.Parse("2006-01-02", referenceDate)
	if err != nil {
		return "", false
	}
	for step := 1; step <= 14; step++ {
		date := ref.AddDate(0, 0, -step)
		switch date.Weekday() {
		case time.Saturday, time.Sunday:
			continue
		}
		return date.Format("2006-01-02"), true
	}
	return "", false
}

func lastKnownPreviousBasisStrict(d *Deps, quote lastKnownPriceDTO, now time.Time) bool {
	return d != nil && lastKnownEvaluationClosed(d, quote.Market, quote.QuoteAxis, now)
}

func lastKnownClosedSelectedStale(d *Deps, market, axis string, q lastKnownPriceDTO, now time.Time) bool {
	if q.Price == nil || q.PriceDate == "" {
		return true
	}
	scopeAxis := axis
	if market == "kr" {
		scopeAxis = "krx"
	}
	if scope, ok := lastKnownClosedSessionAt(d, market, scopeAxis, now); ok && !scope.end.IsZero() {
		return q.PriceDate < scope.end.In(lastKnownMarketLocation(market)).Format("2006-01-02")
	}
	_, end, _, valid := lastKnownDailySource(d, market, axis, q.Symbol, "", now)
	if !valid {
		return false
	}
	limit := lastKnownDailyDateLimit(d, market, axis, end, now)
	return limit != "" && q.PriceDate < limit
}

func lastKnownDailyPreviousClose(ctx context.Context, d *Deps, quote lastKnownPriceDTO, referenceDate, previousDate string, previousKnown bool, now time.Time) (float64, string, bool) {
	market := quote.Market
	dailyAxis := quote.QuoteAxis
	if market == "us" {
		dailyAxis = "regular"
	} else if market != "kr" {
		return 0, "", false
	} else {
		switch strings.ToLower(strings.TrimSpace(quote.QuoteAxis)) {
		case "krx", "nxt", "unified", "j", "nx", "un":
		default:
			dailyAxis = "krx"
		}
	}
	referenceDay, err := time.Parse("2006-01-02", referenceDate)
	if err != nil {
		return 0, "", false
	}
	cacheAxis, end, exchange, valid := lastKnownDailySource(d, market, dailyAxis, quote.Symbol, "", now)
	if !valid {
		return 0, "", false
	}
	var cache *projectionCloseCache
	if d != nil {
		cache = d.projectionCloses
	}
	_, _, bars, _, reason, providerFailed := cache.dailyObserved(ctx, d,
		portfoliomodel.Holding{Market: market, Symbol: quote.Symbol, Exchange: exchange},
		cacheAxis, end, "", false, now, false)
	if reason != "" || providerFailed {
		return 0, "", false
	}
	bestDate, bestClose := "", 0.0
	var bestTs int64
	for _, bar := range bars {
		if bar.State != "Closed" || bar.Settlement <= 0 || bar.Settlement > now.Unix() ||
			!finiteQuoteNumber(bar.Candle.Close) || bar.Candle.Close <= 0 || bar.Candle.Ts >= referenceDay.Unix() {
			continue
		}
		date := time.Unix(bar.Candle.Ts, 0).UTC().Format("2006-01-02")
		if previousKnown && date != previousDate {
			continue
		}
		if date > bestDate || date == bestDate && bar.Candle.Ts > bestTs {
			bestDate, bestClose, bestTs = date, bar.Candle.Close, bar.Candle.Ts
		}
	}
	if bestDate == "" {
		return 0, "", false
	}
	return bestClose, bestDate, true
}

func lastKnownUSLatestTradingDate(d *Deps, now time.Time) (string, bool) {
	if d == nil || d.OrderAuthority == nil && d.MarketCalendar == nil && d.WTSCalendar == nil {
		return "", false
	}
	et := now.In(ussession.Location())
	date := time.Date(et.Year(), et.Month(), et.Day(), 0, 0, 0, 0, ussession.Location())
	if et.Hour()*3600+et.Minute()*60+et.Second() < 9*3600+30*60 {
		date = date.AddDate(0, 0, -1)
	}
	reader := projectionCalendarReader(d)
	if reader != nil {
		known := true
		for step := 0; step < 14; step++ {
			candidate := date.AddDate(0, 0, -step)
			if weekday := candidate.Weekday(); weekday == time.Saturday || weekday == time.Sunday {
				continue
			}
			entry, err := reader.MarketLiveEntry("us", "regular", candidate.Format("20060102"))
			if err != nil {
				known = false
				break
			}
			open, ok := projectionEntryOpen(entry)
			if !ok {
				known = false
				break
			}
			if open {
				return candidate.Format("2006-01-02"), true
			}
		}
		if known {
			return "", false
		}
	}
	for step := 0; step < 14; step++ {
		candidate := date.AddDate(0, 0, -step)
		if weekday := candidate.Weekday(); weekday == time.Saturday || weekday == time.Sunday {
			continue
		}
		return candidate.Format("2006-01-02"), true
	}
	return "", false
}

func lastKnownStaleUSOrderbookDate(d *Deps, market, priceDate string, now time.Time) bool {
	if market != "us" || strings.TrimSpace(priceDate) == "" {
		return false
	}
	latest, ok := lastKnownUSLatestTradingDate(d, now)
	if !ok {
		return false
	}
	date, err := time.Parse("2006-01-02", priceDate)
	if err != nil {
		return false
	}
	return date.Format("2006-01-02") < latest
}

func lastKnownStaleUSOrderbook(d *Deps, record marketdata.LastKnownRecord, now time.Time) bool {
	return lastKnownStaleUSOrderbookDate(d, record.Market, record.PriceDate, now)
}
