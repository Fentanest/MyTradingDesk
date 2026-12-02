package handlers

import (
	"context"
	"encoding/json"
	"io"
	"math"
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
// written before, at or after the lookup / unstamped / forming / unverified),
// stored raw rows (none / eligible prior / forming current day only / unverified
// prior), the once-a-day confirmed lookup (absent / present / searched without a
// candidate / failed) and a trading-date change. Expected values follow the
// per-poll daily query (dc41822c) for the same provider and store, except where
// that baseline dropped real rows (see REPORT r4); "calls" asserts the daily query
// is not repeated per poll unless the lookup really failed.
type priorMatrixCell struct {
	name, market         string
	confirmed            bool                  // a confirmed lookup was made earlier today (from provider0)
	provider0            func(*preopenSources) // provider at that earlier lookup
	provider             func(*preopenSources) // provider now (what a per-poll query would answer)
	store                func(*preopenSources) // stored canonical rows now (raw D removed unless re-added)
	storeState, rawState string                // overrides stored adjusted / raw D row State (Forming/Unverified)
	providerState        string                // overrides the provider rows' State during the polls
	providerEmpty        bool                  // the provider answers with no rows (healthy)
	providerCurrentOnly  bool                  // the provider has only the traded current-day row
	providerFailure      string                // "http" (503) or "health" (200 with health=query_failed, no rows)
	day                  int                   // poll trading-date offset
	want                 float64
	wantDate             string // "" = no real prior regular close exists; the provider delta remains
	wantFailed           bool
	firstCalls           int32 // daily queries allowed in the first poll (default 1)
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

// States added after the 4th review (raw without an eligible prior, same-date
// timing, no-candidate and failed lookups). Kept apart from priorMatrixCells,
// whose 18 cells review harnesses run with their own provider shapes.
func priorMatrixMoreCells() []priorMatrixCell {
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
	both := func(a, b func(*preopenSources)) func(*preopenSources) {
		return func(s *preopenSources) { a(s); b(s) }
	}
	rawCurrent := func(s *preopenSources) {
		s.rows[priorMatrixKey(us, false)] = []chartCacheBar{preopenBar("2026-11-12T00:00:00Z", 356, 100)}
	}
	rawCurrentKR := func(s *preopenSources) {
		s.rows[priorMatrixKey(kr, false)] = []chartCacheBar{preopenBar("2026-11-12T00:00:00Z", 1290000, 100)}
	}
	rawPrior := func(s *preopenSources) {
		s.rows[priorMatrixKey(us, false)] = []chartCacheBar{preopenBar("2026-11-11T00:00:00Z", 350, 100)}
	}
	return []priorMatrixCell{
		// Stored raw rows without an eligible prior bar do not decide (4th review R4-1).
		{name: "raw_current_older/no_confirmed", market: us, provider: none, store: both(only1110(us, 348.5), rawCurrent), want: 355.53, wantDate: "2026-11-11"},
		{name: "raw_current_older/confirmed", market: us, confirmed: true, provider: none, store: both(only1110(us, 348.5), rawCurrent), want: 355.53, wantDate: "2026-11-11"},
		{name: "raw_current_gap/confirmed", market: us, confirmed: true, provider: none, store: both(emptyD(us), rawCurrent), want: 355.53, wantDate: "2026-11-11"},
		{name: "raw_unverified_gap/confirmed", market: us, confirmed: true, provider: none, store: both(emptyD(us), rawPrior), rawState: "Unverified", want: 355.53, wantDate: "2026-11-11"},
		{name: "kr_raw_current_older/confirmed", market: kr, confirmed: true, provider: none, store: both(only1110(kr, 1212000), rawCurrentKR), want: 1277000, wantDate: "2026-11-11"},
		// Same date: the later-obtained data wins (stamped after / unstamped fresh read / equal clock).
		{name: "newer/no_confirmed", market: us, provider: only1110(us, 348.5), store: prior(us, 355.53, "2026-11-12T15:10:00Z"), want: 355.53, wantDate: "2026-11-11"},
		{name: "corrected/no_confirmed", market: us, provider: prior(us, 360, ""), store: prior(us, 360, "2026-11-12T15:10:00Z"), want: 360, wantDate: "2026-11-11"},
		{name: "unstamped/no_confirmed", market: us, provider: none, store: prior(us, 360, ""), want: 360, wantDate: "2026-11-11"},
		{name: "equal_stamp/confirmed", market: us, confirmed: true, provider: none, store: prior(us, 360, "2026-11-12T14:30:00Z"), want: 360, wantDate: "2026-11-11"},
		{name: "forming/confirmed", market: us, confirmed: true, provider: none, store: none, storeState: "Forming", want: 355.53, wantDate: "2026-11-11"},
		{name: "unverified/no_confirmed", market: us, provider: none, store: none, storeState: "Unverified", want: 355.53, wantDate: "2026-11-11"},
		// The lookup completes without an eligible row: kept for the day, never re-asked per poll (R4-3).
		{name: "confirmed_unverified/stored", market: us, provider: prior(us, 400, ""), providerState: "Unverified", store: prior(us, 355.53, "2026-11-11T22:00:00Z"), want: 355.53, wantDate: "2026-11-11"},
		{name: "confirmed_forming/stored", market: us, provider: none, providerState: "Forming", store: none, want: 355.53, wantDate: "2026-11-11", firstCalls: 5},
		{name: "confirmed_empty/gap", market: us, provider: none, providerEmpty: true, store: emptyD(us), want: 354.8, firstCalls: 5},
		{name: "confirmed_current_only/gap", market: us, provider: none, providerCurrentOnly: true, store: emptyD(us), want: 354.8, firstCalls: 5},
		{name: "confirmed_current_only/ancient_store", market: us, provider: none, providerCurrentOnly: true, store: func(s *preopenSources) {
			s.rows[priorMatrixKey(us, true)] = []chartCacheBar{preopenBar("2018-11-09T00:00:00Z", 348.5, 10000)}
			priorMatrixObserved(s, us, "2018-11-10T00:00:00Z")
		}, want: 348.5, wantDate: "2018-11-09", firstCalls: 5},
		// A failed lookup is not kept: it is asked again and reported (HTTP), or asked again (provider-failure health).
		{name: "failure_http/stored", market: us, provider: none, providerFailure: "http", store: none, want: 355.53, wantDate: "2026-11-11", wantFailed: true},
		{name: "failure_health/stored", market: us, provider: none, providerFailure: "health", store: none, want: 355.53, wantDate: "2026-11-11", wantFailed: true, firstCalls: 5},
	}
}

func TestOpenAxisPriorRegularCloseMatrix(t *testing.T) {
	for _, cell := range append(priorMatrixCells(), priorMatrixMoreCells()...) {
		// Provider answer shapes: an open-session answer (asked the provider, traded
		// current-day row) and one without either (opening minutes / not asked).
		shapes := []string{"today_trade", "no_today_trade"}
		if cell.providerEmpty || cell.providerCurrentOnly || cell.providerFailure != "" {
			shapes = []string{"today_trade"}
		}
		for _, shape := range shapes {
			cell, shape := cell, shape
			t.Run(shape+"/"+cell.name, func(t *testing.T) { priorMatrixRun(t, cell, shape) })
		}
	}
}

func priorMatrixRun(t *testing.T, cell priorMatrixCell, shape string) {
	now, _ := time.Parse(time.RFC3339, "2026-11-12T15:30:00Z")
	axis, code := "regular", "AAPL"
	if cell.market == "kr" {
		now, _ = time.Parse(time.RFC3339, "2026-11-12T01:30:00Z")
		axis, code = "krx", "000660"
	}
	var mu sync.Mutex
	polling := false
	provider, store := preopenData(), preopenData()
	if cell.provider0 != nil {
		cell.provider0(&provider)
	}
	store.rows[priorMatrixKey(cell.market, false)] = nil // raw regular D not stored unless the cell adds it
	cell.store(&store)
	var calls atomic.Int32
	setState := func(answer *chartCacheResponse, state string) {
		for i := range answer.Bars {
			answer.Bars[i].State = state
			if state == "Forming" {
				answer.Bars[i].CurrentBar, answer.Bars[i].Settlement = true, now.Add(time.Hour).Unix()
			}
		}
	}
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(strings.NewReader(string(b)))
		mu.Lock()
		defer mu.Unlock()
		var req struct {
			Key chartCacheKey `json:"key"`
		}
		_ = json.Unmarshal(b, &req)
		rec := httptest.NewRecorder()
		var answer chartCacheResponse
		if !strings.Contains(string(b), "retained_snapshot") {
			calls.Add(1)
			if polling && cell.providerFailure == "http" {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			provider.serve(rec, r)
			_ = json.Unmarshal(rec.Body.Bytes(), &answer)
			answer.ProviderCalls = 0
			if shape == "today_trade" {
				answer.ProviderCalls = 1
			}
			if polling && cell.providerFailure == "health" {
				answer.Health, answer.Bars = "query_failed", []chartCacheBar{}
			}
			if polling && cell.providerState != "" {
				setState(&answer, cell.providerState)
			}
			_ = json.NewEncoder(w).Encode(answer)
			return
		}
		store.serve(rec, r)
		_ = json.Unmarshal(rec.Body.Bytes(), &answer)
		if req.Key.Timeframe == "D" && req.Key.Adjusted && cell.storeState != "" {
			setState(&answer, cell.storeState)
		}
		if req.Key.Timeframe == "D" && !req.Key.Adjusted && cell.rawState != "" {
			setState(&answer, cell.rawState)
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
		if _, _, _, reason, _ := d.projectionCloses.confirmed(context.Background(), d, holding, cacheAxis, end, "", false, at); reason != "" {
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
	switch {
	case cell.providerEmpty:
		provider.rows[priorMatrixKey(cell.market, true)] = nil
	case cell.providerCurrentOnly:
		provider.rows[priorMatrixKey(cell.market, true)] = []chartCacheBar{preopenBar(today+"T00:00:00Z", current, 100)}
	case shape == "today_trade":
		priorMatrixSet(&provider, cell.market, today, current, 100)
	}
	polling = true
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
			t.Logf("PRIOR_MATRIX %s/%s poll=%d calls=%d %s", shape, cell.name, poll, calls.Load()-before, raw)
		}
		out, after = append(out, q), append(after, calls.Load()-before)
	}
	t.Run("value", func(t *testing.T) {
		for i, q := range out {
			want := priorMatrixLive(cell.market, code, now).Price - cell.want
			if q.Kind != "live_tick" || q.QueryFailed != cell.wantFailed || q.PreviousClose == nil || *q.PreviousClose != cell.want || q.PreviousCloseDate != cell.wantDate || q.Change == nil || math.Abs(*q.Change-want) > 1e-9 {
				raw, _ := json.Marshal(q)
				t.Errorf("poll %d: want prior %v (%s), got %s", i, cell.want, cell.wantDate, raw)
			}
		}
	})
	t.Run("calls", func(t *testing.T) {
		first := cell.firstCalls
		if first == 0 {
			first = 1
		}
		if cell.providerFailure != "" {
			// A failed lookup is never kept, so each poll asks again.
			if after[0] == 0 || after[2] != 3*after[0] {
				t.Errorf("failed lookup must be asked again each poll: %v", after)
			}
		} else if after[0] > first || after[2] != after[0] {
			t.Errorf("daily queries per poll (cumulative): %v", after)
		}
	})
}

// A stored answer reused from the bounded snapshot cache keeps the time it was
// read; a later confirmed lookup of the same date is the later-obtained value
// (4th review R4-2, reviewer counterexample kept as is).
func TestOpenAxisPriorCloseCachedStoreKeepsReadTime(t *testing.T) {
	now, _ := time.Parse(time.RFC3339, "2026-11-12T15:30:00Z")
	provider := preopenData()
	priorMatrixSet(&provider, "us", "2026-11-12", 356, 100)
	stored := preopenData()
	priorMatrixSet(&stored, "us", "2026-11-11", 350, 12000)
	var mu sync.Mutex
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(strings.NewReader(string(b)))
		mu.Lock()
		defer mu.Unlock()
		var req struct {
			Key chartCacheKey `json:"key"`
		}
		_ = json.Unmarshal(b, &req)
		if strings.Contains(string(b), "retained_snapshot") {
			if !req.Key.Adjusted {
				_ = json.NewEncoder(w).Encode(chartCacheResponse{Key: req.Key, AsOf: requestAsOf(b), Source: "LS", Reason: "retained_traded_observations"})
				return
			}
			stored.serve(w, r)
			return
		}
		rec := httptest.NewRecorder()
		provider.serve(rec, r)
		var answer chartCacheResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &answer)
		answer.ProviderCalls = 1
		_ = json.NewEncoder(w).Encode(answer)
	}))
	defer core.Close()
	d := preopenDeps(t, "us", core.URL)
	d.OrderAuthority.Calendar = n6Calendar{state: map[string]string{"regular": "KnownOpen"}}
	// Unstamped stored 350 read at t-1s stays in the 5s snapshot cache.
	if _, ok := lastKnownTradedSnapshotAdjusted(context.Background(), d, "us", "regular", "AAPL", "D", "2026-11-12", now.Add(-time.Second), true); !ok {
		t.Fatal("snapshot read failed")
	}
	// A later confirmed lookup obtains 355.53; the store is updated too.
	if _, _, _, reason, _ := d.projectionCloses.confirmed(context.Background(), d, portfoliomodel.Holding{Market: "us", Symbol: "AAPL", Exchange: "NAS"}, "regular", "2026-11-12", "", false, now.Add(-500*time.Millisecond)); reason != "" {
		t.Fatal(reason)
	}
	mu.Lock()
	stored = preopenData()
	mu.Unlock()
	d.OrderAuthority.Now = func() time.Time { return now }
	q := selectLastKnownPriceFromRecords(context.Background(), d, "us", "regular", "AAPL", priorMatrixLive("us", "AAPL", now), now, nil, nil, true)
	if q.PreviousClose == nil || *q.PreviousClose != 355.53 || q.PreviousCloseDate != "2026-11-11" {
		raw, _ := json.Marshal(q)
		t.Fatalf("older cached store displaced the later confirmed lookup: %s", raw)
	}
}

