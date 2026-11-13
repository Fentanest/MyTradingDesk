package handlers

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
	portfoliomodel "github.com/koreainvestment/open-trading-api/api-gateway-go/portfolio"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/ussession"
)

// The prior regular close of a fresh open-axis trade, for every combination of
// the stored canonical daily (none / same date / older / newer / corrected /
// written before the lookup / forming / unverified / raw present) and the
// once-a-day confirmed lookup (absent / present), plus a trading-date change.
// Expected values are what the per-poll daily query (dc41822c) answers for the
// same provider and store; "calls" asserts the daily query is not repeated per poll.
type priorMatrixCell struct {
	name, market string
	confirmed    bool                  // a confirmed lookup was made earlier today (from provider0)
	provider0    func(*preopenSources) // provider at that earlier lookup
	provider     func(*preopenSources) // provider now (what a per-poll query would answer)
	store        func(*preopenSources) // stored canonical rows now (raw D removed unless re-added)
	storeState   string                // overrides stored D row State (Forming/Unverified)
	day          int                   // poll trading-date offset
	want         float64
	wantDate     string
}

func priorMatrixKey(market string, adjusted bool) string {
	if market == "kr" {
		return preopenKey(chartCacheKey{Market: "kr", Axis: "J", Session: "J", Timeframe: "D", Adjusted: adjusted})
	}
	return preopenKey(chartCacheKey{Market: "us", Axis: "NAS", Session: "regular", Timeframe: "D", Adjusted: adjusted})
}

// priorMatrixSet sets (or with close<0 removes) the adjusted D row of date: the
// basis of the daily query and of the canonical store (raw stays as the cell sets it).
func priorMatrixSet(s *preopenSources, market, date string, close, volume float64) {
	for _, adjusted := range []bool{true} {
		key := priorMatrixKey(market, adjusted)
		rows := []chartCacheBar{}
		found := false
		for _, bar := range s.rows[key] {
			if time.Unix(bar.Candle.Ts, 0).UTC().Format("2006-01-02") == date {
				found = true
				if close < 0 {
					continue
				}
				bar.Candle.Open, bar.Candle.High, bar.Candle.Low, bar.Candle.Close, bar.Candle.Volume = close, close, close, close, volume
			}
			rows = append(rows, bar)
		}
		if !found && close >= 0 {
			rows = append(rows, preopenBar(date+"T00:00:00Z", close, volume))
		}
		s.rows[key] = rows
	}
}

func priorMatrixObserved(s *preopenSources, market, at string) {
	if s.observed == nil {
		s.observed = map[string]string{}
	}
	s.observed[priorMatrixKey(market, true)] = at
}

func priorMatrixLive(market, code string, at time.Time) marketdata.Quote {
	if market == "kr" {
		local := at.In(kstZone)
		return marketdata.Quote{Code: code, Present: true, Price: 1291000, Open: 1280000, High: 1295000, Low: 1279000, AccVolume: 1000, Change: 14000, ChangePct: 1.09, RecvTs: at.Add(-2 * time.Second).UnixMilli(), Market: "kr", FeedMode: "krx", TZ: "Asia/Seoul", Date: local.Format("20060102"), TradeTime: local.Add(-2 * time.Second).Format("150405")}
	}
	local := at.In(ussession.Location())
	return marketdata.Quote{Code: code, Present: true, Price: 356.5, Open: 350, High: 357, Low: 349, AccVolume: 1000, Change: 1.7, ChangePct: 0.479, RecvTs: at.Add(-2 * time.Second).UnixMilli(), Market: "us", SessionCode: "regular", TZ: "America/New_York", Date: local.Format("20060102"), TradeTime: local.Add(-2 * time.Second).Format("150405")}
}

