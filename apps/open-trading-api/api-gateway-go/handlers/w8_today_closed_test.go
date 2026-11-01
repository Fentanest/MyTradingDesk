package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
)

func TestW8TodayClosedDaySkipsCoreAndPreservesUnknown(t *testing.T) {
	var calls atomic.Int32
	// A pre-existing Friday anchor in Core must never be requested on the closed Sunday.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		p3cCacheWire(t, w, r, []chartCacheBar{}, "gap")
	}))
	defer server.Close()
	for _, tc := range []struct {
		name, date, clock, session, mode, status string
		wantCalls                                int32
	}{
		{"closed J", "2026-11-01", "07:00:00", "J", "", "closed_day", 0},
		{"closed NX", "2026-11-01", "07:00:00", "NX", "", "closed_day", 0},
		{"closed UN", "2026-11-01", "07:00:00", "UN", "", "closed_day", 0},
		{"open before market", "2026-11-02", "08:59:59", "J", "", "before_open", 0},
		{"J at open", "2026-11-02", "09:00:00", "J", "", "partial", 1},
		{"NX before open", "2026-11-02", "07:59:59", "NX", "", "before_open", 0},
		{"NX at open", "2026-11-02", "08:00:00", "NX", "", "partial", 1},
		{"UN before open", "2026-11-02", "07:59:59", "UN", "", "before_open", 0},
		{"special before open", "2026-01-02", "09:59:59", "J", "", "before_open", 0},
		{"special at open", "2026-01-02", "10:00:00", "J", "", "partial", 1},
		{"reader failure", "2026-11-01", "07:00:00", "J", "broken", "calendar_unavailable", 1},
		{"one closed one unknown", "2026-11-01", "07:00:00", "UN", "missing_nxt", "calendar_unavailable", 1},
		{"one open one closed", "2026-11-02", "08:30:00", "UN", "closed_nxt", "before_open", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls.Store(0)
			now, _ := time.ParseInLocation("2006-01-02 15:04:05", tc.date+" "+tc.clock, kstZone)
			reader := NewWTSCalendar(t.TempDir())
			doc := p2bF1Document(t, wtsOfficialJSON, nil)
			if tc.mode == "missing_nxt" {
				rows := doc.Entries[:0]
				for _, row := range doc.Entries {
					if row.Entry.Date != "20261101" || row.Entry.Venue != "nxt" {
						rows = append(rows, row)
					}
				}
				doc.Entries = rows
			}
			if tc.mode == "closed_nxt" {
				for i := range doc.Entries {
					row := &doc.Entries[i]
					if row.Entry.Date == "20261102" && row.Entry.Venue == "nxt" {
						row.Status = "closed"
						row.Entry.State = calendarRuleClosed
					}
				}
			}
			if err := writeCalendarAtomic(reader.path(), doc); err != nil {
				t.Fatal(err)
			}
			if tc.mode == "broken" {
				if err := os.WriteFile(reader.path(), []byte("invalid"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			deps := &Deps{RustEngine: server.URL, WTSCalendar: reader, OrderAuthority: &OrderAuthority{Now: func() time.Time { return now }}}
			app := fiber.New()
			RegisterMarketRedis(app.Group("/api/markets/realtime"), deps)
			response, err := app.Test(httptest.NewRequest("GET", "/api/markets/realtime/minute-candles/005930?market="+tc.session+"&period=3m&window=today", nil), testWaitLimitMS(t))
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			var out map[string]any
			json.NewDecoder(response.Body).Decode(&out)
			if response.StatusCode != 200 || calls.Load() != tc.wantCalls || out["window_status"] != tc.status {
				t.Fatal(response.StatusCode, calls.Load(), out)
			}
			if tc.wantCalls == 0 {
				window := out["window"].(map[string]any)
				if out["source"] != "wts-calendar" || out["venue"] != venueForMarket(tc.session) || out["period"] != "3m" || out["error"] != "" || len(out["candles"].([]any)) != 0 || out["trading_date"] != tc.date || out["as_of"] != now.UTC().Format(time.RFC3339) || out["state_as_of"] != out["as_of"] || out["coverage_status"] != "unavailable" || out["empty_kind"] != "window" || out["current_bar_state"] != "not_expected" || out["current_bar_ts"] != nil {
					t.Fatal(out)
				}
				if tc.status == "closed_day" {
					if window["start_ts"] != nil || window["end_ts"] != nil || len(out["execution_windows"].([]any)) != 0 || out["empty_reason"] != "확인된 휴장일" {
						t.Fatal(out)
					}
				} else {
					clock := "08:00:00"
					if tc.session == "J" || tc.mode == "closed_nxt" {
						clock = "09:00:00"
					}
					if tc.date == "2026-01-02" {
						clock = "10:00:00"
					}
					start, _ := time.ParseInLocation("2006-01-02 15:04:05", tc.date+" "+clock, kstZone)
					if window["start_ts"] != float64(start.Unix()) || window["end_ts"].(float64) <= window["start_ts"].(float64) || len(out["execution_windows"].([]any)) == 0 || out["empty_reason"] != "선택 거래 창 시작 전" {
						t.Fatal(out)
					}
				}
				if _, ok := out["cache_verified"]; ok {
					t.Fatal("fabricated cache proof", out)
				}
			}
		})
	}
}
