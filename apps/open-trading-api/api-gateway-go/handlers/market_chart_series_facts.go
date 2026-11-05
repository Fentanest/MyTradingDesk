package handlers

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/intraday"
)

// ChartSeriesFacts carries decoded core facts. Market adapters own wire names
// and source policy; rendering cannot promote provisional history to current.
type ChartSeriesFacts struct {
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
