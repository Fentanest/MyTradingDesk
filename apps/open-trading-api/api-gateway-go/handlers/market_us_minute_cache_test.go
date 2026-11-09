package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// Adopted from the fixed P3K2 review reproduction; the calendar fixture is the
// gateway's existing official WTS artifact, with no service or broker calls.
func TestReviewP3K2WeekendKeepsLatestTradingDay(t *testing.T) {
	root := t.TempDir() // no calendar artifact
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Key  chartCacheKey `json:"key"`
			From string        `json:"from"`
			To   string        `json:"to"`
			AsOf string        `json:"as_of"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Error(err)
			return
		}
		t.Logf("cache window=%s..%s session=%s", input.From, input.To, input.Key.Session)
		bars := []any{}
		for _, at := range []time.Time{atET(2026, 8, 5, 10, 0), atET(2026, 8, 6, 10, 0), atET(2026, 8, 7, 10, 0), atET(2026, 9, 4, 10, 0)} {
			date := at.Format("2006-01-02")
			if date >= input.From && date <= input.To {
				bars = append(bars, map[string]any{"candle": map[string]any{"ts": at.Unix(), "open": 10, "high": 11, "low": 9, "close": 10, "volume": 1}, "state": "Closed"})
			}
		}
		json.NewEncoder(w).Encode(map[string]any{"key": input.Key, "source": "LS", "as_of": input.AsOf, "verified": false, "health": "unverified", "bars": bars})
	}))
	defer server.Close()
	d := &Deps{DataRoot: root, RustEngine: server.URL}
	bars, note, available := readUSCacheMinuteCandles(d, "AAPL", "NAS", "regular", "", "", "1", atET(2026, 8, 9, 12, 0))
	if !available || len(bars) != 1 || bars[0].Ts != atET(2026, 8, 7, 10, 0).Unix() {
		t.Fatalf("recent Friday lost on Sunday: rows=%d available=%v note=%q", len(bars), available, note)
	}
	bars, note, available = readUSCacheMinuteCandles(d, "AAPL", "NAS", "regular", "", "", "3", atET(2026, 8, 9, 12, 0))
	if !available || len(bars) != 3 {
		t.Fatalf("days=3 lost at query stage: rows=%d note=%q", len(bars), note)
	}
	bars, note, available = readUSCacheMinuteCandles(d, "AAPL", "NAS", "regular", "", "", "1", atET(2026, 9, 7, 12, 0))
	if !available || len(bars) != 1 || bars[0].Ts != atET(2026, 9, 4, 10, 0).Unix() {
		t.Fatalf("holiday lost preceding Friday: rows=%d note=%q", len(bars), note)
	}
	bars, note, available = readUSCacheMinuteCandles(d, "AAPL", "NAS", "regular", "", "", "10", atET(2026, 8, 9, 12, 0))
	if !available || len(bars) != 3 || bars[2].C != 10 || bars[2].V != 1 {
		t.Fatalf("received values lost without calendar: rows=%v note=%q", bars, note)
	}
}

func TestReviewP3K2DaytimeKeepsInRangeBars(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Key  chartCacheKey `json:"key"`
			From string        `json:"from"`
			To   string        `json:"to"`
			AsOf string        `json:"as_of"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Error(err)
			return
		}
		if input.To != "2026-08-12" {
			t.Errorf("ET end-date evening requires next trading date: to=%s", input.To)
		}
		asOf, _ := time.Parse(time.RFC3339, input.AsOf)
		bars := []any{}
		// The cache includes the preceding evening for each requested trading day.
		for _, day := range []int{9, 10, 11} {
			at := atET(2026, 8, day, 20, 0)
			if !at.After(asOf) {
				bars = append(bars, map[string]any{"candle": map[string]any{"ts": at.Unix(), "open": 10, "high": 11, "low": 9, "close": 10, "volume": 1}, "state": "Closed"})
			}
		}
		json.NewEncoder(w).Encode(map[string]any{"key": input.Key, "source": "LS", "as_of": input.AsOf, "verified": false, "health": "unverified", "bars": bars})
	}))
	defer server.Close()
	d := &Deps{RustEngine: server.URL}
	bars, note, available := readUSCacheMinuteCandles(d, "AAPL", "NAS", "daytime", "20260810", "20260811", "", atET(2026, 8, 11, 12, 0))
	if !available || len(bars) != 1 || bars[0].Ts != atET(2026, 8, 10, 20, 0).Unix() {
		t.Fatalf("Monday ET evening lost with Sunday spillover: rows=%d available=%v note=%q", len(bars), available, note)
	}
	bars, note, available = readUSCacheMinuteCandles(d, "AAPL", "NAS", "daytime", "20260810", "20260811", "", atET(2026, 8, 12, 12, 0))
	if !available || len(bars) != 2 || bars[1].Ts != atET(2026, 8, 11, 20, 0).Unix() {
		t.Fatalf("ET range end evening lost: rows=%d available=%v note=%q", len(bars), available, note)
	}
}

func TestUSMinuteWindowDoesNotRequireCalendarOrCutExplicitDates(t *testing.T) {
	now := atET(2026, 11, 27, 15, 30)
	start, end, note, err := usMinuteCacheWindow(&Deps{DataRoot: t.TempDir()}, "after", "20260801", "20260930", "", now)
	if err != nil || start.Format("20060102") != "20260801" || end.Format("20060102") != "20260930" || note != "" {
		t.Fatalf("requested window changed: %s..%s note=%q err=%v", start, end, note, err)
	}
}
