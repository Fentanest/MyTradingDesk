package handlers

// Daily-close trading-day adapter. This is deliberately separate from the live
// snapshot gate (`marketdata.FromTradingDay`): the live gate uses the current or
// upcoming session day, while the daily-close reader needs the **most recent
// confirmed (or current) daily row**. At midnight, on weekends and on holidays
// that is the previous verified trading day; during a verified session it is
// today.
//
// The source is the same WTS domestic calendar that feeds ProjectMarketSession
// and the core session authority. Unknown or missing dates are never treated as
// holidays: walking backwards stops at the first missing/unverified entry and
// reports no evidence, so a Friday close can never stand in for an unreported
// Monday.

import (
	"strings"
	"time"
)

const krTradingZone = "Asia/Seoul"

// lastConfirmedKRTradingDay reads the WTS calendar and returns the daily-close
// trading day. The second result is false when the calendar is unavailable or
// the day before the first verified open day cannot be established.
func lastConfirmedKRTradingDay(d *Deps, now time.Time) (string, bool) {
	if d == nil {
		return "", false
	}
	reader, err := wtsCalendarForDeps(d).sessionSnapshot()
	if err != nil {
		return "", false
	}
	days, ok := reader.(wtsCalendarSnapshot)
	if !ok {
		return "", false
	}
	return confirmedKRTradingDay(days, now)
}

// confirmedKRTradingDay is the pure calendar decision. During a verified session
// (08:00 onward) an open today is the current daily row; otherwise the latest
// verified open day strictly before today is used. Closed today skips to the
// previous open day. Unknown/missing entries stop the walk.
func confirmedKRTradingDay(days wtsCalendarSnapshot, now time.Time) (string, bool) {
	local := now.In(kstZone)
	today := local.Format("20060102")
	if local.Hour()*3600+local.Minute()*60+local.Second() >= krFirstSessionBoundarySeconds {
		entry, ok := days[[3]string{"kr", "krx", today}]
		switch {
		case !ok || entry.State == calendarUnverified:
			return "", false
		case krCalendarDayOpen(entry):
			return krISODay(today), true
		case krCalendarDayClosed(entry):
			return latestKROpenDayBefore(days, today)
		default:
			return "", false
		}
	}
	return latestKROpenDayBefore(days, today)
}

const krFirstSessionBoundarySeconds = 8 * 3600 // contracts/domestic-session-contract.json nxt_pre_open

// latestKROpenDayBefore walks one calendar day at a time. A verified closed day is
// skipped; an unverified or missing day ends the walk with no evidence.
func latestKROpenDayBefore(days wtsCalendarSnapshot, today string) (string, bool) {
	day, err := time.ParseInLocation("20060102", today, kstZone)
	if err != nil {
		return "", false
	}
	for step := 1; step <= 31; step++ {
		date := day.AddDate(0, 0, -step).Format("20060102")
		entry, ok := days[[3]string{"kr", "krx", date}]
		if !ok || entry.State == calendarUnverified {
			return "", false
		}
		if krCalendarDayOpen(entry) {
			return krISODay(date), true
		}
		if !krCalendarDayClosed(entry) {
			return "", false
		}
	}
	return "", false
}

func krCalendarDayAdmitted(entry marketCalendarLedgerEntry, confirmed, rule string) bool {
	switch entry.State {
	case confirmed:
		return !officialTagged(entry) || officialAdmitted(entry)
	case rule:
		return officialAdmitted(entry) || mcalAdmitted(entry)
	}
	return false
}

// krCalendarDayOpen mirrors the admission rules already used by
// previousKRXTradingDayKST and ProjectMarketSession: an official-tagged entry
// that is not admitted is not a fact, and a rule-projected open day counts only
// with official or imported-calendar admission.
func krCalendarDayOpen(entry marketCalendarLedgerEntry) bool {
	return krCalendarDayAdmitted(entry, calendarConfirmedOpen, calendarRuleOpen)
}

// krCalendarDayClosed mirrors the open-side admission rules: an official-tagged
// holiday that is not admitted is not a fact, and a rule-projected closed day
// counts only with official or imported-calendar admission.
func krCalendarDayClosed(entry marketCalendarLedgerEntry) bool {
	return krCalendarDayAdmitted(entry, calendarConfirmedClosed, calendarRuleClosed)
}

func krISODay(date string) string {
	day, ok := parseKSTDate(date)
	if !ok {
		return ""
	}
	return day.Format("2006-01-02")
}

func parseKSTDate(value string) (time.Time, bool) {
	raw := strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(value), "-", ""), "/", "")
	if len(raw) != 8 {
		return time.Time{}, false
	}
	day, err := time.ParseInLocation("20060102", raw, kstZone)
	if err != nil {
		return time.Time{}, false
	}
	return day, true
}
