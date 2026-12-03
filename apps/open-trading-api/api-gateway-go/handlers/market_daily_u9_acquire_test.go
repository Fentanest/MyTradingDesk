package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type u9Stub struct {
	mu    sync.Mutex
	calls []string
	delay time.Duration
	fail  func(date string) string
}

func (s *u9Stub) install(t *testing.T) {
	resetDailyU9Store()
	original := dailyU9Fetch
	t.Cleanup(func() {
		u9WaitForWorkers(t)
		dailyU9Fetch = original
		resetDailyU9Store()
	})
	dailyU9Fetch = func(ctx context.Context, d *Deps, code, date string, asof time.Time) (chartCacheResponse, string) {
		s.mu.Lock()
		s.calls = append(s.calls, code+":"+date)
		s.mu.Unlock()
		select {
		case <-time.After(s.delay):
		case <-ctx.Done():
			return chartCacheResponse{}, "시세 조회 실패"
		}
		if s.fail != nil {
			if reason := s.fail(date); reason != "" {
				return chartCacheResponse{}, reason
			}
		}
		day, _ := time.ParseInLocation("20060102", date, kstZone)
		bar := p3cBar(day.Add(16*time.Hour).Unix(), 10, "Closed")
		bar.Candle.High, bar.Candle.Low, bar.Candle.Close = 72000, 68000, 71500
		return chartCacheResponse{Health: "healthy", Verified: true, AsOf: asof.UTC().Format(time.RFC3339), Bars: []chartCacheBar{bar}}, ""
	}
}
func (s *u9Stub) count() int { s.mu.Lock(); defer s.mu.Unlock(); return len(s.calls) }

func u9Rows(dates ...string) []dailyLiveCandle {
	rows := []dailyLiveCandle{}
	for _, date := range dates {
		rows = append(rows, dailyLiveCandle{Date: date, O: 70000, H: 71000, L: 69000, C: 70500, V: 1})
	}
	return rows
}

var u9Now = time.Date(2026, 10, 6, 12, 0, 0, 0, kstZone)

func u9Backdate(d time.Duration) {
	dailyU9Store.Lock()
	for k, e := range dailyU9Store.entries {
		e.stored = e.stored.Add(-d)
		dailyU9Store.entries[k] = e
	}
	dailyU9Store.Unlock()
}

func u9WaitForWorkers(t *testing.T) {
	t.Helper()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	timeout := time.NewTimer(2 * time.Second)
	defer timeout.Stop()
	for {
		dailyU9Store.Lock()
		running := len(dailyU9Store.running)
		dailyU9Store.Unlock()
		if running == 0 {
			return
		}
		select {
		case <-ticker.C:
		case <-timeout.C:
			t.Fatalf("finished worker still registered: %d running", running)
		}
	}
}

// A cold lookup is slower than the daily response's wait. The append must still
// happen: per date, newest first, finished dates kept, later requests query only
// dates that are still missing.
func TestDailyU9AppendCompletesAcrossRequestsPerDate(t *testing.T) {
	stub := &u9Stub{delay: 600 * time.Millisecond}
	stub.install(t)
	d := &Deps{RustEngine: "http://core.invalid"}
	rows := u9Rows("20261001", "20261002", "20261005")
	applyDailyU9(u9At(d, u9Now), "005930", rows) // waits ~1s: only the newest date is finished
	if rows[2].DailyDisplay.AfterClose == nil || rows[0].DailyDisplay.AfterClose != nil || rows[0].DailyDisplay.Reason != "미확보(불러오는 중)" {
		t.Fatalf("newest-first / pending state wrong: %+v %+v", rows[2].DailyDisplay, rows[0].DailyDisplay)
	}
	u9WaitForWorkers(t)
	rows = u9Rows("20261001", "20261002", "20261005")
	applyDailyU9(u9At(d, u9Now), "005930", rows)
	for _, r := range rows {
		if r.DailyDisplay.AfterClose == nil || *r.DailyDisplay.AfterClose != 71500 || !r.DailyDisplay.DisplayOnly || r.C != 70500 {
			t.Fatalf("append not completed or official price changed: %+v", r)
		}
	}
	if stub.count() != 3 || stub.calls[0] != "005930:20261005" {
		t.Fatalf("expected one lookup per date, newest first: %v", stub.calls)
	}
}

