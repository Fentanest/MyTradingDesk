package handlers

import (
	"bytes"
	"encoding/json"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/intraday"
)

// ChartSeriesFacts carries decoded core facts. Market adapters own wire names
// and source policy; rendering cannot promote provisional history to current.
type ChartSeriesFacts struct {
	TodayContext        map[string]any     `json:"-"`
	MinuteDisplay       json.RawMessage    `json:"-"`
	BackfillBars        *int               `json:"backfill_bars,omitempty"`
	Intraday            intraday.Transport `json:"-"`
	PersistenceCoverage json.RawMessage    `json:"persistence_coverage"`
	// 왜 0행인가. 행이 있으면 엔진이 null 을 준다.
	EmptyReason string `json:"empty_reason"`
	// 사유의 **기계 분기 어휘** — fetch_failed|window|not_ingested|axis_empty.
	// 미장 경로(`market_overseas_chart.go`)와 같은 표다.
	EmptyKind string `json:"empty_kind"`
	// 이 축이 아는 가장 최근 봉(YYYYMMDD)과 오늘까지의 캘린더 일수.
	// count>0 인데 계열이 얼어 있는 경우는 empty_reason 이 잡지 못한다.
	LatestBarDate            string          `json:"latest_bar_date"`
	AxisStaleDays            *int64          `json:"axis_stale_days"`
	CurrentBarState          string          `json:"current_bar_state"`
	CurrentBarTs             *int64          `json:"current_bar_ts"`
	ExpectedBucket           string          `json:"expected_bucket"`
	StateAsOf                string          `json:"state_as_of"`
	RetryAt                  string          `json:"retry_at"`
	ProviderFailureReason    *string         `json:"provider_failure_reason"`
	ProviderRetryAfter       *string         `json:"provider_retry_after"`
	ProviderPrefixRetryAfter *string         `json:"provider_prefix_retry_after"`
	ProviderMissingRange     json.RawMessage `json:"provider_missing_range"`
	CurrentBarSource         string          `json:"current_bar_source"`
	// N0 exact 관측성. Rust가 만든 enum/축/거래일을 Gateway가 재해석하지 않고
	// 통과시키며, md:last 시드가 성공해도 provider 레그 결과는 그대로 보존한다.
	TradingDate          string          `json:"trading_date"`
	ExpectedSourceAxis   string          `json:"expected_source_axis"`
	LiveLegOutcome       string          `json:"live_leg_outcome"`
	LiveLegRows          int             `json:"live_leg_rows"`
	SkippedReason        string          `json:"skipped_reason"`
	ProviderErrorClass   string          `json:"provider_error_class"`
	ProviderErrorMessage string          `json:"provider_error_message"`
	CurrentBarFinality   string          `json:"current_bar_finality"`
	ProviderFinality     string          `json:"provider_finality"`
	ProviderCapturedAt   string          `json:"provider_captured_at"`
	PeriodSeed           json.RawMessage `json:"period_seed"`
	CurrentBarCoverage   string          `json:"current_bar_capture_coverage"`
}

func chartGapReason(class string) *string {
	if class != "gap" && class != "range_incomplete" {
		return nil
	}
	note := "일부 구간을 받지 못했습니다"
	return &note
}
func chartSeriesNotice(out fiber.Map, count int) {
	if count > 0 {
		if _, ok := out["empty_reason"].(string); ok {
			out["empty_reason"] = ""
		}
	}
	if note := chartGapReason(asString(out["provider_error_class"])); note != nil {
		out["provider_failure_reason"] = *note
	}
}

func normalizeProviderFinality(value string) string {
	switch strings.TrimSpace(value) {
	case "forming", "provisional", "final", "unknown":
		return strings.TrimSpace(value)
	default:
		return "unknown"
	}
}

