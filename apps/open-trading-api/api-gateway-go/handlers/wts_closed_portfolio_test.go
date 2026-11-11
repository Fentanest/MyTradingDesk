package handlers

import (
	"context"
	"encoding/json"
	p "github.com/koreainvestment/open-trading-api/api-gateway-go/portfolio"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestClosedPortfolioDailyHistoryAcceptsEveryUSDisplayAxis(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var in struct {
			Key  chartCacheKey
			AsOf string `json:"as_of"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Fatal(err)
		}
		if in.Key.Axis != "NAS" || in.Key.Session != "regular" || in.Key.Timeframe != "D" {
			t.Errorf("wrong daily source axis: %+v", in.Key)
		}
		day, _ := time.Parse("2006-01-02", "2026-11-11")
		bar := chartCacheBar{State: "Closed", Settlement: day.Unix()}
		bar.Candle.Ts = day.Unix()
		bar.Candle.Close = 350
		json.NewEncoder(w).Encode(chartCacheResponse{Key: in.Key, Source: "LS", AsOf: in.AsOf, Health: "healthy", Verified: true, Bars: []chartCacheBar{bar}})
	}))
	defer server.Close()
	at := time.Date(2026, 11, 14, 0, 0, 0, 0, time.UTC)
	calendar := n6Calendar{state: map[string]string{"regular": "KnownClosed"}}
	deps := &Deps{RustEngine: server.URL, OrderAuthority: &OrderAuthority{Calendar: calendar}}
	holding := p.Holding{Market: "us", Symbol: "AAPL", Exchange: "NAS", CurrentPrice: 0}
	for _, axis := range []string{"closed", "regular", "daytime", "premarket", "after"} {
		history, ok := projectionDailyHistory(context.Background(), deps, holding, axis, "2026-11-01", "2026-11-14", at)
		if !ok || len(history.Bars) != 1 {
			t.Fatalf("%s: %+v %v", axis, history, ok)
		}
		dto, ok, reason := cachedLastKnownDailyCloseDTO(context.Background(), deps, nil, "us", axis, "AAPL", "NAS", "", at)
		if !ok || reason != "" || dto.Price == nil || *dto.Price != 350 || dto.PriceDate != "2026-11-11" {
			t.Fatalf("%s: %+v %s", axis, dto, reason)
		}
		got, _, reason := projectionDisplayPrice(context.Background(), deps, p.Account{}, holding, axis, projectionAxisStateRequest{Market: "us", Axis: axis}, at)
		if reason != "" || got.Price != "350" || got.PriceDate != "2026-11-11" {
			t.Fatalf("%s: %+v %s", axis, got, reason)
		}
	}
	if calls == 0 {
		t.Fatal("no history read")
	}
	holding.Exchange = "UNKNOWN"
	if _, ok := projectionDailyHistory(context.Background(), deps, holding, "closed", "2026-11-01", "2026-11-14", at); ok {
		t.Fatal("unknown listing exchange must not be guessed")
	}
}