// Only the visible dates are looked up; older bars are left untouched.
func TestDailyU9LooksUpOnlyVisibleDates(t *testing.T) {
	stub := &u9Stub{}
	stub.install(t)
	d := &Deps{RustEngine: "http://core.invalid"}
	dates := []string{}
	day := time.Date(2026, 1, 1, 0, 0, 0, 0, kstZone)
	for len(dates) < dailyU9VisibleBars+40 {
		dates = append(dates, day.Format("20060102"))
		day = day.AddDate(0, 0, 1)
	}
	rows := u9Rows(dates...)
	budget := dailyU9PerDateBudget
	t.Cleanup(func() {
		u9WaitForWorkers(t)
		dailyU9PerDateBudget = budget
	})
	dailyU9PerDateBudget = time.Minute
	applyDailyU9Range(u9At(d, day.AddDate(0, 0, 5)), "005930", rows, dates[len(dates)-5]) // only the last 5 dates are visible
	applyDailyU9(u9At(d, day.AddDate(0, 0, 5)), "000660", u9Rows(dates...))               // default: newest dailyU9VisibleBars
	u9WaitForWorkers(t)
	if rows[0].DailyDisplay != nil || rows[len(rows)-6].DailyDisplay != nil || rows[len(rows)-1].DailyDisplay == nil {
		t.Fatal("dates outside the visible range were handled")
	}
	stub.mu.Lock()
	n := map[string]int{}
	for _, c := range stub.calls {
		n[c[:6]]++
	}
	stub.mu.Unlock()
	if n["005930"] != 5 || n["000660"] != dailyU9VisibleBars {
		t.Fatalf("looked up more than the visible dates: %v", n)
	}
}

// G3: after entries expire, after a failure, and for a new date, a new request
// really acquires again; "불러오는 중" is never shown with no work behind it.
func TestDailyU9ReacquiresAfterExpiryFailureAndNewDate(t *testing.T) {
	failing := atomic.Bool{}
	failing.Store(true)
	stub := &u9Stub{fail: func(date string) string {
		if failing.Load() {
			return "시세 조회 실패"
		}
		return ""
	}}
	stub.install(t)
	d := &Deps{RustEngine: "http://core.invalid"}
	rows := u9Rows("20261002", "20261005")
	applyDailyU9(u9At(d, u9Now), "005930", rows)
	if rows[1].DailyDisplay.Reason != "미확보(시세 조회 실패)" || stub.count() != 2 {
		t.Fatalf("failure not shown per date: %+v calls=%d", rows[1].DailyDisplay, stub.count())
	}
	failing.Store(false)
	u9Backdate(dailyU9FailTTL + time.Second) // failure TTL over
	rows = u9Rows("20261002", "20261005")
	applyDailyU9(u9At(d, u9Now), "005930", rows)
	if rows[1].DailyDisplay.AfterClose == nil || stub.count() != 4 {
		t.Fatalf("no new acquisition after a failure: %+v calls=%d", rows[1].DailyDisplay, stub.count())
	}
	u9Backdate(dailyU9FinalTTL + time.Second) // completed-date TTL over
	rows = u9Rows("20261002", "20261005")
	applyDailyU9(u9At(d, u9Now), "005930", rows)
	if rows[1].DailyDisplay.AfterClose == nil || stub.count() != 6 {
		t.Fatalf("no new acquisition after TTL expiry: %+v calls=%d", rows[1].DailyDisplay, stub.count())
	}
	rows = u9Rows("20261001", "20261002", "20261005") // a new date
	applyDailyU9(u9At(d, u9Now), "005930", rows)
	if rows[0].DailyDisplay.AfterClose == nil || stub.count() != 7 {
		t.Fatalf("new date not acquired: %+v calls=%d", rows[0].DailyDisplay, stub.count())
	}
	u9WaitForWorkers(t)
}

