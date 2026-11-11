package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/intraday"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestChartRecoveryFailedReadKeepsRowsAndReason(t *testing.T) {
	now := time.Date(2026, 11, 4, 16, 0, 0, 0, time.UTC)
	n17Clock(t, now)
	for _, count := range []int{0, 5} {
		t.Run(string(rune('0'+count)), func(t *testing.T) {
			core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var in chartSeriesRequest
				if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
					t.Error(err)
					return
				}
				out := chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: "LS", Health: "query_failed", Reason: "provider_query_failed", Bars: []chartCacheBar{}}
				for i := 0; i < count; i++ {
					out.Bars = append(out.Bars, p3cBar(now.Add(time.Duration(i-5)*time.Minute).Unix(), float64(i+1), "Closed"))
				}
				if in.DisplayAcquisition != nil {
					a := in.DisplayAcquisition
					out.Acquisition = &chartAcquisition{Contract: "minute_first_page_v1", State: "failed", ID: "fixture", Revision: 1, Generation: a.RequestGeneration, Deadline: a.AcquisitionControl.Deadline}
				}
				json.NewEncoder(w).Encode(out)
			}))
			defer core.Close()
			var logs bytes.Buffer
			old := log.Writer()
			log.SetOutput(&logs)
			defer log.SetOutput(old)
			app := fiber.New()
			app.Use(StandardizeHTTPErrors)
			app.Get("/api/markets/overseas/candles/:symbol", overseasChartCandles(&Deps{RustEngine: core.URL}))
			res, err := app.Test(httptest.NewRequest("GET", "/api/markets/overseas/candles/AAPL?exchange=NAS&period=1m&session=all&view=desk_all_sessions_v1&limit=1680", nil))
			if err != nil {
				t.Fatal(err)
			}
			wire, _ := io.ReadAll(res.Body)
			res.Body.Close()
			var body struct {
				Candles                                []minuteOutCandle `json:"candles"`
				Error, EmptyKind, ProviderErrorMessage string
			}
			var fields map[string]json.RawMessage
			json.Unmarshal(wire, &fields)
			if details := fields["details"]; len(details) > 0 {
				json.Unmarshal(details, &fields)
			}
			json.Unmarshal(fields["candles"], &body.Candles)
			json.Unmarshal(fields["error"], &body.Error)
			json.Unmarshal(fields["empty_kind"], &body.EmptyKind)
			json.Unmarshal(fields["provider_error_message"], &body.ProviderErrorMessage)
			want := 200
			if count == 0 {
				want = 502
			}
			if res.StatusCode != want || len(body.Candles) != count || body.EmptyKind != "query_failed" || !strings.Contains(body.Error, "provider_query_failed") || body.ProviderErrorMessage != "provider_query_failed" {
				t.Fatalf("status=%d body=%s", res.StatusCode, wire)
			}
			if count > 0 && (body.Candles[count-1].C != 70500 || body.Candles[count-1].V != 5) {
				t.Fatalf("received value changed: %s", wire)
			}
			day, _ := time.Parse("2006-01-02", "2026-11-04")
			for _, kind := range []string{"first_page", "continuation"} {
				in := planChartRequest(context.Background(), chartCacheKey{Market: "us", Axis: "NAS", Symbol: "AAPL", Timeframe: "1m", Session: "all"}, day, day, now)
				in.DisplayAcquisition = &minuteAcquisitionRequest{RequestGeneration: 1, AcquisitionControl: minuteWire{Deadline: now.Add(20 * time.Second).UnixMilli()}}
				if kind == "continuation" {
					in.DisplayAcquisition.Continuation = "opaque-secret-not-logged"
				}
				if _, failure := serveChartSeries(context.Background(), &Deps{RustEngine: core.URL}, in, now); failure != "" {
					t.Fatal(failure)
				}
				if !strings.Contains(logs.String(), "request="+kind) {
					t.Fatalf("phase absent: %s", logs.String())
				}
			}
			for _, field := range []string{"request=uncontrolled", "empty_kind=query_failed", "core_elapsed_ms=", "reason=\"provider_query_failed\""} {
				if !strings.Contains(logs.String(), field) {
					t.Fatalf("missing %s: %s", field, logs.String())
				}
			}
			if strings.Contains(logs.String(), "Bad Gateway") || strings.Contains(logs.String(), "opaque-secret") {
				t.Fatalf("unexplained failure/identifier: %s", logs.String())
			}
			t.Logf("rows=%d HTTP=%d error=%q LOG=%s", count, res.StatusCode, body.Error, logs.String())
		})
	}
}

func TestChartRecoveryExpiryRetainsHistoricalInputs(t *testing.T) {
	raw := []byte(`{"historical":"received"}`)
	desk := json.RawMessage(`{"state":"available","rows":[{"ts":60,"close":123}],"api_observation":{"request_generation":7},"forming":{"row_index":0}}`)
	payload := map[string]any{"candles": []int{1}, "desk_chart": desk, "current_bar_state": "present", "current_bar_ts": 60}
	intraday.Attach(payload, intraday.Transport{Wire: raw})
	expireChartAuthority(payload, nil)
	if !bytes.Equal(intraday.FromPayload(payload).Wire, raw) || payload["stale"] != true || payload["current_bar_ts"] != nil || payload["current_bar_state"] != "missing_retryable" {
		t.Fatalf("lost received wire or current authority survived: %+v", payload)
	}
	var before, after map[string]any
	json.Unmarshal(desk, &before)
	json.Unmarshal(payload["desk_chart"].(json.RawMessage), &after)
	if !reflect.DeepEqual(before["rows"], after["rows"]) || !reflect.DeepEqual(before["api_observation"], after["api_observation"]) || after["state"] != "stale" || after["forming"] != nil || before["forming"] == nil {
		t.Fatalf("history changed or source mutated: before=%s after=%s", desk, payload["desk_chart"])
	}
}
