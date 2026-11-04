// SPLIT-P3C: KR chart transport for the core-owned KIS history cache.
package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/gofiber/fiber/v2"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

type chartCacheKey struct {
	Market    string `json:"market"`
	Axis      string `json:"axis"`
	Symbol    string `json:"symbol"`
	Timeframe string `json:"timeframe"`
	Adjusted  bool   `json:"adjusted"`
	Session   string `json:"session"`
}
type chartCacheBar struct {
	Candle struct {
		Ts     int64   `json:"ts"`
		Open   float64 `json:"open"`
		High   float64 `json:"high"`
		Low    float64 `json:"low"`
		Close  float64 `json:"close"`
		Volume float64 `json:"volume"`
	} `json:"candle"`
	State      string  `json:"state"`
	CurrentBar bool    `json:"current_bar"`
	Settlement int64   `json:"settlement_at"`
	QuotedAt   *string `json:"quoted_at,omitempty"`
}
type chartCacheResponse struct {
	MinuteDisplay json.RawMessage        `json:"minute_display"`
	BackfillBars  *int                   `json:"-"` // Rows in this response, before the unverified display gate.
	ProviderCalls int                    `json:"provider_calls"`
	Key           chartCacheKey          `json:"key"`
	Source        string                 `json:"source"`
	AsOf          string                 `json:"as_of"`
	Bars          []chartCacheBar        `json:"bars"`
	Health        string                 `json:"health"`
	Verified      bool                   `json:"verified"`
	Reason        string                 `json:"reason"`
	Continuity    []chartCacheContinuity `json:"continuity"`
}
type chartCacheContinuity struct {
	Ts    int64  `json:"ts"`
	State string `json:"state"`
}

func chartAxis(venue string) string {
	switch venue {
	case "nxt":
		return "NX"
	case "unified":
		return "UN"
	default:
		return "J"
	}
}
func chartDate(raw string, fallback time.Time) (time.Time, error) {
	if raw == "" {
		return time.Parse("2006-01-02", fallback.In(kstZone).Format("2006-01-02"))
	}
	return time.Parse("20060102", strings.ReplaceAll(raw, "-", ""))
}

// Core selects whole W/M/Y periods intersecting from/to and labels each bar
// with its last trading date. Compare period membership, not that physical
// label against a mid-period boundary. D/minute retain exact date bounds.
func chartPeriodDate(day time.Time, period string) string {
	switch period {
	case "W":
		day = day.AddDate(0, 0, -(int(day.Weekday())+6)%7)
	case "M":
		day = day.AddDate(0, 0, 1-day.Day())
	case "Y":
		day = time.Date(day.Year(), time.January, 1, 0, 0, 0, 0, day.Location())
	}
	return day.Format("2006-01-02")
}
func fetchChartCache(d *Deps, code, venue, period, from, to string, adjusted bool, now time.Time) (chartCacheResponse, string) {
	return fetchChartCacheContext(context.Background(), d, code, venue, period, from, to, adjusted, now)
}

// A unified 3m day with a provider gap never becomes "healthy" in core, so every
// poll re-pages the provider (7 calls, ~1.7s; 6 parallel reads queued to 9s and
// the 20s control window returned 502). Reuse a verified read for a few seconds.
var chartMinuteCacheTTL = 20 * time.Second

type chartMinuteCacheEntry struct {
	at  time.Time
	out chartCacheResponse
}

var chartMinuteCache = struct {
	sync.Mutex
	entries map[string]chartMinuteCacheEntry
	flights map[string]chan struct{}
}{entries: map[string]chartMinuteCacheEntry{}, flights: map[string]chan struct{}{}}

