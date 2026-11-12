// U9 is a display object only. Official J cache bars remain unchanged.
package handlers

import (
	"context"
	"math"
	"sort"
	"sync"
	"time"
)

// Cause of the old always-failing append: one 30m lookup spanned the whole daily
// range and was cut at 1s, but the core builds 30m bars from many 1m provider
// pages, so a cold lookup cannot finish in 1s. The lookup is now per date, newest
// (visible) dates first, finished results are kept, and a date that is still being
// acquired is reported as its own "미확보(불러오는 중)" instead of a blanket failure.
// The daily response waits at most dailyU9LookupBudget for acquisition progress;
// acquisition itself is not cut off by that wait.
const dailyU9LookupBudget = time.Second

// A cold date needs several provider pages at the broker's rate limit.
var dailyU9PerDateBudget = 2 * time.Minute

const (
	dailyU9FinalTTL = 30 * time.Minute
	dailyU9LiveTTL  = 20 * time.Second
	dailyU9FailTTL  = 30 * time.Second
)

// dailyU9Fetch is replaceable by tests.
var dailyU9Fetch = fetchChartCacheContext

type dailyU9Entry struct {
	r      chartCacheResponse
	fail   string
	stored time.Time
	asof   time.Time
}

var dailyU9Store = struct {
	sync.Mutex
	entries map[string]dailyU9Entry
	wanted  map[string]map[string]time.Time // code -> date -> as-of
	running map[string]chan struct{}        // code -> closed when worker drains
}{entries: map[string]dailyU9Entry{}, wanted: map[string]map[string]time.Time{}, running: map[string]chan struct{}{}}

func resetDailyU9Store() {
	dailyU9Store.Lock()
	dailyU9Store.entries = map[string]dailyU9Entry{}
	dailyU9Store.wanted = map[string]map[string]time.Time{}
	dailyU9Store.Unlock()
}

// A completed session is evaluated at that date's fixed 20:30 cutoff.
func dailyU9CompletedAsOf(asof time.Time) bool {
	k := asof.In(kstZone)
	return k.Hour() == 20 && k.Minute() == 30 && k.Second() == 0
}

func dailyU9Key(d *Deps, code, date string) string {
	engine := ""
	if d != nil {
		engine = d.RustEngine
	}
	return engine + "|" + code + "|" + date
}

func dailyU9EntryFresh(e dailyU9Entry, asof time.Time) bool {
	age := time.Since(e.stored)
	switch {
	case e.fail != "":
		return age < dailyU9FailTTL
	case e.asof.Equal(asof) && dailyU9CompletedAsOf(asof):
		return age < dailyU9FinalTTL
	default:
		return age < dailyU9LiveTTL
	}
}

type dailyU9 struct {
	RegularClose *float64 `json:"regular_close"`
	AfterHigh    *float64 `json:"after_high"`
	AfterLow     *float64 `json:"after_low"`
	AfterClose   *float64 `json:"after_close"`
	Reason       string   `json:"reason"`
	QuotedAt     *string  `json:"quoted_at"`
	DisplayOnly  bool     `json:"display_only"`
}