// G4: acquisition for a date ends, with the core call cancelled, when nothing asks
// for it any more (symbol switched / chart closed).
func TestDailyU9AcquisitionStopsWhenNoLongerRequested(t *testing.T) {
	cancelled := make(chan struct{})
	resetDailyU9Store()
	original, lease := dailyU9Fetch, dailyU9Lease
	t.Cleanup(func() {
		u9WaitForWorkers(t)
		dailyU9Fetch, dailyU9Lease = original, lease
		resetDailyU9Store()
	})
	dailyU9Lease = 1500 * time.Millisecond
	started := make(chan struct{}, 1)
	dailyU9Fetch = func(ctx context.Context, d *Deps, code, date string, asof time.Time) (chartCacheResponse, string) {
		started <- struct{}{}
		<-ctx.Done()
		close(cancelled)
		return chartCacheResponse{}, "시세 조회 실패"
	}
	d := &Deps{RustEngine: "http://core.invalid"}
	applyDailyU9(u9At(d, u9Now), "005930", u9Rows("20261005"))
	<-started
	select {
	case <-cancelled:
	case <-time.After(6 * time.Second):
		t.Fatal("in-flight core call was not cancelled after the request lapsed")
	}
	u9WaitForWorkers(t)
	dailyU9Store.Lock()
	defer dailyU9Store.Unlock()
	if len(dailyU9Store.entries) != 0 || len(dailyU9Store.running) != 0 {
		t.Fatalf("abandoned acquisition left state: entries=%d running=%v", len(dailyU9Store.entries), dailyU9Store.running)
	}
}

// G4: no more than dailyU9MaxWorkers symbols acquire at the same time.
func TestDailyU9ConcurrentSymbolsAreCapped(t *testing.T) {
	var active, peak atomic.Int32
	resetDailyU9Store()
	original := dailyU9Fetch
	t.Cleanup(func() {
		u9WaitForWorkers(t)
		dailyU9Fetch = original
		resetDailyU9Store()
	})
	dailyU9Fetch = func(ctx context.Context, d *Deps, code, date string, asof time.Time) (chartCacheResponse, string) {
		n := active.Add(1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		time.Sleep(300 * time.Millisecond)
		active.Add(-1)
		return chartCacheResponse{Health: "healthy", Verified: true, AsOf: asof.UTC().Format(time.RFC3339), Bars: []chartCacheBar{}}, ""
	}
	d := &Deps{RustEngine: "http://core.invalid"}
	u9At(d, u9Now)
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			applyDailyU9(d, fmt.Sprintf("00593%d", i), u9Rows("20261005"))
		}(i)
	}
	wg.Wait()
	u9WaitForWorkers(t)
	if peak.Load() > dailyU9MaxWorkers || peak.Load() == 0 {
		t.Fatalf("peak concurrent acquisitions=%d, cap=%d", peak.Load(), dailyU9MaxWorkers)
	}
}

