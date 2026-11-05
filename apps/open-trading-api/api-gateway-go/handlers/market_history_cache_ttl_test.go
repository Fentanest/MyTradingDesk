package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// Existing chart tests expect every read to reach the fake core.
func init() { chartMinuteCacheTTL = 0 }

func TestChartMinuteCacheReusesVerifiedReadWithinTTL(t *testing.T) {
	var hits atomic.Int32
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(500)
	}))
	defer core.Close()
	chartMinuteCacheTTL = time.Minute
	defer func() { chartMinuteCacheTTL = 0 }()
	now := time.Now()
	day := time.Date(2026, 11, 3, 0, 0, 0, 0, time.UTC)
	in := planChartRequest(context.Background(), chartCacheKey{"kr", "J", "005930", "3m", false, "J"}, day, day, now)
	key := chartSeriesCacheKey(&Deps{RustEngine: core.URL}, in, now)
	chartMinuteCache.Lock()
	chartMinuteCache.entries[key] = chartMinuteCacheEntry{time.Now(), chartCacheResponse{AsOf: in.AsOf, Health: "gap", Verified: true, Bars: []chartCacheBar{}}}
	chartMinuteCache.Unlock()
	out, failure := fetchChartCacheContext(context.Background(), &Deps{RustEngine: core.URL}, "005930", "krx", "3m", "20261103", "20261103", false, now)
	if failure != "" || out.Health != "gap" || hits.Load() != 0 {
		t.Fatalf("cache not used: %q %q hits=%d", failure, out.Health, hits.Load())
	}
}

