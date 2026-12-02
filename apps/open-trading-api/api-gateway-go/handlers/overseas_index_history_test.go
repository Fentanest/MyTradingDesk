package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
)

func TestSWP14OverseasHistoryRangeAndAnnualContract(t *testing.T) {
	var seen map[string]any
	healthy, gapYear := true, false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/history-cache" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&seen); err != nil {
			t.Error(err)
		}
		key := asMap(seen["key"])
		if key["symbol"] != "SPI@SPX" || key["session"] != "regular" || key["adjusted"] != true {
			t.Errorf("key=%v", key)
		}
		ts := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC).Unix()
		health, source := "healthy", "LS"
		if !healthy {
			health, source = "unverified", "legacy_unattributed"
		}
		state, settlement := "Closed", ts
		if key["timeframe"] == "Y" {
			zone, _ := time.LoadLocation("America/New_York")
			asOf, _ := time.Parse(time.RFC3339, seen["as_of"].(string))
			if !healthy {
				ts = time.Date(asOf.In(zone).Year(), 1, 1, 0, 0, 0, 0, time.UTC).Unix()
				state = "Forming"
			}
			settlement = time.Date(time.Unix(ts, 0).Year(), 12, 31, 16, 0, 0, 0, zone).Unix()
		}
		body := map[string]any{
			"key": key, "as_of": seen["as_of"], "source": source, "health": health, "verified": healthy,
			"bars": []any{map[string]any{"candle": map[string]any{"ts": ts, "open": 100, "high": 110, "low": 90, "close": 105, "volume": 0}, "state": state, "settlement_at": settlement}},
		}
		if gapYear {
			body["continuity"] = []any{map[string]any{"ts": ts, "state": "gap"}}
		}
		_ = json.NewEncoder(w).Encode(body)
	}))
	defer server.Close()
	app := fiber.New()
	app.Get("/index/:code", marketOverseasIndexSeries(&Deps{RustEngine: server.URL}))
	for _, query := range []string{"timeframe=1y", "timeframe=1d&from=20250101&to=20250131"} {
		response, err := app.Test(httptest.NewRequest("GET", "/index/SPX?"+query, nil), testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		var body map[string]any
		_ = json.NewDecoder(response.Body).Decode(&body)
		response.Body.Close()
		if response.StatusCode != 200 || len(asArray(body["candles"])) != 1 || body["display_only"] != true {
			t.Fatalf("%s: %v", query, body)
		}
		if query == "timeframe=1y" {
			if asMap(seen["key"])["timeframe"] != "Y" {
				t.Fatalf("annual route bypassed U35: %v", seen)
			}
			asOf, err := time.Parse(time.RFC3339, seen["as_of"].(string))
			if err != nil {
				t.Fatal(err)
			}
			zone, err := time.LoadLocation("America/New_York")
			if err != nil {
				t.Fatal(err)
			}
			year := asOf.In(zone).Year()
			if seen["to"] != strconv.Itoa(year)+"-12-31" || seen["from"] != strconv.Itoa(year-19)+"-01-01" {
				t.Fatalf("current year or existing twenty-year window lost: %v", seen)
			}
		} else if seen["from"] != "2025-01-01" || seen["to"] != "2025-01-31" {
			t.Fatalf("lost range: %v", seen)
		}
	}
	// A year built from missing months keeps its received value but is labeled partial.
	gapYear = true
	response, err := app.Test(httptest.NewRequest("GET", "/index/SPX?timeframe=1y", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	var gapBody map[string]any
	json.NewDecoder(response.Body).Decode(&gapBody)
	response.Body.Close()
	if len(asArray(gapBody["candles"])) != 1 || len(asArray(gapBody["partial_periods"])) != 1 || gapBody["stale"] != true || !strings.Contains(asString(gapBody["stale_reason"]), "부분값") {
		t.Fatalf("partial year was not labeled: %v", gapBody)
	}
	gapYear = false
	healthy = false
	response, err = app.Test(httptest.NewRequest("GET", "/index/SPX?timeframe=1y", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	var partial map[string]any
	json.NewDecoder(response.Body).Decode(&partial)
	response.Body.Close()
	if response.StatusCode != 200 || partial["cache_verified"] != false || len(asArray(partial["candles"])) != 1 || parseFloat64Loose(asMap(asArray(partial["candles"])[0])["close"]) != 105 {
		t.Fatalf("unverified year lost received values: %v", partial)
	}
	if len(asArray(partial["forming_bars"])) != 1 {
		t.Fatalf("forming year was not reported as forming: %v", partial)
	}
	response, err = app.Test(httptest.NewRequest("GET", "/index/SPX?timeframe=1d&from=bad&to=20250101", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != 400 {
		t.Fatal("invalid history range must be rejected")
	}
}

func TestOverseasIndexSOXXHistoryPeriods(t *testing.T) {
	for _, tc := range []struct {
		timeframe, period, health string
		retained, stale           bool
	}{
		{"1d", "D", "healthy", false, false},
		{"1w", "W", "provider_not_provided", false, true},
		{"1mo", "M", "gap", false, true},
		{"1y", "Y", "healthy", false, true},
		{"1y", "Y", "query_failed", true, true},
	} {
		t.Run(tc.period+"/"+tc.health, func(t *testing.T) {
			closed := p3cBar(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC).Unix(), 100, "Closed")
			forming := p3cBar(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Unix(), 200, "Forming")
			key := chartCacheKey{"us", "USI", "USI@SOXX", tc.period, true, "regular"}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var in struct {
					Key  chartCacheKey `json:"key"`
					AsOf string        `json:"as_of"`
					From string        `json:"from"`
					To   string        `json:"to"`
				}
				if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
					t.Error(err)
					return
				}
				if r.Method != http.MethodPost || r.URL.Path != "/api/history-cache" || in.Key != key ||
					in.From != "2025-01-01" || in.To != "2026-12-31" {
					t.Errorf("unexpected SOXX request: %s %s %+v", r.Method, r.URL.Path, in)
				}
				rows := []chartCacheBar{closed, forming}
				cache := indexDisplayCache{
					chartCacheResponse: chartCacheResponse{
						Key: in.Key, AsOf: in.AsOf, Source: "LS", Health: tc.health, Verified: !tc.retained, Bars: rows,
						Continuity: []chartCacheContinuity{{Ts: closed.Candle.Ts, State: "healthy"}, {Ts: forming.Candle.Ts, State: "gap"}},
					},
					DisplayBars: rows,
				}
				if tc.retained {
					cache.Bars = []chartCacheBar{}
				}
				if err := json.NewEncoder(w).Encode(cache); err != nil {
					t.Error(err)
				}
			}))
			defer server.Close()
			app := fiber.New()
			app.Get("/index/:code", marketOverseasIndexSeries(&Deps{RustEngine: server.URL}))
			query := "/index/SOXX?from=20250101&to=20261231&timeframe=" + tc.timeframe
			response, err := app.Test(httptest.NewRequest("GET", query, nil), testWaitLimitMS(t))
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			var body map[string]any
			if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			field, empty := "candles", "display_bars"
			if tc.retained {
				field, empty = empty, field
			}
			bars, formingBars := asArray(body[field]), asArray(body["forming_bars"])
			if response.StatusCode != 200 || body["source"] != "history-cache:LS" || body["display_only"] != true ||
				len(bars) != 2 || len(asArray(body[empty])) != 0 ||
				len(formingBars) != 1 || asMap(formingBars[0])["ts"] != float64(forming.Candle.Ts) ||
				(body["stale"] == true) != tc.stale {
				t.Fatalf("wrong SOXX bar or freshness state: %#v", body)
			}
			partial := asArray(body["partial_periods"])
			if (tc.period == "Y" && (len(partial) != 1 || partial[0] != "2026")) ||
				(tc.period != "Y" && len(partial) != 0) {
				t.Fatalf("wrong SOXX partial periods: %#v", body)
			}
		})
	}
}
