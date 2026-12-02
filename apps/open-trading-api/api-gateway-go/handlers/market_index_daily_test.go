package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
)

func TestP3K2IndexPeriodsUseKISCacheWithoutStoreOrSynthesis(t *testing.T) {
	var storeCalls, cacheCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/history-cache" {
			storeCalls.Add(1)
			http.Error(w, "forbidden store", 500)
			return
		}
		cacheCalls.Add(1)
		var input struct {
			Key  chartCacheKey `json:"key"`
			AsOf string        `json:"as_of"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Error(err)
			return
		}
		if r.Method != "POST" || input.Key.Market != "kr" || input.Key.Axis != "J" || input.Key.Symbol != "0001" || !input.Key.Adjusted || input.Key.Session != "J" {
			t.Errorf("wrong KIS key: %+v", input.Key)
		}
		label := map[string]string{"D": "20260826", "W": "20260824", "M": "20260801", "Y": "20260101"}[input.Key.Timeframe]
		day, _ := time.Parse("20060102", label)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"key": input.Key, "source": "KIS", "as_of": input.AsOf, "health": "healthy", "verified": true,
			"bars": []any{
				map[string]any{"candle": map[string]any{"ts": day.Unix(), "open": 3200, "high": 3230, "low": 3190, "close": 3225.5, "volume": 20}, "state": "Closed"},
				map[string]any{"candle": map[string]any{"ts": time.Date(2026, 8, 27, 0, 0, 0, 0, time.UTC).Unix(), "open": 3900, "high": 4000, "low": 3800, "close": 3999.9, "volume": 5}, "state": "Forming"},
			},
		})
	}))
	defer server.Close()
	deps := &Deps{RustEngine: server.URL, DataRoot: t.TempDir()}
	app := fiber.New()
	app.Get("/index", marketIndexDailyChart(deps))
	for _, period := range []string{"D", "W", "M", "Y", "Q"} {
		response, err := app.Test(httptest.NewRequest("GET", "/index?FID_COND_MRKT_DIV_CODE=U&FID_INPUT_ISCD=0001&FID_INPUT_DATE_1=20260101&FID_INPUT_DATE_2=20260827&FID_PERIOD_DIV_CODE="+period, nil), testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		var body map[string]any
		if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if period == "Q" {
			if response.StatusCode != 503 || len(asArray(body["output2"])) != 0 || body["source"] != "history-cache:KIS" {
				t.Fatalf("unsupported: %#v", body)
			}
			continue
		}
		rows := asArray(body["output2"])
		label := map[string]string{"D": "20260826", "W": "20260824", "M": "20260801", "Y": "20260101"}[period]
		forming := asArray(body["forming_bars"])
		if len(forming) != 1 || parseFloat64Loose(asMap(forming[0])["bstp_nmix_prpr"]) != 3999.9 || asString(asMap(forming[0])["stck_bsop_date"]) != "20260827" {
			t.Fatalf("%s forming bar was dropped or mislabeled: %#v", period, body["forming_bars"])
		}
		if body["source"] != "history-cache:KIS" || body["freshness"] != "fresh" || len(rows) != 1 || asString(asMap(rows[0])["stck_bsop_date"]) != label || parseFloat64Loose(asMap(rows[0])["bstp_nmix_prpr"]) != 3225.5 {
			t.Fatalf("%s provider output: %#v", period, body)
		}
	}
	if storeCalls.Load() != 0 || cacheCalls.Load() != 4 {
		t.Fatalf("store=%d cache=%d", storeCalls.Load(), cacheCalls.Load())
	}
}

func TestDomesticIndexYearUsesOneSetOfCoreBars(t *testing.T) {
	closed := p3cBar(time.Date(2025, 12, 30, 0, 0, 0, 0, time.UTC).Unix(), 100, "Closed")
	forming := p3cBar(time.Date(2026, 11, 27, 0, 0, 0, 0, time.UTC).Unix(), 128179359, "Forming")
	forming.Candle.Open, forming.Candle.High, forming.Candle.Low = 4224.53, 9385.59, 4216.68
	forming.Candle.Close = 4915.68
	forming.Settlement = time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC).Unix()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Key  chartCacheKey `json:"key"`
			AsOf string        `json:"as_of"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Error(err)
			return
		}
		if r.URL.Path != "/api/history-cache" || in.Key.Symbol != "0001" || in.Key.Timeframe != "Y" {
			t.Errorf("unexpected core request: %s %+v", r.URL.Path, in.Key)
		}
		rows := []chartCacheBar{closed, forming}
		out := indexDisplayCache{
			chartCacheResponse: chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: "KIS", Health: "healthy", Verified: true, Bars: rows},
			DisplayBars:        rows, // Core also sends the merged rows for display.
		}
		switch calls.Add(1) {
		case 2:
			out.Health = "provider_not_provided"
			out.Continuity = []chartCacheContinuity{
				{Ts: time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC).Unix(), State: "provider_not_provided"},
				{Ts: closed.Candle.Ts, State: "healthy"},
			}
		case 3:
			out.Bars = []chartCacheBar{}
			out.Health, out.Verified = "query_failed", false
			out.Continuity = []chartCacheContinuity{{Ts: forming.Candle.Ts, State: "gap"}}
		case 4:
			out.Bars, out.DisplayBars = rows[1:], nil
			out.Health = "gap"
			out.Continuity = []chartCacheContinuity{{Ts: closed.Candle.Ts, State: "gap"}}
		}
		if err := json.NewEncoder(w).Encode(out); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	app := fiber.New()
	app.Get("/index", marketIndexDailyChart(&Deps{RustEngine: server.URL, DataRoot: t.TempDir()}))
	for _, tc := range []struct {
		name, field, partialYear string
		prefixMissing            bool
		status                   int
	}{
		{"same rows in both core fields", "output2", "", false, 200},
		{"older supply absent", "output2", "2024", true, 200},
		{"retained display only with a gap", "display_bars", "2026", false, 200},
		{"only forming with a gap", "output2", "2025", false, 503},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const query = "/index?FID_COND_MRKT_DIV_CODE=U&FID_INPUT_ISCD=0001&FID_INPUT_DATE_1=20240101&FID_INPUT_DATE_2=20261129&FID_PERIOD_DIV_CODE=Y"
			response, err := app.Test(httptest.NewRequest("GET", query, nil), testWaitLimitMS(t))
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			var body map[string]any
			if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			rows := asArray(body["forming_bars"])
			if response.StatusCode != tc.status || len(rows) != 1 {
				t.Fatalf("status %d, want exactly one forming year: %#v", response.StatusCode, body)
			}
			row := asMap(rows[0])
			if row["stck_bsop_date"] != "20261127" || row["bstp_nmix_oprc"] != 4224.53 || row["bstp_nmix_hgpr"] != 9385.59 || row["bstp_nmix_lwpr"] != 4216.68 || row["bstp_nmix_prpr"] != 4915.68 || row["acml_vol"] != float64(128179359) {
				t.Fatalf("forming year differs from core OHLCV: %#v", row)
			}
			closedRows := asArray(body[tc.field])
			if tc.status == 503 {
				if len(closedRows) != 0 || body["unavailable"] != true {
					t.Fatalf("forming year entered the closed result: %#v", body)
				}
			} else if len(closedRows) != 1 || asMap(closedRows[0])["stck_bsop_date"] != "20251230" ||
				(tc.field == "display_bars" && (len(asArray(body["output2"])) != 0 || body["freshness"] != "stale")) {
				t.Fatalf("closed year was misplaced: %#v", body)
			}
			partial := asArray(body["partial_periods"])
			if (tc.status == 200 && body["history_partial"] != tc.prefixMissing) ||
				(tc.partialYear == "" && len(partial) != 0) ||
				(tc.partialYear != "" && (len(partial) != 1 || partial[0] != tc.partialYear)) {
				t.Fatalf("year continuity was lost or mistaken for a supply prefix: %#v", body)
			}
		})
	}
}