// The core is asked for ONE date's 15:30-20:00 window, not the whole day or range.
func TestDailyU9AsksCoreForOneDateWindow(t *testing.T) {
	var got map[string]any
	var path string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		json.NewDecoder(r.Body).Decode(&got)
		var in struct {
			Key  chartCacheKey `json:"key"`
			AsOf string        `json:"as_of"`
		}
		raw, _ := json.Marshal(got)
		json.Unmarshal(raw, &in)
		asofAt, _ := time.Parse(time.RFC3339, in.AsOf)
		dayAt := time.Date(2026, 10, 2, 0, 0, 0, 0, kstZone)
		json.NewEncoder(w).Encode(chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: "KIS", Health: "healthy", Verified: true, Bars: []chartCacheBar{},
			WindowObservation: n22Observation(t, "005930", dayAt, asofAt, "1")})
	}))
	defer server.Close()
	asof := time.Date(2026, 10, 2, 20, 30, 0, 0, kstZone)
	_, fail := fetchDailyU9Window(context.Background(), &Deps{RustEngine: server.URL}, "005930", "20261002", asof)
	if fail != "" || path != "/api/history-cache/window" || got["from"] != "2026-10-02" || got["to"] != "2026-10-02" ||
		got["window_start"] != "153000" || got["window_end"] != "200000" {
		t.Fatalf("fail=%q path=%s body=%v", fail, path, got)
	}
}

// R2-G4UI: a value that finished after the response (slow acquisition) must still be
// there for the chart's next poll, 60s later, and is then shown. Same for the live day.
func TestDailyU9FinishedValueSurvivesUntilNextPoll(t *testing.T) {
	stub := &u9Stub{delay: 1800 * time.Millisecond}
	stub.install(t)
	d := &Deps{RustEngine: "http://core.invalid"}
	now := time.Date(2026, 10, 6, 17, 0, 0, 0, kstZone) // the day is still forming
	rows := u9Rows("20261006")
	applyDailyU9(u9At(d, now), "005930", rows)
	if rows[0].DailyDisplay.Reason != "미확보(불러오는 중)" {
		t.Fatalf("first response should be pending: %+v", rows[0].DailyDisplay)
	}
	u9WaitForWorkers(t)
	u9Backdate(60 * time.Second) // next poll is 60s after the first response
	rows = u9Rows("20261006")
	applyDailyU9(u9At(d, now.Add(time.Minute)), "005930", rows)
	if rows[0].DailyDisplay.AfterClose == nil || stub.count() != 1 {
		t.Fatalf("finished value expired before the next poll: %+v calls=%d", rows[0].DailyDisplay, stub.count())
	}
}

