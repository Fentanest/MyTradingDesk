package handlers

import (
	"testing"
	"time"
)

// FLOW X4: the fallback must skip KRX holidays (2026-10-09 Hangul Day), not just weekends.
func TestPreviousKRXTradingDaySkipsHoliday(t *testing.T) {
	root := t.TempDir()
	mk := func(date, state string) marketCalendarLedgerEntry {
		e := marketCalendarLedgerEntry{Market: "kr", Venue: "krx", Date: date, State: state, Source: "kis:CTCA0903R/opnd_yn"}
		e.Proof.ProofID = "fixture-" + date
		return e
	}
	entries := []marketCalendarLedgerEntry{mk("20261008", calendarConfirmedOpen), mk("20261009", calendarConfirmedClosed), mk("20261012", calendarConfirmedOpen)}
	writeP3GIndexArtifact(t, root, entries)
	now := time.Date(2026, 10, 12, 17, 0, 0, 0, kstZone)
	if got := previousKRXTradingDayKST(&Deps{DataRoot: root}, now); got != "20261008" {
		t.Fatalf("previous trading day = %q, want 20261008", got)
	}
}

// No verified earlier open day: report unavailable, never the closed 10/09 or a weekday guess.
func TestPreviousKRXTradingDayUnavailableWithoutVerifiedOpenDay(t *testing.T) {
	root := t.TempDir()
	e := marketCalendarLedgerEntry{Market: "kr", Venue: "krx", Date: "20261009", State: calendarConfirmedClosed, Source: "kis:CTCA0903R/opnd_yn"}
	e.Proof.ProofID = "fixture-20261009"
	o := e
	o.Date, o.State, o.Proof.ProofID = "20261012", calendarConfirmedOpen, "fixture-20261012"
	writeP3GIndexArtifact(t, root, []marketCalendarLedgerEntry{e, o})
	now := time.Date(2026, 10, 12, 17, 0, 0, 0, kstZone)
	if got := previousKRXTradingDayKST(&Deps{DataRoot: root}, now); got != "" {
		t.Fatalf("unverified fallback returned %s", got)
	}
	if got := previousKRXTradingDayKST(&Deps{DataRoot: t.TempDir()}, now); got != "" {
		t.Fatalf("missing calendar returned %s", got)
	}
}