// Used by both domestic period/cache responses and overseas period/minute responses.
func chartSeriesFactsJSON(f ChartSeriesFacts, out fiber.Map) {
	intraday.Attach(out, f.Intraday)
	out["persistence_coverage"] = normalizePersistenceCoverage(f.PersistenceCoverage)
	out["empty_reason"] = f.EmptyReason
	out["empty_kind"] = f.EmptyKind
	out["current_bar_state"] = f.CurrentBarState
	out["current_bar_ts"] = f.CurrentBarTs
	out["expected_bucket"] = f.ExpectedBucket
	out["state_as_of"] = f.StateAsOf
	out["retry_at"] = f.RetryAt
	out["current_bar_source"] = f.CurrentBarSource
	out["trading_date"] = f.TradingDate
	out["expected_source_axis"] = f.ExpectedSourceAxis
	out["live_leg_outcome"] = f.LiveLegOutcome
	out["live_leg_rows"] = f.LiveLegRows
	out["skipped_reason"] = f.SkippedReason
	out["provider_error_class"] = f.ProviderErrorClass
	out["provider_error_message"] = f.ProviderErrorMessage
	out["current_bar_finality"] = f.CurrentBarFinality
	out["provider_finality"] = normalizeProviderFinality(f.ProviderFinality)
	out["provider_captured_at"] = func() any {
		if strings.TrimSpace(f.ProviderCapturedAt) == "" {
			return nil
		}
		return f.ProviderCapturedAt
	}()
	if seed := bytes.TrimSpace(f.PeriodSeed); len(seed) > 0 && string(seed) != "null" {
		out["period_seed"] = f.PeriodSeed
	} else {
		out["period_seed"] = nil
	}
	out["current_bar_capture_coverage"] = f.CurrentBarCoverage
}

// chartSeriesView is wire-shape input, not acquisition policy. In particular,
// current-row authority and persistence coverage arrive as independent facts.
type chartSeriesView struct {
	Facts     *ChartSeriesFacts
	FactsJSON func(ChartSeriesFacts, fiber.Map)
	Failure   *string
	Count     bool
}

// All chart routes assemble the decoded rows through this projection. Legacy
// key presence/nullability is explicit; no authority is inferred from count.
func renderChartSeries[T any](rows []T, fields fiber.Map, view chartSeriesView) fiber.Map {
	if rows == nil {
		rows = []T{}
	}
	fields["candles"] = rows
	if view.Count {
		fields["count"] = len(rows)
	}
	if view.Facts != nil {
		view.FactsJSON(*view.Facts, fields)
	}
	if view.Failure != nil {
		fields["error"] = *view.Failure
		chartSeriesEmptyFailure(fields, len(rows), *view.Failure)
	}
	chartSeriesNotice(fields, len(rows))
	return fields
}

// The decoder supplies the current-row predicate. A provisional historical
// row is never current merely because it is the last row in the response.
func chartCurrentRow[T any](rows []T, current func(T) bool) *T {
	for i := len(rows) - 1; i >= 0; i-- {
		if current(rows[i]) {
			row := rows[i]
			return &row
		}
	}
	return nil
}

// The composite decoder has no provider correction-end proof. Its legacy
// current fields are nullable, unlike the provider/cache response's strings.
func compositeMinuteFactsJSON(f ChartSeriesFacts, out fiber.Map) {
	out["current_bar_state"] = f.CurrentBarState
	out["current_bar_ts"] = f.CurrentBarTs
	for key, value := range map[string]string{
		"current_bar_source": f.CurrentBarSource, "current_bar_finality": f.CurrentBarFinality,
		"current_bar_capture_coverage": f.CurrentBarCoverage,
	} {
		out[key] = nil
		if f.CurrentBarTs != nil {
			out[key] = value
		}
	}
	out["provider_finality"] = normalizeProviderFinality(f.ProviderFinality)
	out["provider_captured_at"] = nil
	if f.ProviderCapturedAt != "" {
		out["provider_captured_at"] = f.ProviderCapturedAt
	}
}

func applyCurrentMinuteFacts(facts *ChartSeriesFacts, current *minuteOutCandle) {
	if current == nil || krCacheExpired(facts.Intraday) {
		return
	}
	facts.CurrentBarState = "present"
	facts.CurrentBarTs = &current.Ts
	facts.CurrentBarSource = current.Source
	facts.CurrentBarFinality = current.Finality
	facts.CurrentBarCoverage = current.CaptureCoverage
}

// Decoder legs are ordered by authority (cache, correction, live). This same
// merge/state plan also handles a sole authoritative provider leg. Completeness
// and finality are row facts; source availability never grants either proof.
type minuteSeriesLeg struct {
	Rows                               []minuteOutCandle
	Available, Required, RepairPartial bool
	// FinalAuthority: 이 레그의 `Finality == "final"` 행은 같은 Ts 에 대해 뒤
	// 레그가 덮지 않는다. 직접 조회한 확정 N분봉이 1분 피드 집계·보정 봉으로
	// 바뀌지 않게 하려는 것이며, 형성 중 버킷은 권위가 없어 그대로 오버레이된다.
	// 권위 레그는 뒤 레그보다 먼저 와야 한다(현재 store→correction→feed 순서).
	FinalAuthority  bool
	Source, Failure string
}
type minuteSeriesWindow struct {
	Limit          int
	From, To, Days string
	DateOf         func(time.Time) string
	RangeDate      func(time.Time) string
}
type minuteSeriesProjection struct {
	Rows            []minuteOutCandle
	Current         *minuteOutCandle
	Source          string
	Failed, Partial bool
}