func priorMatrixCells() []priorMatrixCell {
	us, kr := "us", "kr"
	none := func(s *preopenSources) {}
	emptyD := func(market string) func(*preopenSources) {
		return func(s *preopenSources) { s.rows[priorMatrixKey(market, true)] = nil }
	}
	only1110 := func(market string, close float64) func(*preopenSources) {
		return func(s *preopenSources) {
			priorMatrixSet(s, market, "2026-11-11", -1, 0)
			priorMatrixSet(s, market, "2026-11-12", -1, 0)
			priorMatrixSet(s, market, "2026-11-10", close, 10000)
			priorMatrixObserved(s, market, "2026-11-10T22:00:00Z")
		}
	}
	prior := func(market string, close float64, observed string) func(*preopenSources) {
		return func(s *preopenSources) {
			priorMatrixSet(s, market, "2026-11-11", close, 12000)
			if observed != "" {
				priorMatrixObserved(s, market, observed)
			}
		}
	}
	next := func(market string, close float64) func(*preopenSources) {
		return func(s *preopenSources) { priorMatrixSet(s, market, "2026-11-12", close, 100) }
	}
	return []priorMatrixCell{
		{name: "gap/no_confirmed", market: us, provider: none, store: emptyD(us), want: 355.53, wantDate: "2026-11-11"},
		{name: "gap/confirmed", market: us, confirmed: true, provider: none, store: emptyD(us), want: 355.53, wantDate: "2026-11-11"},
		{name: "same/no_confirmed", market: us, provider: none, store: none, want: 355.53, wantDate: "2026-11-11"},
		{name: "same/confirmed", market: us, confirmed: true, provider: none, store: none, want: 355.53, wantDate: "2026-11-11"},
		{name: "older/no_confirmed", market: us, provider: none, store: only1110(us, 348.5), want: 355.53, wantDate: "2026-11-11"},
		{name: "older/confirmed", market: us, confirmed: true, provider: none, store: only1110(us, 348.5), want: 355.53, wantDate: "2026-11-11"},
		// The earlier lookup predates the 11/11 row; the store and provider now have it.
		{name: "newer/confirmed", market: us, confirmed: true, provider0: only1110(us, 348.5), provider: none, store: prior(us, 355.53, "2026-11-12T15:00:00Z"), want: 355.53, wantDate: "2026-11-11"},
		{name: "corrected_after_lookup/confirmed", market: us, confirmed: true, provider: prior(us, 360, ""), store: prior(us, 360, "2026-11-12T15:10:00Z"), want: 360, wantDate: "2026-11-11"},
		{name: "corrected_unstamped/confirmed", market: us, confirmed: true, provider: prior(us, 360, ""), store: prior(us, 360, ""), want: 360, wantDate: "2026-11-11"},
		{name: "written_before_lookup/no_confirmed", market: us, provider: none, store: prior(us, 350, "2026-11-11T22:00:00Z"), want: 355.53, wantDate: "2026-11-11"},
		{name: "written_before_lookup/confirmed", market: us, confirmed: true, provider: none, store: prior(us, 350, "2026-11-11T22:00:00Z"), want: 355.53, wantDate: "2026-11-11"},
		{name: "forming/no_confirmed", market: us, provider: none, store: none, storeState: "Forming", want: 355.53, wantDate: "2026-11-11"},
		{name: "unverified/confirmed", market: us, confirmed: true, provider: none, store: none, storeState: "Unverified", want: 355.53, wantDate: "2026-11-11"},
		{name: "raw_present/confirmed", market: us, confirmed: true, provider: none, store: func(s *preopenSources) {
			priorMatrixSet(s, us, "2026-11-11", 360, 12000)
			rows := []chartCacheBar{}
			for _, bar := range s.rows[priorMatrixKey(us, true)] {
				if time.Unix(bar.Candle.Ts, 0).UTC().Format("2006-01-02") == "2026-11-11" {
					bar.Candle.Close = 350
				}
				rows = append(rows, bar)
			}
			s.rows[priorMatrixKey(us, false)] = rows
		}, want: 350, wantDate: "2026-11-11"},
		{name: "next_date_stored/confirmed", market: us, confirmed: true, provider: next(us, 366), store: next(us, 366), day: 1, want: 366, wantDate: "2026-11-12"},
		{name: "next_date_unstored/confirmed", market: us, confirmed: true, provider: next(us, 366), store: func(s *preopenSources) { priorMatrixSet(s, us, "2026-11-12", -1, 0) }, day: 1, want: 366, wantDate: "2026-11-12"},
		{name: "kr_gap/no_confirmed", market: kr, provider: none, store: emptyD(kr), want: 1277000, wantDate: "2026-11-11"},
		{name: "kr_older/confirmed", market: kr, confirmed: true, provider: none, store: only1110(kr, 1212000), want: 1277000, wantDate: "2026-11-11"},
	}
}

