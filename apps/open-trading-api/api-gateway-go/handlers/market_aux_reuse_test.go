package handlers

import (
	"encoding/json"
	"github.com/gofiber/fiber/v2"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"
	"time"
)

func TestAuxReuseMainMinuteCarriesExistingTodayCoordinatesWithoutAnotherRead(t *testing.T) {
	contract, err := filepath.Abs("../contracts")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CANDLE_SLOT_CONTRACT_DIR", contract)
	now := time.Date(2026, 11, 6, 12, 0, 0, 0, kstZone)
	var calls atomic.Int32
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var in chartSeriesRequest
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Error(err)
			return
		}
		out := chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: "KIS", Health: "healthy", Verified: true,
			Bars:          []chartCacheBar{p3cBar(now.Add(-time.Minute).Unix(), 5, "Closed")},
			MinuteDisplay: json.RawMessage(`{"minutes":[],"sessions":[],"api_authority_before":1793934000}`)}
		json.NewEncoder(w).Encode(out)
	}))
	defer core.Close()
	d := &Deps{RustEngine: core.URL, DataRoot: t.TempDir(), OrderAuthority: &OrderAuthority{Now: func() time.Time { return now }}}
	app := fiber.New()
	app.Get("/minute/:code", marketMinuteCandles(d))
	res, err := app.Test(httptest.NewRequest("GET", "/minute/005930?market=J&period=1m", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var body struct {
		Candles []minuteOutCandle `json:"candles"`
		Context map[string]any    `json:"today_context"`
		Source  json.RawMessage   `json:"minute_display"`
	}
	if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != 200 || len(body.Candles) != 1 || calls.Load() != 1 || len(body.Source) == 0 {
		t.Fatalf("lost main/read count: %+v calls=%d", body, calls.Load())
	}
	expected := cacheTodayDisplay(d, "J", now, chartCacheResponse{Bars: []chartCacheBar{p3cBar(now.Add(-time.Minute).Unix(), 5, "Closed")}, Health: "healthy", Verified: true}, "")
	for _, key := range []string{"window", "execution_windows", "coverage_status", "window_status"} {
		a, _ := json.Marshal(body.Context[key])
		b, _ := json.Marshal(expected[key])
		if string(a) != string(b) {
			t.Fatalf("%s changed: %s != %s", key, a, b)
		}
	}
	if body.Context["trading_date"] != "2026-11-06" || body.Context["as_of"] != now.UTC().Format(time.RFC3339) {
		t.Fatal(body.Context)
	}
}

func TestAuxReuseContextKeepsAcquisitionDayAcrossMidnight(t *testing.T) {
	contract, _ := filepath.Abs("../contracts")
	t.Setenv("CANDLE_SLOT_CONTRACT_DIR", contract)
	before := time.Date(2026, 11, 6, 23, 59, 58, 0, kstZone)
	r := chartCacheResponse{Key: chartCacheKey{Market: "kr", Axis: "J", Session: "J"}, AsOf: before.UTC().Format(time.RFC3339), Health: "healthy", Verified: true,
		Bars: []chartCacheBar{p3cBar(before.Add(-time.Hour).Unix(), 7, "Closed")}}
	bars := append([]chartCacheBar(nil), r.Bars...)
	got := chartSourceTodayContext(&Deps{DataRoot: t.TempDir()}, r, before.Add(8*time.Second), "")
	if got["trading_date"] != "2026-11-06" || got["as_of"] != r.AsOf || !reflect.DeepEqual(r.Bars, bars) {
		t.Fatal("request clock/source changed", got)
	}
}
