package handlers

import (
	"bytes"
	"encoding/json"
	"github.com/gofiber/fiber/v2"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

func p3cCacheWire(t *testing.T, w http.ResponseWriter, r *http.Request, bars []chartCacheBar, health string) {
	t.Helper()
	if r.Method != "POST" || r.URL.Path != "/api/history-cache" {
		t.Errorf("unexpected store call: %s %s", r.Method, r.URL)
		http.Error(w, "wrong route", 400)
		return
	}
	var in struct {
		Key  chartCacheKey `json:"key"`
		AsOf string        `json:"as_of"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		t.Fatal("cache request")
	}
	json.NewEncoder(w).Encode(chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: "KIS", Verified: health != "unverified", Health: health, Bars: bars, Reason: func() string {
		if health != "healthy" {
			return "provider_not_provided"
		}
		return ""
	}()})
}

// p3cPinnedDeps fixes the handler clock (Deps.OrderAuthority.Now) at a mid-day
// KST time. Bars built from time.Now() fell on the previous KST date when a run
// crossed midnight (00:00-00:01 KST), so the "today" window rejected them.
var p3cPinnedNow = time.Date(2026, 10, 21, 11, 0, 0, 0, kstZone)

func p3cPinnedDeps(url string) *Deps {
	return &Deps{RustEngine: url, OrderAuthority: &OrderAuthority{Now: func() time.Time { return p3cPinnedNow }}}
}

func TestLive2DailyDeskRequestsMA240WindowAndPreservesExplicitRange(t *testing.T) {
	var starts []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Key  chartCacheKey `json:"key"`
			From string        `json:"from"`
			AsOf string        `json:"as_of"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Fatal(err)
		}
		starts = append(starts, in.From)
		json.NewEncoder(w).Encode(chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: "KIS", Verified: true, Health: "healthy", Bars: []chartCacheBar{}})
	}))
	defer server.Close()
	for _, from := range []string{"", "20261001"} {
		_, failure := fetchChartCache(p3cPinnedDeps(server.URL), "005930", "krx", "D", from, "20261026", false, p3cPinnedNow)
		if failure != "" {
			t.Fatal(failure)
		}
	}
	if len(starts) != 2 || starts[0] != "2025-03-05" || starts[1] != "2026-10-01" {
		t.Fatalf("daily windows = %v", starts)
	}
}
func p3cBar(ts int64, v float64, state string) chartCacheBar {
	var b chartCacheBar
	b.Candle.Ts = ts
	b.Candle.Open = 70000
	b.Candle.High = 71000
	b.Candle.Low = 69000
	b.Candle.Close = 70500
	b.Candle.Volume = v
	b.State = state
	b.CurrentBar = state == "Forming"
	b.Settlement = ts + 60
	return b
}
func TestP3CChartRoutesUseCacheAndRequestTimeValues(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var b []chartCacheBar
		ts := p3cPinnedNow.Add(-time.Minute).Unix()
		// Route DTOs keep request-time forming values; no local 6-hour cache.
		b = append(b, p3cBar(ts, float64(calls), "Forming"))
		p3cCacheWire(t, w, r, b, "healthy")
	}))
	defer server.Close()
	app := fiber.New()
	d := p3cPinnedDeps(server.URL)
	app.Get("/daily/:code", marketDailyChart(d))
	app.Get("/live/:code", marketDailyLiveCandles(d))
	app.Get("/minute/:code", marketMinuteCandles(d))
	for _, path := range []string{"/daily/005930?market=NX", "/live/005930?market=NX", "/minute/005930?market=NX&period=1m", "/minute/005930?market=NX&period=3m&window=today"} {
		for repeat := 0; repeat < 2; repeat++ {
			resp, err := app.Test(httptest.NewRequest("GET", path, nil), testWaitLimitMS(t))
			if err != nil {
				t.Fatal(err)
			}
			var out map[string]any
			json.NewDecoder(resp.Body).Decode(&out)
			resp.Body.Close()
			if resp.StatusCode != 200 || out["source"] != "history-cache:KIS" || out["error"] != "" || out["feed_overlay"] == true {
				t.Fatal(path, out)
			}
			field, value := "candles", "v"
			if path[:6] == "/daily" {
				field, value = "output2", "acml_vol"
			}
			rows := out[field].([]any)
			if len(rows) != 1 {
				t.Fatal(out)
			}
			// Each read really reaches core; repeated chart reads cannot freeze forming.
			if rows[0].(map[string]any)[value] == nil {
				t.Fatal(out)
			}
		}
	}
	if calls != 8 {
		t.Fatal("local cache or hidden source fallback", calls)
	}
}
func TestP3CCacheFailureAndGapStayExplicit(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { p3cCacheWire(t, w, r, []chartCacheBar{}, "gap") }))
	defer server.Close()
	bars, err, facts := fetchStoreMinuteCandles(&Deps{RustEngine: server.URL}, "005930", "krx", "1m", 10, "", "")
	if err != "" || len(bars) != 0 || facts.EmptyKind != "cache_unavailable" || facts.EmptyReason == "" {
		t.Fatal(err, facts)
	}
	server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "offline", 503) })
	_, err, facts = fetchStoreMinuteCandles(&Deps{RustEngine: server.URL}, "005930", "krx", "1m", 10, "", "")
	if err == "" {
		t.Fatal("HTTP failure hidden", facts)
	}
}
func TestP3CU9MeasuredFixture(t *testing.T) {
	raw, err := os.ReadFile("testdata/split-p3c-u9-005930-20261002.json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Symbol  string    `json:"symbol"`
		Date    string    `json:"date"`
		Total   float64   `json:"total_volume"`
		Volumes []float64 `json:"after_half_hours"`
	}
	if json.Unmarshal(raw, &f) != nil {
		t.Fatal("fixture")
	}
	if f.Symbol != "005930" {
		t.Fatal(f)
	}
	day, _ := time.ParseInLocation("20060102", f.Date, kstZone)
	official := dailyLiveCandle{Date: f.Date, O: 70000, H: 71000, L: 69000, C: 70500, V: f.Total}
	r := chartCacheResponse{Health: "healthy", Verified: true, AsOf: day.Add(21 * time.Hour).UTC().Format(time.RFC3339), Bars: []chartCacheBar{}}
	r.Bars = append(r.Bars, p3cBar(day.Add(15*time.Hour+30*time.Minute).Unix(), 999999, "Closed"))
	for i, v := range f.Volumes {
		b := p3cBar(day.Add(16*time.Hour+time.Duration(i)*30*time.Minute).Unix(), v, "Closed")
		b.Candle.High = 72000
		b.Candle.Low = 68000
		b.Candle.Close = 71500
		r.Bars = append(r.Bars, b)
	}
	r.Bars = append(r.Bars, p3cBar(day.Add(20*time.Hour).Unix(), 999999, "Closed"))
	got := dailyU9FromMinutes(official, r, "")
	if got.AfterHigh == nil || *got.AfterHigh != 72000 || *got.AfterLow != 68000 || *got.AfterClose != 71500 || official.V != 11501250 {
		t.Fatalf("U9 %#v", got)
	}
	r.Health = "query_failed"
	got = dailyU9FromMinutes(official, r, "")
	if got.AfterClose != nil || got.Reason == "" || official.V != f.Total {
		t.Fatal("unavailable after price fabricated", got)
	}
}

