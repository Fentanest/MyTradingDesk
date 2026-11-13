package handlers

import (
	"context"
	"encoding/json"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestClosedKRDailyFinalityRefreshOnceAndRetryWithoutLosingValue(t *testing.T) {
	boundary, _ := time.Parse(time.RFC3339, "2026-11-12T21:00:00Z")
	ts := boundary.Add(-21 * time.Hour).Unix()
	var calls atomic.Int64
	var fail atomic.Bool
	var gate atomic.Bool
	entered, release := make(chan struct{}), make(chan struct{})
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Key      chartCacheKey   `json:"key"`
			AsOf     string          `json:"as_of"`
			Retained json.RawMessage `json:"retained_snapshot"`
		}
		if e := json.NewDecoder(r.Body).Decode(&in); e != nil {
			t.Error(e)
			return
		}
		at, _ := time.Parse(time.RFC3339, in.AsOf)
		b := chartCacheBar{State: "Forming", Settlement: boundary.Unix(), CurrentBar: at.Before(boundary)}
		b.Candle.Ts, b.Candle.Open, b.Candle.High, b.Candle.Low, b.Candle.Close, b.Candle.Volume = ts, 208500, 214000, 206000, 206500, 19721557
		reason := "retained_traded_observations"
		if len(in.Retained) == 0 {
			calls.Add(1)
			if gate.CompareAndSwap(true, false) {
				close(entered)
				<-release
			}
			if fail.Load() {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			b.Candle.Close, b.State, b.CurrentBar = 208000, "Closed", false
			reason = ""
		}
		_ = json.NewEncoder(w).Encode(chartCacheResponse{Key: in.Key, Source: "KIS", AsOf: in.AsOf, Bars: []chartCacheBar{b}, Reason: reason, Health: "healthy", Verified: true})
	}))
	defer core.Close()
	d := &Deps{RetainedHistory: newRetainedHistoryReader(core.URL, []byte("synthetic-retained-secret-32-bytes")), projectionCloses: &projectionCloseCache{}, OrderAuthority: &OrderAuthority{Calendar: n6Calendar{state: map[string]string{"krx": "KnownOpen", "nxt": "KnownOpen"}}}}
	read := func(axis string, now time.Time, adjusted bool) (chartCacheResponse, bool, bool) {
		state := &lastKnownReadState{}
		ctx := context.WithValue(context.Background(), lastKnownReadStateKey{}, state)
		rows, ok := lastKnownTradedSnapshotAdjusted(ctx, d, "kr", axis, "005930", "D", "", now, adjusted)
		return rows, ok, state.failed
	}
	rows, ok, _ := read("krx", boundary.Add(-time.Minute), false)
	if !ok || rows.Bars[0].Candle.Close != 206500 || calls.Load() != 0 {
		t.Fatal(rows, calls.Load())
	}
	fail.Store(true)
	for i := 0; i < 2; i++ {
		rows, ok, failed := read("krx", boundary.Add(time.Minute), false)
		if !ok || !failed || rows.Bars[0].Candle.Close != 206500 || calls.Load() != int64(i+1) {
			t.Fatal("failed refresh changed stored value or hid failure", rows, calls.Load(), failed)
		}
	}
	fail.Store(false)
	gate.Store(true)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rows, ok, failed := read("krx", boundary.Add(2*time.Minute), false)
			if !ok || failed || rows.Bars[0].Candle.Close != 208000 {
				t.Error(rows, ok, failed)
			}
		}()
	}
	<-entered
	close(release)
	wg.Wait()
	if calls.Load() != 3 {
		t.Fatal("concurrent refresh did not join", calls.Load())
	}
	for i := 0; i < 4; i++ {
		rows, ok, _ = read("krx", boundary.Add(time.Duration(i+3)*time.Minute), false)
		if !ok || rows.Bars[0].Candle.Close != 208000 || calls.Load() != 3 {
			t.Fatal(rows, calls.Load())
		}
	}
	// Each selected axis/adjustment coordinate refreshes independently once.
	for _, axis := range []string{"nxt", "unified"} {
		for i := 0; i < 2; i++ {
			rows, ok, _ = read(axis, boundary.Add(7*time.Minute), false)
			if !ok || rows.Bars[0].Candle.Close != 208000 {
				t.Fatal(axis, rows)
			}
		}
	}
	if calls.Load() != 5 {
		t.Fatal("axis refresh count", calls.Load())
	}
	for i := 0; i < 2; i++ {
		rows, ok, _ = read("krx", boundary.Add(7*time.Minute), true)
		if !ok || rows.Bars[0].Candle.Close != 208000 {
			t.Fatal(rows)
		}
	}
	if calls.Load() != 6 {
		t.Fatal("adjustment key not isolated", calls.Load())
	}
	// Exercise the actual closed-tab selector: failed collection cannot hide
	// the stored price, and successful recovery replaces it on the next poll.
	d.projectionCloses = &projectionCloseCache{}
	d.LastKnownQuotes = n14BWriteRecords(t)
	fail.Store(true)
	value := selectLastKnownPriceFromRecords(context.Background(), d, "kr", "krx", "005930", marketdata.Quote{}, boundary.Add(8*time.Minute), nil, nil, true)
	if value.Price == nil || *value.Price != 206500 || !value.QueryFailed || value.Source != "daily_observation" {
		t.Fatal("closed tab lost provisional value", value)
	}
	fail.Store(false)
	value = selectLastKnownPriceFromRecords(context.Background(), d, "kr", "krx", "005930", marketdata.Quote{}, boundary.Add(9*time.Minute), nil, nil, true)
	if value.Price == nil || *value.Price != 208000 || value.QueryFailed || value.Source != "daily_close" {
		t.Fatal("closed tab failed to recover", value)
	}

}
