package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
)

// Adopted from the fixed P3K2 review reproduction; the calendar fixture is the
// gateway's existing official WTS artifact, with no service or broker calls.
func TestUSMinuteCacheWeekendKeepsLatestTradingDay(t *testing.T) {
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

func TestUSMinuteCacheDaytimeKeepsInRangeBars(t *testing.T) {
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

func TestUSMinuteCacheWindowPreservesExplicitDatesAndUses960MinuteDays(t *testing.T) {
	now := atET(2026, 11, 27, 15, 30)
	start, end, err := usMinuteCacheWindow("after", "20260801", "20260930", "", now)
	if err != nil || start.Format("20060102") != "20260801" || end.Format("20060102") != "20260930" {
		t.Fatalf("requested window changed: %s..%s err=%v", start, end, err)
	}
	start, end, err = usMinuteCacheWindow("all", "", "", "", now)
	if err != nil || start.Format("20060102") != "20261126" || end.Format("20060102") != "20261127" {
		t.Fatalf("2048 bars at 960 minutes/day should cover two dates: %s..%s err=%v", start, end, err)
	}
}

func TestUSMinuteCacheDirectPeriodAndSharedReuse(t *testing.T) {
	oldTTL := chartMinuteCacheTTL
	chartMinuteCacheTTL = 20 * time.Second
	t.Cleanup(func() { chartMinuteCacheTTL = oldTTL })
	now := atET(2026, 12, 2, 23, 0)
	for _, tc := range []struct {
		period string
		width  time.Duration
	}{
		{"5m", 5 * time.Minute},
		{"60m", time.Hour},
		{"120m", 2 * time.Hour},
	} {
		t.Run(tc.period, func(t *testing.T) {
			var calls atomic.Int32
			bars := []chartCacheBar{
				p3cBar(atET(2026, 12, 2, 0, 0).Unix(), 9001, "Closed"),
				p3cBar(atET(2026, 12, 2, 4, 0).Unix(), 537, "Closed"),
				p3cBar(atET(2026, 12, 2, 16, 0).Unix(), 0, "Closed"),
				p3cBar(atET(2026, 12, 2, 20, 0).Unix(), 9002, "Closed"),
			}
			for i := range bars {
				bars[i].Settlement = bars[i].Candle.Ts + int64(tc.width/time.Second)
			}
			core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				var in chartSeriesRequest
				if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
					t.Error(err)
					return
				}
				want := chartCacheKey{"us", "NAS", "AAPL", tc.period, false, "all"}
				if r.Method != http.MethodPost || r.URL.Path != "/api/history-cache" || in.Key != want || in.Desk != nil {
					t.Errorf("request = %s %s key=%+v desk=%+v, want history-cache %+v without desk", r.Method, r.URL, in.Key, in.Desk, want)
				}
				json.NewEncoder(w).Encode(chartCacheResponse{
					Key: in.Key, AsOf: in.AsOf, Source: "LS", Verified: true, Health: "healthy", Bars: bars,
				})
			}))
			defer core.Close()
			deps := &Deps{RustEngine: core.URL, OrderAuthority: &OrderAuthority{Now: func() time.Time { return now }}}
			app := fiber.New()
			RegisterMarketRedis(app.Group("/api/markets/realtime"), deps)

			for _, query := range []string{"", "", "&session=all", "&session=all"} {
				path := "/api/markets/realtime/minute-candles/AAPL?market=us&exchange=NAS&period=" + tc.period + "&from=20261202&to=20261203" + query
				res, err := app.Test(httptest.NewRequest(http.MethodGet, path, nil), testWaitLimitMS(t))
				if err != nil {
					t.Fatal(err)
				}
				var got struct {
					Candles []minuteOutCandle `json:"candles"`
				}
				err = json.NewDecoder(res.Body).Decode(&got)
				res.Body.Close()
				if err != nil || res.StatusCode != http.StatusOK || len(got.Candles) != 2 {
					t.Fatalf("status=%d rows=%+v err=%v", res.StatusCode, got.Candles, err)
				}
				for i, row := range got.Candles {
					c := bars[i+1].Candle
					if row.Ts != c.Ts || row.O != c.Open || row.H != c.High || row.L != c.Low ||
						row.C != c.Close || row.V != c.Volume || row.Finality != "final" || row.Source != "history-cache:LS" {
						t.Fatalf("native row changed: got=%+v want=%+v", row, c)
					}
				}
				if calls.Load() != 1 {
					t.Fatalf("Core calls=%d after query %q, want one total", calls.Load(), query)
				}
			}
		})
	}
}

