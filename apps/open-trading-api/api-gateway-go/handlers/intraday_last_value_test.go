package handlers

import (
	"context"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func intradayData(fresh bool) preopenSources {
	data := preopenData()
	data.observed = map[string]string{}
	for _, axis := range []string{"J", "NX", "UN"} {
		price := 1271000.0
		if axis == "NX" {
			price = 1274000
		}
		if axis == "UN" {
			price = 1284000
		}
		current := price
		if fresh {
			current = 1284000
			if axis == "NX" {
				current = 1286000
			}
		}
		for _, adjusted := range []bool{false, true} {
			key := preopenKey(chartCacheKey{Market: "kr", Axis: axis, Session: axis, Timeframe: "D", Adjusted: adjusted})
			rows := data.rows[key]
			rows[len(rows)-1] = preopenBar("2026-11-12T00:00:00Z", current, 1187263)
			data.rows[key] = rows
			data.observed[key] = "2026-11-12T00:15:10Z"
			if fresh {
				data.observed[key] = "2026-11-12T01:50:25Z"
			}
		}
		key := preopenKey(chartCacheKey{Market: "kr", Axis: axis, Session: axis, Timeframe: "3m"})
		data.rows[key] = []chartCacheBar{preopenBar("2026-11-12T00:15:00Z", price, 1250)}
		// This axis source stopped acquiring after 09:15.
		data.observed[key] = "2026-11-12T00:15:10Z"
	}
	return data
}
func intradayDeps(t *testing.T, core string, at time.Time) *Deps {
	d := preopenDeps(t, "kr", core)
	d.OrderAuthority.Now = func() time.Time { return at }
	d.OrderAuthority.Calendar = n6Calendar{state: map[string]string{"krx": "KnownOpen", "nxt": "KnownOpen"}}
	q := n14BRecord("kr", "000660", "unified", "2026-11-12", "2026-11-12T01:51:02Z", 1285000)
	q.Payload["change"], q.Payload["change_pct"] = "8000", "0.626468285"
	d.LastKnownQuotes = n14BWriteRecords(t, q)
	return d
}
func TestIntradayCachedAxisUsesCadenceThenTransparentLiveFallback(t *testing.T) {
	now, _ := time.Parse(time.RFC3339, "2026-11-12T01:51:22Z")
	for _, fresh := range []bool{false, true} {
		data := intradayData(fresh)
		core := httptest.NewServer(http.HandlerFunc(data.serve))
		d := intradayDeps(t, core.URL, now)
		ctx := context.WithValue(context.Background(), lastKnownPollKey{}, time.Minute)
		for _, axis := range []string{"krx", "nxt", "unified"} {
			records, err := lastKnownRequestRecords(d, "kr", []string{"000660"}, lastKnownPriceAxes("kr"), "trade")
			got := selectLastKnownPriceFromRecords(ctx, d, "kr", axis, "000660", marketdata.Quote{}, now, records["000660"], err, false)
			want, sourceAxis := 1285000.0, "unified"
			if fresh && axis != "unified" {
				want = 1284000
				sourceAxis = axis
				if axis == "nxt" {
					want = 1286000
				}
			}
			if got.Price == nil || *got.Price != want || got.QuoteAxis != sourceAxis || got.PriceDate != "2026-11-12" || got.PreviousClose == nil || *got.PreviousClose != 1277000 || got.ChangePct == nil || *got.ChangePct == 0 || !got.DisplayOnly {
				t.Fatalf("fresh=%v axis=%s: %+v", fresh, axis, got)
			}
			if fresh && axis != "unified" && (got.Source != "daily_observation" || got.CacheObservedAt == nil || *got.CacheObservedAt != "2026-11-12T01:50:25Z" || got.QuotedAt != nil) {
				t.Fatal("poll observation was relabelled as a trade", got)
			}
			if (!fresh || axis == "unified") && (got.QuotedAt == nil || *got.QuotedAt != "2026-11-12T01:51:02Z" || got.BasisStart != nil) {
				t.Fatal("mixed record basis", got)
			}
		}
		core.Close()
	}
}
func TestIntradayPollingBoundaryIsSourceCadencePlusExistingGrace(t *testing.T) {
	now, _ := time.Parse(time.RFC3339, "2026-11-12T01:51:22Z")
	p := 1284000.0
	for _, market := range []string{"kr", "us"} {
		axis, other := "krx", "unified"
		if market == "us" {
			axis, other = "regular", "daytime"
		}
		nativeAt := now.Add(-time.Second).Format(time.RFC3339)
		live := lastKnownPriceDTO{Market: market, QuoteAxis: other, Price: &p, PriceDate: "2026-11-12", QuotedAt: &nativeAt}
		recent := now.Add(-57 * time.Second).Format(time.RFC3339)
		polled := lastKnownPriceDTO{Market: market, QuoteAxis: axis, Price: &p, PriceDate: "2026-11-12", Source: "daily_observation", CacheObservedAt: &recent, PollIntervalMs: 30000}
		if lastKnownDisplayAfter(polled, live, axis, now, time.Minute, true) {
			t.Fatal("30s source borrowed the 60s chart cadence")
		}
		polled.PollIntervalMs = 60000
		if !lastKnownDisplayAfter(polled, live, axis, now, time.Minute, true) {
			t.Fatal("healthy chart source older than20s was discarded")
		}
		for _, age := range []time.Duration{79 * time.Second, 80 * time.Second, 81 * time.Second} {
			stamp := now.Add(-age).Format(time.RFC3339)
			q := lastKnownPriceDTO{Market: market, QuoteAxis: axis, Price: &p, PriceDate: "2026-11-12", Source: "daily_observation", CacheObservedAt: &stamp}
			want := age <= time.Minute+domesticFeedStatusFreshness
			if lastKnownDisplayAfter(q, live, axis, now, time.Minute, true) != want {
				t.Fatal(market, age, want)
			}
		}
	}
}