func TestLSUpcodeMappingMatchesOfficialT1511Specification(t *testing.T) {
	want := map[string]string{
		"0001": "001", // KIS 코스피 -> LS 코스피
		"1001": "301", // KIS 코스닥 -> LS 코스닥
		"2001": "101", // KIS 코스피200 -> LS 코스피200
	}
	for kisCode, lsCode := range want {
		if got := lsUpcodeForKISIndexCode(kisCode); got != lsCode {
			t.Fatalf("KIS %s mapped to LS %s, want %s", kisCode, got, lsCode)
		}
	}
}

func TestLive4IndexWeekFreshnessUsesClosedPeriodAndRetainsSupplyDeficit(t *testing.T) {
	for _, tc := range []struct {
		name                          string
		verified, missingLast         bool
		freshness                     string
		health, firstState, lastState string
		partial                       bool
	}{
		{"older supply absent", true, false, "stale", "provider_not_provided", "provider_not_provided", "healthy", true},
		{"latest closed week absent", true, true, "stale", "provider_not_provided", "provider_not_provided", "provider_not_provided", false},
		{"gap despite latest closed week present", true, false, "stale", "gap", "gap", "healthy", false},
		{"unverified response", false, false, "unavailable", "provider_not_provided", "provider_not_provided", "healthy", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ts := func(day string) int64 { d, _ := time.Parse("20060102", day); return d.Unix() }
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var input struct {
					Key  chartCacheKey `json:"key"`
					AsOf string        `json:"as_of"`
				}
				if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
					t.Error(err)
					return
				}
				bars := []any{}
				for _, day := range []string{"20261016", "20261023"} {
					if tc.missingLast && day == "20261023" {
						continue
					}
					bars = append(bars, map[string]any{"candle": map[string]any{"ts": ts(day), "open": 100, "high": 103, "low": 99, "close": 102, "volume": 20}, "state": "Closed"})
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"key": input.Key, "as_of": input.AsOf, "source": "KIS", "bars": bars,
					"health": tc.health, "verified": tc.verified,
					"continuity": []any{map[string]any{"ts": ts("20261009"), "state": tc.firstState}, map[string]any{"ts": ts("20261016"), "state": "healthy"}, map[string]any{"ts": ts("20261023"), "state": tc.lastState}},
				})
			}))
			defer server.Close()
			deps, closeCalendar := indexCalendarTestDeps(t, server.URL, "20261026")
			defer closeCalendar()
			app := fiber.New()
			app.Get("/index", marketIndexDailyChart(deps))
			response, err := app.Test(httptest.NewRequest("GET", "/index?FID_COND_MRKT_DIV_CODE=U&FID_INPUT_ISCD=0001&FID_INPUT_DATE_1=20261001&FID_INPUT_DATE_2=20261027&FID_PERIOD_DIV_CODE=W", nil), testWaitLimitMS(t))
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			var body map[string]any
			if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if !tc.verified {
				if response.StatusCode != 200 || body["cache_verified"] != false || len(asArray(body["output2"])) != 2 || parseFloat64Loose(asMap(asArray(body["output2"])[0])["bstp_nmix_prpr"]) != 102 {
					t.Fatalf("unverified provider rows lost: %#v", body)
				}
				return
			}
			if body["expected_data_as_of"] != "20261026" || body["freshness"] != tc.freshness || body["cache_health"] != tc.health || body["history_partial"] != tc.partial || len(asArray(body["output2"])) == 0 {
				t.Fatalf("%#v", body)
			}
		})
	}
}