func TestUSMinuteCacheLiveOverlayExcludesDaytimeAndKeepsETGrid(t *testing.T) {
	at := func(day, hour, minute int) int64 { return atET(2026, 12, day, hour, minute).Unix() }
	bars := []marketdata.MinuteBar{
		{Ts: at(1, 20, 0), Session: "daytime", Vol: 99},
		{Ts: at(2, 3, 59), Vol: 98}, // Written before the feed carried session labels.
		{Ts: at(2, 4, 1), Session: "premarket", Open: 10, High: 13, Low: 9, Cls: 12, Vol: 7},
	}
	kept, _ := filterFeedBarsBySession(bars, "")
	out := aggregateFeedBars(kept, 120)
	if len(out) != 1 || out[0].Ts != at(2, 4, 0) || out[0].V != 7 {
		t.Fatalf("chronological live overlay = %+v", out)
	}
	kept, unlabeled := filterFeedBarsBySession(bars, "daytime")
	if len(kept) != 1 || kept[0] != bars[0] || unlabeled != 1 {
		t.Fatalf("explicit daytime feed = %+v, unlabeled=%d", kept, unlabeled)
	}
}

func TestOverseasChartDaytimeDisplayStaysSeparateFromDeskHistory(t *testing.T) {
	now := atET(2026, 12, 2, 10, 0)
	pinOverseasChartClock(t, now)
	daytime, regular := atET(2026, 12, 1, 20, 0).Unix(), atET(2026, 12, 2, 9, 30).Unix()
	wire := func(session string, ts int64, volume int) []byte {
		out := map[string]any{
			"symbol": "AAPL", "period": "5m", "session": session, "source": "ls_g3203",
			"count": 1, "total_count": 1, "session_counts": map[string]int{session: 1},
			"candles": []any{map[string]any{"session": session, "ts": ts, "open": 10,
				"high": 13, "low": 9, "close": 12, "volume": volume}},
		}
		if session == "regular" {
			out["session"] = "all"
			out["session_counts"].(map[string]int)["daytime"] = 0
			out["desk_chart"] = map[string]any{"schema_version": 1, "reason": "evidence_unavailable"}
		}
		encoded, err := json.Marshal(out)
		if err != nil {
			t.Fatal(err)
		}
		return encoded
	}
	dayCore, dayRequest := engineStub(t, http.StatusOK, string(wire("daytime", daytime, 420)))
	deskCore, deskRequest := deskHistoryStub(t, string(wire("regular", regular, 193)))
	base := "/api/markets/overseas/candles/AAPL?exchange=NAS&period=5m"
	for _, tc := range []struct {
		core, query, session string
		ts                   int64
		volume, daytimeCount float64
	}{
		{dayCore.URL, "&session=daytime", "daytime", daytime, 420, 1},
		{deskCore.URL, "&view=desk_all_sessions_v1&session=all", "regular", regular, 193, 0},
	} {
		out := callOverseasChart(t, &Deps{RustEngine: tc.core}, base+tc.query)
		rows, ok := out["candles"].([]any)
		if !ok || len(rows) != 1 {
			t.Fatalf("%s response = %+v", tc.query, out)
		}
		row := rows[0].(map[string]any)
		if row["session"] != tc.session || row["ts"] != float64(tc.ts) || row["v"] != tc.volume ||
			out["session_counts"].(map[string]any)["daytime"] != tc.daytimeCount {
			t.Fatalf("%s response = %+v", tc.query, out)
		}
	}
	if got := dayRequest.Load(); got != "/api/ls/overseas/candles/AAPL?period=5m&session=daytime&exchange=82&limit=3000" {
		t.Fatalf("daytime request = %v", got)
	}
	if got := deskRequest.Load().(chartSeriesRequest); got.Key != (chartCacheKey{"us", "NAS", "AAPL", "5m", false, "all"}) || got.Desk == nil {
		t.Fatalf("desk request = %+v", got)
	}
}