// R3-G4E: the core's verified no-trade window is "장후 거래 없음" with no value (not
// "미확보", never the regular price), it is kept like any finished value so the same
// window is not asked again, and an open window is only "아직 없음".
func TestDailyU9VerifiedNoTradeWindowIsNotUnavailableAndIsReused(t *testing.T) {
	var calls atomic.Int32
	resetDailyU9Store()
	original := dailyU9Fetch
	t.Cleanup(func() {
		u9WaitForWorkers(t)
		dailyU9Fetch = original
		resetDailyU9Store()
	})
	dailyU9Fetch = func(ctx context.Context, d *Deps, code, date string, asof time.Time) (chartCacheResponse, string) {
		calls.Add(1)
		return chartCacheResponse{Health: "no_trade", Verified: true, Reason: "window_no_trade", AsOf: asof.UTC().Format(time.RFC3339), Bars: []chartCacheBar{}}, ""
	}
	d := &Deps{RustEngine: "http://core.invalid"}
	for i := 0; i < 2; i++ {
		rows := u9Rows("20261002")
		applyDailyU9(u9At(d, u9Now), "005930", rows)
		got := rows[0].DailyDisplay
		if got.Reason != "장후 거래 없음" || got.AfterClose != nil || got.AfterHigh != nil || got.RegularClose != nil {
			t.Fatalf("verified no-trade window shown as %+v", got)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("finished no-trade window asked again: calls=%d", calls.Load())
	}
	open := dailyU9FromMinutes(u9Rows("20261006")[0], chartCacheResponse{Health: "no_trade", Verified: false, Reason: "window_no_trade_so_far", AsOf: "2026-10-06T09:00:00Z"}, "")
	if open.Reason != "장후 거래 아직 없음" || open.AfterClose != nil {
		t.Fatalf("open window shown as %+v", open)
	}
	unprovided := dailyU9FromMinutes(u9Rows("20261002")[0], chartCacheResponse{Health: "provider_not_provided", Reason: "window_rows_not_provided", AsOf: "2026-10-02T11:30:00Z"}, "")
	if unprovided.Reason == "장후 거래 없음" || unprovided.Reason == "장후 거래 아직 없음" {
		t.Fatalf("unproved window read as no trade: %+v", unprovided)
	}
}

// R3-G4TIME: a finished value kept and delivered later carries the as_of of the query it
// came from (not the delivery time), and no trade time is invented when the core sends none.
func TestDailyU9KeptValueCarriesItsQueryAsOf(t *testing.T) {
	resetDailyU9Store()
	t.Cleanup(resetDailyU9Store)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var in map[string]any
		json.NewDecoder(req.Body).Decode(&in)
		day, _ := time.ParseInLocation("20060102", "20261112", kstZone)
		asofAt, _ := time.Parse(time.RFC3339, in["as_of"].(string))
		// The real core Bar has no quoted_at.
		json.NewEncoder(w).Encode(map[string]any{"key": in["key"], "as_of": in["as_of"], "source": "KIS", "health": "healthy", "verified": true,
			"bars": []any{map[string]any{"candle": map[string]any{"ts": day.Add(17*time.Hour + 30*time.Minute).Unix(), "open": 100, "high": 110, "low": 99, "close": 105, "volume": 7},
				"settlement_at": day.Add(18 * time.Hour).Unix(), "state": "Closed", "current_bar": false}},
			"window_observation": n22Observation(t, "005930", day, asofAt, "1")})
	}))
	defer server.Close()
	d := &Deps{RustEngine: server.URL}
	queried := time.Date(2026, 11, 12, 18, 0, 0, 0, kstZone)
	rows := u9Rows("20261112")
	applyDailyU9(u9At(d, queried), "005930", rows)
	if rows[0].DailyDisplay.AfterClose == nil {
		t.Fatalf("value not acquired: %+v", rows[0].DailyDisplay)
	}
	rows = u9Rows("20261112")
	applyDailyU9(u9At(d, queried.Add(2*time.Minute)), "005930", rows) // kept value, delivered at 18:02
	got := rows[0].DailyDisplay
	want := queried.UTC().Format(time.RFC3339)
	if got.AfterClose == nil || *got.AfterClose != 105 || got.QueryAsOf == nil || *got.QueryAsOf != want || got.QuotedAt != nil {
		t.Fatalf("kept value lost its query time or invented a trade time: %+v query_as_of=%v", got, got.QueryAsOf)
	}
}

