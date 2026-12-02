package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
)

func TestLastKnownUSBatchStartsFastSymbolsWhileFirstIsBlocked(t *testing.T) {
	codes := strings.Fields("AAPL MSFT NVDA TSLA AMD META GOOG AMZN QCOM INTC")
	var fast atomic.Int32
	allFast := make(chan struct{})
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Key  chartCacheKey
			AsOf string `json:"as_of"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		if in.Key.Symbol == codes[0] {
			select {
			case <-allFast:
			case <-r.Context().Done():
				return
			}
		} else if fast.Add(1) == int32(len(codes)-1) {
			close(allFast)
		}
		_ = json.NewEncoder(w).Encode(chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: "LS",
			Health: "healthy", ProviderCalls: 1, Bars: []chartCacheBar{preopenBar("2026-11-11T00:00:00Z", 111, 10)}})
	}))
	defer core.Close()
	d := preopenDeps(t, "us", core.URL)
	d.RetainedHistory = nil
	d.OrderAuthority.Now = func() time.Time { return time.Date(2026, 11, 12, 15, 0, 0, 0, time.UTC) }
	d.OrderAuthority.Calendar = n6Calendar{state: map[string]string{"regular": "KnownOpen"}}
	type catalogEntry struct {
		Symbol   string `json:"symbol"`
		Exchange string `json:"exchange"`
	}
	catalog := make([]catalogEntry, 0, len(codes))
	for _, code := range codes {
		catalog = append(catalog, catalogEntry{code, "NAS"})
	}
	body, _ := json.Marshal(catalog)
	if err := os.WriteFile(filepath.Join(d.DataRoot, "shared/catalog/us/symbols.json"), body, 0640); err != nil {
		t.Fatal(err)
	}
	app := fiber.New()
	app.Get("/prices", func(c *fiber.Ctx) error { return marketRedisLastKnownPrices(c, d) })
	res, err := app.Test(httptest.NewRequest(http.MethodGet, "/prices?market=us&session=regular&codes="+strings.Join(codes, ","), nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out struct {
		Quotes      []lastKnownPriceDTO
		QueryFailed bool `json:"query_failed"`
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != http.StatusOK || out.QueryFailed || fast.Load() != 9 || len(out.Quotes) != 10 {
		t.Fatalf("batch starved behind the blocked symbol: status=%d fast=%d %+v", res.StatusCode, fast.Load(), out)
	}
	for i, q := range out.Quotes {
		if q.Symbol != codes[i] || q.Price == nil || *q.Price != 111 || q.QueryFailed || q.DailyCloseReason != "" {
			t.Fatalf("quote %d: %+v", i, q)
		}
	}
}

func TestLastKnownDisplayUsesTradeAndObservationTimes(t *testing.T) {
	now := time.Date(2026, 11, 12, 15, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name       string
		quoted     time.Duration
		start, end time.Duration
		minute     bool
		want       bool
	}{
		{"newer-minute", -15 * time.Second, -10 * time.Second, 0, true, true},
		{"overlapping-minute", -5 * time.Second, -10 * time.Second, 0, true, false},
		{"expired-trade-at-past-minute-end", -10 * time.Minute, -11 * time.Minute, -10 * time.Minute, true, false},
		{"newer-daily-observation", -time.Second, 0, 0, false, true},
		{"equal-daily-observation", 0, 0, 0, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stamp := func(delta time.Duration) *string {
				value := now.Add(delta).Format(time.RFC3339Nano)
				return &value
			}
			observation := lastKnownPriceDTO{QuoteAxis: "regular", PriceDate: "2026-11-12",
				Source: "daily_observation", CacheObservedAt: stamp(0)}
			if tc.minute {
				observation.Source = "minute_close"
				observation.BasisStart, observation.BasisEnd = stamp(tc.start), stamp(tc.end)
			}
			trade := lastKnownPriceDTO{QuoteAxis: observation.QuoteAxis, PriceDate: observation.PriceDate, QuotedAt: stamp(tc.quoted)}
			if a, b := lastKnownDisplayAfter(observation, trade, "regular", now, 3*time.Minute, true),
				lastKnownDisplayAfter(trade, observation, "regular", now, 3*time.Minute, true); a != tc.want || b == tc.want {
				t.Fatalf("observation ranked after trade=%t, trade ranked after observation=%t; want %t/%t", a, b, tc.want, !tc.want)
			}
		})
	}
}
