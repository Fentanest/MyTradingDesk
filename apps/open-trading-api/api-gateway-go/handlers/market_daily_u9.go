// U9 is a display object only. Official J cache bars remain unchanged.
package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"math"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

// KRX after-hours display of the daily chart (display_only; official D/W/M/Y
// prices are never changed).
//
// Cause of the old always-failing append: one 30m lookup spanned the whole daily
// range and was cut at 1s, but the core built 30m bars from the whole 09:00-20:00
// day of 1m provider pages, so a cold lookup could not finish in 1s. Now:
//   - only the visible dates (newest dailyU9VisibleBars, or from the request's
//     daily_display_from) are looked up, newest first;
//   - the core is asked for the 15:30-20:00 window of ONE date, and uses the same
//     axis' stored 1m series when that provably covers the window;
//   - acquisition runs outside the daily request. The response waits at most
//     dailyU9LookupBudget for progress (it must not hold the official daily
//     bars), a date still being acquired is "미확보(불러오는 중)" and finished
//     dates are kept for later requests;
//   - acquisition for a date stops when no request has asked for it for
//     dailyU9Lease (symbol switched, chart closed): the HTTP call to the core is
//     cancelled, which ends the core's provider paging;
//   - at most dailyU9MaxWorkers symbols acquire at once; provider calls still go
//     through the shared KIS history budget.
const dailyU9LookupBudget = time.Second

const (
	dailyU9VisibleBars = 160
	dailyU9MaxWorkers  = 2

	dailyU9WindowStart = "153000" // keeps the 15:30 closing-auction bar for regular_close
	dailyU9WindowEnd   = "200000"
	dailyU9FinalTTL    = 30 * time.Minute
	dailyU9LiveTTL     = 20 * time.Second // after the value was shown once
	// A finished value nobody has fetched yet is kept for several 60s polls: a
	// slow acquisition must not expire before the chart's next poll can take it.
	dailyU9UndeliveredTTL = 3 * time.Minute
	dailyU9FailTTL        = 30 * time.Second
)

// A cold date needs several provider pages at the broker's rate limit.
var dailyU9PerDateBudget = 2 * time.Minute

// How long a wanted date stays alive without a new request asking for it. Longer
// than the chart's 60s daily poll, so acquisition continues between two polls.
var dailyU9Lease = 90 * time.Second

var dailyU9Slots = make(chan struct{}, dailyU9MaxWorkers)

// dailyU9Fetch is replaceable by tests.
var dailyU9Fetch = fetchDailyU9Window

type dailyU9Entry struct {
	r           chartCacheResponse
	fail        string
	stored      time.Time
	asof        time.Time
	deliveredAt time.Time // zero until a response carried it
}

type dailyU9Want struct {
	asof  time.Time
	lease time.Time
}

var dailyU9Store = struct {
	sync.Mutex
	entries map[string]dailyU9Entry
	wanted  map[string]map[string]dailyU9Want // symbol key -> date -> want
	running map[string]bool                   // symbol key -> a worker is alive
	changed chan struct{}                     // closed and replaced when an entry is stored
}{entries: map[string]dailyU9Entry{}, wanted: map[string]map[string]dailyU9Want{}, running: map[string]bool{}, changed: make(chan struct{})}

func resetDailyU9Store() {
	dailyU9Store.Lock()
	dailyU9Store.entries = map[string]dailyU9Entry{}
	dailyU9Store.wanted = map[string]map[string]dailyU9Want{}
	dailyU9Store.Unlock()
}

// The KIS daily-minute TR (FHKST03010230) keeps "최대 1년 분봉" (official workbook,
// 주식일별분봉조회 overview). A date older than one calendar year before the request
// date is outside what the provider supplies: it is not asked, and asking again
// cannot change that. The exact boundary near one year is not measured.
const dailyU9OutOfProviderRange = "공급자 제공 범위 밖(분봉 보관 1년)"

// dailyU9ProviderRangeStart is the first date still asked: the same month and day one
// year before the request date (KST), or that month's last day when it does not exist
// (Feb 29 -> Feb 28). time.AddDate would normalize Feb 29 to Mar 1 and drop Feb 28.
func dailyU9ProviderRangeStart(now time.Time) string {
	y, m, d := now.In(kstZone).Date()
	if last := time.Date(y-1, m+1, 0, 0, 0, 0, 0, kstZone).Day(); d > last {
		d = last
	}
	return time.Date(y-1, m, d, 0, 0, 0, 0, kstZone).Format("20060102")
}

