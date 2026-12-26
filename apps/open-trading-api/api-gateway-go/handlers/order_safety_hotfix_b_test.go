package handlers

// L7 hotfix B regressions: preview/capability and special-day projection must
// fail closed. Every case is a synthetic snapshot; no broker transport exists.
import (
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/ussession"
)

func hotfixBPreview(t *testing.T, app *fiber.App, provider string, req OrderResolutionRequest) (int, string) {
	t.Helper()
	status, body := n6Request(t, app, "/order/preview", provider, req)
	return status, string(body)
}

func hotfixBAuthorityApp(t *testing.T, calendar LiveCalendarReader, at time.Time) (*OrderAuthority, *fiber.App) {
	t.Helper()
	authority := &OrderAuthority{Calendar: calendar, Now: func() time.Time { return at }}
	d := &Deps{DataRoot: t.TempDir(), OrderAuthority: authority}
	app := fiber.New()
	RegisterOrderAuthority(app.Group("/order"), d)
	return authority, app
}

func hotfixBEarlyCloseUS(date string) wtsCalendarSnapshot {
	return wtsCalendarSnapshot{
		{"us", "regular", date}: {
			Market: "us", Venue: "regular", Date: date,
			State: calendarConfirmedOpen, Basis: "confirmed", Source: "wts:official-calendar",
			Proof: marketCalendarProof{ProofID: "p"},
			BoundaryOverrides: &boundaryOverrides{
				Timezone: "America/New_York",
				Windows: []boundaryWindow{
					{WindowCode: "premarket", Start: "04:00:00", End: "09:30:00"},
					{WindowCode: "regular", Start: "09:30:00", End: "13:00:00"},
					{WindowCode: "after", Start: "13:00:00", End: "17:00:00"},
				},
			},
		},
	}
}

func hotfixBUSLimitRequest() OrderResolutionRequest {
	return OrderResolutionRequest{Operation: "new", Market: "us", StockCode: "AAPL", Action: "BUY", Quantity: 1, Price: 100, OrderType: "limit"}
}

func hotfixBKRRequest(operation string) OrderResolutionRequest {
	return OrderResolutionRequest{Operation: operation, Market: "kr", StockCode: "005930", Action: "BUY", Quantity: 1, Price: 70000, OrderType: "limit"}
}

func TestOrderSafetyHotfixBUSEarlyCloseCapabilityAndPreviewBlock(t *testing.T) {
	at, _ := time.Parse(time.RFC3339, "2026-11-27T17:30:00-05:00") // Black Friday, after 17:00 early close
	authority, app := hotfixBAuthorityApp(t, hotfixBEarlyCloseUS("20261127"), at)
	cap := authority.Capability("ls", "prod", "us", "AAPL", "BUY", "")
	if cap.BlockReason == "" || len(cap.SupportedOrderTypes) != 0 {
		t.Fatalf("17:30 EST capability must be fail-closed: %+v", cap)
	}
	status, body := hotfixBPreview(t, app, "ls", hotfixBUSLimitRequest())
	if status != 400 || !strings.Contains(body, "session_unavailable") {
		t.Fatalf("17:30 EST limit preview HTTP=%d body=%s", status, body)
	}
}

func TestOrderSafetyHotfixBUSBrokerWindowAndHolidayPreviewBlock(t *testing.T) {
	for _, tc := range []struct{ name, at, provider string }{
		{"kiwoom-settlement-gap", "2026-12-07T20:15:00-05:00", "kiwoom"},
		{"ls-daytime", "2026-12-07T20:35:00-05:00", "ls"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			at, _ := time.Parse(time.RFC3339, tc.at)
			_, app := hotfixBAuthorityApp(t, n6Calendar{}, at)
			status, body := hotfixBPreview(t, app, tc.provider, hotfixBUSLimitRequest())
			if status != 400 || !strings.Contains(body, "broker_order_window_closed") {
				t.Fatalf("%s limit preview HTTP=%d body=%s", tc.name, status, body)
			}
		})
	}
	t.Run("us-holiday", func(t *testing.T) {
		at, _ := time.Parse(time.RFC3339, "2026-11-26T10:00:00-05:00")
		_, app := hotfixBAuthorityApp(t, n6Calendar{state: map[string]string{"regular": "KnownClosed"}}, at)
		status, body := hotfixBPreview(t, app, "kiwoom", hotfixBUSLimitRequest())
		if status != 400 || !strings.Contains(body, "session_unavailable") {
			t.Fatalf("holiday limit preview HTTP=%d body=%s", status, body)
		}
	})
}

