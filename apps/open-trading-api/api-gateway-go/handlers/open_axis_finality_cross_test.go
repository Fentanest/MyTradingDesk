package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
	portfoliomodel "github.com/koreainvestment/open-trading-api/api-gateway-go/portfolio"
)

// Where the open-axis daily-lookup repair meets the KR daily finality repair:
// one fake core serves the stored (retained) rows and the normal daily query.
// The KR row of date X settles at X+1 06:00 KST (X 21:00Z); a stored row
// received before that stays non-Closed until a post-boundary receipt.
type finalityCrossCore struct {
	mu          sync.Mutex
	storedFinal bool   // the stored 11/12 row was re-received after its boundary
	noRaw       bool   // no raw (unadjusted) rows are stored
	late        bool   // the normal query still answers 11/12 as not final after its boundary
	firstOnly   bool   // listed on 11/12: no earlier daily row exists
	fail        string // "", "http", "health": the normal daily query fails
	general     atomic.Int32
}

func (f *finalityCrossCore) serve(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Key      chartCacheKey   `json:"key"`
		AsOf     string          `json:"as_of"`
		Retained json.RawMessage `json:"retained_snapshot"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	at, _ := time.Parse(time.RFC3339, in.AsOf)
	boundary1111, _ := time.Parse(time.RFC3339, "2026-11-11T21:00:00Z")
	boundary1112, _ := time.Parse(time.RFC3339, "2026-11-12T21:00:00Z")
	boundary1113, _ := time.Parse(time.RFC3339, "2026-11-13T21:00:00Z")
	open1113, _ := time.Parse(time.RFC3339, "2026-11-13T00:00:00Z") // the 11/13 row exists once that day trades
	bar := func(date string, close, volume float64, settle time.Time, state string) chartCacheBar {
		b := preopenBar(date+"T00:00:00Z", close, volume)
		b.State, b.Settlement, b.CurrentBar = state, settle.Unix(), at.Before(settle)
		return b
	}
	f.mu.Lock()
	storedFinal, fail, noRaw, late := f.storedFinal, f.fail, f.noRaw, f.late
	f.mu.Unlock()
	out := chartCacheResponse{Key: in.Key, Source: "KIS", AsOf: in.AsOf, Health: "healthy", Verified: true}
	if len(in.Retained) > 0 {
		out.Reason, out.Verified = "retained_traded_observations", false
		if in.Key.Timeframe != "D" || noRaw && !in.Key.Adjusted {
			_ = json.NewEncoder(w).Encode(out)
			return
		}
		var mode struct {
			Before string `json:"before"`
			Limit  int    `json:"limit"`
		}
		_ = json.Unmarshal(in.Retained, &mode)
		state := "Forming" // received on 11/12, before its boundary
		close := 206500.0
		if storedFinal {
			state, close = "Closed", 208000
		}
		rows := []chartCacheBar{bar("2026-11-11", 1277000, 3440919, boundary1111, "Closed"), bar("2026-11-12", close, 19721557, boundary1112, state)}
		if f.firstOnly {
			rows = rows[1:]
		}
		if !at.Before(open1113) {
			rows = append(rows, bar("2026-11-13", 210500, 15000000, boundary1113, "Forming")) // received during that day
		}
		if mode.Before != "" {
			kept := []chartCacheBar{}
			for _, b := range rows {
				if time.Unix(b.Candle.Ts, 0).UTC().Format("2006-01-02") < mode.Before {
					kept = append(kept, b)
				}
			}
			rows = kept
		}
		if mode.Limit > 0 && len(rows) > mode.Limit {
			rows = rows[len(rows)-mode.Limit:]
		}
		out.Bars = rows
		_ = json.NewEncoder(w).Encode(out)
		return
	}
	// Normal daily query (the open-axis confirmed lookup or the closed-axis
	// finality refresh): the provider answer as received now.
	if in.Key.Timeframe == "30m" {
		out.Bars = []chartCacheBar{f1Bar(time.Date(2026, 11, 12, 15, 30, 0, 0, kstZone), 207000)}
		_ = json.NewEncoder(w).Encode(out)
		return
	}
	if in.Key.Timeframe != "D" { // minute evidence requests are not daily lookups
		_ = json.NewEncoder(w).Encode(out)
		return
	}
	f.general.Add(1)
	if fail == "http" {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	row1112 := bar("2026-11-12", 206500, 19721557, boundary1112, "Forming")
	if !at.Before(boundary1112) && !late {
		row1112 = bar("2026-11-12", 208000, 19721557, boundary1112, "Closed")
	}
	out.ProviderCalls, out.Bars = 1, []chartCacheBar{bar("2026-11-11", 1277000, 3440919, boundary1111, "Closed"), row1112}
	if f.firstOnly {
		out.Bars = out.Bars[1:]
		if at.Before(boundary1112) {
			out.Health, out.Reason = "gap", "insufficient_closed_history" // no closed row yet (core min_bars)
		}
	}
	if !at.Before(boundary1113) {
		out.Bars = append(out.Bars, bar("2026-11-13", 210500, 15000000, boundary1113, "Closed"))
	} else if !at.Before(open1113) {
		out.Bars = append(out.Bars, bar("2026-11-13", 210500, 15000000, boundary1113, "Forming"))
	}
	if fail == "health" {
		out.Health, out.Verified = "query_failed", false
	}
	_ = json.NewEncoder(w).Encode(out)
}

func finalityCrossDeps(t *testing.T, f *finalityCrossCore) *Deps {
	core := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(core.Close)
	d := &Deps{RetainedHistory: newRetainedHistoryReader(core.URL, []byte("synthetic-retained-secret-32-bytes")), RustEngine: core.URL, projectionCloses: &projectionCloseCache{}, OrderAuthority: &OrderAuthority{Calendar: n6Calendar{state: map[string]string{"krx": "KnownOpen", "nxt": "KnownOpen"}}}}
	d.LastKnownQuotes = n14BWriteRecords(t)
	return d
}

// Open axis on 11/13: the stored 11/12 row was received before its finality
// boundary and never re-received, so neither it nor the older stored 11/11 row
// stands for the prior regular close; the day's confirmed lookup (after the
// boundary) has the Closed 208000 row. Once the stored row is final, the stored
// raw rows decide as before with no lookup. An open-axis poll never runs the
// closed-axis finality refresh.
func TestOpenAxisPriorCloseUsesOnlyFinalizedRows(t *testing.T) {
	for _, storedFinal := range []bool{false, true} {
		f := &finalityCrossCore{storedFinal: storedFinal}
		d := finalityCrossDeps(t, f)
		start, _ := time.Parse(time.RFC3339, "2026-11-13T01:30:00Z") // 10:30 KST
		for poll := 0; poll < 3; poll++ {
			now := start.Add(time.Duration(poll) * 6 * time.Second)
			d.OrderAuthority.Now = func() time.Time { return now }
			q := selectLastKnownPriceFromRecords(context.Background(), d, "kr", "krx", "005930", priorMatrixLive("kr", "005930", now), now, nil, nil, true)
			raw, _ := json.Marshal(q)
			if q.Kind != "live_tick" || q.QueryFailed || q.PreviousClose == nil || *q.PreviousClose != 208000 || q.PreviousCloseDate != "2026-11-12" {
				t.Fatalf("stored final=%v poll %d: %s", storedFinal, poll, raw)
			}
			want := int32(1)
			if storedFinal {
				want = 0
			}
			if f.general.Load() != want {
				t.Fatalf("stored final=%v poll %d: normal daily queries %d, want %d", storedFinal, poll, f.general.Load(), want)
			}
		}
	}
}

// The closed-axis finality sequence is the same with or without an earlier
// open-axis poll that filled the day's confirmed cache: same values and the same
// queries per step (provisional stored value before the boundary, refresh after
// it, reuse).
func TestClosedAxisFinalityUnaffectedByOpenAxisLookup(t *testing.T) {
	boundary, _ := time.Parse(time.RFC3339, "2026-11-12T21:00:00Z")
	steps := []time.Duration{-time.Minute, time.Minute, 2 * time.Minute}
	run := func(openPoll bool) ([]string, []int32) {
		f := &finalityCrossCore{}
		d := finalityCrossDeps(t, f)
		if openPoll {
			open, _ := time.Parse(time.RFC3339, "2026-11-12T01:30:00Z") // 10:30 KST, prior 11/11
			f.mu.Lock()
			f.noRaw = true // no raw rows at that moment: the confirmed lookup runs
			f.mu.Unlock()
			d.OrderAuthority.Now = func() time.Time { return open }
			q := selectLastKnownPriceFromRecords(context.Background(), d, "kr", "krx", "005930", priorMatrixLive("kr", "005930", open), open, nil, nil, true)
			if q.Kind != "live_tick" || q.PreviousClose == nil || *q.PreviousClose != 1277000 || f.general.Load() != 1 {
				raw, _ := json.Marshal(q)
				t.Fatalf("open-axis poll: queries=%d %s", f.general.Load(), raw)
			}
			f.mu.Lock()
			f.noRaw = false
			f.mu.Unlock()
		}
		var out []string
		var added []int32
		for _, step := range steps {
			now := boundary.Add(step)
			before := f.general.Load()
			d.OrderAuthority.Now = func() time.Time { return now }
			v := selectLastKnownPriceFromRecords(context.Background(), d, "kr", "krx", "005930", marketdata.Quote{}, now, nil, nil, true)
			if step > 0 {
				acquired := f.general.Load()
				rows, ok := lastKnownTradedSnapshot(context.Background(), d, "kr", "krx", "005930", "D", "", now)
				if !ok || len(rows.Bars) == 0 ||
					rows.Bars[len(rows.Bars)-1].State != "Closed" || rows.Bars[len(rows.Bars)-1].Candle.Close != 208000 ||
					f.general.Load() != acquired {
					t.Fatalf("closed D cache did not keep its settled price: %+v queries=%d", rows, f.general.Load()-acquired)
				}
			}
			raw, _ := json.Marshal(v)
			out, added = append(out, string(raw)), append(added, f.general.Load()-before)
		}
		return out, added
	}
	alone, aloneQueries := run(false)
	after, afterQueries := run(true)
	for i := range steps {
		if alone[i] != after[i] || aloneQueries[i] != afterQueries[i] {
			t.Errorf("step %v: closed tab alone %s (queries %d) vs after an open-axis lookup %s (queries %d)", steps[i], alone[i], aloneQueries[i], after[i], afterQueries[i])
		}
	}
	// The daily finality cache still refreshes at the boundary. The independently
	// evidenced 30-minute closing print controls the card across that refresh.
	var refreshed, reused lastKnownPriceDTO
	_ = json.Unmarshal([]byte(alone[1]), &refreshed)
	_ = json.Unmarshal([]byte(alone[2]), &reused)
	if aloneQueries[0] != 0 || aloneQueries[1] == 0 || aloneQueries[2] != 0 ||
		refreshed.Price == nil || *refreshed.Price != 207000 || refreshed.Source != "daily_close" || refreshed.QueryFailed ||
		refreshed.QuotedAt == nil || *refreshed.QuotedAt != "2026-11-12T06:30:00Z" ||
		reused.Price == nil || *reused.Price != 207000 || reused.QueryFailed {
		t.Errorf("finality sequence: %v queries %v", alone, aloneQueries)
	}
}

// A failed normal daily query is reported and never kept on both paths: the
// open-axis confirmed lookup and the closed-axis finality refresh, for a
// transport/HTTP failure and a provider-failure health answer alike. The verified
// regular closing print remains visible across daily finality failures.
func TestDailyFailureDeliveredAlikeOnOpenAndClosedPaths(t *testing.T) {
	for _, mode := range []string{"http", "health"} {
		t.Run(mode, func(t *testing.T) {
			f := &finalityCrossCore{fail: mode}
			d := finalityCrossDeps(t, f)
			start, _ := time.Parse(time.RFC3339, "2026-11-13T01:30:00Z")
			for poll := 0; poll < 2; poll++ {
				now := start.Add(time.Duration(poll) * 6 * time.Second)
				d.OrderAuthority.Now = func() time.Time { return now }
				q := selectLastKnownPriceFromRecords(context.Background(), d, "kr", "krx", "005930", priorMatrixLive("kr", "005930", now), now, nil, nil, true)
				if !q.QueryFailed || f.general.Load() != int32(poll+1) {
					raw, _ := json.Marshal(q)
					t.Fatalf("open poll %d: queries=%d %s", poll, f.general.Load(), raw)
				}
			}
			boundary, _ := time.Parse(time.RFC3339, "2026-11-12T21:00:00Z")
			d.projectionCloses = &projectionCloseCache{}
			for poll := 0; poll < 2; poll++ {
				before := f.general.Load()
				now := boundary.Add(time.Duration(poll+1) * time.Minute)
				d.OrderAuthority.Now = func() time.Time { return now }
				v := selectLastKnownPriceFromRecords(context.Background(), d, "kr", "krx", "005930", marketdata.Quote{}, now, nil, nil, true)
				if !v.QueryFailed || v.Price == nil || *v.Price != 207000 || v.Source != "daily_close" ||
					v.QuotedAt == nil || *v.QuotedAt != "2026-11-12T06:30:00Z" || f.general.Load() == before {
					raw, _ := json.Marshal(v)
					t.Fatalf("closed poll %d: queries=%d %s", poll, f.general.Load()-before, raw)
				}
			}
		})
	}
}

// A stored read that joins another in flight (same key) reports when that read
// obtained the answer, not its own request time.
func TestJoinedStoredReadKeepsAcquisitionTime(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	var reads atomic.Int32
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Key  chartCacheKey `json:"key"`
			AsOf string        `json:"as_of"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		reads.Add(1)
		once.Do(func() { close(entered); <-release })
		_ = json.NewEncoder(w).Encode(chartCacheResponse{Key: in.Key, Source: "LS", AsOf: in.AsOf, Reason: "retained_traded_observations", Bars: []chartCacheBar{preopenBar("2026-11-11T00:00:00Z", 355.53, 12000)}})
	}))
	defer core.Close()
	d := preopenDeps(t, "us", core.URL)
	d.OrderAuthority.Calendar = n6Calendar{state: map[string]string{"regular": "KnownOpen"}}
	leaderAt, _ := time.Parse(time.RFC3339, "2026-11-12T15:30:00Z")
	// Earlier clock: a cached entry is never used before its read time, so only
	// a real join (not a cache hit) answers with one read at leaderAt.
	joinerAt := leaderAt.Add(-time.Second)
	var leader, joiner time.Time
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, leader, _ = lastKnownTradedSnapshotAcquired(context.Background(), d, "us", "regular", "AAPL", "D", "2026-11-12", leaderAt, true)
	}()
	<-entered
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, joiner, _ = lastKnownTradedSnapshotAcquired(context.Background(), d, "us", "regular", "AAPL", "D", "2026-11-12", joinerAt, true)
	}()
	time.Sleep(100 * time.Millisecond) // let the joiner reach the leader's flight
	close(release)
	wg.Wait()
	if reads.Load() != 1 || !leader.Equal(leaderAt) || !joiner.Equal(leaderAt) {
		t.Fatalf("reads=%d leader=%s joiner=%s, want one read obtained at %s", reads.Load(), leader, joiner, leaderAt)
	}
}