func TestP3CU9PublicRouteAndOfficialWeekly(t *testing.T) {
	day, _ := time.ParseInLocation("20060102", "20261002", kstZone)
	for _, period := range []string{"D", "W"} {
		calls := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			raw, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(raw))
			var in struct {
				Key chartCacheKey `json:"key"`
			}
			json.Unmarshal(raw, &in)
			b := p3cBar(time.Date(2026, 10, 2, 0, 0, 0, 0, time.UTC).Unix(), 11501250, "Closed")
			bars := []chartCacheBar{b}
			if in.Key.Timeframe == "30m" {
				if in.Key.Axis != "J" || in.Key.Adjusted {
					t.Fatal(in.Key)
				}
				bars = []chartCacheBar{}
				for i := 0; i < 8; i++ {
					v := 33000.0
					if i == 7 {
						v = 33612
					}
					if in.Key.Axis == "NX" {
						v = 100000
					}
					bars = append(bars, p3cBar(day.Add(16*time.Hour+time.Duration(i)*30*time.Minute).Unix(), v, "Closed"))
				}
			}
			p3cCacheWire(t, w, r, bars, "healthy")
		}))
		app := fiber.New()
		app.Get("/daily/:code", marketDailyLiveCandles(&Deps{RustEngine: server.URL}))
		out := seriesGet(t, app, "/daily/005930?market=J&period="+period+"&from=20261002&to=20261002")
		server.Close()
		rows := out["candles"].([]any)
		if len(rows) != 1 {
			t.Fatal(out)
		}
		row := rows[0].(map[string]any)
		if row["v"] != float64(11501250) {
			t.Fatal("official volume changed", row)
		}
		if period == "D" {
			display := row["daily_display"].(map[string]any)
			if _, derived := display["regular_volume"]; calls != 2 || derived || display["after_close"] != float64(70500) {
				t.Fatal(calls, row)
			}
		} else if calls != 1 || row["daily_display"] != nil {
			t.Fatal("weekly altered", calls, row)
		}
	}
}
func TestP3CWeekendMinuteRangeUsesWTSCalendar(t *testing.T) {
	contract, err := loadSlotContract()
	if err != nil {
		t.Fatal(err)
	}
	var table wtsOfficialTable
	json.Unmarshal(wtsOfficialJSON, &table)
	now := time.Date(2026, 10, 4, 12, 0, 0, 0, kstZone)
	document, err := buildWTSCalendar(contract, table, nil, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := writeCalendarAtomic(NewWTSCalendar(root).path(), document); err != nil {
		t.Fatal(err)
	}
	day := time.Date(2026, 10, 2, 10, 0, 0, 0, kstZone)
	display := cacheTodayDisplay(&Deps{DataRoot: root}, "J", day, chartCacheResponse{Health: "gap", Verified: true}, "")
	window := display["window"].(map[string]any)
	if window["start_ts"].(*int64) == nil || *window["start_ts"].(*int64) != day.Add(-time.Hour).Unix() || *window["end_ts"].(*int64) != day.Add(5*time.Hour+30*time.Minute).Unix() || display["window_status"] != "partial" || display["coverage_status"] != "partial" {
		t.Fatal("server calendar window lost", display)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(raw))
		var input struct {
			From string `json:"from"`
			To   string `json:"to"`
		}
		json.Unmarshal(raw, &input)
		if input.From != "2026-10-01" || input.To != "2026-10-04" {
			t.Fatal(input)
		}
		p3cCacheWire(t, w, r, []chartCacheBar{}, "gap")
	}))
	defer server.Close()
	_, fetchErr := fetchChartCache(&Deps{RustEngine: server.URL, DataRoot: root}, "005930", "nxt", "1m", "", "", false, now)
	if fetchErr != "" {
		t.Fatal(fetchErr)
	}
}