// Only a verified finished session is kept for dailyU9FinalTTL. An unverified core
// answer for a past date (not provided, unparsed rows, query failure) is never shown as
// finished and is asked again after dailyU9UndeliveredTTL (3 min), not on every 60s poll:
// over polls at 0,1,2,3 minutes it is asked twice, a verified date once.
func TestDailyU9UnverifiedPastDateIsNotKeptAsFinished(t *testing.T) {
	calls := map[string]int{}
	var mu sync.Mutex
	resetDailyU9Store()
	original := dailyU9Fetch
	t.Cleanup(func() {
		u9WaitForWorkers(t)
		dailyU9Fetch = original
		resetDailyU9Store()
	})
	dailyU9Fetch = func(ctx context.Context, d *Deps, code, date string, asof time.Time) (chartCacheResponse, string) {
		mu.Lock()
		calls[date]++
		mu.Unlock()
		if date == "20261002" {
			return chartCacheResponse{Health: "provider_not_provided", Reason: "window_rows_not_provided", AsOf: asof.UTC().Format(time.RFC3339), Bars: []chartCacheBar{}}, ""
		}
		return chartCacheResponse{Health: "no_trade", Verified: true, Reason: "window_no_trade", AsOf: asof.UTC().Format(time.RFC3339), Bars: []chartCacheBar{}}, ""
	}
	d := &Deps{RustEngine: "http://core.invalid"}
	for poll := 0; poll < 4; poll++ {
		rows := u9Rows("20261001", "20261002")
		applyDailyU9(u9At(d, u9Now.Add(time.Duration(poll)*time.Minute)), "005930", rows)
		if got := rows[1].DailyDisplay; !strings.HasPrefix(got.Reason, "미확보(") || got.AfterClose != nil || got.RegularClose != nil {
			t.Fatalf("poll %d: unverified date shown as finished: %+v", poll, rows[1].DailyDisplay)
		}
		u9WaitForWorkers(t) // finish acquiring any re-requested date
		dailyU9Store.Lock() // the next poll is 60s later
		for k, e := range dailyU9Store.entries {
			e.stored = e.stored.Add(-time.Minute)
			if !e.deliveredAt.IsZero() {
				e.deliveredAt = e.deliveredAt.Add(-time.Minute)
			}
			dailyU9Store.entries[k] = e
		}
		dailyU9Store.Unlock()
	}
	mu.Lock()
	defer mu.Unlock()
	if calls["20261001"] != 1 || calls["20261002"] != 2 {
		t.Fatalf("calls per date over polls at 0..3 min = %v, want verified 1 and unverified 2 (again only after 3 min)", calls)
	}
}

func TestDailyU9IncompleteWindowIsUnavailableAndExpiresBeforeFinalTTL(t *testing.T) {
	day := time.Date(2026, 10, 2, 0, 0, 0, 0, kstZone)
	asof := day.Add(20*time.Hour + 30*time.Minute)
	bar := p3cBar(day.Add(18*time.Hour).Unix(), 10, "Closed")
	bar.Candle.High, bar.Candle.Low, bar.Candle.Close = 72000, 68000, 71500
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(chartCacheResponse{
			Key: chartCacheKey{"kr", "J", "005930", "30m", false, "J"}, Source: "KIS",
			AsOf: asof.UTC().Format(time.RFC3339), Health: "unverified", Reason: "window_rows_incomplete",
			Bars: []chartCacheBar{bar},
		})
	}))
	defer server.Close()
	r, fail := fetchDailyU9Window(context.Background(), &Deps{RustEngine: server.URL}, "005930", "20261002", asof)
	if fail != "" || len(r.Bars) != 1 || r.Bars[0].Candle.Close != bar.Candle.Close {
		t.Fatalf("incomplete response was rejected or lost its bar: %+v failure=%q", r, fail)
	}
	got := dailyU9FromMinutes(u9Rows("20261002")[0], r, "")
	if got.AfterHigh != nil || got.AfterLow != nil || got.AfterClose != nil || got.AfterObs != nil ||
		!strings.HasPrefix(got.Reason, "미확보(") || !strings.Contains(got.Reason, "window_rows_incomplete") {
		t.Fatalf("incomplete response promoted to a finished price or lost its reason: %+v", got)
	}
	e := dailyU9Entry{r: r, asof: asof, stored: time.Now()}
	if !dailyU9EntryFresh(e, asof) {
		t.Fatal("incomplete response should be briefly reusable")
	}
	e.stored = e.stored.Add(-dailyU9UndeliveredTTL)
	if dailyU9EntryFresh(e, asof) {
		t.Fatal("incomplete response remained fresh after the unverified TTL")
	}
}

