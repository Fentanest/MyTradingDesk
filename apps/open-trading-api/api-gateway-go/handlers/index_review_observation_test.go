package handlers

// 지수 마지막 확인 시각 — 정식 검수(RV-WTS-UNCOVER-INDEX)·Astra 설계(ASTRA-R2-DESIGN-20261128)의 판별 시험.
// 시각의 주어는 화면에 남는 최신 봉 한 개: 그 봉의 값을 이번 호출에서 증권사 응답으로 받았다고
// 코어가 말할 때(latest_received)만 그 시각을 기록한다. 이전 봉의 정정은 반영하되 최신 봉 시각은 유지.
import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
)

const (
	obsT0 = "2026-09-03T15:00:00Z" // 기존 최신 봉의 확인 시각
	obsT1 = "2026-09-04T01:00:00Z" // 새 응답 페이지 수신 시각
)

// A = 이전 봉, B = 최종 표시(최신) 봉.
func obsBar(day int, close float64) chartCacheBar {
	b := p3cBar(time.Date(2025, 9, day, 0, 0, 0, 0, time.UTC).Unix(), 5, "Closed")
	b.Candle.Open, b.Candle.High, b.Candle.Low, b.Candle.Close = close, close, close, close
	b.Settlement = time.Date(2025, 9, day, 20, 0, 0, 0, time.UTC).Unix()
	return b
}

var (
	obsA = obsBar(2, 100)
	obsB = obsBar(3, 105)
)

func resetIndexObservation(key string) {
	marketDataCache.mu.Lock()
	delete(marketDataCache.items, key)
	marketDataCache.mu.Unlock()
	indexObservations.Lock()
	delete(indexObservations.items, key)
	indexObservations.Unlock()
}

// 행 수준 수신 표식: true = 이번 호출에서 공급자가 이 봉을 줬다.
func obsFlag(bar chartCacheBar, received bool) chartCacheBar {
	bar.ProviderReceived = &received
	return bar
}

func obsHistory(t *testing.T, reply func(int, map[string]any) (int, map[string]any)) (func() (int, map[string]any), string) {
	return obsHistoryFor(t, "1d", reply)
}

func obsHistoryFor(t *testing.T, timeframe string, reply func(int, map[string]any) (int, map[string]any)) (func() (int, map[string]any), string) {
	t.Helper()
	key := marketCacheKey("overseas-index-history", "SPX", timeframe, "20250902", "20250904", "50")
	marketDataCache.mu.Lock()
	delete(marketDataCache.items, key)
	marketDataCache.mu.Unlock()
	resetIndexObservation(key)
	t.Cleanup(func() { resetIndexObservation(key) })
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
		resp, err := app.Test(httptest.NewRequest("GET", "/index/SPX?timeframe="+timeframe+"&from=20250902&to=20250904&count=50", nil), testWaitLimitMS(t))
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

// 코어 응답 본문. evidence != "" 이면 최신 봉(마지막 bars)을 그 시각에 받았다고 말한다.
func obsBody(in map[string]any, health string, evidenceAt string, bars ...chartCacheBar) map[string]any {
	if bars == nil {
		bars = []chartCacheBar{}
	}
	out := map[string]any{"key": in["key"], "as_of": in["as_of"], "source": "LS", "health": health, "verified": health == "healthy", "bars": bars}
	if health == "query_failed" {
		out["reason"] = "fixture_provider_failure"
	}
	if evidenceAt != "" && len(bars) > 0 {
		out["latest_received"] = map[string]any{"ts": bars[len(bars)-1].Candle.Ts, "at": evidenceAt}
	}
	return out
}

func obsCloses(body map[string]any, field string) []float64 {
	var closes []float64
	for _, row := range asArray(body[field]) {
		closes = append(closes, parseFloat64Loose(asMap(row)["close"]))
	}
	return closes
}

func obsSame(t *testing.T, got []float64, want ...float64) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("closes=%v want=%v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("closes=%v want=%v", got, want)
		}
	}
}

