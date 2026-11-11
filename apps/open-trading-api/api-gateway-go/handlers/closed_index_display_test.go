package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
)

// Retained index observations are display data, never a successful refresh or
// a replacement for the benchmark/order consumers' official candle arrays.
func TestClosedIndexHistoryRetainsObservedValues(t *testing.T) {
	for _, market := range []string{"domestic", "overseas"} {
		t.Run(market, func(t *testing.T) {
			retained := true
			stamp := time.Date(2025, 1, 15, 0, 0, 0, 0, time.UTC).Unix()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/history-cache" {
					t.Errorf("unexpected upstream %s", r.URL.Path)
					http.Error(w, "unexpected", 500)
					return
				}
				var input map[string]any
				if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
					t.Error(err)
					return
				}
				source := "KIS"
				if market == "overseas" {
					source = "LS"
				}
				display := []any{}
				if retained {
					display = append(display, map[string]any{"candle": map[string]any{"ts": stamp, "open": 100, "high": 99, "low": 90, "close": 105, "volume": 0}, "state": "Closed", "settlement_at": stamp + 86400})
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"key": input["key"], "as_of": input["as_of"], "source": source, "health": "query_failed", "verified": false, "reason": "provider_unavailable", "bars": []any{}, "display_bars": display})
			}))
			defer server.Close()
			app := fiber.New()
			deps := &Deps{RustEngine: server.URL, DataRoot: t.TempDir()}
			route, official, closeField := "/index?FID_COND_MRKT_DIV_CODE=U&FID_INPUT_ISCD=0001&FID_INPUT_DATE_1=20250101&FID_INPUT_DATE_2=20250131&FID_PERIOD_DIV_CODE=D", "output2", "bstp_nmix_prpr"
			if market == "domestic" {
				app.Get("/index", marketIndexDailyChart(deps))
			} else {
				app.Get("/index/:code", marketOverseasIndexSeries(deps))
				route, official, closeField = "/index/SPX?timeframe=1d&from=20250101&to=20250131", "candles", "close"
			}
			read := func() (int, map[string]any) {
				response, err := app.Test(httptest.NewRequest("GET", route, nil), testWaitLimitMS(t))
				if err != nil {
					t.Fatal(err)
				}
				defer response.Body.Close()
				var body map[string]any
				if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
					t.Fatal(err)
				}
				return response.StatusCode, body
			}
			status, body := read()
			rows := asArray(body["display_bars"])
			if status != 200 || len(rows) != 1 || parseFloat64Loose(asMap(rows[0])[closeField]) != 105 || body["data_as_of"] != "20250115" || body["stale"] != true || len(asArray(body[official])) != 0 || body["cache_verified"] != false || body["cache_health"] != "query_failed" {
				t.Fatalf("retained observation lost or promoted: status=%d body=%v", status, body)
			}
			fields := map[string]string{"open": "open", "high": "high", "low": "low", "close": "close", "volume": "volume"}
			if market == "domestic" {
				fields = map[string]string{"open": "bstp_nmix_oprc", "high": "bstp_nmix_hgpr", "low": "bstp_nmix_lwpr", "close": "bstp_nmix_prpr", "volume": "acml_vol"}
			}
			for field, expected := range map[string]float64{"open": 100, "high": 99, "low": 90, "close": 105, "volume": 0} {
				if parseFloat64Loose(asMap(rows[0])[fields[field]]) != expected {
					t.Fatalf("%s changed: %v", field, rows[0])
				}
			}
			if body["stale_reason"] != "시세 캐시 미확보: query_failed (provider_unavailable)" {
				t.Fatalf("failure provenance lost: %v", body)
			}
			if market == "overseas" {
				if parseFloat64Loose(asMap(rows[0])["ts"]) != float64(stamp) {
					t.Fatalf("timestamp changed: %v", body)
				}
			} else if asMap(rows[0])["stck_bsop_date"] != "20250115" {
				t.Fatalf("date changed: %v", body)
			}
			retained = false
			status, body = read()
			if status != 503 || body["unavailable"] != true || len(asArray(body[official])) != 0 || len(asArray(body["display_bars"])) != 0 {
				t.Fatalf("missing data fabricated: status=%d body=%v", status, body)
			}
		})
	}
}
