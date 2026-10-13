package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestN6CalendarProjectionReplacesWeekendOnlyAuthority(t *testing.T) {
	now, _ := time.Parse(time.RFC3339, "2026-09-04T10:00:00+09:00")
	for _, state := range []string{"KnownClosed", "Unknown", "KnownOpen", "stale"} {
		t.Run(state, func(t *testing.T) {
			realSends := 0
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				date := "20260904"
				if state == "stale" {
					date = "20260903"
				}
				json.NewEncoder(w).Encode(map[string]any{"market_trading_date": date, "calendar_state": state, "venues": map[string]any{"krx": map[string]string{"state": state, "phase": "regular"}, "nxt": map[string]string{"state": state, "phase": "main"}}})
			}))
			defer server.Close()
			got := readOrderSession(context.Background(), server.Client(), server.URL, now, time.FixedZone("KST", 9*3600))
			if got.Tradeable != (state == "KnownOpen") || got.IsTradingDay != (state == "KnownOpen") {
				t.Fatalf("%s: %+v", state, got)
			}
			if realSends != 0 || calls != 1 {
				t.Fatalf("실전송=%d mock=%d", realSends, calls)
			}
		})
	}
}
