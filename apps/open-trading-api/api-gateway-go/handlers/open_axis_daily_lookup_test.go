package handlers

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
)

// Open axis + fresh requested-axis trade: the price lookup must not send the
// per-symbol daily query (the broker-capable /api/history-cache call) at all.
func TestOpenAxisFreshTradeDoesNotQueryDailyHistory(t *testing.T) {
	for _, tc := range []struct {
		market, axis, code, at string
	}{
		{"us", "regular", "AAPL", "2026-11-12T15:30:00Z"},
		{"kr", "krx", "000660", "2026-11-12T01:30:00Z"},
	} {
		t.Run(tc.market, func(t *testing.T) {
			data := preopenData()
			var brokerCapable atomic.Int32
			core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				if !strings.Contains(string(body), "retained_snapshot") {
					brokerCapable.Add(1)
				}
				r.Body = io.NopCloser(strings.NewReader(string(body)))
				data.serve(w, r)
			}))
			defer core.Close()
			now, _ := time.Parse(time.RFC3339, tc.at)
			d := preopenDeps(t, tc.market, core.URL)
			d.OrderAuthority.Now = func() time.Time { return now }
			d.OrderAuthority.Calendar = n6Calendar{state: map[string]string{"krx": "KnownOpen", "regular": "KnownOpen"}}
			live := func(code string) marketdata.Quote {
				q := marketdata.Quote{Code: code, Present: true, Price: 356.5, Open: 350, High: 357, Low: 349, AccVolume: 1000, RecvTs: now.Add(-2 * time.Second).UnixMilli()}
				if tc.market == "us" {
					q.Market, q.SessionCode, q.TZ, q.Date, q.TradeTime = "us", "regular", "America/New_York", "20261112", "103000"
				} else {
					q.Market, q.FeedMode, q.TZ, q.Date, q.TradeTime, q.Price = "kr", "krx", "Asia/Seoul", "20261112", "103000", 1291000
				}
				return q
			}
			for i := 0; i < 7; i++ {
				q := selectLastKnownPriceFromRecords(context.Background(), d, tc.market, tc.axis, tc.code, live(tc.code), now, nil, nil, true)
				if q.Kind != "live_tick" || q.Source != "ls-redis" || q.QueryFailed || q.DailyCloseReason != "" || q.Price == nil {
					t.Fatalf("poll %d: %+v", i, q)
				}
			}
			if n := brokerCapable.Load(); n != 0 {
				t.Fatalf("daily history queried %d times for fresh open-axis trades", n)
			}
			// Without a fresh trade on the requested axis the daily query is still needed.
			selectLastKnownPriceFromRecords(context.Background(), d, tc.market, tc.axis, tc.code, marketdata.Quote{}, now, nil, nil, true)
			if brokerCapable.Load() == 0 {
				t.Fatal("daily query must remain when no fresh trade is selected")
			}
		})
	}
}
