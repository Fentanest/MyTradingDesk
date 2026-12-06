package handlers

import (
	"context"
	"encoding/json"
	"io"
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
					bar.Candle.Volume = 1 // OHLC bounds apply to positive-volume observations.
					bar.Candle.High = 90
				}
				out.DisplayBars = []chartCacheBar{bar}
				_ = json.NewEncoder(w).Encode(out)
			}))
			defer server.Close()
			out, note := fetchIndexChartCache(context.Background(), &Deps{RustEngine: server.URL}, "0001", "5m", "20261020", "20261020", now)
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

func TestLive3IndexPeriodRangeUsesCoreBuckets(t *testing.T) {
	now := time.Date(2026, 10, 26, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct{ period, from, to, label, adjacent string }{
		{"W", "20250406", "20250406", "20250404", "20250411"},
		{"M", "20250401", "20250429", "20250430", "20250530"},
		{"Y", "20250101", "20251229", "20251231", "20260102"},
	} {
		t.Run(tc.period, func(t *testing.T) {
			label, err := time.Parse("20060102", tc.label)
			if err != nil {
				t.Fatal(err)
			}
			bar := p3cBar(label.Unix(), 100, "Closed")
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var in struct {
					Key  chartCacheKey `json:"key"`
					AsOf string        `json:"as_of"`
				}
				if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
					t.Error(err)
				}
				_ = json.NewEncoder(w).Encode(indexDisplayCache{
					chartCacheResponse: chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: "LS", Health: "healthy", Verified: true, Bars: []chartCacheBar{bar}},
					DisplayBars:        []chartCacheBar{bar},
				})
			}))
			defer server.Close()
			d := &Deps{RustEngine: server.URL}
			got, failure := fetchIndexChartCache(context.Background(), d, "NAS@IXIC", tc.period, tc.from, tc.to, now)
			if failure != "" || len(got.Bars) != 1 || len(got.DisplayBars) != 1 {
				t.Fatalf("period rejected: %s %+v", failure, got)
			}
			if rows := indexCacheCandlesToKISOutput2(got.Bars, tc.period, tc.from, tc.to); len(rows) != 1 {
				t.Fatal("domestic index converter dropped the accepted period")
			}
			adjacent, err := time.Parse("20060102", tc.adjacent)
			if err != nil {
				t.Fatal(err)
			}
			bar.Candle.Ts = adjacent.Unix()
			if _, failure := fetchIndexChartCache(context.Background(), d, "NAS@IXIC", tc.period, tc.from, tc.to, now); failure == "" {
				t.Fatal("adjacent period admitted")
			}
			if rows := indexCacheCandlesToKISOutput2([]chartCacheBar{bar}, tc.period, tc.from, tc.to); len(rows) != 0 {
				t.Fatal("domestic index converter admitted adjacent period")
			}
		})
	}
}

// The caller's lifetime must reach the shared core history read, including the
// coordinate-owner wait. A blocked core request is canceled by the gateway
// client, not left to its own 30s transport timeout.
func TestFetchIndexChartCachePropagatesCallerCancellation(t *testing.T) {
	now := time.Date(2026, 10, 20, 23, 0, 0, 0, kstZone)
	for _, code := range []string{"0001", "NAS@IXIC"} {
		t.Run(code, func(t *testing.T) {
			seen := make(chan struct{})
			coreCanceled := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				// The real Axum route extracts its JSON body before it waits on
				// the coordinate owner, so consume the body before blocking.
				_, _ = io.ReadAll(r.Body)
				close(seen)
				select {
				case <-r.Context().Done():
					close(coreCanceled)
				case <-time.After(10 * time.Second):
				}
			}))
			defer server.Close()
			ctx, cancel := context.WithCancel(context.Background())
			result := make(chan string, 1)
			go func() {
				_, note := fetchIndexChartCache(ctx, &Deps{RustEngine: server.URL}, code, "D", "20261020", "20261020", now)
				result <- note
			}()
			select {
			case <-seen:
			case <-time.After(2 * time.Second):
				t.Fatal("index cache request never reached the core")
			}
			cancel()
			select {
			case note := <-result:
				if note == "" {
					t.Fatal("canceled index cache request reported success")
				}
			case <-time.After(2 * time.Second):
				t.Fatal("caller cancellation did not interrupt the 30s index cache request")
			}
			select {
			case <-coreCanceled:
			case <-time.After(2 * time.Second):
				t.Fatal("core history-cache request context stayed open after the gateway canceled")
			}
		})
	}
}
