package handlers

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
)

// The chart indicator lines are a read-only GET: both workspace kinds forward the path
// parameters and query to the engine's indicator-series route, and nothing else is called.
func TestAutoTradingIndicatorSeriesProxyForwardsPathAndQuery(t *testing.T) {
	const body = `{"status":"success","data":{"available":false,"series":[]}}`
	for _, kind := range []string{"dry-run", "live-order"} {
		t.Run(kind, func(t *testing.T) {
			var calls []string
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls = append(calls, r.Method+" "+r.URL.Path)
				if r.URL.Query().Get("timeframe") != "5m" || r.URL.Query().Get("limit") != "300" ||
					r.URL.Query().Get("workspace_kind") != kind {
					t.Errorf("unexpected query: %s", r.URL.RawQuery)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, body)
			}))
			defer upstream.Close()
			app := fiber.New()
			RegisterAutoTrading(app.Group("/api/auto-trading"), &Deps{RustEngine: upstream.URL})
			response, err := app.Test(httptest.NewRequest(http.MethodGet,
				"/api/auto-trading/"+kind+"/jobs/job-1/stocks/005930/indicator-series?timeframe=5m&limit=300", nil))
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			got, err := io.ReadAll(response.Body)
			if err != nil || response.StatusCode != http.StatusOK || string(got) != body {
				t.Fatalf("response = %d %s, err=%v", response.StatusCode, got, err)
			}
			if len(calls) != 1 || calls[0] != "GET /api/auto-trading/jobs/job-1/stocks/005930/indicator-series" {
				t.Fatalf("upstream calls = %v", calls)
			}
		})
	}
}
