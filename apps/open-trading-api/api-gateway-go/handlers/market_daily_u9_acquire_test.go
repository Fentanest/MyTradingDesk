package handlers

import (
	"context"
	"sync"
	"testing"
	"time"
)

// A cold 30m lookup needs many provider pages and cannot finish inside the daily
// response wait. The append must still happen: per date, newest first, finished
// dates kept, and later requests query only dates that are still missing.
func TestDailyU9AppendCompletesAcrossRequestsPerDate(t *testing.T) {
	resetDailyU9Store()
	t.Cleanup(resetDailyU9Store)
	original := dailyU9Fetch
	t.Cleanup(func() { dailyU9Fetch = original })
	var mu sync.Mutex
	var order []string
	dailyU9Fetch = func(ctx context.Context, d *Deps, code, venue, period, from, to string, adjusted bool, now time.Time) (chartCacheResponse, string) {
		if from != to || venue != "krx" || period != "30m" {
			t.Errorf("not a single-date krx 30m lookup: %s %s %s %s", venue, period, from, to)
		}
		mu.Lock()
		order = append(order, from)
		mu.Unlock()
		time.Sleep(600 * time.Millisecond) // cold acquisition
		day, _ := time.ParseInLocation("20060102", from, kstZone)
		bar := p3cBar(day.Add(16*time.Hour).Unix(), 10, "Closed")
		bar.Candle.High, bar.Candle.Low, bar.Candle.Close = 72000, 68000, 71500
		return chartCacheResponse{Health: "healthy", Verified: true, AsOf: now.UTC().Format(time.RFC3339), Bars: []chartCacheBar{bar}}, ""
	}
	dates := []string{"20261001", "20261002", "20261005"}
	now := time.Date(2026, 10, 6, 12, 0, 0, 0, kstZone)
	mk := func() []dailyLiveCandle {
		rows := []dailyLiveCandle{}
		for _, date := range dates {
			rows = append(rows, dailyLiveCandle{Date: date, O: 70000, H: 71000, L: 69000, C: 70500, V: 1})
		}
		return rows
	}
	d := &Deps{RustEngine: "http://core.invalid"}
	rows := mk()
	applyDailyU9(d, "005930", rows, now) // waits ~1s: only the newest date is finished
	if rows[2].DailyDisplay.AfterClose == nil || rows[0].DailyDisplay.AfterClose != nil || rows[0].DailyDisplay.Reason != "미확보(불러오는 중)" {
		t.Fatalf("newest-first / pending state wrong: %+v %+v", rows[2].DailyDisplay, rows[0].DailyDisplay)
	}
	time.Sleep(1500 * time.Millisecond)
	rows = mk()
	applyDailyU9(d, "005930", rows, now)
	for _, r := range rows {
		if r.DailyDisplay.AfterClose == nil || *r.DailyDisplay.AfterClose != 71500 || !r.DailyDisplay.DisplayOnly || r.C != 70500 {
			t.Fatalf("append not completed or official price changed: %+v", r)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(order) != 3 || order[0] != "20261005" {
		t.Fatalf("expected one lookup per date, newest first: %v", order)
	}
}