// R4-G4-V0: a zero-volume after-hours bar is the provider's no-trade row. Its price is
// never an after-hours trade value: an all-zero window is "장후 거래 없음" with no value,
// and in a partly traded window only the traded bars make high/low/close.
func TestDailyU9ZeroVolumeAfterBarsMakeNoValue(t *testing.T) {
	day, _ := time.ParseInLocation("20060102", "20261002", kstZone)
	asof := day.Add(20*time.Hour + 30*time.Minute).UTC().Format(time.RFC3339)
	noTrade := p3cBar(day.Add(17*time.Hour+30*time.Minute).Unix(), 0, "Closed")
	noTrade.Candle.High, noTrade.Candle.Low, noTrade.Candle.Close = 99999, 1, 50000
	row := u9Rows("20261002")[0]
	all0 := dailyU9FromMinutes(row, chartCacheResponse{Health: "healthy", Verified: true, AsOf: asof, Bars: []chartCacheBar{noTrade}}, "")
	if all0.AfterHigh != nil || all0.AfterLow != nil || all0.AfterClose != nil || all0.Reason != "장후 거래 없음" {
		t.Fatalf("zero-volume window shown as an after-hours trade: %+v", all0)
	}
	traded := p3cBar(day.Add(16*time.Hour).Unix(), 5, "Closed")
	traded.Candle.High, traded.Candle.Low, traded.Candle.Close = 72000, 68000, 71500
	part := dailyU9FromMinutes(row, chartCacheResponse{Health: "healthy", Verified: true, AsOf: asof, Bars: []chartCacheBar{traded, noTrade}}, "")
	if part.AfterHigh == nil || *part.AfterHigh != 72000 || *part.AfterLow != 68000 || *part.AfterClose != 71500 || part.Reason != "" {
		t.Fatalf("partly traded window used a no-trade bar: %+v", part)
	}
}

// R4 provider range: FHKST03010230 keeps at most one year of minutes. An older date is
// not asked and is shown with the fixed reason (no value, no query time); permanent /
// unparsed / transient reasons are told apart.
func TestDailyU9DateBeyondProviderRangeIsNotAskedAndSaysWhy(t *testing.T) {
	stub := &u9Stub{}
	stub.install(t)
	d := &Deps{RustEngine: "http://core.invalid"}
	now := time.Date(2026, 11, 12, 12, 0, 0, 0, kstZone)
	for i := 0; i < 2; i++ {
		rows := u9Rows("20251111", "20251112")
		applyDailyU9Range(u9At(d, now), "005930", rows, "20251101")
		out, in := rows[0].DailyDisplay, rows[1].DailyDisplay
		if out.Reason != dailyU9OutOfProviderRange || out.AfterClose != nil || out.RegularClose != nil || out.QueryAsOf != nil {
			t.Fatalf("date beyond the provider range: %+v", out)
		}
		if in.AfterClose == nil {
			t.Fatalf("date inside the range was not acquired: %+v", in)
		}
	}
	stub.mu.Lock()
	calls := append([]string(nil), stub.calls...)
	stub.mu.Unlock()
	if len(calls) != 1 || calls[0] != "005930:20251112" {
		t.Fatalf("provider asked for %v, want only the in-range date once", calls)
	}
	row := u9Rows("20261002")[0]
	unparsed := dailyU9FromMinutes(row, chartCacheResponse{Health: "unverified", Reason: "window_rows_unparsed", AsOf: "2026-10-02T11:30:00Z"}, "").Reason
	transient := dailyU9FromMinutes(row, chartCacheResponse{Health: "query_failed", Reason: "history_consumer_expired", AsOf: "2026-10-02T11:30:00Z"}, "").Reason
	if !strings.Contains(unparsed, "window_rows_unparsed") || !strings.Contains(transient, "query_failed") ||
		unparsed == transient || unparsed == dailyU9OutOfProviderRange || transient == dailyU9OutOfProviderRange {
		t.Fatalf("reasons not told apart: permanent=%q unparsed=%q transient=%q", dailyU9OutOfProviderRange, unparsed, transient)
	}
}

