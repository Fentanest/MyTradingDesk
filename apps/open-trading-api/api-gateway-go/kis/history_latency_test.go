package kis

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
)

// LIVE5-R1: keep the actual shared lease/pacing and fixed physical-call counts.
// Rust's daily_latency fixture proves the 14 -> 5 and 7 -> 5 pagination counts;
// this fixture isolates their contention cost from calendar/disk processing.
func TestLIVE5HistoryLatencyWithFixedPageCounts(t *testing.T) {
	t.Setenv("KIS_COLLECTION_RPS", "10")
	t.Setenv("KIS_PROD_COLLECTION_PERCENT", "50")
	for _, dailyCalls := range []int{14, 5} {
		t.Run(fmt.Sprint(dailyCalls), func(t *testing.T) {
			var mu sync.Mutex
			var sends []time.Time
			var dailySends, lastDailySend int
			var responseTime time.Duration
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/oauth2/tokenP" {
					fmt.Fprintf(w, `{"access_token":"fixture","access_token_token_expired":%q}`, time.Now().In(time.FixedZone("KST", 9*3600)).Add(2*time.Hour).Format("2006-01-02 15:04:05"))
					return
				}
				start := time.Now()
				mu.Lock()
				sends = append(sends, start)
				if r.URL.Query().Get("FID_INPUT_ISCD") == "005930" {
					dailySends++
					lastDailySend = len(sends)
				}
				mu.Unlock()
				time.Sleep(50 * time.Millisecond)
				mu.Lock()
				responseTime += time.Since(start)
				mu.Unlock()
				fmt.Fprint(w, `{"rt_cd":"0"}`)
			}))
			defer server.Close()
			c := NewClient(auth.NewManager(&config.Config{MyApp: "fixture", MySec: "fixture", ProdUrl: server.URL}))
			ctx := auth.WithKISOrigin(context.Background(), "history_cache")
			if _, err := c.auth.Token(ctx, "default", "prod"); err != nil {
				t.Fatal(err)
			}
			// One main chart, one seven-page minute read, six one-page sidebars.
			counts := []int{dailyCalls, 7, 1, 1, 1, 1, 1, 1}
			elapsed := make([]time.Duration, len(counts))
			var callElapsed time.Duration
			var wg sync.WaitGroup
			start := time.Now()
			for i, count := range counts {
				wg.Add(1)
				go func(i, count int) {
					defer wg.Done()
					for page := 0; page < count; page++ {
						before := time.Now()
						path, tr, q := mk4KR, "FHKST03010100", map[string]string{"FID_PERIOD_DIV_CODE": "D"}
						if i == 1 {
							path, tr, q = "/uapi/domestic-stock/v1/quotations/inquire-time-dailychartprice", "FHKST03010230", map[string]string{
								"FID_COND_MRKT_DIV_CODE": "J", "FID_PW_DATA_INCU_YN": "N", "FID_FAKE_TICK_INCU_YN": "",
							}
						}
						if i == 0 {
							q["FID_INPUT_ISCD"] = "005930"
						}
						_, _, err := c.CallWithHeaders(ctx, "default", "prod", "GET", path, tr, q, nil, nil)
						if err != nil {
							t.Error(err)
							return
						}
						mu.Lock()
						callElapsed += time.Since(before)
						mu.Unlock()
					}
					elapsed[i] = time.Since(start)
				}(i, count)
			}
			wg.Wait()
			wall := time.Since(start)
			var admitted time.Duration
			for key, metric := range c.metrics.core.Durations {
				if key.Origin == "history_cache" && (key.TRID == "FHKST03010100" || key.TRID == "FHKST03010230") {
					admitted += time.Duration(metric.Sum * float64(time.Second))
				}
			}
			t.Logf("LIVE5 daily_calls=%d total_calls=%d fixed_response_ms=50 pacing_ms=200 wall_ms=%d daily_ms=%d response_sum_ms=%d pacing_plus_transport_sum_ms=%d lease_plus_preparation_sum_ms=%d completions=%v", dailyCalls, len(sends), wall.Milliseconds(), elapsed[0].Milliseconds(), responseTime.Milliseconds(), (admitted - responseTime).Milliseconds(), (callElapsed - admitted).Milliseconds(), elapsed)
			if len(sends) != dailyCalls+13 || dailySends != dailyCalls {
				t.Fatalf("physical calls: daily=%d total=%d, want %d and %d", dailySends, len(sends), dailyCalls, dailyCalls+13)
			}
			for i := 1; i < len(sends); i++ {
				if sends[i].Sub(sends[i-1]) < 195*time.Millisecond {
					t.Fatal("shared key pacing exceeded")
				}
			}
			// In the fixed response model the 16th send finishes at 3.8s; the
			// 17th finishes at 4.05s (50ms response plus 200ms between calls).
			// Check that daily makes progress in the actual shared lease queue.
			t.Logf("daily last physical send=%d/%d", lastDailySend, len(sends))
			if dailyCalls == 5 && lastDailySend > 16 {
				t.Fatalf("daily chart was starved by other pages: last physical send %d, want at most 16", lastDailySend)
			}
		})
	}
}