func chartCacheTestCore(t *testing.T, verified bool, entered, release chan struct{}, hits *atomic.Int32) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n := hits.Add(1); entered != nil && n == 1 {
			close(entered)
			<-release
		}
		var in struct {
			Key  chartCacheKey `json:"key"`
			AsOf string        `json:"as_of"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Error(err)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"key": in.Key, "as_of": in.AsOf, "source": "KIS", "health": "gap", "verified": verified, "bars": []any{}})
	}))
}

func TestChartMinuteCacheDoesNotStoreUnverifiedRead(t *testing.T) {
	chartMinuteCacheTTL = 20 * time.Second
	defer func() { chartMinuteCacheTTL = 0 }()
	var hits atomic.Int32
	core := chartCacheTestCore(t, false, nil, nil, &hits)
	defer core.Close()
	now := time.Date(2026, 11, 3, 13, 0, 0, 0, time.UTC)
	for i := 0; i < 2; i++ {
		if _, failure := fetchChartCacheContext(context.Background(), &Deps{RustEngine: core.URL}, "005930", "unified", "3m", "20261103", "20261103", false, now); failure != "" {
			t.Fatal(failure)
		}
	}
	if hits.Load() != 2 {
		t.Fatalf("unverified response reused: upstream calls=%d, want 2", hits.Load())
	}
}

func TestChartMinuteCacheWaiterLeavesOnOwnCancel(t *testing.T) {
	chartMinuteCacheTTL = 20 * time.Second
	defer func() { chartMinuteCacheTTL = 0 }()
	entered, release := make(chan struct{}), make(chan struct{})
	var hits atomic.Int32
	core := chartCacheTestCore(t, true, entered, release, &hits)
	defer core.Close()
	now := time.Date(2026, 11, 3, 13, 0, 0, 0, time.UTC)
	deps := &Deps{RustEngine: core.URL}
	leader := make(chan struct{})
	go func() {
		defer close(leader)
		fetchChartCacheContext(context.Background(), deps, "005930", "unified", "3m", "20261103", "20261103", false, now)
	}()
	<-entered
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	waiter := make(chan string, 1)
	go func() {
		_, failure := fetchChartCacheContext(ctx, deps, "005930", "unified", "3m", "20261103", "20261103", false, now)
		waiter <- failure
	}()
	select {
	case failure := <-waiter:
		if failure == "" {
			t.Error("cancelled waiter returned success")
		}
	case <-time.After(500 * time.Millisecond):
		t.Error("waiter ignored its own deadline")
	}
	close(release)
	<-leader
	// An already-cancelled call must not receive cached success either.
	done, cancel2 := context.WithCancel(context.Background())
	cancel2()
	if _, failure := fetchChartCacheContext(done, deps, "005930", "unified", "3m", "20261103", "20261103", false, now); failure == "" {
		t.Error("already-cancelled call got data")
	}
}

func TestChartMinuteCacheSharedAcrossProviderAdapters(t *testing.T) {
	chartMinuteCacheTTL = 20 * time.Second
	defer func() { chartMinuteCacheTTL = 0 }()
	for _, market := range []string{"kr", "us"} {
		t.Run(market, func(t *testing.T) {
			var hits atomic.Int32
			entered, release := make(chan struct{}), make(chan struct{})
			core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if hits.Add(1) == 1 {
					close(entered)
					<-release
				}
				var in chartSeriesRequest
				if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
					t.Error(err)
					return
				}
				out := chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: chartSeriesPolicies[market].provider, Health: "healthy", Verified: true, Bars: []chartCacheBar{}}
				if in.Desk != nil {
					out.DeskChartResponse = json.RawMessage(`{"symbol":"AAPL","period":"1m","session":"all","candles":[],"desk_chart":{"schema_version":1,"state":"unavailable","reason":"evidence_unavailable"}}`)
				}
				_ = json.NewEncoder(w).Encode(out)
			}))
			defer core.Close()
			now := time.Date(2026, 11, 5, 13, 0, 10, 0, time.UTC)
			key := chartCacheKey{Market: market, Axis: "UN", Symbol: "005930", Timeframe: "1m", Session: "UN"}
			if market == "us" {
				key.Axis, key.Symbol, key.Session = "NAS", "AAPL", "all"
			}
			in := planChartRequest(context.Background(), key, now, now, now)
			if market == "us" {
				in.Desk = &deskHistoryRequest{Limit: 1680, IncludeToday: true}
			}
			deps := &Deps{RustEngine: core.URL}
			done := make(chan string, 2)
			go func() { _, failure := serveChartSeriesCached(context.Background(), deps, in, now); done <- failure }()
			<-entered
			go func() { _, failure := serveChartSeriesCached(context.Background(), deps, in, now); done <- failure }()
			close(release)
			for i := 0; i < 2; i++ {
				if failure := <-done; failure != "" {
					t.Fatal(failure)
				}
			}
			later := in
			later.AsOf = now.Add(time.Second).Format(time.RFC3339)
			out, failure := serveChartSeriesCached(context.Background(), deps, later, now.Add(time.Second))
			if failure != "" || hits.Load() != 1 || out.AsOf != in.AsOf {
				t.Fatalf("repeat reacquired or renewed authority: calls=%d as_of=%s failure=%q", hits.Load(), out.AsOf, failure)
			}
			chartMinuteCache.Lock()
			active := len(chartMinuteCache.flights)
			chartMinuteCache.Unlock()
			if active != 0 {
				t.Fatalf("completed flights leaked: %d", active)
			}
		})
	}
}

func TestDeskMinuteCacheRetainsRevalidationRangeAndExpiryGuards(t *testing.T) {
	chartMinuteCacheTTL = 20 * time.Second
	defer func() { chartMinuteCacheTTL = 0 }()
	var hits atomic.Int32
	now := time.Date(2026, 11, 5, 13, 0, 10, 0, time.UTC)
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		var in chartSeriesRequest
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Error(err)
			return
		}
		_ = json.NewEncoder(w).Encode(chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: "LS", Health: "healthy", Verified: true, Bars: []chartCacheBar{},
			DeskChartResponse: json.RawMessage(`{"symbol":"AAPL","period":"1m","session":"all","candles":[],"desk_chart":{"schema_version":1,"state":"unavailable","reason":"evidence_unavailable"}}`)})
	}))
	defer core.Close()
	deps := &Deps{RustEngine: core.URL}
	in := planChartRequest(context.Background(), chartCacheKey{"us", "NAS", "AAPL", "1m", false, "all"}, now, now, now)
	in.Desk = &deskHistoryRequest{Limit: 1680, IncludeToday: true}
	read := func(input chartSeriesRequest, at time.Time, want int32) {
		t.Helper()
		if _, failure := serveChartSeriesCached(context.Background(), deps, input, at); failure != "" || hits.Load() != want {
			t.Fatalf("calls=%d want=%d failure=%q", hits.Load(), want, failure)
		}
	}
	read(in, now, 1)
	read(in, now, 1)
	for i, intent := range []string{"periodic", "reconnect", "session_transition"} {
		input := in
		desk := *in.Desk
		desk.Validation = intent
		input.Desk = &desk
		read(input, now, int32(i+2))
	}
	input := in
	desk := *in.Desk
	desk.Limit = 2000
	input.Desk = &desk
	read(input, now, 5)
	next := in
	next.AsOf = now.Add(time.Minute).Format(time.RFC3339)
	read(next, now.Add(time.Minute), 6)
	key := chartSeriesCacheKey(deps, in, now)
	chartMinuteCache.Lock()
	entry := chartMinuteCache.entries[key]
	entry.out.DeskChartResponse = json.RawMessage(`{"symbol":"AAPL","period":"1m","session":"all","candles":[],"desk_chart":{"valid_until":1}}`)
	chartMinuteCache.entries[key] = entry
	chartMinuteCache.Unlock()
	read(in, now, 7)
	chartMinuteCache.Lock()
	entry = chartMinuteCache.entries[key]
	entry.at = time.Now().Add(-time.Minute)
	chartMinuteCache.entries[key] = entry
	chartMinuteCache.Unlock()
	read(in, now, 8)
}

func TestDeskMinuteCacheNeverStoresInvalidDisplayEnvelope(t *testing.T) {
	chartMinuteCacheTTL = 20 * time.Second
	defer func() { chartMinuteCacheTTL = 0 }()
	var hits atomic.Int32
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		var in chartSeriesRequest
		_ = json.NewDecoder(r.Body).Decode(&in)
		_ = json.NewEncoder(w).Encode(chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: "LS", Health: "healthy", Verified: true, Bars: []chartCacheBar{}, DeskChartResponse: json.RawMessage(`{}`)})
	}))
	defer core.Close()
	now := time.Date(2026, 11, 5, 13, 0, 10, 0, time.UTC)
	in := planChartRequest(context.Background(), chartCacheKey{"us", "NAS", "AAPL", "1m", false, "all"}, now, now, now)
	in.Desk = &deskHistoryRequest{Limit: 1680}
	for i := 0; i < 2; i++ {
		serveChartSeriesCached(context.Background(), &Deps{RustEngine: core.URL}, in, now)
	}
	if hits.Load() != 2 {
		t.Fatalf("invalid display response cached: %d", hits.Load())
	}
}

func TestDeskMinuteCacheDecoderPreservesEvidenceBytes(t *testing.T) {
	raw := []byte(`{"symbol":"AAPL","period":"1m","session":"all","candles":[],"desk_chart":{"schema_version":1,"state":"unavailable"},"intraday_evidence_result":{"error":"range_not_supported","evidence":null}}`)
	before := bytes.Clone(raw)
	for i := 0; i < 2; i++ {
		decoded, failure := decodeOverseasChart(raw, "AAPL", "1m", "all")
		if failure != "" || decoded.DeskChart == nil || !bytes.Equal(raw, before) {
			t.Fatalf("cache decode mutated raw metadata: pass=%d failure=%q", i, failure)
		}
	}
}