// The daily-lookup cache follows the same finality rule as the stored-read
// cache: an answer obtained before a row's boundary (05:59 closed-tab valuation,
// 11/12 still forming) is revisited at that boundary, so the 10:30 open axis
// gets the finalized 11/12 close with one more lookup, then reuses it (8th
// review R8-F1, reviewer sequence kept).
func TestDailyLookupObtainedBeforeFinalityIsRevisitedAtBoundary(t *testing.T) {
	f := &finalityCrossCore{}
	d := finalityCrossDeps(t, f)
	boundary, _ := time.Parse(time.RFC3339, "2026-11-12T21:00:00Z")
	warm := boundary.Add(-time.Minute) // 05:59 KST 11/13
	if _, _, _ = projectionDisplayPrice(context.Background(), d, portfoliomodel.Account{}, portfoliomodel.Holding{Market: "kr", Symbol: "005930"}, "krx", projectionAxisStateRequest{Axis: "J"}, warm); f.general.Load() != 1 {
		t.Fatalf("closed valuation did not make the confirmed lookup: %d", f.general.Load())
	}
	open, _ := time.Parse(time.RFC3339, "2026-11-13T01:30:00Z") // 10:30 KST
	for poll := 0; poll < 4; poll++ {
		now := open.Add(time.Duration(poll) * 6 * time.Second)
		d.OrderAuthority.Now = func() time.Time { return now }
		q := selectLastKnownPriceFromRecords(context.Background(), d, "kr", "krx", "005930", priorMatrixLive("kr", "005930", now), now, nil, nil, true)
		if q.PreviousClose == nil || *q.PreviousClose != 208000 || q.PreviousCloseDate != "2026-11-12" || q.QueryFailed || f.general.Load() != 2 {
			raw, _ := json.Marshal(q)
			t.Fatalf("poll %d: lookups=%d %s", poll, f.general.Load(), raw)
		}
	}
}

