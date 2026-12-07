package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// 행 25(정정): docs/project-contracts.md 는 「거래량 0의 OHLC 범위 검사만 면제하고 양수·유한 가격/유한·음수 아닌 거래량 검사는
// 유지한다」고 정한다. 그래서 거래량 0 봉은 고가<시가 같은 범위 모순이어도 받은 값 그대로 보존되고(결함 아님),
// 가격이 양수가 아니거나 거래량이 음수인 봉, 거래량이 있는데 범위가 모순인 봉은 거부된다.
func TestIndexBarValidationFollowsContractZeroVolumeRangeExemption(t *testing.T) {
	now := time.Date(2026, 10, 20, 23, 0, 0, 0, kstZone)
	for _, tc := range []struct {
		name                      string
		open, high, low, cls, vol float64
		accepted                  bool
	}{
		{"zero volume with broken range is kept as received", 100, 90, 99, 101, 0, true},
		{"zero volume flat bar is kept", 100, 100, 100, 100, 0, true},
		{"positive volume with broken range is rejected", 100, 90, 99, 101, 5, false},
		{"zero volume with non-positive price is rejected", 0, 90, 99, 101, 0, false},
		{"negative volume is rejected", 100, 101, 99, 100, -1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var request struct {
					Key  chartCacheKey `json:"key"`
					AsOf string        `json:"as_of"`
				}
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Error(err)
				}
				out := indexDisplayCache{chartCacheResponse: chartCacheResponse{Key: request.Key, Source: "KIS", AsOf: request.AsOf, Health: "unverified", Bars: []chartCacheBar{}}}
				bar := chartCacheBar{State: "Closed", Settlement: now.Add(-time.Hour).Unix()}
				bar.Candle.Ts = indexMinuteTestTS(2026, 10, 20, 15, 30)
				bar.Candle.Open, bar.Candle.High, bar.Candle.Low, bar.Candle.Close, bar.Candle.Volume = tc.open, tc.high, tc.low, tc.cls, tc.vol
				out.DisplayBars = []chartCacheBar{bar}
				_ = json.NewEncoder(w).Encode(out)
			}))
			defer server.Close()
			out, note := fetchIndexChartCache(context.Background(), &Deps{RustEngine: server.URL}, "0001", "5m", "20261020", "20261020", now)
			if tc.accepted && (note != "" || len(out.DisplayBars) != 1 || out.DisplayBars[0].Candle.High != tc.high) {
				t.Fatalf("contract-allowed bar was dropped or altered: %+v note=%q", out.DisplayBars, note)
			}
			if !tc.accepted && (note == "" || len(out.DisplayBars) != 0) {
				t.Fatalf("invalid bar accepted: %+v note=%q", out.DisplayBars, note)
			}
		})
	}
}
