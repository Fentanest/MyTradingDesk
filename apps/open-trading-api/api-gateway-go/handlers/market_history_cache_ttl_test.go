package handlers

import (
	"context"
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
