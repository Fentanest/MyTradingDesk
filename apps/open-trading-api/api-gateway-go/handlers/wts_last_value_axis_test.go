package handlers

import (
	"context"
	"encoding/json"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestLastValuePrefersRequestedAxisAndLatestReceivedDaily(t *testing.T) {
	now := time.Date(2026, 11, 12, 0, 55, 0, 0, kstZone)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Key  chartCacheKey
			AsOf string `json:"as_of"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Fatal(err)
		}
		day, _ := time.Parse("2006-01-02", "2026-11-11")
		price := map[string]float64{"J": 1291000, "NX": 1288000, "UN": 1290000, "NAS": 350}[in.Key.Axis]
		previous := chartCacheBar{State: "Closed", Settlement: day.Add(-24 * time.Hour).Unix()}
		previous.Candle.Ts = day.Add(-24 * time.Hour).Unix()
		previous.Candle.Close = 1212000
		latest := chartCacheBar{State: "Forming", CurrentBar: true, Settlement: now.Add(time.Hour).Unix()}
		latest.Candle.Ts = day.Unix()
		latest.Candle.Close = price
		json.NewEncoder(w).Encode(chartCacheResponse{Key: in.Key, Source: "KIS", AsOf: in.AsOf, Health: "healthy", Verified: true, Bars: []chartCacheBar{previous, latest}})
	}))
	defer server.Close()
	un := n14BRecord("kr", "000660", "unified", "2026-11-11", "2026-11-11T10:59:59Z", 1290000)
	nx := n14BRecord("kr", "000660", "nxt", "2026-11-11", "2026-11-11T10:50:00Z", 1287000)
	d := &Deps{RustEngine: server.URL, LastKnownQuotes: n14BWriteRecords(t, un, nx)}
	got := selectLastKnownPrice(context.Background(), d, "kr", "krx", "000660", marketdata.Quote{}, now)
	if got.Price == nil || *got.Price != 1291000 || got.PriceDate != "2026-11-11" || got.QuoteAxis != "krx" || got.Source != "daily_observation" || !got.DisplayOnly {
		t.Fatalf("KRX selected another axis/older close: %+v", got)
	}
	for _, market := range []string{"kr", "us"} {
		axes := map[string][]string{"kr": {"krx", "nxt", "unified"}, "us": {"daytime", "premarket", "regular", "after"}}[market]
		records := []marketdata.LastKnownRecord{}
		for i, axis := range axes {
			rec := n14BRecord(market, "ONE", axis, "2026-11-10", time.Date(2026, 11, 10, 1+i, 0, 0, 0, time.UTC).Format(time.RFC3339), float64(100+i))
			records = append(records, rec)
		}
		deps := &Deps{LastKnownQuotes: n14BWriteRecords(t, records...)}
		for i, axis := range axes {
			q := selectLastKnownPrice(context.Background(), deps, market, axis, "ONE", marketdata.Quote{}, now)
			if q.Price == nil || *q.Price != float64(100+i) || q.QuoteAxis != axis {
				t.Fatalf("%s/%s mismatched: %+v", market, axis, q)
			}
		}
	}
}
