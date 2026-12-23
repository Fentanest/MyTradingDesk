package kst

import (
	"testing"
	"time"
)

func TestLocationFixedKSTWithoutDST(t *testing.T) {
	loc := Location()
	if loc == nil {
		t.Fatal("Location() returned nil")
	}
	if loc.String() != "KST" {
		t.Fatalf("Location().String() = %q, want %q", loc.String(), "KST")
	}
	if Name != "KST" {
		t.Fatalf("Name = %q, want KST", Name)
	}
	if OffsetSeconds != 9*3600 {
		t.Fatalf("OffsetSeconds = %d, want 32400 (test must fail if the constant drifts)", OffsetSeconds)
	}
	winter := time.Date(2026, 1, 15, 12, 0, 0, 0, loc)
	_, winterOffset := winter.Zone()
	if winterOffset != 9*3600 {
		t.Fatalf("winter offset = %d, want 32400", winterOffset)
	}
	summer := time.Date(2026, 7, 15, 12, 0, 0, 0, loc)
	_, summerOffset := summer.Zone()
	if summerOffset != 9*3600 {
		t.Fatalf("summer offset = %d, want 32400 (KST has no DST)", summerOffset)
	}
	if winterOffset != summerOffset {
		t.Fatalf("offset changed across seasons: winter=%d summer=%d", winterOffset, summerOffset)
	}
}

func TestUTCBoundaryConversion(t *testing.T) {
	before := time.Date(2026, 1, 15, 14, 59, 59, 0, time.UTC)
	if got := DateYYYYMMDD(before); got != "20260115" {
		t.Fatalf("DateYYYYMMDD(14:59:59Z) = %q, want 20260115", got)
	}
	if got := DateISO(before); got != "2026-01-15" {
		t.Fatalf("DateISO(14:59:59Z) = %q, want 2026-01-15", got)
	}
	after := time.Date(2026, 1, 15, 15, 0, 0, 0, time.UTC)
	if got := DateYYYYMMDD(after); got != "20260116" {
		t.Fatalf("DateYYYYMMDD(15:00:00Z) = %q, want 20260116", got)
	}
	if got := DateISO(after); got != "2026-01-16" {
		t.Fatalf("DateISO(15:00:00Z) = %q, want 2026-01-16", got)
	}
	// The underlying instant must be unchanged by conversion.
	if !In(after).Equal(after) {
		t.Fatalf("In changed the instant: %v vs %v", In(after), after)
	}
	if _, offset := In(after).Zone(); offset != OffsetSeconds {
		t.Fatalf("In offset = %d, want %d", offset, OffsetSeconds)
	}
}

func TestNowAndParseUseFixedKST(t *testing.T) {
	now := Now()
	if _, offset := now.Zone(); offset != OffsetSeconds {
		t.Fatalf("Now offset = %d, want %d", offset, OffsetSeconds)
	}
	if now.Location().String() != "KST" {
		t.Fatalf("Now location = %q, want KST", now.Location().String())
	}

	parsed, err := Parse("2006-01-02 15:04:05", "2026-08-19 09:30:00")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if got := parsed.Format(time.RFC3339); got != "2026-08-19T09:30:00+09:00" {
		t.Fatalf("Parse RFC3339 = %q, want 2026-08-19T09:30:00+09:00", got)
	}
	if _, offset := parsed.Zone(); offset != OffsetSeconds {
		t.Fatalf("Parse offset = %d, want %d", offset, OffsetSeconds)
	}
	if got := parsed.UTC().Format(time.RFC3339); got != "2026-08-19T00:30:00Z" {
		t.Fatalf("Parse UTC = %q, want 2026-08-19T00:30:00Z", got)
	}
	if _, err := Parse("2006-01-02", "not-a-date"); err == nil {
		t.Fatal("Parse accepted an invalid date")
	}
}