// 첫 성공(B 를 T0 에 받음) 다음에 코어 응답 mid 가 오고, 그 다음 호출은 503 이다.
func obsScenario(t *testing.T, mid func(in map[string]any) map[string]any) (first, second, third map[string]any) {
	t.Helper()
	read, _ := obsHistory(t, func(i int, in map[string]any) (int, map[string]any) {
		switch i {
		case 0:
			return 200, obsBody(in, "healthy", obsT0, obsA, obsB)
		case 1:
			return 200, mid(in)
		}
		return 503, map[string]any{"error": "fixture_transport_failed"}
	})
	_, first = read()
	_, second = read()
	_, third = read()
	return
}

// 수신 0건: 코어가 저장 봉을 bars(와 display_bars)로 되돌려 준다 → 시각 T0 그대로, 반복 실패도 같은 문구.
func TestIndexObservationReplayOfStoredBarsKeepsT0(t *testing.T) {
	for name, build := range map[string]func(in map[string]any) map[string]any{
		"bars_and_display": func(in map[string]any) map[string]any {
			out := obsBody(in, "query_failed", "", obsA, obsB)
			out["display_bars"] = []chartCacheBar{obsA, obsB}
			return out
		},
		"display_only": func(in map[string]any) map[string]any {
			out := obsBody(in, "query_failed", "")
			out["display_bars"] = []chartCacheBar{obsA, obsB}
			return out
		},
	} {
		t.Run(name, func(t *testing.T) {
			_, second, third := obsScenario(t, build)
			if second["observed_at"] != obsT0 {
				t.Errorf("immediate display lost the known time of the same newest bar: %v", second["observed_at"])
			}
			if third["observed_at"] != obsT0 || third["stale_reason"] != "조회 실패 · 마지막 확인 "+obsT0 {
				t.Errorf("503 replay moved the time: %v / %v", third["observed_at"], third["stale_reason"])
			}
			obsSame(t, obsCloses(third, "display_bars"), 100, 105)
		})
	}
}

// 차가운 캐시: 재생(display 만)으로는 관측 캐시를 만들지 않는다. 뒤이은 503 에 보존분 0개.
func TestIndexObservationColdReplayCreatesNoSnapshot(t *testing.T) {
	read, _ := obsHistory(t, func(i int, in map[string]any) (int, map[string]any) {
		if i > 0 {
			return 503, map[string]any{"error": "fixture_transport_failed"}
		}
		out := obsBody(in, "query_failed", "")
		out["display_bars"] = []chartCacheBar{obsA, obsB}
		return 200, out
	})
	read()
	_, last := read()
	if len(asArray(last["display_bars"])) != 0 {
		t.Errorf("a replay invented a snapshot: %v", last)
	}
}

// 증거 없는 수신(범위 밖 이전 봉만 받음·구 코어·저장 응답 등): 건강 상태가 무엇이든 T0 유지.
func TestIndexObservationNoEvidenceKeepsT0WhateverTheHealth(t *testing.T) {
	for _, health := range []string{"query_failed", "healthy", "gap", "unverified"} {
		t.Run(health, func(t *testing.T) {
			_, second, third := obsScenario(t, func(in map[string]any) map[string]any {
				return obsBody(in, health, "", obsB) // 반환 범위 안 저장 봉만, 수신 증거 없음
			})
			if third["observed_at"] != obsT0 {
				t.Errorf("no evidence yet time moved: second=%v third=%v", second["observed_at"], third["observed_at"])
			}
		})
	}
}

// 창 안 이전 봉 A 만 101 로 정정 수신, 최신 B=105 는 저장분 → 정정값은 반영(새 응답·503 재생 모두 [101,105]), B 시각 T0.
func TestIndexObservationEarlierBarCorrectionKeepsNewestBarTime(t *testing.T) {
	corrected := obsBar(2, 101)
	_, second, third := obsScenario(t, func(in map[string]any) map[string]any {
		return obsBody(in, "query_failed", "", corrected, obsB)
	})
	obsSame(t, obsCloses(second, "candles"), 101, 105)
	if second["observed_at"] != obsT0 {
		t.Errorf("newest bar time moved on an earlier bar's receipt: %v", second["observed_at"])
	}
	obsSame(t, obsCloses(third, "display_bars"), 101, 105)
	if third["observed_at"] != obsT0 {
		t.Errorf("replay time: %v", third["observed_at"])
	}
}