// Astra P3C-R1/R3 counterexamples, retained as regression tests.
func TestReviewP3CU9KeepsKRXAxis(t *testing.T) {
	missingAfter := false
	day, _ := time.ParseInLocation("20060102", "20261002", kstZone)
	seen := ""
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Key  chartCacheKey
			AsOf string `json:"as_of"`
		}
		json.NewDecoder(r.Body).Decode(&input)
		seen = input.Key.Axis
		b := p3cBar(day.Add(16*time.Hour).Unix(), 264612, "Closed")
		if input.Key.Axis == "NX" {
			b.Candle.Close = 99999 // an NX after price must never reach KRX
		}
		if missingAfter {
			b.Candle.Ts = day.Add(9 * time.Hour).Unix()
		}
		json.NewEncoder(w).Encode(chartCacheResponse{Key: input.Key, AsOf: input.AsOf, Source: "KIS", Health: "healthy", Verified: true, Bars: []chartCacheBar{b}})
	}))
	defer server.Close()
	rows := []dailyLiveCandle{{Date: "20261002", O: 70000, H: 71000, L: 69000, C: 70500, V: 11501250}}
	applyDailyU9(&Deps{RustEngine: server.URL}, "005930", rows, day.Add(21*time.Hour))
	d := rows[0].DailyDisplay
	if d.AfterClose == nil {
		t.Fatalf("unexpected unavailable: %+v", d)
	}
	t.Logf("actual requested_axis=%s after_close=%.0f expected_J_after_close=70500", seen, *d.AfterClose)
	if seen != "J" || *d.AfterClose != 70500 {
		t.Error("KRX J daily is mixed with NX after minutes")
	}
	// The current J slot contract can omit aftermarket. Even a healthy
	// regular-only J response must leave the U9 after price unavailable, with V intact.
	missingAfter = true
	applyDailyU9(&Deps{RustEngine: server.URL}, "005930", rows, day.Add(21*time.Hour))
	if seen != "J" || rows[0].DailyDisplay.AfterClose != nil || rows[0].DailyDisplay.Reason == "" || rows[0].V != 11501250 {
		t.Fatal("missing J after minutes replaced or treated as zero", seen, rows[0])
	}
}
func TestReviewP3CDateLabelBeforeNine(t *testing.T) {
	now := time.Date(2026, 10, 2, 8, 30, 0, 0, kstZone)
	ts := time.Date(2026, 10, 2, 0, 0, 0, 0, time.UTC).Unix()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p3cCacheWire(t, w, r, []chartCacheBar{p3cBar(ts, 100, "Forming")}, "healthy")
	}))
	defer server.Close()
	out, why := fetchChartCache(&Deps{RustEngine: server.URL}, "005930", "nxt", "D", "20261002", "20261002", false, now)
	t.Logf("as_of=%s date_label=%s error=%q rows=%d", now.Format(time.RFC3339), time.Unix(ts, 0).UTC().Format(time.RFC3339), why, len(out.Bars))
	if why != "" || len(out.Bars) != 1 {
		t.Error("valid request-time NX daily date label must survive 08:30 KST")
	}
}