func TestOpenAxisPriorRegularCloseMatrix(t *testing.T) {
	for _, cell := range priorMatrixCells() {
		t.Run(cell.name, func(t *testing.T) {
			now, _ := time.Parse(time.RFC3339, "2026-11-12T15:30:00Z")
			axis, code := "regular", "AAPL"
			if cell.market == "kr" {
				now, _ = time.Parse(time.RFC3339, "2026-11-12T01:30:00Z")
				axis, code = "krx", "000660"
			}
			var mu sync.Mutex
			provider, store := preopenData(), preopenData()
			if cell.provider0 != nil {
				cell.provider0(&provider)
			}
			store.rows[priorMatrixKey(cell.market, false)] = nil // raw regular D not stored
			cell.store(&store)
			var calls atomic.Int32
			core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				r.Body = io.NopCloser(strings.NewReader(string(b)))
				mu.Lock()
				defer mu.Unlock()
				if !strings.Contains(string(b), "retained_snapshot") {
					// An open-session provider answer: it asked the provider and has the traded current-day row.
					calls.Add(1)
					rec := httptest.NewRecorder()
					provider.serve(rec, r)
					var answer chartCacheResponse
					_ = json.Unmarshal(rec.Body.Bytes(), &answer)
					answer.ProviderCalls = 1
					_ = json.NewEncoder(w).Encode(answer)
					return
				}
				var req struct {
					Key chartCacheKey `json:"key"`
				}
				_ = json.Unmarshal(b, &req)
				if cell.storeState == "" || req.Key.Timeframe != "D" {
					store.serve(w, r)
					return
				}
				rec := httptest.NewRecorder()
				store.serve(rec, r)
				var answer chartCacheResponse
				_ = json.Unmarshal(rec.Body.Bytes(), &answer)
				for i := range answer.Bars {
					answer.Bars[i].State = cell.storeState
					if cell.storeState == "Forming" {
						answer.Bars[i].CurrentBar, answer.Bars[i].Settlement = true, now.Add(time.Hour).Unix()
					}
				}
				_ = json.NewEncoder(w).Encode(answer)
			}))
			defer core.Close()
			d := preopenDeps(t, cell.market, core.URL)
			d.OrderAuthority.Calendar = n6Calendar{state: map[string]string{"krx": "KnownOpen", "regular": "KnownOpen"}}
			if cell.confirmed {
				// The day's confirmed lookup through its real path, an hour before the polls.
				at := now.Add(-time.Hour)
				holding := portfoliomodel.Holding{Market: cell.market, Symbol: code, Exchange: "NAS"}
				cacheAxis, end := "regular", ussession.TradingDateAt(at)
				if cell.market == "kr" {
					holding.Exchange, cacheAxis, end = "", "J", at.In(kstZone).Format("2006-01-02")
				}
				if _, _, _, reason := d.projectionCloses.confirmed(context.Background(), d, holding, cacheAxis, end, "", false, at); reason != "" {
					t.Fatal(reason)
				}
			}
			mu.Lock()
			provider = preopenData()
			cell.provider(&provider)
			today, current := now.AddDate(0, 0, cell.day).In(ussession.Location()).Format("2006-01-02"), 356.0
			if cell.market == "kr" {
				today, current = now.AddDate(0, 0, cell.day).In(kstZone).Format("2006-01-02"), 1290000
			}
			priorMatrixSet(&provider, cell.market, today, current, 100)
			mu.Unlock()
			before := calls.Load()
			var out []lastKnownPriceDTO
			var after []int32
			for poll := 0; poll < 3; poll++ {
				at := now.AddDate(0, 0, cell.day).Add(time.Duration(poll) * 6 * time.Second)
				d.OrderAuthority.Now = func() time.Time { return at }
				ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
				q := selectLastKnownPriceFromRecords(ctx, d, cell.market, axis, code, priorMatrixLive(cell.market, code, at), at, nil, nil, true)
				cancel()
				if testing.Verbose() {
					raw, _ := json.Marshal(q)
					t.Logf("PRIOR_MATRIX %s poll=%d calls=%d %s", cell.name, poll, calls.Load()-before, raw)
				}
				out, after = append(out, q), append(after, calls.Load()-before)
			}
			t.Run("value", func(t *testing.T) {
				for i, q := range out {
					want := priorMatrixLive(cell.market, code, now).Price - cell.want
					if q.Kind != "live_tick" || q.QueryFailed || q.PreviousClose == nil || *q.PreviousClose != cell.want || q.PreviousCloseDate != cell.wantDate || q.Change == nil || *q.Change != want {
						raw, _ := json.Marshal(q)
						t.Errorf("poll %d: want prior %v (%s), got %s", i, cell.want, cell.wantDate, raw)
					}
				}
			})
			t.Run("calls", func(t *testing.T) {
				if after[0] > 1 || after[2] != after[0] {
					t.Errorf("daily queries per poll (cumulative): %v", after)
				}
			})
		})
	}
}
