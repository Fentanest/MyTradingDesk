package handlers

import (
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
	key := core.URL + "|005930|krx|3m|20261103|20261103|false"
	chartMinuteCache.Lock()
	chartMinuteCache.entries[key] = chartMinuteCacheEntry{time.Now(), chartCacheResponse{Health: "gap", Verified: true, Bars: []chartCacheBar{}}}
	chartMinuteCache.Unlock()
	out, failure := fetchChartCacheContext(context.Background(), &Deps{RustEngine: core.URL}, "005930", "krx", "3m", "20261103", "20261103", false, time.Now())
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