func dailyU9BeyondProviderRange(date string, now time.Time) bool {
	return date < dailyU9ProviderRangeStart(now)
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
	case e.asof.Equal(asof) && dailyU9CompletedAsOf(asof) && e.r.Verified:
		// Only a verified finished session (a confirmed no-trade window included) is
		// kept long.
		return age < dailyU9FinalTTL
	case e.asof.Equal(asof) && dailyU9CompletedAsOf(asof):
		// An unverified answer for a past session is a failure to read, not a result:
		// it stays unverified (shown with its reason, never as finished) and is asked
		// again after dailyU9UndeliveredTTL, not on every 60s poll, so many unverified
		// dates cannot use up the shared history budget. A forming day keeps the live
		// lifetime below (its "so far" answer is a real-time value).
		return age < dailyU9UndeliveredTTL
	case e.deliveredAt.IsZero():
		return age < dailyU9UndeliveredTTL
	default:
		return time.Since(e.deliveredAt) < dailyU9LiveTTL
	}
}

// fetchDailyU9Window asks the core for one date's after-hours window of 30m bars.
func fetchDailyU9Window(ctx context.Context, d *Deps, code, date string, asof time.Time) (out chartCacheResponse, failure string) {
	if d == nil || d.RustEngine == "" {
		return out, "core-engine 미설정"
	}
	day, err := time.ParseInLocation("20060102", date, kstZone)
	if err != nil {
		return out, "조회 종료일 오류"
	}
	key := chartCacheKey{"kr", "J", code, "30m", false, "J"}
	iso := day.Format("2006-01-02")
	body, _ := json.Marshal(map[string]any{
		"key": key, "from": iso, "to": iso, "as_of": asof.UTC().Format(time.RFC3339), "min_bars": 1,
		"window_start": dailyU9WindowStart, "window_end": dailyU9WindowEnd,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(d.RustEngine, "/")+"/api/history-cache/window", bytes.NewReader(body))
	if err != nil {
		return out, "요청 생성 실패"
	}
	req.Header.Set("Content-Type", "application/json")
	raw, status, err := readChartResponse(req, dailyU9PerDateBudget)
	if err != nil || status != http.StatusOK {
		log.Printf("daily after-hours window failed symbol=%s date=%s status=%d", code, date, status)
		return out, "시세 조회 실패"
	}
	if json.Unmarshal(raw, &out) != nil || out.Key != key || out.Source != "KIS" || out.AsOf != asof.UTC().Format(time.RFC3339) || out.Bars == nil || out.Health == "" {
		return chartCacheResponse{}, "시세 응답 확인 실패"
	}
	return out, ""
}

type dailyU9 struct {
	RegularClose *float64 `json:"regular_close"`
	// after_high/after_low replace the daily candle's high/low in the after-hours view
	// (kr-daily-display.ts): the regular-session high/low extended by traded after-hours
	// bars, never the after-hours range alone. after_close is the last traded after bar's close.
	AfterHigh  *float64 `json:"after_high"`
	AfterLow   *float64 `json:"after_low"`
	AfterClose *float64 `json:"after_close"`
	Reason     string   `json:"reason"`
	QuotedAt   *string  `json:"quoted_at"` // trade time of the last after-hours row; null when unknown
	// QueryAsOf is the as_of of the core query this display came from, unchanged
	// however long the finished value was kept; null when no query answered yet.
	QueryAsOf   *string `json:"query_as_of"`
	DisplayOnly bool    `json:"display_only"`
}

// 30m cache bars are complete aggregates of KIS 1m, and 16:00/20:00
// are exact grid boundaries. Only after-window prices contribute. The daily V
// is already the whole trading day (2026-10-22) and the official KIS spec has
// no regular-only volume, so no volume is derived here.
func dailyU9FromMinutes(b dailyLiveCandle, r chartCacheResponse, fetchError string) *dailyU9 {
	out := &dailyU9{Reason: fetchError, DisplayOnly: true}
	if fetchError == "" && r.AsOf != "" {
		asOf := r.AsOf
		out.QueryAsOf = &asOf
	}
	// The core proved the window by a successful walk below its start and found no
	// trade: no after-hours value (never a regular-session price or a made-up bar),
	// and not "미확보". While the window is still open that is only "so far".
	if out.Reason == "" && r.Health == "no_trade" {
		if r.Verified && r.Reason == "window_no_trade" {
			out.Reason = "장후 거래 없음"
		} else {
			out.Reason = "장후 거래 아직 없음"
		}
		return out
	}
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
		// A zero-volume bar is the provider's no-trade row (kept by the core as
		// received); its price is not an after-hours trade, so it never makes a value.
		if m.Ts < start || m.Ts >= end || m.Ts > asof.Unix() || !(m.Volume > 0) {
			continue
		}
		h = math.Max(h, m.High)
		l = math.Min(l, m.Low)
		c = m.Close
		count++
		quoted = bar.QuotedAt
	}
	// A healthy cache proves its selected window; no traded after-hours bar during
	// elapsed trading time is no after-market price (shown as no trade, value "-").
	if count == 0 {
		out.Reason = "장후 거래 아직 없음"
		if asof.Unix() >= end {
			out.Reason = "장후 거래 없음"
		}
		return out
	}
	out.AfterHigh = &h
	out.AfterLow = &l
	out.AfterClose = &c
	out.QuotedAt = quoted
	return out
}