func TestLive2F1DefaultWindowStopsAtAxisUnverifiedCalendar(t *testing.T) {
	raw, err := os.ReadFile("testdata/live2-calendar-unverified.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		From, To   string
		Unverified map[string][]string
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	first, _ := time.Parse("2006-01-02", fixture.From)
	end, _ := time.Parse("2006-01-02", fixture.To)
	reader := wtsCalendarSnapshot{}
	for day := first; !day.After(end); day = day.AddDate(0, 0, 1) {
		for _, venue := range []string{"krx", "nxt"} {
			state := calendarConfirmedClosed
			bounds := fixture.Unverified[venue]
			date := day.Format("2006-01-02")
			if date >= bounds[0] && date <= bounds[1] {
				state = calendarUnverified
			}
			reader[[3]string{"kr", venue, day.Format("20060102")}] = marketCalendarLedgerEntry{State: state}
		}
	}
	for _, tc := range []struct{ venue, period, want string }{
		{"krx", "D", "2024-02-01"}, {"nxt", "D", "2025-03-04"}, {"unified", "D", "2024-02-01"},
		{"krx", "M", "2024-02-01"}, {"nxt", "M", "2025-04-01"}, {"unified", "M", "2024-02-01"},
		{"krx", "Y", "2025-01-01"}, {"nxt", "Y", "2026-01-01"}, {"unified", "Y", "2025-01-01"},
	} {
		got := chartVerifiedStart(reader, tc.venue, tc.period, first, end).Format("2006-01-02")
		if got != tc.want {
			t.Fatalf("%s/%s start=%s want=%s", tc.venue, tc.period, got, tc.want)
		}
	}
	// Launch-day uncertainty still cuts UN; only the prelaunch NXT rows differ.
	reader[[3]string{"kr", "nxt", "20250304"}] = marketCalendarLedgerEntry{State: calendarUnverified}
	if got := chartVerifiedStart(reader, "unified", "M", first, end).Format("2006-01-02"); got != "2025-04-01" {
		t.Fatalf("postlaunch UN must retain NXT guard: %s", got)
	}
	if got := chartCacheDisplayNote(chartCacheResponse{Health: "unverified", Reason: "calendar_unverified"}); got != "장 달력 확인 중" {
		t.Fatal(got)
	}
	if got := chartCacheDisplayNote(chartCacheResponse{Health: "provider_not_provided", Verified: true, Bars: []chartCacheBar{{}}}); got != "일부 데이터 없음" {
		t.Fatal(got)
	}
}

// Calendar coverage starts in 2016 for KRX. Absence before that is not an
// explicitly unverified trading date and must not discard provider history.
func TestLive2F2DefaultWindowKeepsDatesAbsentFromCalendar(t *testing.T) {
	start := time.Date(2006, 10, 31, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 10, 26, 0, 0, 0, 0, time.UTC)
	reader := wtsCalendarSnapshot{}
	for _, venue := range []string{"krx", "nxt"} {
		reader[[3]string{"kr", venue, "20160101"}] = marketCalendarLedgerEntry{State: calendarConfirmedClosed}
		reader[[3]string{"kr", venue, "20261026"}] = marketCalendarLedgerEntry{State: calendarConfirmedOpen}
	}
	for _, venue := range []string{"krx", "nxt", "unified"} {
		for _, period := range []string{"D", "M", "Y"} {
			if got := chartVerifiedStart(reader, venue, period, start, end); !got.Equal(start) {
				t.Fatalf("%s/%s absent entry cut %s to %s", venue, period, start, got)
			}
		}
	}
}

// Read-only core responses captured on 2026-10-26. Core selects whole W/M/Y
// periods; physical_ts is the last trading date, even when to is mid-period.
func TestLive3HistoryPeriodRangeUsesCoreBuckets(t *testing.T) {
	for _, tc := range []struct{ axis, period, from, to, adjacent string }{
		{"NX", "Y", "2016-01-01", "2025-12-29", "2026-01-02"},
		{"NX", "W", "2025-03-31", "2025-04-03", "2025-04-11"},
		{"NX", "W", "2025-04-06", "2025-04-06", "2025-04-11"},
		{"J", "M", "2025-04-01", "2025-04-29", "2025-05-30"},
		{"UN", "Y", "2025-01-01", "2025-12-29", "2026-01-02"},
	} {
		t.Run(tc.axis+tc.period+"/"+tc.from, func(t *testing.T) {
			raw, err := os.ReadFile("testdata/live3-history/" + tc.axis + "-" + tc.period + ".json")
			if err != nil {
				t.Fatal(err)
			}
			var wire chartCacheResponse
			if err := json.Unmarshal(raw, &wire); err != nil {
				t.Fatal(err)
			}
			now, err := time.Parse(time.RFC3339Nano, wire.AsOf)
			if err != nil {
				t.Fatal(err)
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var in struct{ From, To string }
				if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
					t.Error(err)
				}
				if in.From != tc.from || in.To != tc.to {
					t.Errorf("request silently widened: %+v", in)
				}
				json.NewEncoder(w).Encode(wire)
			}))
			defer server.Close()
			// Match the real request's RFC3339 seconds precision; rows are unchanged.
			wire.AsOf = now.UTC().Format(time.RFC3339)
			got, failure := fetchChartCache(&Deps{RustEngine: server.URL}, "005930", venueForMarket(tc.axis), tc.period, tc.from, tc.to, false, now)
			if failure != "" || len(got.Bars) != 1 || got.Bars[0] != wire.Bars[0] {
				t.Fatalf("whole period rejected/changed: %s %+v", failure, got)
			}
			// An adjacent period is still out of range, even if prices are valid.
			adjacent, err := time.Parse("2006-01-02", tc.adjacent)
			if err != nil {
				t.Fatal(err)
			}
			wire.Bars[0].Candle.Ts = adjacent.Unix()
			if _, failure := fetchChartCache(&Deps{RustEngine: server.URL}, "005930", venueForMarket(tc.axis), tc.period, tc.from, tc.to, false, now); failure == "" {
				t.Fatal("out-of-period candle admitted")
			}
		})
	}
}

