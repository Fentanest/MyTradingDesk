package handlers

// 정식 검수(RV-WTS-UNCOVER-INDEX, merge-6e43eecc) 반례 R1~R3 + 정상 빈 결과 비발명.
import (
	"encoding/json"
	"github.com/gofiber/fiber/v2"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func rrBar() chartCacheBar {
	b := p3cBar(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC).Unix(), 5, "Closed")
	b.Settlement = time.Date(2025, 12, 31, 21, 0, 0, 0, time.UTC).Unix()
	return b
}
func rrHistory(t *testing.T, reply func(int, map[string]any) (int, map[string]any)) (func() (int, map[string]any), string) {
	t.Helper()
	key := marketCacheKey("overseas-index-history", "SPX", "1y", "20250101", "20251231", "50")
	marketDataCache.mu.Lock()
	delete(marketDataCache.items, key)
	marketDataCache.mu.Unlock()
	t.Cleanup(func() { marketDataCache.mu.Lock(); delete(marketDataCache.items, key); marketDataCache.mu.Unlock() })
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in map[string]any
		json.NewDecoder(r.Body).Decode(&in)
		status, out := reply(calls, in)
		calls++
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(server.Close)
	app := fiber.New()
	app.Get("/index/:code", marketOverseasIndexSeries(&Deps{RustEngine: server.URL}))
	return func() (int, map[string]any) {
		resp, err := app.Test(httptest.NewRequest("GET", "/index/SPX?timeframe=1y&from=20250101&to=20251231&count=50", nil), testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		json.NewDecoder(resp.Body).Decode(&out)
		t.Logf("HTTP=%d wire=%v", resp.StatusCode, out)
		return resp.StatusCode, out
	}, key
}
func rrBody(in map[string]any) map[string]any {
	return map[string]any{"key": in["key"], "as_of": in["as_of"], "source": "LS", "health": "healthy", "verified": true, "bars": []chartCacheBar{rrBar()}}
}
func TestIndexObservationHistoryApplicationFailureKeepsLastObservedBars(t *testing.T) {
	read, _ := rrHistory(t, func(i int, in map[string]any) (int, map[string]any) {
		out := rrBody(in)
		if i > 0 {
			out["health"] = "query_failed"
			out["verified"] = false
			out["reason"] = "fixture_provider_failure"
			out["bars"] = []chartCacheBar{}
			out["display_bars"] = []chartCacheBar{}
		}
		return 200, out
	})
	_, first := read()
	if len(asArray(first["candles"])) != 1 {
		t.Fatal("fixture first observation missing")
	}
	status, last := read()
	if status != 200 || len(asArray(last["display_bars"])) != 1 || last["stale"] != true {
		t.Error("HTTP 200 core query_failed lost known last observation")
	}
}
func TestIndexObservationRetainedReadDoesNotAdvanceObservedClock(t *testing.T) {
	const observed = "2026-09-03T15:00:00Z"
	read, key := rrHistory(t, func(i int, in map[string]any) (int, map[string]any) {
		if i > 0 {
			return 503, map[string]any{"error": "fixture_transport_failed"}
		}
		out := rrBody(in)
		out["health"] = "query_failed"
		out["verified"] = false
		out["reason"] = "fixture_provider_failure"
		out["bars"] = []chartCacheBar{}
		out["display_bars"] = []chartCacheBar{rrBar()}
		out["cache_observed_at"] = observed
		return 200, out
	})
	storeMarketCache(key, "LS-index", fiber.Map{"candles": []any{rrBar().Candle}, "observed_at": observed}, -time.Hour, -time.Hour)
	read()
	_, last := read()
	if last["observed_at"] != observed {
		t.Errorf("failed retained read advanced observation time: expected=%s actual=%v", observed, last["observed_at"])
	}
}
func TestIndexObservationHistoryFailurePreservesPartialYear(t *testing.T) {
	read, _ := rrHistory(t, func(i int, in map[string]any) (int, map[string]any) {
		if i > 0 {
			return 503, map[string]any{"error": "fixture_transport_failed"}
		}
		out := rrBody(in)
		out["continuity"] = []any{map[string]any{"ts": rrBar().Candle.Ts, "state": "gap"}}
		return 200, out
	})
	_, first := read()
	if len(asArray(first["partial_periods"])) != 1 {
		t.Fatal("fixture partial period was not classified")
	}
	_, last := read()
	if len(asArray(last["display_bars"])) != 1 {
		t.Fatal("last bar lost")
	}
	if len(asArray(last["partial_periods"])) != 1 {
		t.Error("known partial-year metadata lost on failed refresh")
	}
}
func TestIndexObservationGenuineEmptyDoesNotInventBars(t *testing.T) {
	read, _ := rrHistory(t, func(i int, in map[string]any) (int, map[string]any) {
		out := rrBody(in)
		if i > 0 {
			out["bars"] = []chartCacheBar{}
			out["display_bars"] = []chartCacheBar{}
			out["health"] = "gap"
			out["reason"] = "insufficient_closed_history"
		}
		return 200, out
	})
	read()
	_, last := read()
	if len(asArray(last["display_bars"])) != 0 || len(asArray(last["candles"])) != 0 {
		t.Error("genuine empty response invented bars")
	}
}

// R2(2차 재검수): 새로 실패한 조회에서 코어가 저장 봉을 bars 에도 되돌려 주면(provider_bars=0)
// 그것은 새 관측이 아니다 — 뒤이은 실패 응답의 마지막 확인 시각이 실패 시각으로 갱신되면 안 된다.
func TestIndexObservationStoredBarsInBarsAfterFailedRefreshDoNotAdvanceClock(t *testing.T) {
	const observed = "2026-09-03T15:00:00Z"
	read, key := rrHistory(t, func(i int, in map[string]any) (int, map[string]any) {
		if i > 0 {
			return 503, map[string]any{"error": "fixture_transport_failed"}
		}
		out := rrBody(in)
		out["health"], out["verified"], out["reason"] = "query_failed", false, "fixture_provider_failure"
		stored := rrBar()
		stored.ProviderReceived = new(bool) // 저장 봉을 되돌려 준 것: 이번 호출에서 받은 봉이 아니다
		out["bars"] = []chartCacheBar{stored}
		out["display_bars"] = []chartCacheBar{stored}
		return 200, out
	})
	storeMarketCache(key, "LS-index", fiber.Map{"candles": []any{rrBar().Candle}, "observed_at": observed}, -time.Hour, -time.Hour)
	read()
	status, last := read()
	if status != 200 || len(asArray(last["display_bars"])) != 1 || last["observed_at"] != observed {
		t.Errorf("stored bars replayed after a failed refresh moved the observed time: expected=%s got=%v", observed, last["observed_at"])
	}
}

// 실제로 일부 봉을 받은 뒤 끊긴 조회(provider_bars>0, query_failed)는 새 관측이므로 기록한다.
func TestIndexObservationPartialReceiptBeforeFailureIsRecorded(t *testing.T) {
	const old = "2026-09-03T15:00:00Z"
	read, key := rrHistory(t, func(i int, in map[string]any) (int, map[string]any) {
		if i > 0 {
			return 503, map[string]any{"error": "fixture_transport_failed"}
		}
		out := rrBody(in)
		out["health"], out["verified"], out["reason"] = "query_failed", false, "fixture_provider_failure"
		received := rrBar()
		yes := true
		received.ProviderReceived = &yes
		out["bars"] = []chartCacheBar{received}
		return 200, out
	})
	storeMarketCache(key, "LS-index", fiber.Map{"candles": []any{rrBar().Candle}, "observed_at": old}, -time.Hour, -time.Hour)
	read()
	_, last := read()
	if last["observed_at"] == old || last["observed_at"] == nil {
		t.Errorf("bars received before the failure were not recorded as a new observation: %v", last["observed_at"])
	}
}

// R2(3차 재확인): 코어가 요청 범위 밖의 이전 봉만 받고 실패해 범위 안 저장 봉만 되돌려 주면
// (그 봉은 provider_received=false) 받은 봉 개수가 양수여도 저장 봉의 관측 시각은 그대로여야 한다.
func TestIndexObservationOutOfWindowReceiptDoesNotAdvanceClock(t *testing.T) {
	const observed = "2026-09-03T15:00:00Z"
	// 실패(query_failed)뿐 아니라 실패 없이 범위 밖 봉만 받은 응답(healthy)도 같다.
	for _, health := range []string{"query_failed", "healthy"} {
		t.Run(health, func(t *testing.T) {
			read, key := rrHistory(t, func(i int, in map[string]any) (int, map[string]any) {
				if i > 0 {
					return 503, map[string]any{"error": "fixture_transport_failed"}
				}
				out := rrBody(in)
				out["health"], out["verified"], out["reason"] = health, health == "healthy", "fixture"
				stored := rrBar()
				stored.ProviderReceived = new(bool)
				out["bars"] = []chartCacheBar{stored}
				out["display_bars"] = []chartCacheBar{stored}
				out["provider_calls"] = 1
				return 200, out
			})
			storeMarketCache(key, "LS-index", fiber.Map{"candles": []any{rrBar().Candle}, "observed_at": observed}, -time.Hour, -time.Hour)
			read()
			_, last := read()
			if last["observed_at"] != observed {
				t.Errorf("out-of-window receipt moved the observed time of the stored bar: expected=%s got=%v", observed, last["observed_at"])
			}
		})
	}
}