// The other way round: an answer obtained after the boundary (06:01 closed-tab
// valuation, 11/12 final) is reused by the same day's open axis without asking
// again, and the next trading day asks once for its own prior close (11/13).
func TestDailyLookupObtainedAfterFinalityIsReusedThatDayOnly(t *testing.T) {
	f := &finalityCrossCore{}
	d := finalityCrossDeps(t, f)
	boundary, _ := time.Parse(time.RFC3339, "2026-11-12T21:00:00Z")
	if _, _, _ = projectionDisplayPrice(context.Background(), d, portfoliomodel.Account{}, portfoliomodel.Holding{Market: "kr", Symbol: "005930"}, "krx", projectionAxisStateRequest{Axis: "J"}, boundary.Add(time.Minute)); f.general.Load() != 1 {
		t.Fatalf("closed valuation did not make the confirmed lookup: %d", f.general.Load())
	}
	for _, day := range []struct {
		open    string
		prior   float64
		date    string
		lookups int32
	}{{"2026-11-13T01:30:00Z", 208000, "2026-11-12", 1}, {"2026-11-14T01:30:00Z", 210500, "2026-11-13", 2}} {
		open, _ := time.Parse(time.RFC3339, day.open)
		for poll := 0; poll < 3; poll++ {
			now := open.Add(time.Duration(poll) * 6 * time.Second)
			d.OrderAuthority.Now = func() time.Time { return now }
			q := selectLastKnownPriceFromRecords(context.Background(), d, "kr", "krx", "005930", priorMatrixLive("kr", "005930", now), now, nil, nil, true)
			if q.PreviousClose == nil || *q.PreviousClose != day.prior || q.PreviousCloseDate != day.date || q.QueryFailed || f.general.Load() != day.lookups {
				raw, _ := json.Marshal(q)
				t.Fatalf("%s poll %d: lookups=%d %s", day.open, poll, f.general.Load(), raw)
			}
		}
	}
}

