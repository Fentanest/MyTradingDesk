package handlers

import (
	"testing"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/ussession"
)

func krDayMap(states map[string]string) wtsCalendarSnapshot {
	out := wtsCalendarSnapshot{}
	for date, state := range states {
		out[[3]string{"kr", "krx", date}] = marketCalendarLedgerEntry{
			Market: "kr", Venue: "krx", Date: date, State: state, Basis: "confirmed",
			Proof: marketCalendarProof{ProofID: "proof-" + date},
		}
	}
	return out
}

func kstAt(y int, m time.Month, d, h, min int) time.Time {
	return time.Date(y, m, d, h, min, 0, 0, kstZone)
}

func etAt(y int, m time.Month, d, h, min int) time.Time {
	return time.Date(y, m, d, h, min, 0, 0, ussession.Location())
}

// The KR trading day starts at the contract's first session boundary (08:00 KST),
// not at midnight. Before it, on weekends, and on holidays the latest verified
// open day stays in effect so the last session's value survives.
func TestCurrentKRTradingDayUsesLatestVerifiedSession(t *testing.T) {
	days := krDayMap(map[string]string{
		"20260803": calendarConfirmedOpen,   // Mon
		"20260804": calendarConfirmedOpen,   // Tue
		"20260807": calendarConfirmedOpen,   // Fri
		"20260808": calendarConfirmedClosed, // Sat
		"20260809": calendarConfirmedClosed, // Sun
		"20260810": calendarConfirmedOpen,   // Mon
		"20260811": calendarConfirmedClosed, // Tue holiday
		"20260812": calendarConfirmedOpen,   // Wed
	})
	cases := []struct {
		name string
		now  time.Time
		want string
		ok   bool
	}{
		{"midnight before first boundary", kstAt(2026, 8, 4, 0, 5), "2026-08-03", true},
		{"one minute before first boundary", kstAt(2026, 8, 4, 7, 59), "2026-08-03", true},
		{"first boundary opens the new day", kstAt(2026, 8, 4, 8, 0), "2026-08-04", true},
		{"after the closing session", kstAt(2026, 8, 4, 20, 30), "2026-08-04", true},
		{"saturday keeps friday", kstAt(2026, 8, 8, 12, 0), "2026-08-07", true},
		{"monday before open keeps friday", kstAt(2026, 8, 10, 0, 5), "2026-08-07", true},
		{"weekday holiday keeps previous open day", kstAt(2026, 8, 11, 12, 0), "2026-08-10", true},
		{"unknown date is not guessed", kstAt(2026, 8, 6, 12, 0), "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := currentKRTradingDay(days, tc.now)
			if got != tc.want || ok != tc.ok {
				t.Fatalf("currentKRTradingDay(%s) = %q,%v want %q,%v", tc.now, got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestKRSessionTradingDayRollsAtFirstBoundary(t *testing.T) {
	if got, ok := krTradingDayFromLocal("20260804", "075900"); !ok || got != "2026-08-03" {
		t.Fatalf("07:59 should belong to the previous session day: %q,%v", got, ok)
	}
	if got, ok := krTradingDayFromLocal("20260804", "080000"); !ok || got != "2026-08-04" {
		t.Fatalf("08:00 should open the new session day: %q,%v", got, ok)
	}
	if got, ok := krTradingDayFromLocal("2026-08-04", "15:30:00"); !ok || got != "2026-08-04" {
		t.Fatalf("regular close should stay on its own day: %q,%v", got, ok)
	}
}

// The same comparison runs for both markets. The adapter only supplies the
// trading days; the equality and fallback rules are shared.
func TestSnapshotTradingDayComparisonIsMarketShared(t *testing.T) {
	krDays := krDayMap(map[string]string{
		"20260803": calendarConfirmedOpen,
		"20260804": calendarConfirmedOpen,
		"20260807": calendarConfirmedOpen,
		"20260808": calendarConfirmedClosed,
		"20260810": calendarConfirmedOpen,
		"20260811": calendarConfirmedClosed,
	})
	krModel := func(now time.Time) marketdata.TradingDayModel {
		day, _ := currentKRTradingDay(krDays, now)
		return marketdata.TradingDayModel{Zone: krTradingZone, Current: day, FromLocal: krTradingDayFromLocal}
	}
	krSnapshot := func(date, clock string) marketdata.Quote {
		return marketdata.Quote{Present: true, TZ: krTradingZone, Date: date, TradeTime: clock}
	}
	cases := []struct {
		name   string
		model  marketdata.TradingDayModel
		quote  marketdata.Quote
		now    time.Time
		accept bool
	}{
		// KR: midnight/weekend/holiday keep the latest verified session value.
		{"kr previous session survives midnight", krModel(kstAt(2026, 8, 4, 0, 5)), krSnapshot("20260803", "153000"), kstAt(2026, 8, 4, 0, 5), true},
		{"kr previous session is dropped at 08:00", krModel(kstAt(2026, 8, 4, 8, 0)), krSnapshot("20260803", "153000"), kstAt(2026, 8, 4, 8, 0), false},
		{"kr friday survives saturday", krModel(kstAt(2026, 8, 8, 12, 0)), krSnapshot("20260807", "153000"), kstAt(2026, 8, 8, 12, 0), true},
		{"kr thursday is not saturday's value", krModel(kstAt(2026, 8, 8, 12, 0)), krSnapshot("20260806", "153000"), kstAt(2026, 8, 8, 12, 0), false},
		{"kr holiday keeps monday", krModel(kstAt(2026, 8, 11, 12, 0)), krSnapshot("20260810", "153000"), kstAt(2026, 8, 11, 12, 0), true},
		{"kr nxt after stays overnight", krModel(kstAt(2026, 8, 5, 7, 59)), krSnapshot("20260804", "195900"), kstAt(2026, 8, 5, 7, 59), true},
		{"kr nxt after is dropped at 08:00", krModel(kstAt(2026, 8, 5, 8, 0)), krSnapshot("20260804", "195900"), kstAt(2026, 8, 5, 8, 0), false},
		// US: one overnight daytime trading day survives ET midnight; Friday is
		// still rejected on Saturday.
		{"us daytime crosses ET midnight", marketdata.USSessionTradingDayModel(etAt(2026, 8, 11, 1, 30)), marketdata.Quote{Present: true, TZ: ussession.ZoneName, Date: "20260810", TradeTime: "235000"}, etAt(2026, 8, 11, 1, 30), true},
		{"us friday is rejected on saturday", marketdata.USSessionTradingDayModel(etAt(2026, 8, 8, 12, 0)), marketdata.Quote{Present: true, TZ: ussession.ZoneName, Date: "20260807", TradeTime: "155900"}, etAt(2026, 8, 8, 12, 0), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.quote.FromTradingDay(tc.model, tc.now); got != tc.accept {
				t.Fatalf("FromTradingDay = %v want %v", got, tc.accept)
			}
		})
	}
}

func TestKRCalendarRuleOpenNeedsAdmission(t *testing.T) {
	entry := marketCalendarLedgerEntry{State: calendarRuleOpen, Basis: "rule_projected"}
	if krCalendarDayOpen(entry) {
		t.Fatal("unadmitted rule-projected open must not count as a verified trading day")
	}
	entry.Proof.Official = &officialEvidence{verified: true, Entry: officialObject{"proof": map[string]any{"last_verified_at": time.Now().Add(-time.Minute).UTC().Format(time.RFC3339Nano)}}}
	if !krCalendarDayOpen(entry) {
		t.Fatal("admitted rule-projected open should count")
	}
}
