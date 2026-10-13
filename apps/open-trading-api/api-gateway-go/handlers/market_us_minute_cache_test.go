package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Adopted from the fixed P3K2 review reproduction; the calendar fixture is the
// gateway's existing official WTS artifact, with no service or broker calls.
func TestReviewP3K2WeekendKeepsLatestTradingDay(t *testing.T) {
	root := t.TempDir()
	c, err := loadSlotContract()
	if err != nil {
		t.Fatal(err)
	}
	var table wtsOfficialTable
	if err := json.Unmarshal(wtsOfficialJSON, &table); err != nil {
		t.Fatal(err)
	}
	doc, err := buildWTSCalendar(c, table, nil, nil, atET(2026, 8, 9, 12, 0))
	if err != nil {
		t.Fatal(err)
	}
	if err := writeCalendarAtomic(NewWTSCalendar(root).path(), doc); err != nil {
		t.Fatal(err)
	}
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
		json.NewEncoder(w).Encode(map[string]any{"key": input.Key, "source": "LS", "as_of": input.AsOf, "verified": true, "health": "healthy", "bars": bars})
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
	_, note, _ = readUSCacheMinuteCandles(d, "AAPL", "NAS", "regular", "", "", "10", atET(2026, 8, 9, 12, 0))
	if !strings.Contains(note, "2,048") || !strings.Contains(note, "잘라") {
		t.Fatalf("capacity truncation not explained: %q", note)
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
		json.NewEncoder(w).Encode(map[string]any{"key": input.Key, "source": "LS", "as_of": input.AsOf, "verified": true, "health": "healthy", "bars": bars})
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

// r2: use the checked-in WTS early-close authority and the actual query selector.
// Enumerate only its requested after-session minute grid (no HTTP/provider calls).
func TestReviewP3K2R2EarlyCloseWindowFitsCoreCapacity(t *testing.T) {
	root := t.TempDir()
	now := atET(2026, 11, 27, 15, 30)
	c, err := loadSlotContract()
	if err != nil {
		t.Fatal(err)
	}
	var table wtsOfficialTable
	if err := json.Unmarshal(wtsOfficialJSON, &table); err != nil {
		t.Fatal(err)
	}
	doc, err := buildWTSCalendar(c, table, nil, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	calendar := NewWTSCalendar(root)
	if err := writeCalendarAtomic(calendar.path(), doc); err != nil {
		t.Fatal(err)
	}
	start, end, note, err := usMinuteCacheWindow(&Deps{DataRoot: root}, "after", "", "", "", now)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := calendar.sessionSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	slots, dates := 0, 0
	for day := start; !day.After(end); day = day.AddDate(0, 0, 1) {
		e, err := reader.MarketLiveEntry("us", "regular", day.Format("20060102"))
		if err != nil {
			t.Fatal(err)
		}
		if e.State != calendarConfirmedOpen && e.State != calendarRuleOpen {
			continue
		}
		windows := []boundaryWindow{{WindowCode: "after", Start: "16:00:00", End: "20:00:00"}}
		if e.BoundaryOverrides != nil {
			windows = e.BoundaryOverrides.Windows
		}
		n := 0
		for _, w := range windows {
			if w.WindowCode != "after" {
				continue
			}
			a, err := time.ParseInLocation("2006-01-02 15:04:05", day.Format("2006-01-02")+" "+w.Start, now.Location())
			if err != nil {
				t.Fatal(err)
			}
			b, err := time.ParseInLocation("2006-01-02 15:04:05", day.Format("2006-01-02")+" "+w.End, now.Location())
			if err != nil {
				t.Fatal(err)
			}
			// core expected(): half-open slots, retaining timestamp <= as_of.
			for ts := a; ts.Before(b) && !ts.After(now); ts = ts.Add(time.Minute) {
				n++
			}
		}
		slots += n
		if n > 0 {
			dates++
		}
		t.Logf("date=%s expected_after_slots=%d", day.Format("2006-01-02"), n)
	}
	t.Logf("window=%s..%s active_dates=%d expected_slots=%d note=%q", start.Format("2006-01-02"), end.Format("2006-01-02"), dates, slots, note)
	if slots > 2048 {
		t.Fatalf("core rejects this query: expected slots=%d > MAX_BARS=2048", slots)
	}
	if dates != 8 || start.Format("2006-01-02") != "2026-11-17" || end.Format("2006-01-02") != "2026-11-27" {
		t.Fatalf("early-close date not counted in selected window: %s..%s active_dates=%d", start.Format("2006-01-02"), end.Format("2006-01-02"), dates)
	}
	if !strings.Contains(note, "2,048") || !strings.Contains(note, "최근 8 거래일") || !strings.Contains(note, "잘라") {
		t.Fatalf("truncation reason does not match actual range: %q", note)
	}
}