func requestAsOf(body []byte) string {
	var req struct {
		AsOf string `json:"as_of"`
	}
	_ = json.Unmarshal(body, &req)
	return req.AsOf
}

// Clock the fixture's deadline from observed request arrival, independently of
// how long the client takes to reach the loopback server.
type dailyLookupFixtureDeadline struct {
	context.Context
	expired <-chan struct{}
}

func (d dailyLookupFixtureDeadline) Done() <-chan struct{} { return d.expired }

func (d dailyLookupFixtureDeadline) Err() error {
	select {
	case <-d.expired:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

// A failed daily lookup is never kept as an observation, whether or not rows
// came with it, so the next poll asks again and a recovered answer is seen; a
// healthy answer is then reused. Provider-failure health (core HTTP 200) is
// reported as a failed query like transport/HTTP failures and the deadline
// (5th review R5-F1: zero-volume and eligible rows with health=query_failed).
func TestDailyLookupFailureIsNotKeptAndRecoveryArrives(t *testing.T) {
	answer := func(w http.ResponseWriter, r *http.Request, health string, price, volume float64, empty bool) {
		var in struct {
			Key  chartCacheKey `json:"key"`
			AsOf string        `json:"as_of"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		settled, _ := time.Parse(time.RFC3339, "2026-11-11T21:00:00Z")
		bars := []chartCacheBar{}
		if !empty {
			b := preopenBar("2026-11-11T00:00:00Z", price, volume)
			b.State, b.CurrentBar, b.Settlement = "Closed", false, settled.Unix()
			bars = append(bars, b)
		}
		_ = json.NewEncoder(w).Encode(chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: "LS", Health: health, ProviderCalls: 1, Bars: bars})
	}
	for _, mode := range []string{"http", "transport", "deadline", "cancel", "health_empty", "health_zero_volume", "health_rows"} {
		t.Run(mode, func(t *testing.T) {
			var stage, calls atomic.Int32
			expired := [2]chan struct{}{make(chan struct{}), make(chan struct{})}
			var expire [2]sync.Once
			core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				poll := stage.Load()
				if poll >= 2 {
					answer(w, r, "healthy", 360, 12000, false)
					return
				}
				switch mode {
				case "http":
					w.WriteHeader(http.StatusServiceUnavailable)
				case "transport":
					if c, _, err := w.(http.Hijacker).Hijack(); err == nil {
						_ = c.Close()
					}
				case "deadline":
					_, _ = io.Copy(io.Discard, r.Body)
					expire[poll].Do(func() { close(expired[poll]) })
					<-r.Context().Done()
				case "health_empty":
					answer(w, r, "query_failed", 355.53, 12000, true)
				case "health_zero_volume":
					answer(w, r, "query_failed", 355.53, 0, false)
				case "health_rows":
					answer(w, r, "query_failed", 355.53, 12000, false)
				default:
					t.Errorf("unexpected request for %s", mode)
				}
			}))
			defer core.Close()
			d := preopenDeps(t, "us", core.URL)
			d.RetainedHistory = nil
			d.OrderAuthority.Calendar = n6Calendar{state: map[string]string{"regular": "KnownOpen"}}
			start, _ := time.Parse(time.RFC3339, "2026-11-12T15:30:00Z")
			perFailed := int32(1)
			switch mode {
			case "health_empty":
				perFailed = 5 // every search window is asked
			case "cancel":
				perFailed = 0
			}
			for poll := 0; poll < 4; poll++ {
				stage.Store(int32(poll))
				now := start.Add(time.Duration(poll) * 6 * time.Second)
				parent := context.Background()
				if mode == "deadline" && poll < 2 {
					parent = dailyLookupFixtureDeadline{Context: parent, expired: expired[poll]}
				}
				ctx, cancel := context.WithTimeout(parent, 8*time.Second)
				if mode == "cancel" && poll < 2 {
					cancel()
				}
				q := selectLastKnownPriceFromRecords(ctx, d, "us", "regular", "AAPL", priorMatrixLive("us", "AAPL", now), now, nil, nil, true)
				if mode == "deadline" && poll < 2 && ctx.Err() != context.DeadlineExceeded {
					t.Errorf("poll %d: expected the received request to expire, got %v", poll, ctx.Err())
				}
				cancel()
				raw, _ := json.Marshal(q)
				want := (int32(poll) + 1) * perFailed
				if poll >= 2 {
					want = 2*perFailed + 1
				}
				if calls.Load() != want {
					t.Errorf("poll %d: daily queries %d, want %d (failure kept or recovery not reused): %s", poll, calls.Load(), want, raw)
				}
				if poll < 2 && !q.QueryFailed {
					t.Errorf("poll %d: failed lookup reported as normal: %s", poll, raw)
				}
				if poll >= 2 && (q.QueryFailed || q.PreviousClose == nil || *q.PreviousClose != 360 || q.PreviousCloseDate != "2026-11-11") {
					t.Errorf("poll %d: recovery not visible: %s", poll, raw)
				}
			}
		})
	}
}

// Which daily answers are kept as observations: answer health x the rows it
// carried x a required date. Kept = a second lookup inside the lifetime asks
// nothing. Only a healthy (or gap) completed search is kept; a missing required
// date is never kept; query_failed is a failure (flag, never kept) reported
// ahead of "no data" and "required date missing"; unverified is never kept and
// is not a failure — the chart paths' split. reason "" = a close was found.
func TestDailyLookupKeepRuleByHealthAndRows(t *testing.T) {
	settled, _ := time.Parse(time.RFC3339, "2026-11-11T21:00:00Z")
	rows := map[string]func() []chartCacheBar{
		"none": func() []chartCacheBar { return []chartCacheBar{} },
		"zero_volume_prior": func() []chartCacheBar {
			b := preopenBar("2026-11-11T00:00:00Z", 355.53, 0)
			b.State, b.Settlement = "Closed", settled.Unix()
			return []chartCacheBar{b}
		},
		"eligible_prior": func() []chartCacheBar {
			b := preopenBar("2026-11-11T00:00:00Z", 355.53, 12000)
			b.State, b.Settlement = "Closed", settled.Unix()
			return []chartCacheBar{b}
		},
		"forming_current_only": func() []chartCacheBar {
			b := preopenBar("2026-11-12T00:00:00Z", 356, 100)
			b.State, b.CurrentBar, b.Settlement = "Forming", true, settled.Add(24*time.Hour).Unix()
			return []chartCacheBar{b}
		},
		"unverified_prior": func() []chartCacheBar {
			b := preopenBar("2026-11-11T00:00:00Z", 355.53, 12000)
			b.State, b.Settlement = "Unverified", settled.Unix()
			return []chartCacheBar{b}
		},
	}
	for _, required := range []string{"", "2026-11-11"} {
		for _, health := range []string{"healthy", "gap", "unverified", "query_failed"} {
			for _, kind := range []string{"none", "zero_volume_prior", "eligible_prior", "forming_current_only", "unverified_prior"} {
				required, health, kind := required, health, kind
				name := "required_none"
				if required != "" {
					name = "required_" + required
				}
				t.Run(name+"/"+health+"/"+kind, func(t *testing.T) {
					var calls atomic.Int32
					core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						calls.Add(1)
						var in struct {
							Key  chartCacheKey `json:"key"`
							AsOf string        `json:"as_of"`
						}
						_ = json.NewDecoder(r.Body).Decode(&in)
						_ = json.NewEncoder(w).Encode(chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: "LS", Health: health, ProviderCalls: 1, Bars: rows[kind]()})
					}))
					defer core.Close()
					d := preopenDeps(t, "us", core.URL)
					at, _ := time.Parse(time.RFC3339, "2026-11-12T15:30:00Z")
					holding := portfoliomodel.Holding{Market: "us", Symbol: "AAPL", Exchange: "NAS"}
					_, _, _, _, reason, failed := d.projectionCloses.dailyObserved(context.Background(), d, holding, "regular", "2026-11-12", required, false, at, false)
					first := calls.Load()
					_, _, _, _, again, againFailed := d.projectionCloses.dailyObserved(context.Background(), d, holding, "regular", "2026-11-12", required, false, at.Add(6*time.Second), false)
					kept := calls.Load() == first
					found := kind == "zero_volume_prior" || kind == "eligible_prior" || kind == "unverified_prior"
					wantReason, wantFirst := "history_search_call_budget_exhausted", int32(5)
					if required != "" {
						wantReason, wantFirst = "required_daily_close_unavailable", 1
					}
					if found {
						wantReason, wantFirst = "", 1
					}
					wantFailed := health == "query_failed"
					if wantFailed && !found {
						wantReason = "history_provider_query_failed"
					}
					wantKept := (health == "healthy" || health == "gap") && (found || required == "")
					if testing.Verbose() {
						t.Logf("KEEP_RULE required=%q health=%s rows=%s queries=%d kept=%v reason=%q failed=%v", required, health, kind, first, kept, reason, failed)
					}
					if first != wantFirst || kept != wantKept || reason != wantReason || failed != wantFailed || again != reason || againFailed != failed {
						t.Errorf("required=%q health=%s rows=%s: queries=%d kept=%v reason=%q failed=%v (again %q/%v), want queries=%d kept=%v reason=%q failed=%v", required, health, kind, first, kept, reason, failed, again, againFailed, wantFirst, wantKept, wantReason, wantFailed)
					}
				})
			}
		}
	}
}

// The worst answer health across search pages decides, in either page order,
// and a provider failure is reported ahead of a missing required date (6th
// review R6-F1).
func TestDailyLookupWorstPageHealthAndRequiredDate(t *testing.T) {
	for _, tc := range []struct {
		name, required string
		pages          []string // answer health per request, cycling; rows are always empty
		wantFailed     bool
		wantReason     string
	}{
		{"unverified_then_failed", "", []string{"unverified", "query_failed", "healthy"}, true, "history_provider_query_failed"},
		{"failed_then_unverified", "", []string{"query_failed", "unverified", "healthy"}, true, "history_provider_query_failed"},
		{"required_healthy", "2026-11-11", []string{"healthy"}, false, "required_daily_close_unavailable"},
		{"required_unverified", "2026-11-11", []string{"unverified"}, false, "required_daily_close_unavailable"},
		{"required_failed", "2026-11-11", []string{"query_failed"}, true, "history_provider_query_failed"},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := calls.Add(1)
				var in struct {
					Key  chartCacheKey `json:"key"`
					AsOf string        `json:"as_of"`
				}
				_ = json.NewDecoder(r.Body).Decode(&in)
				_ = json.NewEncoder(w).Encode(chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: "LS", Health: tc.pages[int(n-1)%len(tc.pages)], ProviderCalls: 1, Bars: []chartCacheBar{}})
			}))
			defer core.Close()
			d := preopenDeps(t, "us", core.URL)
			at, _ := time.Parse(time.RFC3339, "2026-11-12T15:30:00Z")
			for poll := 0; poll < 2; poll++ {
				_, _, _, _, reason, failed := d.projectionCloses.dailyObserved(context.Background(), d, portfoliomodel.Holding{Market: "us", Symbol: "AAPL", Exchange: "NAS"}, "regular", "2026-11-12", tc.required, false, at.Add(time.Duration(poll)*time.Second), false)
				if failed != tc.wantFailed || reason != tc.wantReason {
					t.Errorf("poll %d: reason=%q failed=%v, want %q/%v", poll, reason, failed, tc.wantReason, tc.wantFailed)
				}
			}
		})
	}
}
