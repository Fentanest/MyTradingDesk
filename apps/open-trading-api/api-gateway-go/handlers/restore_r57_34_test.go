package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/ussession"
)

// R57-34: 해외 비정규 세션 카드가 정규 종가를 받더라도 그 세션의 실제 체결로 오인되면 안 된다.
// 정규 종가는 실제 축(regular)·출처(daily_close)·display_only 로 표시되고 요청 세션 축으로 둔갑하지 않는다.
func TestRestoreR57Row34NonRegularSessionNeverLabelsRegularCloseAsOwnTrade(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Key  chartCacheKey `json:"key"`
			AsOf string        `json:"as_of"`
		}
		_ = json.NewDecoder(r.Body).Decode(&input)
		day, _ := time.Parse("2006-01-02", "2026-09-18")
		bar := chartCacheBar{State: "Closed", Settlement: day.Unix()}
		bar.Candle.Ts, bar.Candle.Close, bar.Candle.Volume = day.Unix(), 251, 1
		_ = json.NewEncoder(w).Encode(chartCacheResponse{Key: input.Key, Source: "LS", AsOf: input.AsOf, Health: "healthy", Verified: true, Bars: []chartCacheBar{bar}})
	}))
	defer server.Close()
	now := time.Date(2026, 9, 18, 17, 0, 0, 0, ussession.Location())
	for _, session := range []string{"daytime", "premarket", "after"} {
		deps := &Deps{
			RustEngine: server.URL,
			DataRoot:   writeUSMaster(t, []map[string]any{{"symbol": "AAPL", "exchange": "NAS"}}),
			OrderAuthority: &OrderAuthority{
				Calendar: n6Calendar{state: map[string]string{"regular": "KnownOpen"}},
				Now:      func() time.Time { return now },
			},
		}
		quote := n14BQuote(t, n14BRequest(t, deps, "/api/markets/realtime/prices?codes=AAPL&market=us&session="+session+"&include_stale=true"))
		if quote["source"] != "daily_close" || quote["quote_axis"] != "regular" || quote["price"] != float64(251) || quote["display_only"] != true {
			t.Fatalf("regular close in %s request must keep actual axis and display-only: %#v", session, quote)
		}
	}
}