// applyDailyU9 fills DailyDisplay for the visible dates only. from (YYYYMMDD,
// optional) is the first visible date; default is the newest dailyU9VisibleBars.
func applyDailyU9(d *Deps, code string, bars []dailyLiveCandle, now time.Time) {
	applyDailyU9Range(d, code, bars, now, "")
}

func applyDailyU9Range(d *Deps, code string, bars []dailyLiveCandle, now time.Time, from string) {
	if len(bars) == 0 {
		return
	}
	first := 0
	if from != "" {
		for first < len(bars) && bars[first].Date < from {
			first++
		}
	} else if len(bars) > dailyU9VisibleBars {
		first = len(bars) - dailyU9VisibleBars
	}
	wk := dailyU9Key(d, code, "")
	asofs := make([]time.Time, len(bars))
	start := false
	dailyU9Store.Lock()
	for i := first; i < len(bars); i++ {
		day, err := time.ParseInLocation("20060102", bars[i].Date, kstZone)
		if err != nil || dailyU9BeyondProviderRange(bars[i].Date, now) {
			continue
		}
		// Historical display is evaluated through that date's completed session;
		// a forming day always uses the current request instant.
		asofs[i] = now
		if cutoff := day.Add(20*time.Hour + 30*time.Minute); cutoff.Before(now) {
			asofs[i] = cutoff
		}
		if e, ok := dailyU9Store.entries[dailyU9Key(d, code, bars[i].Date)]; ok && dailyU9EntryFresh(e, asofs[i]) {
			continue
		}
		if dailyU9Store.wanted[wk] == nil {
			dailyU9Store.wanted[wk] = map[string]dailyU9Want{}
		}
		dailyU9Store.wanted[wk][bars[i].Date] = dailyU9Want{asof: asofs[i], lease: time.Now().Add(dailyU9Lease)}
		start = true
	}
	if start && !dailyU9Store.running[wk] {
		dailyU9Store.running[wk] = true
		go dailyU9Worker(d, code)
	}
	dailyU9Store.Unlock()
	// Wait (bounded) for progress; the official daily bars are never held longer.
	timer := time.NewTimer(dailyU9LookupBudget)
	defer timer.Stop()
	for {
		dailyU9Store.Lock()
		complete := true
		for i := first; i < len(bars); i++ {
			if asofs[i].IsZero() {
				continue
			}
			if e, ok := dailyU9Store.entries[dailyU9Key(d, code, bars[i].Date)]; !ok || !dailyU9EntryFresh(e, asofs[i]) {
				complete = false
			}
		}
		changed := dailyU9Store.changed
		dailyU9Store.Unlock()
		if complete {
			break
		}
		select {
		case <-changed:
			continue
		case <-timer.C:
		}
		break
	}
	dailyU9Store.Lock()
	defer dailyU9Store.Unlock()
	for i := first; i < len(bars); i++ {
		if dailyU9BeyondProviderRange(bars[i].Date, now) {
			// A fixed fact, not a failure to retry: no value, no query time.
			bars[i].DailyDisplay = &dailyU9{Reason: dailyU9OutOfProviderRange, DisplayOnly: true}
			continue
		}
		if asofs[i].IsZero() {
			bars[i].DailyDisplay = dailyU9FromMinutes(bars[i], chartCacheResponse{}, "애프터 거래일 확인 실패")
			continue
		}
		e, ok := dailyU9Store.entries[dailyU9Key(d, code, bars[i].Date)]
		if !ok || !dailyU9EntryFresh(e, asofs[i]) {
			// A date that is not stored yet is wanted by the live worker started
			// (or already running) above; it is being acquired.
			bars[i].DailyDisplay = dailyU9FromMinutes(bars[i], chartCacheResponse{}, "불러오는 중")
			continue
		}
		if e.deliveredAt.IsZero() && e.fail == "" {
			e.deliveredAt = time.Now()
			dailyU9Store.entries[dailyU9Key(d, code, bars[i].Date)] = e
		}
		bars[i].DailyDisplay = dailyU9FromMinutes(bars[i], e.r, e.fail)
	}
}

