package handlers

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func indexCalendarTestDeps(t *testing.T, rustEngine, previousDate string) (*Deps, func()) {
	t.Helper()
	root := t.TempDir()
	service := NewMarketCalendarService(&Deps{DataRoot: root})
	entry := marketCalendarLedgerEntry{
		Market: "kr", Venue: "krx", Date: previousDate,
		State: calendarConfirmedOpen, Source: "kis:CTCA0903R/opnd_yn",
	}
	entry.Proof.ProofID = "fixture-proof"
	ledger := marketCalendarLedger{SchemaVersion: 1, Entries: []marketCalendarLedgerEntry{entry}}
	if err := writeCalendarAtomic(service.root+"/market-ledger.json", ledger); err != nil {
		t.Fatal(err)
	}
	writeP3GIndexArtifact(t, root, ledger.Entries)
	return &Deps{DataRoot: root, RustEngine: rustEngine, MarketCalendar: service}, func() {}
}

func TestLatestConfirmedKRXTradingDayCoversHolidayAndSessionBoundaries(t *testing.T) {
	testCases := []struct {
		name string
		now  time.Time
		days []calendarDayEvidence
		want string
	}{
		{
			name: "holiday", now: time.Date(2026, 9, 3, 12, 0, 0, 0, kstZone),
			days: []calendarDayEvidence{{Date: "20260902", OpenYN: "Y"}, {Date: "20260903", OpenYN: "N"}}, want: "20260902",
		},
		{
			name: "pre_open", now: time.Date(2026, 9, 3, 8, 30, 0, 0, kstZone),
			days: []calendarDayEvidence{{Date: "20260902", OpenYN: "Y"}, {Date: "20260903", OpenYN: "Y"}}, want: "20260902",
		},
		{
			name: "during_market", now: time.Date(2026, 9, 3, 13, 0, 0, 0, kstZone),
			days: []calendarDayEvidence{{Date: "20260902", OpenYN: "Y"}, {Date: "20260903", OpenYN: "Y"}}, want: "20260902",
		},
		{
			name: "before_index_settle", now: time.Date(2026, 9, 3, 16, 9, 0, 0, kstZone),
			days: []calendarDayEvidence{{Date: "20260902", OpenYN: "Y"}, {Date: "20260903", OpenYN: "Y"}}, want: "20260902",
		},
		{
			name: "after_finality", now: time.Date(2026, 9, 3, 16, 10, 0, 0, kstZone),
			days: []calendarDayEvidence{{Date: "20260902", OpenYN: "Y"}, {Date: "20260903", OpenYN: "Y"}}, want: "20260903",
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			root := t.TempDir()
			service := NewMarketCalendarService(&Deps{DataRoot: root})
			entries := make([]marketCalendarLedgerEntry, 0, len(testCase.days))
			for _, day := range testCase.days {
				state := calendarConfirmedClosed
				if day.OpenYN == "Y" {
					state = calendarConfirmedOpen
				}
				entry := marketCalendarLedgerEntry{
					Market: "kr", Venue: "krx", Date: day.Date,
					State: state, Source: "kis:CTCA0903R/opnd_yn",
				}
				entry.Proof.ProofID = "fixture-" + day.Date
				entries = append(entries, entry)
			}
			ledger := marketCalendarLedger{SchemaVersion: 1, Entries: entries}
			if err := writeCalendarAtomic(service.root+"/market-ledger.json", ledger); err != nil {
				t.Fatal(err)
			}
			writeP3GIndexArtifact(t, root, entries)
			boundary, err := latestConfirmedKRXTradingDay(
				context.Background(), &Deps{DataRoot: root, MarketCalendar: service}, testCase.now,
			)
			if err != nil {
				t.Fatal(err)
			}
			if boundary.Date != testCase.want {
				t.Fatalf("boundary=%s, want %s", boundary.Date, testCase.want)
			}
			if boundary.Source != "kis:CTCA0903R/opnd_yn" {
				t.Fatalf("calendar source=%q", boundary.Source)
			}
		})
	}
}

func TestLatestConfirmedKRXTradingDayFailsClosedWithoutCalendar(t *testing.T) {
	if _, err := latestConfirmedKRXTradingDay(context.Background(), &Deps{}, time.Now()); err == nil {
		t.Fatal("missing calendar must fail closed")
	}
}