func TestLive3HistoryPeriodRangeKeepsIntegrityGuards(t *testing.T) {
	now := time.Date(2026, 10, 26, 12, 0, 0, 0, time.UTC)
	base := p3cBar(time.Date(2026, 10, 23, 0, 0, 0, 0, time.UTC).Unix(), 100, "Closed")
	for _, tc := range []struct {
		name, period string
		mutate       func(*chartCacheBar)
	}{
		{"daily-outside", "D", func(b *chartCacheBar) {}},
		{"minute-outside", "1m", func(b *chartCacheBar) {}},
		{"future-in-month", "M", func(b *chartCacheBar) { b.Candle.Ts = now.AddDate(0, 0, 1).Unix() }},
		{"closed-unsettled", "M", func(b *chartCacheBar) { b.Settlement = now.Unix() + 60 }},
		{"invalid-price", "M", func(b *chartCacheBar) { b.Candle.High = b.Candle.Low - 1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := base
			tc.mutate(&b)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { p3cCacheWire(t, w, r, []chartCacheBar{b}, "healthy") }))
			defer server.Close()
			if _, failure := fetchChartCache(&Deps{RustEngine: server.URL}, "005930", "nxt", tc.period, "2026-10-01", "2026-10-22", false, now); failure == "" {
				t.Fatal("invalid candle admitted")
			}
		})
	}
}

// The core's current-period authority is independent of delayed KC finality.
func TestLive4F1PastProvisionalDailyIsNeverCurrent(t *testing.T) {
	for _, clock := range []string{"2026-10-25T00:00:00Z", "2026-10-26T00:00:00Z"} {
		now, _ := time.Parse(time.RFC3339, clock)
		day, _ := time.Parse("20060102", "20261023")
		past := p3cBar(day.Unix(), 100, "Forming")
		past.CurrentBar = false
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p3cCacheWire(t, w, r, []chartCacheBar{past}, "healthy")
		}))
		deps := &Deps{RustEngine: server.URL, OrderAuthority: &OrderAuthority{Now: func() time.Time { return now }}}
		bars, _, failure, facts := fetchDailyLiveCandles(deps, "005930", "krx", "D", 400, "20261022", "20261026")
		server.Close()
		if failure != "" || len(bars) != 1 || bars[0].Unsettled || !bars[0].Provisional || facts.CurrentBarState != "not_expected" || facts.CurrentBarTs != nil {
			t.Fatalf("%s bars=%+v facts=%+v error=%s", clock, bars, facts, failure)
		}
	}
}
