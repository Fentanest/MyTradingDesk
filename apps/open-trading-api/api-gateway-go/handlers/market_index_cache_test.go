package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestSWP14IndexDisplayDecoderValidatesIdentitySourceRangeAndOHLCV(t *testing.T) {
	now := time.Date(2026, 10, 20, 23, 0, 0, 0, kstZone)
	for _, defect := range []string{"none", "identity", "source", "range", "ohlcv"} {
		t.Run(defect, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.Method != http.MethodPost || r.URL.Path != "/api/history-cache" {
					t.Errorf("unexpected transport %s %s", r.Method, r.URL.Path)
				}
				var request struct {
					Key  chartCacheKey `json:"key"`
					AsOf string        `json:"as_of"`
				}
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Fatal(err)
				}
				out := indexDisplayCache{chartCacheResponse: chartCacheResponse{
					Key: request.Key, Source: "KIS", AsOf: request.AsOf,
					Health: "unverified", Verified: false, Bars: []chartCacheBar{},
				}}
				bar := chartCacheBar{State: "Closed", Settlement: now.Add(-time.Hour).Unix()}
				bar.Candle.Ts = indexMinuteTestTS(2026, 10, 20, 15, 30)
				bar.Candle.Open, bar.Candle.High, bar.Candle.Low, bar.Candle.Close = 100, 102, 99, 101
				switch defect {
				case "identity":
					out.Key.Symbol = "1001"
				case "source":
					out.Source = "LS"
				case "range":
					bar.Candle.Ts -= 86400
				case "ohlcv":
					bar.Candle.High = 90
				}
				out.DisplayBars = []chartCacheBar{bar}
				_ = json.NewEncoder(w).Encode(out)
			}))
			defer server.Close()
			out, note := fetchIndexChartCache(&Deps{RustEngine: server.URL}, "0001", "5m", "20261020", "20261020", now)
			if defect == "none" {
				if note != "" || len(out.DisplayBars) != 1 || out.Verified || len(out.Bars) != 0 {
					t.Fatalf("display-only contract lost: %+v %s", out, note)
				}
			} else if note == "" || len(out.DisplayBars) != 0 {
				t.Fatalf("%s accepted: %+v %s", defect, out, note)
			}
			if calls != 1 {
				t.Fatalf("calls=%d; no automatic direct KIS fallback allowed", calls)
			}
		})
	}
}
