package handlers

import (
	"github.com/fentanest/mytradingdesk/pkg/svckit/testkit"
	"testing"
	"time"
)

func TestN13R6FixIlliquidIndicationSurvivesNoFrames(t *testing.T) {
	snap, session, now := auctionGatewayFixture()
	later := now.Add(9 * time.Minute)
	session["ts_kst"] = later.Format(time.RFC3339) // authority is live, symbol is quiet
	if got := resolveAuction("005930", "krx", true, snap, session, later); got.State != "available" || got.ExpectedPrice == nil || *got.ExpectedPrice != "72400" {
		t.Fatalf("quiet symbol lost value: %+v", got)
	}
	snap.Fields["recv_ts"] = jsonNumber(now.Add(11 * time.Second).UnixMilli())
	if got := resolveAuction("005930", "krx", true, snap, session, later); got.State != "stale" || *got.Reason != "delayed" {
		t.Fatal("receive-time delay guard lost", got)
	}
}

func TestN13R6FixGatewayRefreshesAtAuthorityBoundary(t *testing.T) {
	for _, tc := range []struct {
		venue, phase string
		edge         time.Time
	}{
		{"krx", "opening_auction", testkit.KST(2026, time.September, 25, 9, 30, 0)},
		{"unified", "closing_auction", testkit.KST(2026, time.September, 25, 15, 20, 0)},
	} {
		t.Run(tc.venue+tc.phase, func(t *testing.T) {
			authority := &OrderAuthority{Calendar: auctionOverrideReader{}}
			old := map[string]any{"krx_phase": "regular", "next_boundary": map[string]time.Time{tc.venue: tc.edge}}
			if got := refreshAuctionAuthority(authority, old, tc.venue, tc.edge.Add(-time.Millisecond)); got["krx_phase"] != "regular" {
				t.Fatal("refreshed early")
			}
			fresh := refreshAuctionAuthority(authority, old, tc.venue, tc.edge)
			if fresh["krx_phase"] != tc.phase {
				t.Fatal(fresh)
			}
			if got := refreshAuctionAuthority(nil, old, tc.venue, tc.edge); got != nil {
				t.Fatal("missing authority promoted stale phase")
			}
			unknown := refreshAuctionAuthority(&OrderAuthority{}, old, tc.venue, tc.edge)
			snap, _, _ := auctionGatewayFixture()
			snap.Fields["venue"] = tc.venue
			snap.Fields["source_time"], snap.Fields["recv_ts"] = tc.edge.Format(time.RFC3339), jsonNumber(tc.edge.UnixMilli())
			if got := resolveAuction("005930", tc.venue, true, snap, unknown, tc.edge); got.State != "available" || got.ExpectedPrice == nil || *got.ExpectedPrice != "72400" || len(got.CalendarDiagnostics) == 0 {
				t.Fatal(got)
			}
		})
	}
}

func TestAuctionDisplayUsesReceiptAgeAndKnownCalendar(t *testing.T) {
	for _, tc := range []struct {
		name, calendar, source, at, state, reason string
	}{
		{"unknown_six_hours", "Unknown", "08:50:00", "14:50:00", "stale", "expired"},
		{"unknown_quiet_nine_minutes", "Unknown", "08:50:00", "08:59:00", "available", ""},
		{"unknown_at_existing_ttl", "Unknown", "08:50:00", "09:30:00", "available", ""},
		{"unknown_past_existing_ttl", "Unknown", "08:50:00", "09:30:01", "stale", "expired"},
		{"known_after_window_and_old_value", "KnownOpen", "08:50:00", "14:50:00", "ended", "outside_auction"},
		{"known_after_window", "KnownOpen", "08:59:58", "09:05:00", "ended", "outside_auction"},
		{"known_closed_after_window", "KnownClosed", "08:59:58", "09:05:00", "ended", "outside_auction"},
		{"known_inside_window", "KnownOpen", "08:50:00", "08:50:00", "available", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snap, session, _ := auctionGatewayFixture()
			parseClock := func(value string) time.Time {
				parsed, err := time.Parse("15:04:05", value)
				if err != nil {
					t.Fatal(err)
				}
				return testkit.KST(2026, time.September, 25, parsed.Hour(), parsed.Minute(), parsed.Second())
			}
			source, at := parseClock(tc.source), parseClock(tc.at)
			snap.Fields["source_time"], snap.Fields["recv_ts"] = source.Format(time.RFC3339), jsonNumber(source.UnixMilli())
			session["calendar_state"], session["ts_kst"] = tc.calendar, at.Format(time.RFC3339)
			out := resolveAuction("005930", "krx", true, snap, session, at)
			if out.State != tc.state || (tc.reason != "" && (out.Reason == nil || *out.Reason != tc.reason)) {
				t.Fatalf("state/reason: %+v", out)
			}
			if out.ExpectedPrice == nil || *out.ExpectedPrice != "72400" || out.ExpectedVolume == nil || *out.ExpectedVolume != "0" || out.SourceTime == nil || *out.SourceTime != snap.Fields["source_time"] || out.Phase == nil || *out.Phase != "opening_auction" {
				t.Fatalf("received values were lost or rewritten: %+v", out)
			}
		})
	}
}

func TestAuctionOutsideWindowWithStaleAuthorityKeepsObservation(t *testing.T) {
	snap, session, _ := auctionGatewayFixture()
	source, at := testkit.KST(2026, time.September, 25, 8, 59, 58), testkit.KST(2026, time.September, 25, 9, 5, 0)
	snap.Fields["source_time"], snap.Fields["recv_ts"] = source.Format(time.RFC3339), jsonNumber(source.UnixMilli())
	session["ts_kst"] = at.Add(-16 * time.Second).Format(time.RFC3339)
	out := resolveAuction("005930", "krx", true, snap, session, at)
	if out.State != "available" || out.ExpectedPrice == nil || *out.ExpectedPrice != "72400" || out.SourceTime == nil || *out.SourceTime != snap.Fields["source_time"] || len(out.CalendarDiagnostics) == 0 {
		t.Fatalf("stale authority changed display state: %+v", out)
	}
}
