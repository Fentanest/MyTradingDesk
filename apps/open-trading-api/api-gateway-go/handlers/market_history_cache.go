// SPLIT-P3C: KR chart transport for the core-owned KIS history cache.
package handlers

import (
	"context"
	"encoding/json"
	"github.com/gofiber/fiber/v2"
	"log"
	"strings"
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
	observedAt *string // Successful provider observation; not a native trade clock.
	Candle     struct {
		Ts     int64   `json:"ts"`
		Open   float64 `json:"open"`
		High   float64 `json:"high"`
		Low    float64 `json:"low"`
		Close  float64 `json:"close"`
		Volume float64 `json:"volume"`
	} `json:"candle"`
	// ProviderReceived: the provider delivered this very bar in this call.
	ProviderReceived *bool   `json:"provider_received"`
	State            string  `json:"state"`
	CurrentBar       bool    `json:"current_bar"`
	Settlement       int64   `json:"settlement_at"`
	QuotedAt         *string `json:"quoted_at,omitempty"`
	BarObservedAt    *string `json:"bar_observed_at,omitempty"`
}
type chartObservationRevision struct {
	CoreEpoch uint64 `json:"core_epoch"`
	Serial    uint64 `json:"serial"`
}

// windowObservationRevision is the N22 after_window_source_v1 identity of one whole-window
// observation (docs/after-window-observation-contract.md). Counter is a uint64 decimal string.
type windowObservationRevision struct {
	Contract    string `json:"contract"`
	Lineage     string `json:"lineage"`
	Window      string `json:"window"`
	View        string `json:"view"`
	Counter     string `json:"counter"`
	Fingerprint string `json:"fingerprint"`
}
type chartCacheResponse struct {
	staleDailyThrough int64             // Unrefreshed tail may still display its price, but is not prior-close evidence.
	CacheObservedAt   *string           `json:"cache_observed_at,omitempty"`
	Acquisition       *chartAcquisition `json:"chart_acquisition,omitempty"`
	HTTPStatus        int               `json:"-"`
	DeskChartResponse json.RawMessage   `json:"desk_chart_response"`
	MinuteDisplay     json.RawMessage   `json:"minute_display"`
	BackfillBars      *int              `json:"-"` // Rows received before an interrupted history query ended.
	ProviderCalls     int               `json:"provider_calls"`
	// LatestReceived: the core states the newest returned bar was itself delivered in
	// this call, with the receipt time of the page that carried it. Absent otherwise.
	LatestReceived *struct {
		Ts int64  `json:"ts"`
		At string `json:"at"`
	} `json:"latest_received"`
	// ObservationRevision: monotonic adoption order issued by core inside the coordinate
	// owner permit when this call adopted at least one received bar into the window.
	ObservationRevision *chartObservationRevision `json:"observation_revision,omitempty"`
	// WindowObservation: N22 identity of the whole after-hours window, only on a verified answer.
	WindowObservation *windowObservationRevision `json:"window_observation,omitempty"`
	// Internal diagnostic, separate from the history reason used in display notes.
	ObservationRevisionError string `json:"observation_revision_error,omitempty"`
	// Bars this call received from the provider (stored bars served back are not
	// counted). Absent from older cores: then only the health tells a failed refresh.
	ProviderBars *int                   `json:"provider_bars"`
	Key          chartCacheKey          `json:"key"`
	Source       string                 `json:"source"`
	AsOf         string                 `json:"as_of"`
	Bars         []chartCacheBar        `json:"bars"`
	Health       string                 `json:"health"`
	Verified     bool                   `json:"verified"`
	Reason       string                 `json:"reason"`
	Continuity   []chartCacheContinuity `json:"continuity"`
	// failureLogged: the read layer already wrote this failure (serveChartSeries);
	// chart entries log only the failures it could not classify by itself.
	failureLogged bool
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

func fetchChartCacheContext(ctx context.Context, d *Deps, code, venue, period, from, to string, adjusted bool, now time.Time) (chartCacheResponse, string) {
	return fetchChartCacheUncached(ctx, d, code, venue, period, from, to, adjusted, now)
}
func fetchChartCacheUncached(ctx context.Context, d *Deps, code, venue, period, from, to string, adjusted bool, now time.Time) (out chartCacheResponse, failure string) {
	started := time.Now()
	var coreElapsed time.Duration
	defer func() {
		if time.Since(started) >= time.Second {
			log.Printf("chart timing symbol=%s axis=%s period=%s as_of=%s total_ms=%d core_ms=%d provider_calls=%d health=%s", code, chartAxis(venue), period, now.UTC().Format(time.RFC3339Nano), time.Since(started).Milliseconds(), coreElapsed.Milliseconds(), out.ProviderCalls, out.Health)
		}
		if isClientCancelFailure(failure) {
			return
		}
		if failure != "" {
			if !out.failureLogged {
				log.Printf("chart lookup failed symbol=%s axis=%s period=%s reason=%q", code, chartAxis(venue), period, failure)
			}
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
	// The request range is independent of calendar admission.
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
	key := chartCacheKey{"kr", chartAxis(venue), code, period, adjusted, chartAxis(venue)}
	input := planChartRequest(ctx, key, start, end, now)
	coreStarted := time.Now()
	out, failure = serveChartSeriesCached(ctx, d, input, now)
	coreElapsed = time.Since(coreStarted)
	return out, failure
}
func chartCacheNote(r chartCacheResponse) string {
	if r.Acquisition != nil && r.Acquisition.State == "partial" {
		return ""
	}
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
	if r.Acquisition != nil && r.Acquisition.State == "partial" {
		return "불러오는 중"
	}
	if r.Reason == "history_consumer_expired" {
		return "조회 시간이 지나 일부 자료만 받았습니다"
	}
	if r.Reason == "history_call_budget_exhausted" {
		return "일부 자료를 받았습니다. 다시 조회해 주세요"
	}
	if r.Reason == "history_backfill_in_progress" {
		return "과거 봉 채우는 중"
	}
	if r.Health == "query_failed" {
		return "조회 실패"
	}
	if len(r.Bars) > 0 || (r.Verified && r.Health == "healthy") {
		return ""
	}
	if r.Health == "provider_not_provided" {
		return "공급사 데이터 없음"
	}
	return "데이터 없음"
}

func chartCacheFacts(r chartCacheResponse) engineSeriesFacts {
	f := engineSeriesFacts{CurrentBarState: "not_expected", StateAsOf: r.AsOf, CurrentBarSource: "history-cache:KIS", ProviderFinality: "unknown", ExpectedSourceAxis: expectedDomesticAxis(venueForMarket(r.Key.Axis))}
	if note := chartCacheNote(r); note != "" {
		if len(r.Bars) == 0 {
			f.EmptyReason = chartCacheDisplayNote(r)
		}
		f.EmptyKind = "cache_unavailable"
		f.ProviderErrorClass, f.ProviderErrorMessage = r.Health, r.Reason
		if r.Health == "query_failed" {
			f.EmptyKind = "query_failed"
		}
		if r.BackfillBars != nil {
			f.EmptyKind = "history_backfill"
			f.BackfillBars = r.BackfillBars
		}
	}
	f.ProviderFailureReason = chartGapReason(r.Health)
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
	chartSeriesNotice(out, len(bars))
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
		out = append(out, minuteOutCandle{Ts: c.Ts, O: c.Open, H: c.High, L: c.Low, C: c.Close, V: c.Volume, Finality: finality, CaptureCoverage: "complete", Source: r.Source})
	}
	return out
}