// R5-G4-HL: after_high/after_low replace the daily candle's high/low in the after-hours
// view, so they are the regular-session range extended by traded after-hours bars — not
// the after-hours range alone — and after_close is the last traded after-hours close.
func TestDailyU9AfterHighLowExtendTheRegularRange(t *testing.T) {
	day, _ := time.ParseInLocation("20060102", "20261002", kstZone)
	asof := day.Add(20*time.Hour + 30*time.Minute).UTC().Format(time.RFC3339)
	bar := func(at time.Duration, v, h, l, c float64) chartCacheBar {
		b := p3cBar(day.Add(at).Unix(), v, "Closed")
		b.Candle.High, b.Candle.Low, b.Candle.Close = h, l, c
		return b
	}
	regular := dailyLiveCandle{Date: "20261002", O: 500, H: 1000, L: 1, C: 500, V: 1}
	inside := dailyU9FromMinutes(regular, chartCacheResponse{Health: "healthy", Verified: true, AsOf: asof,
		Bars: []chartCacheBar{bar(16*time.Hour, 5, 120, 100, 110), bar(17*time.Hour, 3, 115, 105, 112)}}, "")
	if inside.AfterHigh == nil || *inside.AfterHigh != 1000 || *inside.AfterLow != 1 || *inside.AfterClose != 112 {
		t.Fatalf("after-hours inside the regular range: %+v", inside)
	}
	beyond := dailyU9FromMinutes(regular, chartCacheResponse{Health: "healthy", Verified: true, AsOf: asof,
		Bars: []chartCacheBar{bar(16*time.Hour, 5, 1500, 0.5, 900)}}, "")
	if beyond.AfterHigh == nil || *beyond.AfterHigh != 1500 || *beyond.AfterLow != 0.5 || *beyond.AfterClose != 900 {
		t.Fatalf("after-hours beyond the regular range: %+v", beyond)
	}
}

// R5 boundary: the first asked date is the same month/day one year before the request
// date (KST), or that month's last day when it does not exist; that date is asked
// (inclusive), only earlier dates are beyond the provider range.
func TestDailyU9ProviderRangeBoundaryIncludesLeapDays(t *testing.T) {
	cases := []struct {
		now    time.Time
		start  string
		beyond string
		asked  []string
	}{
		{time.Date(2024, 2, 29, 12, 0, 0, 0, kstZone), "20230228", "20230227", []string{"20230228", "20230301"}},
		{time.Date(2025, 2, 28, 12, 0, 0, 0, kstZone), "20240228", "20240227", []string{"20240228", "20240229"}},
		{time.Date(2025, 3, 1, 12, 0, 0, 0, kstZone), "20240301", "20240229", []string{"20240301"}},
		{time.Date(2026, 11, 12, 12, 0, 0, 0, kstZone), "20251112", "20251111", []string{"20251112"}},
		{time.Date(2028, 2, 29, 12, 0, 0, 0, kstZone), "20270228", "20270227", []string{"20270228"}},
		{time.Date(2028, 3, 1, 12, 0, 0, 0, kstZone), "20270301", "20270228", []string{"20270301"}},
		// 2025-02-28 23:30 UTC is 2025-03-01 in KST.
		{time.Date(2025, 2, 28, 23, 30, 0, 0, time.UTC), "20240301", "20240229", []string{"20240301"}},
	}
	for _, c := range cases {
		if got := dailyU9ProviderRangeStart(c.now); got != c.start {
			t.Errorf("now=%s start=%s want %s", c.now, got, c.start)
		}
		if !dailyU9BeyondProviderRange(c.beyond, c.now) {
			t.Errorf("now=%s %s should be beyond the provider range", c.now, c.beyond)
		}
		for _, date := range c.asked {
			if dailyU9BeyondProviderRange(date, c.now) {
				t.Errorf("now=%s %s should be asked", c.now, date)
			}
		}
	}
}

// u9At gives d a clock fixed at now; the after-hours display reads it under its lock.
func u9At(d *Deps, now time.Time) *Deps {
	d.OrderAuthority = &OrderAuthority{Now: func() time.Time { return now }}
	return d
}
