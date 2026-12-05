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
				key.Axis, key.Symbol, key.Session, ts = "AMS", "AAPL", "all", now.Add(-24*time.Hour-5*time.Minute).Unix()
			}
			day, _ := time.Parse("2006-01-02", "2026-11-04")
			want := planChartRequest(context.Background(), key, day, day, now)
			if market == "us" {
				to := "20261103"
				want.Desk = &deskHistoryRequest{To: &to, Limit: 3000}
			}
			var result chartCacheResponse
			core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var in chartSeriesRequest
				if err := json.NewDecoder(r.Body).Decode(&in); err != nil || !reflect.DeepEqual(in, want) {
					t.Errorf("request changed: %+v %v", in, err)
				}
				json.NewEncoder(w).Encode(result)
			}))
			defer core.Close()
			for _, state := range []string{"partial", "failed", "unverified", "wrong-axis"} {
				result = chartCacheResponse{Key: key, AsOf: want.AsOf, Source: chartSeriesPolicies[market].provider,
					Verified: false, Health: "unverified", Bars: []chartCacheBar{}}
				for i := 0; i < 5; i++ {
					bar := p3cBar(ts+int64(i)*60, float64(i+1), "Closed")
					bar.Candle.Close = float64((i + 1) * 10)
					bar.Candle.Open, bar.Candle.High, bar.Candle.Low = bar.Candle.Close, bar.Candle.Close, bar.Candle.Close
					if i == 0 {
						bar.Candle.Volume, bar.Candle.High, bar.Candle.Low = 0, 9, 11
					}
					result.Bars = append(result.Bars, bar)
				}
				if state == "partial" {
					token := "next"
					want.DisplayAcquisition = &minuteAcquisitionRequest{RequestGeneration: 42, AcquisitionControl: minuteWire{Deadline: now.UnixMilli()}}
					result.Acquisition = &chartAcquisition{Contract: "minute_first_page_v1", State: "partial", ID: "fixture", Revision: 1, Continuation: &token, Generation: 42, Deadline: now.UnixMilli()}
				} else {
					want.DisplayAcquisition = nil
				}
				if state == "failed" {
					result.Health, result.Reason = "query_failed", "history_consumer_expired"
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
				if failure != "" || !reflect.DeepEqual(out.Bars, result.Bars) || out.Verified || out.Health != result.Health || out.Reason != result.Reason {
					t.Fatalf("%s rows/metadata changed: %+v %s", state, out, failure)
				}
				if state == "failed" && chartCacheDisplayNote(out) != "조회 시간이 지나 일부 자료만 받았습니다" {
					t.Fatal("expiry reason not translated")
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

func TestMinuteAcquisitionResponseKeepsPartialAndFailedRows(t *testing.T) {
	for _, state := range []string{"partial", "failed", "expired"} {
		app := fiber.New()
		app.Get("/", func(c *fiber.Ctx) error {
			out := chartCacheResponse{Key: chartCacheKey{Market: "us"}, Source: "LS", Health: "query_failed",
				Acquisition: &chartAcquisition{State: state}, Bars: []chartCacheBar{}}
			for i := 0; i < 5; i++ {
				out.Bars = append(out.Bars, p3cBar(int64(60+i*60), float64(i+1), "Closed"))
			}
			return minuteAcquisitionResponse(c, out, "")
		})
		res, err := app.Test(httptest.NewRequest("GET", "/", nil))
		if err != nil {
			t.Fatal(err)
		}
		var body struct {
			Candles     []minuteOutCandle `json:"candles"`
			Verified    bool              `json:"cache_verified"`
			Acquisition chartAcquisition  `json:"chart_acquisition"`
			Error       string            `json:"error"`
		}
		err = json.NewDecoder(res.Body).Decode(&body)
		res.Body.Close()
		wantStatus := 200
		if state == "expired" {
			wantStatus = 410
		}
		if state == "failed" && body.Error == "" {
			t.Fatal("failure marker absent")
		}
		if err != nil || res.StatusCode != wantStatus || len(body.Candles) != 5 || body.Candles[4].V != 5 || body.Candles[0].Source != "LS" || body.Verified || body.Acquisition.State != state {
			t.Fatalf("%s response lost rows/failure: %+v %v", state, body, err)
		}
	}
}

func TestChartObservedDateUsesActualRowsThenLocalOpening(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		zone    *time.Location
		opening int
	}{{kstZone, 9 * 60}, {ny, 9*60 + 30}} {
		now := time.Date(2026, 9, 21, 8, 0, 0, 0, tc.zone)
		if got := chartObservedDate(now, tc.zone, tc.opening).Format("20060102"); got != "20260918" {
			t.Fatal(got)
		}
		row := time.Date(2026, 9, 17, 15, 0, 0, 0, tc.zone).Unix()
		if got := chartObservedDate(now, tc.zone, tc.opening, row, row-86400).Format("20060102"); got != "20260917" {
			t.Fatal(got)
		}
	}
}
