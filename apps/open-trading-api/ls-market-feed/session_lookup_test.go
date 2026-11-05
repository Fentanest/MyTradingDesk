package main

import (
	"testing"
	"time"
)

// Existing phase/contract fixtures cover local boundaries and effective dates.
// Exercise the common instant adapter across ET midnight in both UTC offsets.
func TestSessionWindowLookupZoneAndOvernightOffset(t *testing.T) {
	sharedDomesticProjection()
	for _, tc := range []struct {
		utc, krxPhase string
	}{
		{"2026-08-10T00:00:00Z", KrxRegular}, // Sunday 20:00 EDT, Monday 09:00 KST
		{"2026-11-02T01:00:00Z", KrxRegular}, // Sunday 20:00 EST, Monday 10:00 KST
	} {
		instant, err := time.Parse(time.RFC3339, tc.utc)
		if err != nil {
			t.Fatal(err)
		}
		window, ok := usWindows.lookupAt(instant)
		if !ok || window.Phase != UsSessionDaytime || window.TradingDateOffset != 1 {
			t.Fatalf("%s ET: %+v matched=%v", tc.utc, window, ok)
		}
		// Use the same instant for both markets; the table owns the zone.
		window, ok = krxWindows.lookupAt(instant)
		if !ok || window.Phase != tc.krxPhase {
			t.Fatalf("%s KST: %+v matched=%v", tc.utc, window, ok)
		}
	}
}