// An answer whose newest settled row is not final yet (the normal query still
// answers 11/12 unfinalized after its boundary) is not kept. The publisher
// delta shows without a confirmed date until the next poll gets a settled
// close. Deliberately use a publisher basis different from the older 11/11
// close so treating the older bar as confirmed fails this sequence.
func TestDailyLookupNotFinalYetIsNotKept(t *testing.T) {
	f := &finalityCrossCore{late: true}
	d := finalityCrossDeps(t, f)
	open, _ := time.Parse(time.RFC3339, "2026-11-13T01:30:00Z")
	for poll, want := range []struct {
		prior   float64
		date    string
		lookups int32
	}{{1280000, "", 1}, {208000, "2026-11-12", 2}, {208000, "2026-11-12", 2}} {
		if poll == 1 {
			f.mu.Lock()
			f.late = false
			f.mu.Unlock()
		}
		now := open.Add(time.Duration(poll) * 6 * time.Second)
		d.OrderAuthority.Now = func() time.Time { return now }
		live := priorMatrixLive("kr", "005930", now)
		live.Change = live.Price - 1280000
		live.ChangePct = live.Change / 1280000 * 100
		q := selectLastKnownPriceFromRecords(context.Background(), d, "kr", "krx", "005930", live, now, nil, nil, true)
		if q.PreviousClose == nil || *q.PreviousClose != want.prior || q.PreviousCloseDate != want.date || f.general.Load() != want.lookups {
			raw, _ := json.Marshal(q)
			t.Fatalf("poll %d: lookups=%d %s", poll, f.general.Load(), raw)
		}
	}
}