func fetchChartCacheContext(ctx context.Context, d *Deps, code, venue, period, from, to string, adjusted bool, now time.Time) (chartCacheResponse, string) {
	if !strings.HasSuffix(period, "m") || chartMinuteCacheTTL <= 0 || d == nil {
		return fetchChartCacheUncached(ctx, d, code, venue, period, from, to, adjusted, now)
	}
	if ctx.Err() != nil {
		return chartCacheResponse{}, "조회 취소"
	}
	key := strings.Join([]string{d.RustEngine, code, venue, period, from, to, strconv.FormatBool(adjusted)}, "|")
	chartMinuteCache.Lock()
	if e, ok := chartMinuteCache.entries[key]; ok && time.Since(e.at) < chartMinuteCacheTTL {
		chartMinuteCache.Unlock()
		return e.out, ""
	}
	flight := chartMinuteCache.flights[key]
	if flight == nil {
		flight = make(chan struct{}, 1)
		chartMinuteCache.flights[key] = flight
	}
	chartMinuteCache.Unlock()
	// Identical simultaneous reads wait for the first one instead of each
	// paging the provider; each waiter leaves on its own cancel/deadline.
	select {
	case flight <- struct{}{}:
		defer func() { <-flight }()
	case <-ctx.Done():
		return chartCacheResponse{}, "조회 취소"
	}
	chartMinuteCache.Lock()
	if e, ok := chartMinuteCache.entries[key]; ok && time.Since(e.at) < chartMinuteCacheTTL {
		chartMinuteCache.Unlock()
		return e.out, ""
	}
	chartMinuteCache.Unlock()
	out, failure := fetchChartCacheUncached(ctx, d, code, venue, period, from, to, adjusted, now)
	if failure == "" && out.Verified && out.Health != "query_failed" && out.Health != "unverified" {
		chartMinuteCache.Lock()
		if len(chartMinuteCache.entries) > 256 {
			chartMinuteCache.entries = map[string]chartMinuteCacheEntry{}
			chartMinuteCache.flights = map[string]chan struct{}{}
		}
		chartMinuteCache.entries[key] = chartMinuteCacheEntry{time.Now(), out}
		chartMinuteCache.Unlock()
	}
	return out, failure
}
func fetchChartCacheUncached(ctx context.Context, d *Deps, code, venue, period, from, to string, adjusted bool, now time.Time) (out chartCacheResponse, failure string) {
	started := time.Now()
	var coreElapsed time.Duration
	defer func() {
		if time.Since(started) >= time.Second {
			log.Printf("chart timing symbol=%s axis=%s period=%s as_of=%s total_ms=%d core_ms=%d provider_calls=%d health=%s", code, chartAxis(venue), period, now.UTC().Format(time.RFC3339Nano), time.Since(started).Milliseconds(), coreElapsed.Milliseconds(), out.ProviderCalls, out.Health)
		}
		if failure != "" {
			log.Printf("chart lookup failed symbol=%s axis=%s period=%s reason=%q", code, chartAxis(venue), period, failure)
			failure = "조회 실패"
		} else if note := chartCacheNote(out); note != "" {
			log.Printf("chart lookup incomplete symbol=%s axis=%s period=%s reason=%q", code, chartAxis(venue), period, note)
		}
	}()
	if d == nil || d.RustEngine == "" {
		return out, "core-engine 미설정"
	}
	end, err := chartDate(to, now)
	if err != nil {
		return out, "조회 종료일 오류"
	}
	// About 400 trading days: 239 MA240 warmup bars + about 160 visible bars.
	// Bound this further by each axis's verified calendar below.
	days := 600
	if strings.HasSuffix(period, "m") {
		days = 1
	}
	switch period {
	case "W":
		days = 365
	case "M":
		days = 1095
	case "Y":
		days = 7300
	}
	start, err := chartDate(from, end.AddDate(0, 0, -days))
	if err != nil {
		return out, "조회 시작일 오류"
	}
	if from == "" && !strings.HasSuffix(period, "m") {
		if reader, readErr := wtsCalendarForDeps(d).sessionSnapshot(); readErr == nil {
			start = chartVerifiedStart(reader, venue, period, start, end)
			if start.After(end) {
				return chartCacheResponse{Bars: []chartCacheBar{}, Health: "unverified", Reason: "calendar_unverified"}, ""
			}
		}
	}

	// A weekend/holiday must retain recent trading history. Use the existing
	// WTS artifact, never a weekday guess; its open dates bound the source minute grid.
	if from == "" && strings.HasSuffix(period, "m") {
		if reader, readErr := wtsCalendarForDeps(d).sessionSnapshot(); readErr == nil {
			count := 0
			openDates := 2
			// First 60m paint needs only the latest open date (at most 12
			// unified bars). Explicit-to drag pages retain the two-date window.
			// Before today's first complete hour, show only the previous open
			// date. Asking KIS for the empty current date repeats yesterday's
			// last page; earlier dates remain available through explicit-to drag.
			if period == "60m" && to == "" {
				openDates = 1
				windows, status := cacheTodayWindows(d, chartAxis(venue), now)
				if status != "available" && status != "closed_day" {
					openDates = 2
				}
				if status == "available" {
					first := now.Unix()
					for _, window := range windows {
						if window.Start < first {
							first = window.Start
						}
					}
					if now.Unix() < first+3600 {
						end = end.AddDate(0, 0, -1)
					}
				}
			}
			v := venue
			if v == "unified" {
				v = "nxt"
			}
			for day := end; day.After(end.AddDate(0, 0, -30)); day = day.AddDate(0, 0, -1) {
				entry, entryErr := reader.MarketLiveEntry("kr", v, day.Format("20060102"))
				if entryErr != nil {
					break
				}
				if entry.State == calendarConfirmedOpen || entry.State == calendarRuleOpen {
					start = day
					count++
					if count == openDates {
						if openDates == 1 {
							end = day
						}
						break
					}
				}
			}
		}
	}
	key := chartCacheKey{"kr", chartAxis(venue), code, period, adjusted, chartAxis(venue)}
	input := struct {
		Key     chartCacheKey `json:"key"`
		From    string        `json:"from"`
		To      string        `json:"to"`
		AsOf    string        `json:"as_of"`
		MinBars int           `json:"min_bars"`
		Control *minuteWire   `json:"control,omitempty"`
	}{key, start.Format("2006-01-02"), end.Format("2006-01-02"), now.UTC().Format(time.RFC3339), 1, nil}
	if entry, ok := ctx.Value(minuteContextKey{}).(*minuteEntry); ok {
		input.Control = &entry.wire
	}
	body, _ := json.Marshal(input)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(d.RustEngine, "/")+"/api/history-cache", bytes.NewReader(body))
	if err != nil {
		return out, "시세 조회 실패"
	}
	req.Header.Set("Content-Type", "application/json")
	coreStarted := time.Now()
	resp, err := httpClientFactory(30 * time.Second).Do(req)
	coreElapsed = time.Since(coreStarted)
	if err != nil {
		return out, "시세 조회 실패"
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		// The status stays in the operator log; the screen reason is short.
		log.Printf("history cache %v: HTTP %d", key, resp.StatusCode)
		return out, "시세 조회 실패"
	}
	if json.NewDecoder(resp.Body).Decode(&out) != nil || out.Key != key || out.Source != "KIS" || out.AsOf != input.AsOf || out.Bars == nil || out.Health == "" {
		return chartCacheResponse{}, "시세 응답 확인 실패"
	}

	previous := int64(0)
	minute := strings.HasSuffix(period, "m")
	firstPeriod, lastPeriod := chartPeriodDate(start, period), chartPeriodDate(end, period)
	for _, bar := range out.Bars {
		c := bar.Candle
		if !finiteQuoteNumber(c.Open) || !finiteQuoteNumber(c.High) || !finiteQuoteNumber(c.Low) || !finiteQuoteNumber(c.Close) || !finiteQuoteNumber(c.Volume) {
			return chartCacheResponse{}, "봉 확인 실패"
		}
		day := time.Unix(c.Ts, 0).UTC()
		if minute {
			day = time.Unix(c.Ts, 0).In(kstZone)
		}
		date := day.Format("2006-01-02")
		// D/W/M/Y timestamps are UTC date labels, not observation instants.
		future := date > now.In(kstZone).Format("2006-01-02")
		if minute {
			future = c.Ts > now.Unix()
		}
		periodDate := chartPeriodDate(day, period)
		if c.Ts <= previous || periodDate < firstPeriod || periodDate > lastPeriod || future || c.Low <= 0 || c.High < c.Open || c.High < c.Close || c.Low > c.Open || c.Low > c.Close || c.Volume < 0 || (bar.State != "Closed" && bar.State != "Forming") || (bar.State == "Closed" && bar.Settlement > now.Unix()) {
			return chartCacheResponse{}, "봉 확인 실패"
		}

		if minute && bar.QuotedAt != nil {
			quoted, err := time.Parse(time.RFC3339Nano, *bar.QuotedAt)
			minutes, parseErr := time.ParseDuration(period)
			if parseErr != nil || err != nil || quoted.Unix() < c.Ts || !quoted.Before(time.Unix(c.Ts, 0).Add(minutes)) || quoted.After(now) {
				return chartCacheResponse{}, "체결 시각 확인 실패"
			}
		}
		previous = c.Ts
	}
	if !out.Verified || out.Health == "query_failed" || out.Health == "unverified" {
		if minute && out.Health == "unverified" && out.Reason == "history_backfill_in_progress" {
			count := len(out.Bars)
			out.BackfillBars = &count
		}
		out.Bars = []chartCacheBar{}
	}
	return out, ""
}
func chartCacheNote(r chartCacheResponse) string {
	if r.Verified && r.Health == "healthy" {
		return ""
	}
	return "시세 캐시 미확보: " + r.Health + func() string {
		if r.Reason != "" {
			return " (" + r.Reason + ")"
		}
		return ""
	}()
}