// dailyU9Worker acquires wanted dates newest first. It ends when no date is
// wanted (leases lapse when requests stop), and it deregisters itself under the
// same lock that found the queue empty, so a later request always starts a new
// worker instead of waiting on a finished one.
func dailyU9Worker(d *Deps, code string) {
	wk := dailyU9Key(d, code, "")
	for {
		dailyU9Store.Lock()
		now := time.Now()
		dates := []string{}
		for date, want := range dailyU9Store.wanted[wk] {
			if want.lease.Before(now) {
				delete(dailyU9Store.wanted[wk], date)
				continue
			}
			dates = append(dates, date)
		}
		if len(dates) == 0 {
			delete(dailyU9Store.running, wk)
			delete(dailyU9Store.wanted, wk)
			dailyU9Store.Unlock()
			return
		}
		sort.Sort(sort.Reverse(sort.StringSlice(dates)))
		dailyU9Store.Unlock()
		date := dates[0]
		dailyU9AcquireDate(d, code, wk, date)
	}
}

func dailyU9WantAlive(wk, date string) (dailyU9Want, bool) {
	dailyU9Store.Lock()
	defer dailyU9Store.Unlock()
	want, ok := dailyU9Store.wanted[wk][date]
	return want, ok && want.lease.After(time.Now())
}

func dailyU9AcquireDate(d *Deps, code, wk, date string) {
	// Concurrent symbols are capped; waiting for a slot also ends when the want lapses.
	for acquired := false; !acquired; {
		select {
		case dailyU9Slots <- struct{}{}:
			acquired = true
		case <-time.After(time.Second):
			if _, alive := dailyU9WantAlive(wk, date); !alive {
				dailyU9Store.Lock()
				delete(dailyU9Store.wanted[wk], date)
				dailyU9Store.Unlock()
				return
			}
		}
	}
	defer func() { <-dailyU9Slots }()
	want, alive := dailyU9WantAlive(wk, date)
	if !alive {
		dailyU9Store.Lock()
		delete(dailyU9Store.wanted[wk], date)
		dailyU9Store.Unlock()
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), dailyU9PerDateBudget)
	defer cancel()
	stop := make(chan struct{})
	defer close(stop)
	go func() { // cancel the core call when nobody asks for this date any more
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				if _, alive := dailyU9WantAlive(wk, date); !alive {
					cancel()
					return
				}
			}
		}
	}()
	r, fail := dailyU9Fetch(ctx, d, code, date, want.asof)
	dailyU9Store.Lock()
	defer dailyU9Store.Unlock()
	current, wantedNow := dailyU9Store.wanted[wk][date]
	delete(dailyU9Store.wanted[wk], date)
	if fail != "" && (!wantedNow || !current.lease.After(time.Now())) {
		return // abandoned (nobody asks for it any more): nothing stored, nothing claimed
	}
	dailyU9Store.entries[dailyU9Key(d, code, date)] = dailyU9Entry{r: r, fail: fail, stored: time.Now(), asof: want.asof}
	close(dailyU9Store.changed)
	dailyU9Store.changed = make(chan struct{})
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