// 30m cache bars are complete aggregates of KIS 1m, and 16:00/20:00
// are exact grid boundaries. Only after-window prices contribute. The daily V
// is already the whole trading day (2026-10-22) and the official KIS spec has
// no regular-only volume, so no volume is derived here.
func dailyU9FromMinutes(b dailyLiveCandle, r chartCacheResponse, fetchError string) *dailyU9 {
	out := &dailyU9{Reason: fetchError, DisplayOnly: true}
	if out.Reason == "" {
		out.Reason = chartCacheNote(r)
	}
	if out.Reason != "" {
		out.Reason = "미확보(" + out.Reason + ")"
		return out
	}
	day, err := time.ParseInLocation("20060102", b.Date, kstZone)
	if err != nil {
		out.Reason = "애프터 거래일 확인 실패"
		return out
	}
	out.RegularClose, _ = regularCloseFromMinutes(b.Date, r)
	start := day.Add(16 * time.Hour).Unix()
	end := day.Add(20 * time.Hour).Unix()
	asof, err := time.Parse(time.RFC3339, r.AsOf)
	if err != nil {
		out.Reason = "애프터 조회 시각 확인 실패"
		return out
	}
	h, l, c := b.H, b.L, b.C
	count := 0
	var quoted *string
	for _, bar := range r.Bars {
		m := bar.Candle
		if m.Ts < start || m.Ts >= end || m.Ts > asof.Unix() {
			continue
		}
		h = math.Max(h, m.High)
		l = math.Min(l, m.Low)
		c = m.Close
		count++
		quoted = bar.QuotedAt
	}
	// A healthy cache proves its selected window; missing after rows during
	// elapsed trading time are not evidence of an after-market price.
	if count == 0 {
		out.Reason = "데이터 없음"
		return out
	}
	out.AfterHigh = &h
	out.AfterLow = &l
	out.AfterClose = &c
	out.QuotedAt = quoted
	return out
}
func applyDailyU9(d *Deps, code string, bars []dailyLiveCandle, now time.Time) {
	if len(bars) == 0 {
		return
	}
	// KRX aftermarket is a separate market from NXT. If the J cache cannot
	// supply its after minutes, leave regular volume unavailable; never use NX.
	wk := dailyU9Key(d, code, "")
	asofs := make([]time.Time, len(bars))
	missing := []string{}
	dailyU9Store.Lock()
	for i := range bars {
		day, err := time.ParseInLocation("20060102", bars[i].Date, kstZone)
		if err != nil {
			continue
		}
		// Historical display is evaluated through that date's completed session;
		// a forming day always uses the current request instant.
		asofs[i] = now
		if cutoff := day.Add(20*time.Hour + 30*time.Minute); cutoff.Before(now) {
			asofs[i] = cutoff
		}
		if e, ok := dailyU9Store.entries[dailyU9Key(d, code, bars[i].Date)]; !ok || !dailyU9EntryFresh(e, asofs[i]) {
			missing = append(missing, bars[i].Date)
			if dailyU9Store.wanted[wk] == nil {
				dailyU9Store.wanted[wk] = map[string]time.Time{}
			}
			dailyU9Store.wanted[wk][bars[i].Date] = asofs[i]
		}
	}
	var done chan struct{}
	if len(missing) > 0 {
		if done = dailyU9Store.running[wk]; done == nil {
			done = make(chan struct{})
			dailyU9Store.running[wk] = done
			go dailyU9Worker(d, code, done)
		}
	}
	dailyU9Store.Unlock()
	if done != nil {
		timer := time.NewTimer(dailyU9LookupBudget)
		select {
		case <-done:
		case <-timer.C:
		}
		timer.Stop()
	}
	dailyU9Store.Lock()
	defer dailyU9Store.Unlock()
	for i := range bars {
		if asofs[i].IsZero() {
			bars[i].DailyDisplay = dailyU9FromMinutes(bars[i], chartCacheResponse{}, "애프터 거래일 확인 실패")
			continue
		}
		e, ok := dailyU9Store.entries[dailyU9Key(d, code, bars[i].Date)]
		if !ok || !dailyU9EntryFresh(e, asofs[i]) {
			bars[i].DailyDisplay = dailyU9FromMinutes(bars[i], chartCacheResponse{}, "불러오는 중")
			continue
		}
		bars[i].DailyDisplay = dailyU9FromMinutes(bars[i], e.r, e.fail)
	}
}

// dailyU9Worker acquires wanted dates newest first until none are left.
// Its lifetime is independent of the daily request that started it.
func dailyU9Worker(d *Deps, code string, done chan struct{}) {
	wk := dailyU9Key(d, code, "")
	defer func() {
		dailyU9Store.Lock()
		delete(dailyU9Store.running, code)
		dailyU9Store.Unlock()
		close(done)
	}()
	for {
		dailyU9Store.Lock()
		dates := make([]string, 0, len(dailyU9Store.wanted[wk]))
		for date := range dailyU9Store.wanted[wk] {
			dates = append(dates, date)
		}
		if len(dates) == 0 {
			dailyU9Store.Unlock()
			return
		}
		sort.Sort(sort.Reverse(sort.StringSlice(dates)))
		date := dates[0]
		asof := dailyU9Store.wanted[wk][date]
		delete(dailyU9Store.wanted[wk], date)
		dailyU9Store.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), dailyU9PerDateBudget)
		r, fail := dailyU9Fetch(ctx, d, code, "krx", "30m", date, date, false, asof)
		cancel()
		dailyU9Store.Lock()
		dailyU9Store.entries[dailyU9Key(d, code, date)] = dailyU9Entry{r: r, fail: fail, stored: time.Now(), asof: asof}
		dailyU9Store.Unlock()
	}
}

// The cache preserves the 15:30 closing-auction label. A 15:00 aggregate,
// a 15:00 aggregate or an incomplete auction is no substitute.
func regularCloseFromMinutes(date string, r chartCacheResponse) (*float64, *string) {
	day, err := time.ParseInLocation("20060102", date, kstZone)
	asof, asofErr := time.Parse(time.RFC3339, r.AsOf)
	if err != nil || asofErr != nil || !r.Verified || r.Health != "healthy" || r.Key.Axis != "J" {
		return nil, nil
	}
	closeAt := day.Add(15*time.Hour + 30*time.Minute)
	for _, bar := range r.Bars {
		if bar.Candle.Ts == closeAt.Unix() && bar.State == "Closed" && bar.Settlement > 0 && bar.Settlement <= asof.Unix() && !closeAt.After(asof) && finiteQuoteNumber(bar.Candle.Close) && bar.Candle.Close > 0 {
			price := bar.Candle.Close
			quoted := closeAt.UTC().Format(time.RFC3339)
			return &price, &quoted
		}
	}
	return nil, nil
}