// 최신 B 만 T1 에 재수신(가격 같아도 새 확인), 앞쪽 페이지는 뒤에 실패 → B@T1(처리 시각 T2 가 아님).
func TestIndexObservationNewestBarReceivedAtT1IsRecordedNotTheFailureTime(t *testing.T) {
	_, second, third := obsScenario(t, func(in map[string]any) map[string]any {
		return obsBody(in, "query_failed", obsT1, obsA, obsB)
	})
	if second["observed_at"] != obsT1 || second["stale_reason"] != "조회 실패 · 마지막 확인 "+obsT1 {
		t.Errorf("immediate display: %v / %v", second["observed_at"], second["stale_reason"])
	}
	if third["observed_at"] != obsT1 {
		t.Errorf("replay time: %v", third["observed_at"])
	}
}

// 최신 봉의 값·라벨이 바뀌었는데 수신 근거가 없다 → 다른 값에 T0 를 물려주지 않는다(시각 미상), 값 자체는 표시.
func TestIndexObservationChangedNewestBarWithoutEvidenceHasNoTime(t *testing.T) {
	changedValue, newLabel := obsBar(3, 999), obsBar(4, 105)
	for name, newest := range map[string]chartCacheBar{"value": changedValue, "label": newLabel} {
		t.Run(name, func(t *testing.T) {
			_, second, third := obsScenario(t, func(in map[string]any) map[string]any {
				return obsBody(in, "healthy", "", obsA, newest)
			})
			if second["observed_at"] != nil {
				t.Errorf("time inherited by a different value: %v", second["observed_at"])
			}
			if third["observed_at"] != nil || third["stale_reason"] != "조회 실패 · 마지막 확인 시각 미상" {
				t.Errorf("unknown time not stated as such: %v / %v", third["observed_at"], third["stale_reason"])
			}
			closes := obsCloses(third, "display_bars")
			obsSame(t, closes, 100, parseFloat64Loose(newest.Candle.Close))
		})
	}
}

// 증거 없는 첫 성공은 스냅숏을 시작하지 않는다(구 코어 입력).
func TestIndexObservationFirstSuccessWithoutEvidenceStartsNoSnapshot(t *testing.T) {
	read, _ := obsHistory(t, func(i int, in map[string]any) (int, map[string]any) {
		if i > 0 {
			return 503, map[string]any{"error": "fixture_transport_failed"}
		}
		return 200, obsBody(in, "healthy", "", obsA, obsB)
	})
	_, first := read()
	obsSame(t, obsCloses(first, "candles"), 100, 105)
	if first["observed_at"] != nil {
		t.Errorf("time made up: %v", first["observed_at"])
	}
	_, last := read()
	if len(asArray(last["display_bars"])) != 0 {
		t.Errorf("snapshot without evidence: %v", last)
	}
}

// 부분 연봉: 최신 연도 부분값 표식과 시각 T1 이 빈 query_failed·503 뒤에도 보존된다.
func TestIndexObservationPartialYearAndTimeSurviveFailures(t *testing.T) {
	read, _ := obsHistoryFor(t, "1y", func(i int, in map[string]any) (int, map[string]any) {
		switch i {
		case 0:
			out := obsBody(in, "healthy", obsT1, obsA, obsB)
			out["continuity"] = []any{map[string]any{"ts": obsB.Candle.Ts, "state": "gap"}}
			return 200, out
		case 1:
			return 200, obsBody(in, "query_failed", "")
		}
		return 503, map[string]any{"error": "fixture_transport_failed"}
	})
	_, first := read()
	if len(asArray(first["partial_periods"])) != 1 {
		t.Fatalf("fixture partial year not classified: %v", first)
	}
	for i := 0; i < 2; i++ {
		_, last := read()
		if last["observed_at"] != obsT1 || len(asArray(last["partial_periods"])) != 1 || len(asArray(last["display_bars"])) != 2 {
			t.Errorf("partial year / time lost after failure %d: %v", i, last)
		}
	}
}

