package handlers

// Shared session-trading-day adapter. The US market derives its trading day from
// the ET session timetable alone; the KR market uses the same WTS domestic
// calendar that feeds ProjectMarketSession and the core session authority.
//
// Why the KR adapter keeps the previous day's session: the KR trading day starts
// at the contract's first boundary (nxt_pre_open, 08:00 KST), not at midnight.
// Between the last session's close and the next 08:00 the latest verified trading
// day is still the previous one, so a previous session's snapshot is the latest
// valid value instead of disappearing at 00:00. Weekends and holidays resolve to
// the latest verified open day the same way. Unknown calendar evidence is never
// guessed: the model's Current stays empty and consumers fall back to recv_ts
// freshness (fail-closed).

import (
	"strconv"
	"strings"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
)

const (
	krTradingZone              = "Asia/Seoul"
	krFirstSessionBoundarySecs = 8 * 3600 // contracts/domestic-session-contract.json nxt_pre_open
)

// tradingDayModelFor builds the market adapter for one evaluation instant. Build
// it once per request and reuse it for every snapshot in that request.
func tradingDayModelFor(d *Deps, market string, now time.Time) marketdata.TradingDayModel {
	if market == "us" {
		return marketdata.USSessionTradingDayModel(now)
	}
	return krTradingDayModel(d, now)
}

func krTradingDayModel(d *Deps, now time.Time) marketdata.TradingDayModel {
	model := marketdata.TradingDayModel{Zone: krTradingZone, FromLocal: krTradingDayFromLocal}
	if d != nil {
		if reader, err := wtsCalendarForDeps(d).sessionSnapshot(); err == nil {
			if snapshot, ok := reader.(wtsCalendarSnapshot); ok {
				if day, ok := currentKRTradingDay(snapshot, now); ok {
					model.Current = day
					return model
				}
			}
		}
	}
	// The calendar is missing or does not verify today's date. Keep the previous
	// KR contract rather than inventing a trading day: the snapshot's KST date is
	// compared with today's KST date. The session-day rollover only applies when
	// the calendar supplied the latest verified day.
	model.Current = krISODay(marketdata.TodayKST(now))
	model.FromLocal = krDateOnlyTradingDay
	return model
}

func krDateOnlyTradingDay(date, _ string) (string, bool) {
	day, ok := parseKSTDate(date)
	if !ok {
		return "", false
	}
	return day.Format("2006-01-02"), true
}

// currentKRTradingDay returns the latest verified KR trading day whose session
// day is in effect at now. Before the 08:00 boundary, and on closed/unknown
// dates, that is the latest verified open day strictly before today.
func currentKRTradingDay(days wtsCalendarSnapshot, now time.Time) (string, bool) {
	local := now.In(kstZone)
	today := local.Format("20060102")
	if local.Hour()*3600+local.Minute()*60+local.Second() >= krFirstSessionBoundarySecs {
		entry, ok := days[[3]string{"kr", "krx", today}]
		switch {
		case !ok || entry.State == calendarUnverified:
			// The date's evidence is missing or unverified. Do not guess today
			// open or closed; consumers fall back to recv_ts freshness.
			return "", false
		case krCalendarDayOpen(entry):
			return krISODay(today), true
		case entry.State == calendarConfirmedClosed || entry.State == calendarRuleClosed:
			return latestKROpenDayBefore(days, today)
		default:
			return "", false
		}
	}
	return latestKROpenDayBefore(days, today)
}

// krTradingDayFromLocal maps a KR snapshot's local wall clock to its session
// trading day. All KR venues run inside one KST calendar date; times before the
// day's first session boundary belong to the previous session day.
func krTradingDayFromLocal(date, localTime string) (string, bool) {
	day, ok := parseKSTDate(date)
	if !ok {
		return "", false
	}
	// KR venues never cross KST midnight, so a snapshot without a clock still
	// identifies its own session day. Only the pre-08:00 rollover needs a clock.
	if strings.TrimSpace(localTime) == "" {
		return day.Format("2006-01-02"), true
	}
	seconds, ok := parseFeedClock(localTime)
	if !ok {
		return "", false
	}
	if seconds < krFirstSessionBoundarySecs {
		day = day.AddDate(0, 0, -1)
	}
	return day.Format("2006-01-02"), true
}

func latestKROpenDayBefore(days wtsCalendarSnapshot, today string) (string, bool) {
	best := ""
	for _, day := range days {
		if day.Market != "kr" || day.Venue != "krx" || day.Date >= today || day.Date <= best {
			continue
		}
		if krCalendarDayOpen(day) {
			best = day.Date
		}
	}
	if best == "" {
		return "", false
	}
	return krISODay(best), true
}

// krCalendarDayOpen mirrors the admission rules already used by
// previousKRXTradingDayKST and ProjectMarketSession: an official-tagged entry
// that is not admitted is not a fact, and a rule-projected open day counts only
// with official or imported-calendar admission.
func krCalendarDayOpen(entry marketCalendarLedgerEntry) bool {
	switch entry.State {
	case calendarConfirmedOpen:
		return !officialTagged(entry) || officialAdmitted(entry)
	case calendarRuleOpen:
		return officialAdmitted(entry) || mcalAdmitted(entry)
	}
	return false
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

// parseFeedClock accepts HHMMSS/HHMM with optional separators, matching the bus
// payload formats.
func parseFeedClock(value string) (int, bool) {
	raw := strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(value), ":", ""), " ", "")
	if len(raw) == 4 {
		raw += "00"
	}
	if len(raw) != 6 {
		return 0, false
	}
	for _, r := range raw {
		if r < '0' || r > '9' {
			return 0, false
		}
	}
	hour, _ := strconv.Atoi(raw[0:2])
	minute, _ := strconv.Atoi(raw[2:4])
	second, _ := strconv.Atoi(raw[4:6])
	if hour > 23 || minute > 59 || second > 59 {
		return 0, false
	}
	return hour*3600 + minute*60 + second, true
}