func projectMinuteSeries(legs []minuteSeriesLeg, window minuteSeriesWindow) minuteSeriesProjection {
	merged := make(map[int64]minuteOutCandle)
	finalBars := make(map[int64]bool)
	sources := []string{}
	required, available := 0, 0
	view := minuteSeriesProjection{}
	for _, leg := range legs {
		if leg.Required {
			required++
			if leg.Available {
				available++
			} else {
				view.Partial = true
			}
		}
		if leg.Failure != "" {
			view.Partial = true
		}
		if leg.Available && leg.Source != "" {
			sources = append(sources, leg.Source)
		}
		legFinal := make(map[int64]bool)
		for _, row := range leg.Rows {
			if finalBars[row.Ts] {
				continue
			}
			if leg.RepairPartial {
				prior, found := merged[row.Ts]
				row = feedMinuteBarWithProviderCorrection(prior, row, found)
			}
			merged[row.Ts] = row
			if leg.FinalAuthority && row.Finality == "final" {
				legFinal[row.Ts] = true
			}
		}
		for ts := range legFinal {
			finalBars[ts] = true
		}
	}
	view.Failed = required > 0 && available == 0
	view.Source = strings.Join(sources, "+")
	if view.Source == "" {
		view.Source = "none"
	}
	view.Rows = make([]minuteOutCandle, 0, len(merged))
	for _, row := range merged {
		if window.RangeDate != nil {
			date := window.RangeDate(time.Unix(row.Ts, 0))
			if window.From != "" && date < window.From || window.To != "" && date > window.To {
				continue
			}
		}
		view.Rows = append(view.Rows, row)
	}
	view.Rows = selectChartMinuteRows(view.Rows, window.Limit, window.From, window.To, window.Days, window.DateOf)
	view.Current = currentMinuteBar(view.Rows)
	return view
}

// Only legacy wire shape/provenance differs here. Availability, current-row
// authority and HTTP failure are assembled once from the projection plus the
// decoder's provider/calendar fallback facts; handlers do not recalculate them.
type minuteSeriesResponseFormat struct {
	FactsJSON                                     func(ChartSeriesFacts, fiber.Map)
	SourceFallback                                string
	ErrorKey, QueryFailedKey, PartialKey, NoteKey string
}

var minuteSeriesResponseFormats = map[string]minuteSeriesResponseFormat{
	"kr": {FactsJSON: seriesFactsJSON, SourceFallback: "history-cache:KIS", ErrorKey: "error"},
	"us": {FactsJSON: compositeMinuteFactsJSON, QueryFailedKey: "query_failed", PartialKey: "partial", NoteKey: "note"},
}

type minuteSeriesResponseFacts struct {
	Chart      ChartSeriesFacts
	Failure    string
	EmptyNotes []string
}

func renderMinuteSeries(view minuteSeriesProjection, fields fiber.Map, input minuteSeriesResponseFacts, format minuteSeriesResponseFormat) (fiber.Map, int) {
	source := view.Source
	if source == "none" && format.SourceFallback != "" {
		// A single-provider route historically labels its provenance even when
		// unavailable; this does not grant rows, completeness or current proof.
		source = format.SourceFallback
	}
	fields["source"] = source
	applyCurrentMinuteFacts(&input.Chart, view.Current)
	payload := renderChartSeries(view.Rows, fields, chartSeriesView{Facts: &input.Chart, FactsJSON: format.FactsJSON})
	if format.ErrorKey != "" {
		payload[format.ErrorKey] = input.Failure
		chartSeriesEmptyFailure(payload, len(view.Rows), input.Failure)
	}
	if format.QueryFailedKey != "" {
		payload[format.QueryFailedKey] = view.Failed
	}
	if format.PartialKey != "" {
		payload[format.PartialKey] = view.Partial
	}
	if format.NoteKey != "" {
		payload[format.NoteKey] = ""
		if len(view.Rows) == 0 {
			payload[format.NoteKey] = strings.Trim(strings.Join(input.EmptyNotes, " / "), " / ")
		}
	}
	status := chartSeriesHTTPStatus(input.Failure, input.Chart.EmptyKind, len(view.Rows))
	if view.Failed && len(view.Rows) == 0 && !isClientCancelFailure(input.Failure) {
		status = fiber.StatusBadGateway
	}
	return payload, status
}
