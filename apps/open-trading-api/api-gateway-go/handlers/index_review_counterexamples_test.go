package handlers

// 정식 검수(RV-WTS-UNCOVER-INDEX) 반례: B4 국내 형성 봉만 있는 응답·보관 응답, B5 이력 경로 실패 보존, 기본 경로 반복 실패 안정.
import (
	"encoding/json"
	"github.com/gofiber/fiber/v2"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestIndexReviewFormingOnlyAndRetainedForming(t *testing.T) {
	for _, retained := range []bool{false, true} {
		for _, period := range []string{"D", "W", "M", "Y"} {
			t.Run(period+map[bool]string{false: "_normal", true: "_retained"}[retained], func(t *testing.T) {
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					var in struct {
						Key  chartCacheKey `json:"key"`
						AsOf string        `json:"as_of"`
					}
					json.NewDecoder(r.Body).Decode(&in)
					now := time.Now().In(kstZone)
					label := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
					switch period {
					case "W":
						label = label.AddDate(0, 0, -(int(label.Weekday())+6)%7)
					case "M":
						label = time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
					case "Y":
						label = time.Date(now.Year(), 1, 1, 0, 0, 0, 0, time.UTC)
					}
					bar := p3cBar(label.Unix(), 5, "Forming")
					bar.Settlement = time.Now().Add(48 * time.Hour).Unix()
					out := map[string]any{"key": in.Key, "as_of": in.AsOf, "source": "KIS", "health": "gap", "reason": "insufficient_closed_history", "verified": true, "bars": []chartCacheBar{bar}}
					if retained {
						out["bars"] = []chartCacheBar{}
						out["display_bars"] = []chartCacheBar{p3cBar(time.Date(2025, 12, 1, 0, 0, 0, 0, time.UTC).Unix(), 5, "Closed"), bar}
						out["health"] = "query_failed"
						out["verified"] = false
					}
					json.NewEncoder(w).Encode(out)
				}))
				defer server.Close()
				app := fiber.New()
				app.Get("/index", marketIndexDailyChart(&Deps{RustEngine: server.URL, DataRoot: t.TempDir()}))
				resp, err := app.Test(httptest.NewRequest("GET", "/index?FID_COND_MRKT_DIV_CODE=U&FID_INPUT_ISCD=0001&FID_INPUT_DATE_1=20250101&FID_INPUT_DATE_2=20261231&FID_PERIOD_DIV_CODE="+period, nil), testWaitLimitMS(t))
				if err != nil {
					t.Fatal(err)
				}
				defer resp.Body.Close()
				var out map[string]any
				json.NewDecoder(resp.Body).Decode(&out)
				t.Logf("wire=%v", out)
				if len(asArray(out["forming_bars"])) != 1 {
					t.Errorf("received forming bar vanished: period=%s retained=%v output=%v", period, retained, out)
				}
				if len(asArray(out["output2"])) != 0 {
					t.Error("forming entered closed input")
				}
			})
		}
	}
}
func TestIndexReviewHistoryFailureRetainsLastObservation(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls > 1 {
			http.Error(w, "fixture provider failure", 503)
			return
		}
		var in struct {
			Key  chartCacheKey `json:"key"`
			AsOf string        `json:"as_of"`
		}
		json.NewDecoder(r.Body).Decode(&in)
		bar := p3cBar(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Unix(), 5, "Forming")
		bar.Settlement = time.Date(2026, 12, 31, 21, 0, 0, 0, time.UTC).Unix()
		received := true
		bar.ProviderReceived = &received
		json.NewEncoder(w).Encode(map[string]any{"key": in.Key, "as_of": in.AsOf, "source": "LS", "health": "gap", "reason": "insufficient_closed_history", "verified": true, "bars": []chartCacheBar{bar},
			"latest_received":      map[string]any{"ts": bar.Candle.Ts, "at": "2026-09-03T15:00:00Z"},
			"observation_revision": map[string]any{"core_epoch": 1, "serial": 1}})
	}))
	defer server.Close()
	app := fiber.New()
	app.Get("/index/:code", marketOverseasIndexSeries(&Deps{RustEngine: server.URL}))
	for i := 0; i < 2; i++ {
		resp, err := app.Test(httptest.NewRequest("GET", "/index/SPX?timeframe=1y&from=20260101&to=20261231", nil), testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		var out map[string]any
		json.NewDecoder(resp.Body).Decode(&out)
		resp.Body.Close()
		t.Logf("attempt=%d status=%d wire=%v", i, resp.StatusCode, out)
		if i == 1 && len(asArray(out["display_bars"])) != 1 {
			t.Error("history-path failure dropped last forming observation")
		}
	}
}
func TestIndexReviewBasicRepeatedFailureStable(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++; http.Error(w, "fixture repeated failure", 503) }))
	defer server.Close()
	key := marketCacheKey("overseas-index-ls", "SPX", "1d", "50")
	observed := "2026-09-03T15:00:00Z"
	storeMarketCache(key, "LS-t3518", fiber.Map{"observed_at": observed, "candles": []any{fiber.Map{"ts": 1788393600, "open": 100, "high": 100, "low": 100, "close": 100, "volume": 0}}}, -time.Hour, -time.Hour)
	defer resetIndexObservation(key)
	app := fiber.New()
	app.Get("/index/:code", marketOverseasIndexSeries(&Deps{RustEngine: server.URL}))
	previous := ""
	for i := 0; i < 3; i++ {
		resp, err := app.Test(httptest.NewRequest("GET", "/index/SPX?timeframe=1d&count=50", nil), testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		var out map[string]any
		json.NewDecoder(resp.Body).Decode(&out)
		resp.Body.Close()
		reason := asString(out["stale_reason"])
		if resp.StatusCode != 200 || out["observed_at"] != observed || len(asArray(out["display_bars"])) != 1 || len(asArray(out["candles"])) != 0 {
			t.Fatalf("last observation changed: %v", out)
		}
		if i > 0 && reason != previous {
			t.Fatal("same failure changed notice")
		}
		previous = reason
	}
	if calls != 3 {
		t.Fatalf("physical fake-core failures=%d", calls)
	}
	t.Logf("3 failures: fixed reason=%s; actual observed_at=%s; last price=100 preserved", previous, observed)
}
