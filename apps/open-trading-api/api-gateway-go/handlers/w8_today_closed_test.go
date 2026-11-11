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

func TestW8TodayReadsActualRowsDespiteCalendarAndClock(t *testing.T) {
	var calls atomic.Int32
	// The request date is preserved even when a calendar entry is absent or closed.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var in chartSeriesRequest
		json.NewDecoder(r.Body).Decode(&in)
		at, _ := time.Parse(time.RFC3339, in.AsOf)
		json.NewEncoder(w).Encode(chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: "KIS", Health: "gap", Bars: []chartCacheBar{p3cBar(at.Add(-3*time.Minute).Unix(), 3, "Closed")}})
	}))
	defer server.Close()
	for _, tc := range []struct{ name, date, clock, session, mode string }{
		{"closed", "2026-11-01", "07:00:00", "J", ""},
		{"before open", "2026-11-02", "08:59:59", "J", ""},
		{"NX before open", "2026-11-02", "07:59:59", "NX", ""},
		{"special before open", "2026-01-02", "09:59:59", "J", ""},
		{"broken calendar", "2026-11-01", "07:00:00", "J", "broken"},
		{"unknown unified axis", "2026-11-01", "07:00:00", "UN", "missing_nxt"},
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
			if response.StatusCode != 200 || calls.Load() != 1 || len(asArray(out["candles"])) != 1 || out["empty_reason"] != "" || out["provider_error_class"] != "gap" || out["provider_failure_reason"] != "일부 구간을 받지 못했습니다" {
				t.Fatal(response.StatusCode, calls.Load(), out)
			}
			row := asMap(asArray(out["candles"])[0])
			if parseFloat64Loose(row["c"]) != 70500 || parseFloat64Loose(row["v"]) != 3 || out["cache_verified"] != false {
				t.Fatal("received rows or metadata changed", out)
			}
			window := out["window"].(map[string]any)
			opening := "09:00:00"
			if tc.session != "J" {
				opening = "08:00:00"
			}
			if tc.date == "2026-01-02" {
				opening = "10:00:00"
			}
			start, _ := time.ParseInLocation("2006-01-02 15:04:05", tc.date+" "+opening, kstZone)
			if window["start_ts"] != float64(start.Unix()) || window["end_ts"] == nil {
				t.Fatal("declared start changed", out)
			}

		})
	}
}

func TestTodayDisplayBeforeOpenIsDiagnosticWithoutRows(t *testing.T) {
	now := time.Date(2026, 11, 2, 8, 59, 59, 0, kstZone)
	out := cacheTodayDisplay(&Deps{DataRoot: t.TempDir()}, "J", now, chartCacheResponse{}, "")
	if out["window_status"] != "before_open" || *out["window"].(map[string]any)["start_ts"].(*int64) != now.Add(time.Second).Unix() {
		t.Fatal(out)
	}
}