// 정상 빈 결과(gap)는 봉을 지어내지 않는다.
func TestIndexObservationGenuineEmptyDoesNotInventBars(t *testing.T) {
	read, _ := obsHistory(t, func(i int, in map[string]any) (int, map[string]any) {
		if i == 0 {
			return 200, obsBody(in, "healthy", obsT0, obsA, obsB)
		}
		out := obsBody(in, "gap", "")
		out["reason"] = "insufficient_closed_history"
		out["display_bars"] = []chartCacheBar{}
		return 200, out
	})
	read()
	_, last := read()
	if len(asArray(last["display_bars"])) != 0 || len(asArray(last["candles"])) != 0 {
		t.Error("genuine empty response invented bars")
	}
}

// 같은 키의 늦게 도착한 옛 응답이 더 최신 확인 근거(와 정정값)를 덮지 않는다 — 같은 초 안의 두 정정도 구별한다.
func TestIndexObservationLateOlderResponseDoesNotRollBackEvidence(t *testing.T) {
	key := marketCacheKey("overseas-index-history", "SPX", "late")
	resetIndexObservation(key)
	t.Cleanup(func() { resetIndexObservation(key) })
	latest := indexCandle{Ts: 1, Close: 105}
	at := func(raw string) *indexEvidence { return parseIndexEvidence(1, raw) }
	newer := indexSnapshot{candles: []any{"newer"}, latest: latest, generation: 2}
	older := indexSnapshot{candles: []any{"older"}, latest: latest, generation: 1}
	recordIndexObservation(key, newer, at("2026-09-04T01:00:00.200Z"), true)
	recordIndexObservation(key, older, at("2026-09-04T01:00:00.100Z"), true) // 같은 초, 더 이른 관측
	failure, ok := withLastIndexObservation(key, fiber.Map{})
	if !ok || asArray(failure["display_bars"])[0] != "newer" || failure["observed_at"] != "2026-09-04T01:00:00Z" {
		t.Errorf("older response rolled the snapshot back: %v", failure)
	}

	// Recovered newest-bar confirmation time must not overwrite the bar-series author clock:
	// cold gen=3 correction, then delayed gen=1@T0 and gen=2@T1 both keep gen=3's bars.
	key2 := marketCacheKey("overseas-index-history", "SPX", "late-recovered-clock")
	resetIndexObservation(key2)
	t.Cleanup(func() { resetIndexObservation(key2) })
	recordIndexObservation(key2, indexSnapshot{candles: []any{"gen3-corrected"}, latest: latest, generation: 3}, nil, true)
	recordIndexObservation(key2, indexSnapshot{candles: []any{"gen1-stale"}, latest: latest, generation: 1}, at(obsT0), true)
	recordIndexObservation(key2, indexSnapshot{candles: []any{"gen2-stale"}, latest: latest, generation: 2}, at(obsT1), true)
	failure2, ok2 := withLastIndexObservation(key2, fiber.Map{})
	if !ok2 || asArray(failure2["display_bars"])[0] != "gen3-corrected" || failure2["observed_at"] != obsT1 {
		t.Errorf("recovered clock let older generation replace newer bar series: %v", failure2)
	}
}

