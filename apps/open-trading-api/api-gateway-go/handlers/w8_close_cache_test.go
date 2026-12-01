package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	portfoliomodel "github.com/koreainvestment/open-trading-api/api-gateway-go/portfolio"
)

func TestW8BatchAndSingleShareOfficialCloseCache(t *testing.T) {
	var days, minutes atomic.Int32
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, kstZone)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Key  chartCacheKey
			AsOf string `json:"as_of"`
		}
		json.NewDecoder(r.Body).Decode(&in)
		var bars []chartCacheBar
		switch in.Key.Timeframe {
		case "D":
			days.Add(1)
			bars = []chartCacheBar{f1Bar(time.Date(2026, 10, 28, 0, 0, 0, 0, time.UTC), 90), f1Bar(time.Date(2026, 10, 29, 0, 0, 0, 0, time.UTC), 103)}
		case "30m":
			minutes.Add(1)
			bars = []chartCacheBar{f1Bar(time.Date(2026, 10, 29, 15, 30, 0, 0, kstZone), 100)}
		default:
			t.Errorf("unexpected timeframe %s", in.Key.Timeframe)
		}
		json.NewEncoder(w).Encode(chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: "KIS", Health: "healthy", Verified: true, Bars: bars})
	}))
	defer server.Close()
	calendar := n14ICalendar{}
	n14IAddCalendarDays(calendar, "kr", "krx", map[string]string{
		"20261029": calendarRuleOpen, "20261030": calendarRuleClosed,
		"20261031": calendarRuleClosed, "20261101": calendarRuleClosed,
	})
	deps := &Deps{RustEngine: server.URL, projectionCloses: &projectionCloseCache{}, OrderAuthority: &OrderAuthority{Now: func() time.Time { return now }, Calendar: calendar}}
	app := fiber.New()
	app.Get("/prices", marketRedisPrices(deps))
	app.Get("/price/:code", marketQuotePriceLSFirst(deps))
	codes := "005930,009150,035420,079550,086520,000660"
	for _, path := range []string{"/prices?codes=" + codes, "/prices?codes=" + codes, "/price/005930?unused=1"} {
		response, err := app.Test(httptest.NewRequest("GET", path+"&market=J&include_stale=true", nil), testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		var out map[string]any
		json.NewDecoder(response.Body).Decode(&out)
		response.Body.Close()
		rows, ok := out["quotes"].([]any)
		if !ok {
			rows = []any{out["data"]}
		}
		for _, item := range rows {
			row := item.(map[string]any)
			if response.StatusCode != 200 || row["price"] != float64(100) || row["price_date"] != "2026-10-29" || row["source"] != "daily_close" || row["display_only"] != true || row["quoted_at"] != "2026-10-29T06:30:00Z" || row["change"] != float64(10) {
				t.Fatal(response.StatusCode, out)
			}
		}
		want := int32(len(strings.Split(codes, ",")))
		if days.Load() != want || minutes.Load() != want {
			t.Fatal("repeated close lookup reached Core", days.Load(), minutes.Load())
		}
	}
}

func TestW8KRXCloseUsesReceivedRowsAcrossCacheExpiry(t *testing.T) {
	var calls atomic.Int32
	var fail atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var in struct {
			Key  chartCacheKey
			AsOf string `json:"as_of"`
		}
		json.NewDecoder(r.Body).Decode(&in)
		if fail.Load() {
			w.WriteHeader(502)
			return
		}
		at, _ := time.Parse(time.RFC3339, in.AsOf)
		// Friday's bar stays Forming until Monday's next-trading-day settlement.
		prior := f1Bar(time.Date(2026, 10, 28, 0, 0, 0, 0, time.UTC), 90)
		prior.Settlement = time.Date(2026, 10, 29, 20, 10, 0, 0, kstZone).Unix()
		thursday := f1Bar(time.Date(2026, 10, 29, 0, 0, 0, 0, time.UTC), 100)
		thursday.Settlement = time.Date(2026, 10, 30, 20, 10, 0, 0, kstZone).Unix()
		if at.Unix() < thursday.Settlement {
			thursday.State = "Forming"
		}
		friday := f1Bar(time.Date(2026, 10, 30, 0, 0, 0, 0, time.UTC), 110)
		friday.Settlement = time.Date(2026, 11, 2, 20, 10, 0, 0, kstZone).Unix()
		if at.Unix() < friday.Settlement {
			friday.State = "Forming"
		}
		json.NewEncoder(w).Encode(chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: "KIS", Health: "healthy", Verified: true, Bars: []chartCacheBar{prior, thursday, friday}})
	}))
	defer server.Close()
	deps := &Deps{RustEngine: server.URL, projectionCloses: &projectionCloseCache{}}
	holding := portfoliomodel.Holding{Market: "kr", Symbol: "005930"}
	lookup := func(at time.Time, axis, required, want string, count int32) {
		t.Helper()
		date, _, _, reason, _ := deps.projectionCloses.confirmed(context.Background(), deps, holding, axis, at.In(kstZone).Format("2006-01-02"), required, false, at)
		if date != want || (reason != "") != (want == "") || calls.Load() != count {
			t.Fatalf("date=%s reason=%s calls=%d want=%s/%d", date, reason, calls.Load(), want, count)
		}
	}
	friday := time.Date(2026, 10, 30, 20, 9, 59, 0, kstZone)
	lookup(friday, "J", "", "2026-10-30", 1)
	lookup(friday.Add(500*time.Millisecond), "J", "", "2026-10-30", 1)
	lookup(friday.Add(time.Second), "J", "", "2026-10-30", 2) // Cache expiry refreshes the same received Friday value.
	monday := time.Date(2026, 11, 2, 20, 9, 59, 0, kstZone)
	lookup(monday, "J", "", "2026-10-30", 3)
	lookup(monday.Add(500*time.Millisecond), "J", "", "2026-10-30", 3)
	lookup(monday, "J", "2026-10-30", "2026-10-30", 4) // A required date has its own cache key.
	lookup(monday.Add(time.Second), "J", "", "2026-10-30", 5)
	lookup(monday.Add(2*time.Second), "J", "", "2026-10-30", 5)
	lookup(time.Date(2026, 11, 3, 0, 0, 0, 0, kstZone), "J", "", "2026-10-30", 6)
	lookup(monday, "UN", "", "2026-10-30", 7)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, _, reason, _ := deps.projectionCloses.confirmed(ctx, deps, holding, "NX", "2026-11-02", "", false, monday)
	if reason == "" || calls.Load() != 7 {
		t.Fatal("cancelled request was cached or fetched")
	}
	fail.Store(true)
	lookup(monday, "NX", "", "", 8)
	fail.Store(false)
	lookup(monday, "NX", "", "2026-10-30", 9)
}