// The shared diagnostic remains intact for its other consumers. KR display
// endpoints expose a short status and retain the original in diagnostic fields.
func chartCacheDisplayNote(r chartCacheResponse) string {
	if r.BackfillBars != nil {
		return "과거 봉 채우는 중"
	}
	if r.Verified && r.Health == "healthy" {
		return ""
	}
	if r.Health == "gap" || (r.Health == "provider_not_provided" && len(r.Bars) > 0) {
		return "일부 데이터 없음"
	}
	if r.Health == "provider_not_provided" {
		return "공급사 데이터 없음"
	}
	if strings.HasPrefix(r.Reason, "calendar_") {
		return "장 달력 확인 중"
	}
	return "조회 실패"
}

// Cut only explicitly unverified entries, not dates before calendar coverage.
// Before NXT launched, UN uses KRX alone (same boundary as core expectations).
// period bars must not include an unverified prefix of their week/month/year.
func chartVerifiedStart(reader LiveCalendarReader, venue, period string, start, end time.Time) time.Time {
	// Admission readers deliberately hide unverified rows. The WTS snapshot
	// retains the distinction between an absent date and an explicit rejection.
	snapshot, ok := reader.(wtsCalendarSnapshot)
	if !ok {
		return start
	}
	venues := []string{venue}
	if venue == "unified" {
		venues = []string{"krx", "nxt"}
	}
	for day := end; !day.Before(start); day = day.AddDate(0, 0, -1) {
		for _, v := range venues {
			if venue == "unified" && v == "nxt" && day.Before(time.Date(2025, 3, 4, 0, 0, 0, 0, time.UTC)) {
				continue
			}
			if entry, exists := snapshot[[3]string{"kr", v, day.Format("20060102")}]; exists && entry.State == calendarUnverified {
				start = day.AddDate(0, 0, 1)
				// Advance to a whole period only when the calendar cut the window.
				for !start.After(end) && ((period == "W" && start.Weekday() != time.Monday) ||
					(period == "M" && start.Day() != 1) ||
					(period == "Y" && (start.Month() != time.January || start.Day() != 1))) {
					start = start.AddDate(0, 0, 1)
				}
				return start
			}
		}
	}
	return start
}
func chartCacheFacts(r chartCacheResponse) engineSeriesFacts {
	f := engineSeriesFacts{CurrentBarState: "not_expected", StateAsOf: r.AsOf, CurrentBarSource: "history-cache:KIS", ProviderFinality: "unknown", ExpectedSourceAxis: expectedDomesticAxis(venueForMarket(r.Key.Axis))}
	if note := chartCacheNote(r); note != "" {
		f.EmptyReason = chartCacheDisplayNote(r)
		f.EmptyKind = "cache_unavailable"
		f.ProviderErrorClass, f.ProviderErrorMessage = r.Health, r.Reason
		if r.Health == "query_failed" || r.Health == "unverified" {
			f.EmptyKind = "query_failed"
		}
		if r.BackfillBars != nil {
			f.EmptyKind = "history_backfill"
			f.BackfillBars = r.BackfillBars
		}
	}
	for _, b := range r.Bars {
		if b.State == "Forming" && b.CurrentBar {
			ts := b.Candle.Ts
			f.CurrentBarTs = &ts
			f.CurrentBarState = "present"
			f.CurrentBarFinality = "forming"
			f.ProviderFinality = "forming"
		}
	}
	if len(r.Bars) > 0 {
		f.LatestBarDate = time.Unix(r.Bars[len(r.Bars)-1].Candle.Ts, 0).UTC().Format("20060102")
		if strings.HasSuffix(r.Key.Timeframe, "m") {
			f.LatestBarDate = time.Unix(r.Bars[len(r.Bars)-1].Candle.Ts, 0).In(kstZone).Format("20060102")
		}
		f.TradingDate = f.LatestBarDate
	}
	return f
}
func chartCachePayload(r chartCacheResponse, fetchError, venue, period string, bars []minuteOutCandle) fiber.Map {
	out := fiber.Map{"source": "history-cache:KIS", "venue": venue, "period": period, "candles": bars, "error": fetchError, "cache_health": r.Health, "cache_verified": r.Verified, "cache_reason": r.Reason, "continuity": r.Continuity, "as_of": r.AsOf, "empty_reason": chartCacheDisplayNote(r), "empty_kind": "cache_unavailable", "feed_overlay": false}
	if fetchError != "" {
		out["empty_reason"] = fetchError
	}
	seriesFactsJSON(chartCacheFacts(r), out)
	if fetchError != "" {
		out["empty_reason"] = fetchError
		out["empty_kind"] = "fetch_failed"
	}
	return out
}
func chartCacheMinutes(r chartCacheResponse) []minuteOutCandle {
	out := make([]minuteOutCandle, 0, len(r.Bars))
	for _, b := range r.Bars {
		finality := "final"
		if b.State != "Closed" {
			finality = "forming"
		}
		c := b.Candle
		out = append(out, minuteOutCandle{Ts: c.Ts, O: c.Open, H: c.High, L: c.Low, C: c.Close, V: c.Volume, Finality: finality, CaptureCoverage: "complete", Source: "KIS"})
	}
	return out
}