func TestOrderSafetyHotfixBTossDomesticPreviewBlock(t *testing.T) {
	for _, tc := range []struct {
		name     string
		calendar n6Calendar
		at       string
	}{
		{"holiday", n6Calendar{state: map[string]string{"krx": "KnownClosed", "nxt": "KnownClosed"}}, "2026-12-07T10:00:00+09:00"},
		{"after-hours", n6Calendar{}, "2026-12-07T23:00:00+09:00"},
		{"unknown", n6Calendar{state: map[string]string{"krx": "Unknown", "nxt": "Unknown"}}, "2026-12-07T10:00:00+09:00"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			at, _ := time.Parse(time.RFC3339, tc.at)
			_, app := hotfixBAuthorityApp(t, tc.calendar, at)
			status, body := hotfixBPreview(t, app, "toss", hotfixBKRRequest("new"))
			if status != 400 || !strings.Contains(body, "venue_unavailable_for_symbol") {
				t.Fatalf("toss %s preview HTTP=%d body=%s", tc.name, status, body)
			}
		})
	}
}

func TestOrderSafetyHotfixBNonLSModifyPreviewBlock(t *testing.T) {
	for _, provider := range []string{"kis", "kiwoom", "toss"} {
		for _, tc := range []struct {
			name     string
			calendar n6Calendar
			at       string
		}{
			{"holiday", n6Calendar{state: map[string]string{"krx": "KnownClosed", "nxt": "KnownClosed"}}, "2026-12-07T10:00:00+09:00"},
			{"after-hours", n6Calendar{}, "2026-12-07T23:00:00+09:00"},
			{"unknown", n6Calendar{state: map[string]string{"krx": "Unknown", "nxt": "Unknown"}}, "2026-12-07T10:00:00+09:00"},
		} {
			t.Run(provider+"/"+tc.name, func(t *testing.T) {
				at, _ := time.Parse(time.RFC3339, tc.at)
				_, app := hotfixBAuthorityApp(t, tc.calendar, at)
				status, body := hotfixBPreview(t, app, provider, hotfixBKRRequest("modify"))
				if status != 400 || !strings.Contains(body, "venue_unavailable_for_symbol") {
					t.Fatalf("%s modify %s preview HTTP=%d body=%s", provider, tc.name, status, body)
				}
			})
		}
	}
}

func hotfixBSpecialEntry(market, venue, date string, windows []boundaryWindow, suppressed []string) wtsCalendarSnapshot {
	return wtsCalendarSnapshot{
		{market, venue, date}: {
			Market: market, Venue: venue, Date: date,
			State: calendarConfirmedOpen, Basis: "confirmed", Source: "wts:official-calendar",
			Proof: marketCalendarProof{ProofID: "p"},
			BoundaryOverrides: &boundaryOverrides{
				Timezone:          map[string]string{"kr": "Asia/Seoul", "us": "America/New_York"}[market],
				Windows:           windows,
				SuppressedWindows: suppressed,
			},
		},
	}
}

func TestOrderSafetyHotfixBProjectionSuppressedWindows(t *testing.T) {
	nxtAt, _ := time.Parse(time.RFC3339, "2026-12-07T17:00:00+09:00")
	nxt := hotfixBSpecialEntry("kr", "nxt", "20261207",
		[]boundaryWindow{{WindowCode: "after_execution", Start: "15:40:00", End: "20:00:00"}},
		[]string{"after_execution"})
	if p := ProjectMarketSession(nxt, "kr", nxtAt); p.Venues["nxt"].Phase != "closed" {
		t.Fatalf("suppressed after_execution stayed open: %+v", p.Venues["nxt"])
	}

	usAt, _ := time.Parse(time.RFC3339, "2026-12-07T21:00:00-05:00") // 21:00 EST daytime
	usDate := strings.ReplaceAll(ussession.TradingDateAt(usAt), "-", "")
	us := hotfixBSpecialEntry("us", "regular", usDate,
		[]boundaryWindow{{WindowCode: "daytime_previous", Start: "20:00:00", End: "04:00:00"}},
		[]string{"daytime_previous"})
	if p := ProjectMarketSession(us, "us", usAt); p.Venues["regular"].Phase != "closed" {
		t.Fatalf("suppressed daytime_previous stayed open: %+v", p.Venues["regular"])
	}
}

func TestOrderSafetyHotfixBProjectionCorruptBoundaryClock(t *testing.T) {
	at, _ := time.Parse(time.RFC3339, "2026-12-07T10:00:00+09:00")
	for _, clock := range [][2]string{{"99:99:99", "15:30:00"}, {"bad", "15:30:00"}, {"09:00:00", "bad"}} {
		snapshot := hotfixBSpecialEntry("kr", "krx", "20261207",
			[]boundaryWindow{{WindowCode: "regular", Start: clock[0], End: clock[1]}}, nil)
		p := ProjectMarketSession(snapshot, "kr", at)
		got := p.Venues["krx"]
		if got.State != "Unknown" || got.Phase != "unknown" || got.Reason != "boundary_history_unverified" {
			t.Fatalf("%s-%s corrupt clock stayed open: %+v", clock[0], clock[1], got)
		}
	}
}