// A symbol listed on 11/12: at 05:59 the only daily row is that day's forming
// row, so the confirmed search ends without a candidate. It still saw the row's
// finality boundary (06:00), so the kept answer is revisited then: the 10:30 open
// axis gets the finalized 11/12 close with one more lookup, then reuses it (9th
// review R9-F1, reviewer sequence kept).
func TestDailyLookupWithoutCandidateIsRevisitedAtFinality(t *testing.T) {
	f := &finalityCrossCore{firstOnly: true}
	d := finalityCrossDeps(t, f)
	boundary, _ := time.Parse(time.RFC3339, "2026-11-12T21:00:00Z")
	_, _, _ = projectionDisplayPrice(context.Background(), d, portfoliomodel.Account{}, portfoliomodel.Holding{Market: "kr", Symbol: "005930"}, "krx", projectionAxisStateRequest{Axis: "J"}, boundary.Add(-time.Minute))
	warm := f.general.Load()
	if warm == 0 {
		t.Fatal("closed valuation did not make the confirmed lookup")
	}
	open, _ := time.Parse(time.RFC3339, "2026-11-13T01:30:00Z")
	for poll := 0; poll < 4; poll++ {
		now := open.Add(time.Duration(poll) * 6 * time.Second)
		d.OrderAuthority.Now = func() time.Time { return now }
		q := selectLastKnownPriceFromRecords(context.Background(), d, "kr", "krx", "005930", priorMatrixLive("kr", "005930", now), now, nil, nil, true)
		if q.Kind != "live_tick" || q.QueryFailed || q.PreviousClose == nil || *q.PreviousClose != 208000 || q.PreviousCloseDate != "2026-11-12" || f.general.Load() != warm+1 {
			raw, _ := json.Marshal(q)
			t.Fatalf("poll %d: lookups=%d (warm %d) %s", poll, f.general.Load(), warm, raw)
		}
	}
}
