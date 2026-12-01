package handlers

// N18-A1/F exposes only whether the additional KRX aftermarket data contract is
// known. It is read-only metadata and never grants session or order authority.

import (
	"strings"
	"time"
)

const (
	domesticAftermarketFactRevision = "n18-broker-facts-20260919"
	domesticAftermarketEffective    = "20260914"
)

type DomesticAftermarketSupport struct {
	SchemaVersion int     `json:"schema_version"`
	Scope         string  `json:"scope"`
	FactRevision  string  `json:"fact_revision"`
	EffectiveFrom string  `json:"effective_from"`
	TradingDate   *string `json:"trading_date"`
	State         string  `json:"state"`
	Reason        string  `json:"reason"`
}

func domesticAftermarketSupport(rawDate string, calendarVerified bool) *DomesticAftermarketSupport {
	date, valid := normalizeAuthoritativeTradingDate(rawDate)
	out := &DomesticAftermarketSupport{
		SchemaVersion: 1,
		Scope:         "krx_aftermarket_extension",
		FactRevision:  domesticAftermarketFactRevision,
		EffectiveFrom: domesticAftermarketEffective,
		State:         "unavailable",
		Reason:        "calendar_unverified",
	}
	if valid {
		out.TradingDate = &date
	}
	if !valid || !calendarVerified {
		return out
	}
	if date < domesticAftermarketEffective {
		out.State = "not_effective"
		out.Reason = "before_effective_date"
		return out
	}
	out.Reason = "contracts_pending"
	return out
}

func normalizeAuthoritativeTradingDate(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	format := "20060102"
	if len(raw) == 10 {
		format = "2006-01-02"
	}
	parsed, err := time.Parse(format, raw)
	if err != nil || parsed.Format(format) != raw {
		return "", false
	}
	return parsed.Format("20060102"), true
}

// Availability is evidence about this display response, never order authority.
// Keep the capability producer separate: calendar eligibility alone cannot
// certify an aftermarket close. The only signal is observed J minute rows inside
// the official KRX after-market window (16:00~20:00 from 2026-09-14); without
// them the state stays unavailable/data_unavailable (not applied).
func domesticAftermarketDisplaySupport(bars []dailyLiveCandle) *DomesticAftermarketSupport {
	if len(bars) == 0 {
		return domesticAftermarketSupport("", false)
	}
	last := bars[len(bars)-1]
	out := domesticAftermarketSupport(last.Date, true)
	if out.State == "not_effective" {
		return out
	}
	out.Reason = "data_unavailable"
	if last.DailyDisplay == nil {
		return out
	}
	// Only a real lookup failure stays data_unavailable. "No aftermarket trade (yet)", an
	// acquisition still running and a date beyond the provider range are normal states.
	switch reason := last.DailyDisplay.Reason; {
	case reason == "" && last.DailyDisplay.AfterClose != nil:
		out.State, out.Reason = "available", "applied"
	case reason == "장후 거래 아직 없음" || reason == "장후 거래 없음":
		out.Reason = "no_aftermarket_trades"
	case reason == "미확보(불러오는 중)":
		out.Reason = "pending"
	case reason == dailyU9OutOfProviderRange:
		out.Reason = "out_of_provider_range"
	}
	return out
}
