package handlers

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
)

func TestChartSeriesBothMarketsPreserveRequestAndResultState(t *testing.T) {
	now := time.Date(2026, 11, 4, 16, 0, 0, 0, time.UTC)
	for _, market := range []string{"kr", "us"} {
		t.Run(market, func(t *testing.T) {
			key := chartCacheKey{Market: market, Axis: "NX", Symbol: "005930", Timeframe: "1m", Session: "NX"}
			ts := time.Date(2026, 11, 4, 2, 0, 0, 0, time.UTC).Unix()
			if market == "us" {
				key.Axis, key.Symbol, key.Session, ts = "AMS", "AAPL", "regular", now.Add(-time.Minute).Unix()
			}
			day, _ := time.Parse("2006-01-02", "2026-11-04")
			want := planChartRequest(context.Background(), key, day, day, now)
			var result chartCacheResponse
			core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var in chartSeriesRequest
				if err := json.NewDecoder(r.Body).Decode(&in); err != nil || !reflect.DeepEqual(in, want) {
					t.Errorf("request changed: %+v %v", in, err)
				}
				json.NewEncoder(w).Encode(result)
			}))
			defer core.Close()
			for _, state := range []string{"empty", "bars", "pending", "failed", "wrong-axis"} {
				result = chartCacheResponse{Key: key, AsOf: want.AsOf, Source: chartSeriesPolicies[market].provider, Verified: true, Health: "healthy", Bars: []chartCacheBar{}}
				if state == "bars" || state == "pending" {
					result.Bars = []chartCacheBar{p3cBar(ts, 1, "Closed")}
				}
				if state == "pending" {
					result.Verified, result.Health, result.Reason = false, "unverified", "history_backfill_in_progress"
				}
				if state == "failed" {
					result.Verified, result.Health = false, "query_failed"
				}
				if state == "wrong-axis" {
					result.Key.Axis = "other"
				}
				out, failure := serveChartSeries(context.Background(), &Deps{RustEngine: core.URL}, want, now)
				if state == "wrong-axis" {
					if failure == "" {
						t.Fatal("foreign selection accepted")
					}
					continue
				}
				if failure != "" {
					t.Fatalf("%s: %s", state, failure)
				}
				if (out.BackfillBars != nil) != (state == "pending") {
					t.Fatalf("pending folded into empty/error: %+v", out)
				}
				if state == "pending" && (*out.BackfillBars != 1 || len(out.Bars) != 0) {
					t.Fatal("pending rows became authoritative")
				}
				if state == "bars" && len(out.Bars) != 1 {
					t.Fatal("valid bars lost")
				}
				if state == "empty" && (!out.Verified || out.Health != "healthy" || len(out.Bars) != 0) {
					t.Fatal("zero-row success changed")
				}
				if state == "failed" && out.Health != "query_failed" {
					t.Fatal("error became empty success")
				}
			}
		})
	}
}

func TestChartRequestCancellationReachesBothTransports(t *testing.T) {
	for _, market := range []string{"kr", "us"} {
		t.Run(market, func(t *testing.T) {
			entered, stopped := make(chan struct{}), make(chan struct{})
			core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				io.Copy(io.Discard, r.Body)
				close(entered)
				<-r.Context().Done()
				close(stopped)
			}))
			defer core.Close()
			defer core.CloseClientConnections()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan string, 1)
			go func() {
				d := &Deps{RustEngine: core.URL}
				if market == "us" {
					_, err := fetchOverseasChartContext(ctx, d, "AAPL", "AMS", "60m", "all", 2, 2000, "20261104")
					done <- err
					return
				}
				_, err := serveChartSeries(ctx, d, planChartRequest(ctx, chartCacheKey{Market: "kr"}, time.Now(), time.Now(), time.Now()), time.Now())
				done <- err
			}()
			<-entered
			cancel()
			if failure := <-done; failure == "" {
				t.Fatal("cancel became success")
			}
			select {
			case <-stopped:
			case <-time.After(time.Second):
				t.Fatal("core request still running")
			}
		})
	}
}

func TestChartExpiryBothMarketsRetainHistory(t *testing.T) {
	for _, expire := range []func(map[string]any){krExpiredCurrent, applyChartExpiry} {
		history := []int{1, 2}
		out := map[string]any{"candles": history, "current_bar_state": "present", "current_bar_ts": int64(2), "provider_finality": "forming", "stale_reason": "prior"}
		expire(out)
		if out["current_bar_state"] != "missing_retryable" || out["current_bar_ts"] != nil || out["provider_finality"] != "unknown" || out["stale"] != true || !reflect.DeepEqual(out["candles"], history) {
			t.Fatalf("expiry: %+v", out)
		}
		if out["stale_reason"] != "prior · cache_authority_expired" {
			t.Fatal("expiry reason replaced prior evidence")
		}
	}
}

func TestMinuteExplicitRangeTakesPriorityOverDays(t *testing.T) {
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p3cCacheWire(t, w, r, []chartCacheBar{
			p3cBar(p3cPinnedNow.AddDate(0, 0, -1).Add(-time.Minute).Unix(), 1, "Closed"),
			p3cBar(p3cPinnedNow.Add(-time.Minute).Unix(), 1, "Closed"),
		}, "healthy")
	}))
	defer core.Close()
	app := fiber.New()
	app.Get("/minute/:code", marketMinuteCandles(p3cPinnedDeps(core.URL)))
	resp, err := app.Test(httptest.NewRequest("GET", "/minute/005930?market=NX&period=1m&from=20261020&to=20261021&days=1", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct {
		Candles []minuteOutCandle `json:"candles"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || resp.StatusCode != 200 || len(out.Candles) != 2 {
		t.Fatalf("explicit range trimmed: status=%d rows=%d err=%v", resp.StatusCode, len(out.Candles), err)
	}
}