// 기본(t3518) 경로: 코어가 최신 봉의 첫 페이지 수신 시각을 말한다 → 응답·캐시 적중·실패 재생이 같은 시각 T1.
// 증거가 없으면 시각을 만들지 않고 시각 미상으로 밝힌다. 다른 키(count)의 시각은 독립.
func TestIndexObservationDefaultPathCarriesCoreReceiptTime(t *testing.T) {
	failing := false
	candle := func(ts int64, close float64) map[string]any {
		return map[string]any{"ts": ts, "open": close, "high": close, "low": close, "close": close, "volume": 0}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if failing {
			w.WriteHeader(503)
			_, _ = w.Write([]byte(`{"code":"provider_throttled","message":"rate limited"}`))
			return
		}
		out := map[string]any{"source": "ls-t3518", "candles": []any{candle(86400, 100), candle(172800, 105)}, "pages": 2, "truncated": false}
		if r.URL.Query().Get("count") == "50" {
			out["latest_received"] = map[string]any{"ts": 172800, "at": obsT1}
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	defer server.Close()
	for _, count := range []string{"50", "40"} {
		key := marketCacheKey("overseas-index-ls", "SPX", "1d", count)
		marketDataCache.mu.Lock()
		delete(marketDataCache.items, key)
		marketDataCache.mu.Unlock()
		defer func(key string) {
			marketDataCache.mu.Lock()
			delete(marketDataCache.items, key)
			marketDataCache.mu.Unlock()
		}(key)
	}
	app := fiber.New()
	app.Get("/index/:code", marketOverseasIndexSeries(&Deps{RustEngine: server.URL}))
	read := func(count string) map[string]any {
		resp, err := app.Test(httptest.NewRequest("GET", "/index/SPX?timeframe=1d&count="+count, nil), testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		json.NewDecoder(resp.Body).Decode(&out)
		return out
	}
	first, plain := read("50"), read("40")
	if first["observed_at"] != obsT1 {
		t.Fatalf("receipt time not carried: %v", first["observed_at"])
	}
	if plain["observed_at"] != nil {
		t.Fatalf("time made up without evidence: %v", plain["observed_at"])
	}
	if hit := read("50"); hit["observed_at"] != obsT1 {
		t.Fatalf("cache hit changed the time: %v", hit["observed_at"])
	}
	failing = true
	for _, count := range []string{"50", "40"} {
		marketDataCache.mu.Lock()
		entry := marketDataCache.items[marketCacheKey("overseas-index-ls", "SPX", "1d", count)]
		entry.expiresAt = time.Now().Add(-time.Hour)
		marketDataCache.items[marketCacheKey("overseas-index-ls", "SPX", "1d", count)] = entry
		marketDataCache.mu.Unlock()
	}
	for i := 0; i < 2; i++ {
		down := read("50")
		if down["observed_at"] != obsT1 || down["stale_reason"] != "조회 실패 · 마지막 확인 "+obsT1 {
			t.Errorf("failure %d: %v / %v", i, down["observed_at"], down["stale_reason"])
		}
		unknown := read("40")
		if unknown["observed_at"] != nil || unknown["stale_reason"] != "조회 실패 · 마지막 확인 시각 미상" {
			t.Errorf("failure %d without evidence: %v / %v", i, unknown["observed_at"], unknown["stale_reason"])
		}
	}
}

// Astra R2.3: 같은 라벨의 종가 109@T1 응답 뒤에 더 일찍 관측한 105@T0 응답이 늦게 도착해도
// 정정값과 시각이 되돌아가지 않는다(다음 503 재생이 [100,109]@T1).
func TestIndexObservationLateChangedTailDoesNotOverwriteNewerCorrection(t *testing.T) {
	latest := obsBar(3, 109)
	read, _ := obsHistory(t, func(i int, in map[string]any) (int, map[string]any) {
		switch i {
		case 0:
			return 200, obsBody(in, "healthy", obsT1, obsA, latest)
		case 1:
			return 200, obsBody(in, "healthy", obsT0, obsA, obsB)
		}
		return 503, fiber.Map{"error": "fixture"}
	})
	read()
	_, second := read()
	obsSame(t, obsCloses(second, "candles"), 100, 105) // 이번 응답 자신의 값은 그대로 보인다
	if second["observed_at"] != obsT0 {
		t.Errorf("the older response's own time: %v", second["observed_at"])
	}
	_, down := read()
	obsSame(t, obsCloses(down, "display_bars"), 100, 109)
	if down["observed_at"] != obsT1 {
		t.Errorf("snapshot rolled back: %v", down["observed_at"])
	}
}

// Astra R2.4: 콜드 게이트웨이에서 코어가 [(A,101,받음),(B,105,저장분)] 을 주면 실제로 받은 이전 봉
// 정정은 스냅숏으로 남고(503 뒤에도 [101,105]) 최신 B 의 시각은 미상이다. 수신 0건 재생은 여전히 스냅숏 없음.
func TestIndexObservationColdEarlierReceiptKeepsTheCorrectionWithUnknownTime(t *testing.T) {
	read, _ := obsHistory(t, func(i int, in map[string]any) (int, map[string]any) {
		if i > 0 {
			return 503, fiber.Map{"error": "fixture"}
		}
		a, b := obsFlag(obsBar(2, 101), true), obsFlag(obsB, false)
		out := obsBody(in, "query_failed", "", a, b)
		out["display_bars"] = []chartCacheBar{a, b}
		return 200, out
	})
	_, first := read()
	obsSame(t, obsCloses(first, "candles"), 101, 105)
	if first["observed_at"] != nil || first["stale_reason"] != "조회 실패 · 마지막 확인 시각 미상" {
		t.Errorf("first: %v / %v", first["observed_at"], first["stale_reason"])
	}
	status, down := read()
	obsSame(t, obsCloses(down, "display_bars"), 101, 105)
	if status != 200 || down["observed_at"] != nil || down["stale_reason"] != "조회 실패 · 마지막 확인 시각 미상" {
		t.Errorf("replay: %d %v / %v", status, down["observed_at"], down["stale_reason"])
	}
}

// Astra R2.3/R3: count 로 잘린 앞 행만 증거가 있으면 유지하는 두 봉의 시각은 T0 그대로.
func TestIndexObservationCountCutsOffOnlyTheReceivedRow(t *testing.T) {
	c := obsBar(4, 110)
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls > 2 {
			w.WriteHeader(503)
			return
		}
		var in map[string]any
		json.NewDecoder(r.Body).Decode(&in)
		body := obsBody(in, "healthy", obsT0, obsA, obsB, c)
		if calls == 2 {
			body = obsBody(in, "query_failed", "", obsA, obsB, c)
			body["latest_received"] = map[string]any{"ts": obsA.Candle.Ts, "at": obsT1}
		}
		json.NewEncoder(w).Encode(body)
	}))
	defer server.Close()
	key := marketCacheKey("overseas-index-history", "SPX", "1d", "20250902", "20250904", "2")
	resetIndexObservation(key)
	t.Cleanup(func() { resetIndexObservation(key) })
	app := fiber.New()
	app.Get("/index/:code", marketOverseasIndexSeries(&Deps{RustEngine: server.URL}))
	for i := 0; i < 3; i++ {
		resp, err := app.Test(httptest.NewRequest("GET", "/index/SPX?timeframe=1d&from=20250902&to=20250904&count=2", nil), testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		var body map[string]any
		json.NewDecoder(resp.Body).Decode(&body)
		resp.Body.Close()
		field := "candles"
		if i == 2 {
			field = "display_bars"
		}
		obsSame(t, obsCloses(body, field), 105, 110)
		if i > 0 && body["observed_at"] != obsT0 {
			t.Errorf("response %d: %v", i, body["observed_at"])
		}
	}
}

// Astra r6 B1·B2: 동일 키의 동시 요청이 역순 완료될 때
// 1) 기본 경로의 60초 TTL 캐시와 실패 스냅숏이 같은 채택 결정을 공유해 옛 응답으로 되돌아가지 않고,
// 2) 초 단위 동률 시각에서도 먼저 시작한 요청이 나중 요청을 덮지 않으며,
// 3) 콜드 history에서 이전 봉 정정이 먼저 도착한 뒤 옛 요청이 늦게 끝나도 A=101 정정을 유지하고
//    동일한 최신 봉(B=105)만 과거 확인 시각을 되찾는다(최신 봉 값이 다르면 시각을 물려주지 않음).
func TestIndexObservationReorderedResponsesDoNotRevertCorrections(t *testing.T) {
	cases := []struct {
		name               string
		history            bool
		sameSecond         bool
		changedNewestInNew bool
	}{
		{name: "default"},
		{name: "default_equal_wire_seconds", sameSecond: true},
		{name: "history_cold_earlier_correction", history: true},
		{name: "history_cold_changed_newest_keeps_unknown_time", history: true, changedNewestInNew: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := "/index/SPX?timeframe=1d&count=50"
			key := marketCacheKey("overseas-index-ls", "SPX", "1d", "50")
			if tc.history {
				path += "&from=20250902&to=20250904"
				key = marketCacheKey("overseas-index-history", "SPX", "1d", "20250902", "20250904", "50")
			}
			resetIndexObservation(key)
			t.Cleanup(func() { resetIndexObservation(key) })

			var calls atomic.Int32
			oldEntered, releaseOld := make(chan struct{}), make(chan struct{})
			core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				i := calls.Add(1)
				if i > 2 {
					http.Error(w, "fixture", http.StatusServiceUnavailable)
					return
				}
				if i == 1 {
					close(oldEntered)
					<-releaseOld
				}
				w.Header().Set("Content-Type", "application/json")
				if tc.history {
					var in map[string]any
					json.NewDecoder(r.Body).Decode(&in)
					out := obsBody(in, "healthy", obsT0, obsA, obsB)
					if i == 2 {
						newest := obsB
						if tc.changedNewestInNew {
							newest = obsBar(3, 108)
						}
						out = obsBody(in, "query_failed", "", obsFlag(obsBar(2, 101), true), obsFlag(newest, false))
					}
					json.NewEncoder(w).Encode(out)
					return
				}
				latest, at := obsBar(3, 105), obsT0
				if i == 2 {
					latest, at = obsBar(3, 109), obsT1
				}
				if tc.sameSecond {
					at = obsT0
				}
				json.NewEncoder(w).Encode(fiber.Map{
					"candles":         []any{obsA.Candle, latest.Candle},
					"latest_received": fiber.Map{"ts": latest.Candle.Ts, "at": at},
				})
			}))
			defer core.Close()

			app := fiber.New()
			app.Get("/index/:code", marketOverseasIndexSeries(&Deps{RustEngine: core.URL}))
			read := func() map[string]any {
				resp, err := app.Test(httptest.NewRequest("GET", path, nil), testWaitLimitMS(t))
				if err != nil {
					t.Errorf("route error: %v", err)
					return nil
				}
				defer resp.Body.Close()
				var out map[string]any
				if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
					t.Error(err)
				}
				return out
			}

			oldDone := make(chan map[string]any, 1)
			go func() { oldDone <- read() }()
			<-oldEntered
			newer := read()
			close(releaseOld)
			older := <-oldDone

			// The delayed older request itself still gets its own payload and confirmation time.
			if older["observed_at"] != obsT0 {
				t.Errorf("older own observed_at=%v want %s", older["observed_at"], obsT0)
			}
			if !tc.history {
				wantAt := obsT1
				if tc.sameSecond {
					wantAt = obsT0
				}
				if newer["observed_at"] != wantAt {
					t.Errorf("newer observed_at=%v want %s", newer["observed_at"], wantAt)
				}
				hit := read()
				obsSame(t, obsCloses(hit, "candles"), 100, 109)
				if hit["observed_at"] != wantAt || calls.Load() != 2 {
					t.Errorf("TTL hit regressed: closes=%v at=%v calls=%d", obsCloses(hit, "candles"), hit["observed_at"], calls.Load())
				}
				marketDataCache.mu.Lock()
				e := marketDataCache.items[key]
				e.expiresAt = time.Now().Add(-time.Second)
				marketDataCache.items[key] = e
				marketDataCache.mu.Unlock()

				down := read()
				obsSame(t, obsCloses(down, "display_bars"), 100, 109)
				if down["observed_at"] != wantAt {
					t.Errorf("503 replay observed_at=%v want %s", down["observed_at"], wantAt)
				}
				return
			}

			down := read()
			if tc.changedNewestInNew {
				obsSame(t, obsCloses(down, "display_bars"), 101, 108)
				if down["observed_at"] != nil || down["stale_reason"] != "조회 실패 · 마지막 확인 시각 미상" {
					t.Errorf("changed newest bar inherited older time: at=%v reason=%v", down["observed_at"], down["stale_reason"])
				}
				return
			}
			obsSame(t, obsCloses(down, "display_bars"), 101, 105)
			if down["observed_at"] != obsT0 {
				t.Errorf("identical newest bar lost confirmation time: at=%v", down["observed_at"])
			}
		})
	}
}