func TestLatestConfirmedKRXTradingDayHonorsNonOfficialLateClose(t *testing.T) {
	contract, err := loadSlotContract()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		windows []boundaryWindow
	}{
		{"regular", []boundaryWindow{{WindowCode: "regular", Start: "10:00:00", End: "16:30:00"}}},
		{"closing_auction", []boundaryWindow{{WindowCode: "regular", Start: "10:00:00", End: "16:20:00"}, {WindowCode: "closing_auction", Start: "16:20:00", End: "16:30:00"}}},
		{"single_print", []boundaryWindow{{WindowCode: "regular", Start: "10:00:00", End: "16:20:00"}, {WindowCode: "closing_auction", Start: "16:30:00", End: "16:30:01"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			previous := marketCalendarLedgerEntry{Market: "kr", Venue: "krx", Date: "20261118",
				State: calendarConfirmedOpen, Source: "kis:CTCA0903R/opnd_yn"}
			previous.Proof.ProofID = "fixture-ordinary-day"
			late := previous
			late.Date = "20261119"
			late.Proof.ProofID = "fixture-late-close"
			late.Proof.SourceRefs = []string{"fixture-schedule"}
			late.Proof.SourceRowHashes = []string{calendarHash([]byte(tc.name))}
			late.BoundaryOverrides = &boundaryOverrides{
				Timezone: "Asia/Seoul", Windows: tc.windows, ContractSHA256: contract.hash,
			}
			late.BoundaryOverrides.ProofID = boundaryProofID(late.Market, late.Venue, late.Date, late.BoundaryOverrides, late.Proof.SourceRefs, late.Proof.SourceRowHashes)
			writeP3GIndexArtifact(t, root, []marketCalendarLedgerEntry{previous, late})

			deps := &Deps{DataRoot: root}
			closeAt := time.Date(2026, 11, 19, 16, 30, 0, 0, kstZone)
			settledAt := time.Date(2026, 11, 19, 17, 10, 0, 0, kstZone)
			for _, now := range []time.Time{settledAt.Add(-time.Hour), settledAt.Add(-time.Second)} {
				got, err := latestConfirmedKRXTradingDay(context.Background(), deps, now)
				if err != nil || got.Date != previous.Date {
					t.Fatalf("%s boundary=%+v error=%v, want %s", now, got, err, previous.Date)
				}
			}
			got, err := latestConfirmedKRXTradingDay(context.Background(), deps, settledAt)
			if err != nil || got.Date != late.Date || !got.CloseAt.Equal(closeAt) {
				t.Fatalf("%s boundary=%+v error=%v, want %s close %s", settledAt, got, err, late.Date, closeAt)
			}
		})
	}
}

func TestCompletionDateSeparatesDisplayCeilingFromCalendarRequirement(t *testing.T) {
	boundary := indexCalendarBoundary{Date: "20260902"}
	if got := completionDate("20260903", boundary); got != "20260902" {
		t.Fatalf("today display ceiling changed completeness to %s", got)
	}
	if got := completionDate("20260826", boundary); got != "20260826" {
		t.Fatalf("historical display ceiling completeness=%s", got)
	}
}

// Offline inputs preserve the old date-confirmation vector and source metadata.
func writeP3GIndexArtifact(t *testing.T, root string, entries []marketCalendarLedgerEntry) {
	t.Helper()
	c, err := loadSlotContract()
	if err != nil {
		t.Fatal(err)
	}
	doc := wtsCalendarDocument{SchemaVersion: 1, ContractSHA256: c.hash, GeneratedAt: "fixture"}
	for _, e := range entries {
		e.Basis = "confirmed"
		status := "closed"
		if e.State == calendarConfirmedOpen {
			status = "open"
		}
		doc.Entries = append(doc.Entries, wtsDay{Status: status, Entry: e})
	}
	if err := writeCalendarAtomic(NewWTSCalendar(root).path(), doc); err != nil {
		t.Fatal(err)
	}
}

func TestP3GIndexRuleGradeParity(t *testing.T) {
	c, err := loadSlotContract()
	if err != nil {
		t.Fatal(err)
	}
	var table wtsOfficialTable
	if err := json.Unmarshal(wtsOfficialJSON, &table); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 10, 6, 15, 40, 0, 0, kstZone)
	doc, err := buildWTSCalendar(c, table, nil, nil, at)
	if err != nil {
		t.Fatal(err)
	}
	// Review P3G-R1: the same official-table rule-grade row must remain
	// unconfirmed in both the old ledger reader and the WTS artifact reader.
	var rows []wtsDay
	for _, row := range doc.Entries {
		if row.Entry.Market == "kr" && row.Entry.Venue == "krx" && row.Entry.Date == "20261006" {
			rows = append(rows, row)
		}
	}
	if len(rows) != 1 || rows[0].Entry.State != calendarRuleOpen {
		t.Fatalf("expected one rule-projected KRX row, got %+v", rows)
	}
	doc.Entries = rows
	root := t.TempDir()
	if err := writeCalendarAtomic(NewWTSCalendar(root).path(), doc); err != nil {
		t.Fatal(err)
	}
	service := NewMarketCalendarService(&Deps{DataRoot: root})
	ledger := marketCalendarLedger{SchemaVersion: 2, Entries: []marketCalendarLedgerEntry{rows[0].Entry}}
	if err := writeCalendarAtomic(service.root+"/market-ledger.json", ledger); err != nil {
		t.Fatal(err)
	}
	before, err := service.krDays()
	if err != nil || len(before) != 0 {
		t.Fatalf("old reader: confirmed days=%d err=%v", len(before), err)
	}
	boundary, err := latestConfirmedKRXTradingDay(context.Background(), &Deps{DataRoot: root}, at)
	t.Logf("state=%s old_confirmed_days=%d new_boundary=%s new_error=%v", rows[0].Entry.State, len(before), boundary.Date, err)
	if err == nil || boundary.Date != "" {
		t.Fatalf("same rule-grade evidence must remain unavailable: boundary=%+v err=%v", boundary, err)
	}
}
