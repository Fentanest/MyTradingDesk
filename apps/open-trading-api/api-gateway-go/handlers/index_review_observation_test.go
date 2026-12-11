package handlers

// 지수 마지막 확인 시각 — 정식 검수(RV-WTS-UNCOVER-INDEX)·Astra 설계(ASTRA-R2-DESIGN-20261128)의 판별 시험.
// 시각의 주어는 화면에 남는 최신 봉 한 개: 그 봉의 값을 이번 호출에서 증권사 응답으로 받았다고
// 코어가 말할 때(latest_received)만 그 시각을 기록한다. 이전 봉의 정정은 반영하되 최신 봉 시각은 유지.
import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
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

// 코어 응답 본문. evidenceAt != "" 이면 최신 봉을 포함한 양성 응답으로 명시(행별 boolean 미설정 행은 true)하고
// 기본 작성 순번(core_epoch=1, serial=1)을 붙인다. evidenceAt == "" 이면 넘긴 행의 ProviderReceived 상태를 그대로 보존한다.
func obsBody(in map[string]any, health string, evidenceAt string, bars ...chartCacheBar) map[string]any {
	if bars == nil {
		bars = []chartCacheBar{}
	}
	copied := make([]chartCacheBar, len(bars))
	copy(copied, bars)
	if evidenceAt != "" && len(copied) > 0 {
		for i := range copied {
			if copied[i].ProviderReceived == nil {
				copied[i] = obsFlag(copied[i], true)
			}
		}
	}
	out := map[string]any{"key": in["key"], "as_of": in["as_of"], "source": "LS", "health": health, "verified": health == "healthy", "bars": copied}
	if health == "query_failed" {
		out["reason"] = "fixture_provider_failure"
	}
	if evidenceAt != "" && len(copied) > 0 {
		out["latest_received"] = map[string]any{"ts": copied[len(copied)-1].Candle.Ts, "at": evidenceAt}
		out["observation_revision"] = map[string]any{"core_epoch": 1, "serial": 1}
	}
	return out
}

func obsRev(out map[string]any, epoch, serial uint64) map[string]any {
	out["observation_revision"] = map[string]any{"core_epoch": epoch, "serial": serial}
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

// 창 안 이전 봉 A 만 101 로 정정 수신(A=true, B=false, 유효 순번), 최신 B=105 는 저장분 → 정정값은 반영(새 응답·503 재생 모두 [101,105]), B 시각 T0.
func TestIndexObservationEarlierBarCorrectionKeepsNewestBarTime(t *testing.T) {
	corrected := obsFlag(obsBar(2, 101), true)
	_, second, third := obsScenario(t, func(in map[string]any) map[string]any {
		return obsRev(obsBody(in, "query_failed", "", corrected, obsFlag(obsB, false)), 1, 2)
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
	for _, forming := range []bool{false, true} {
		name := "closed"
		if forming {
			name = "forming"
		}
		t.Run(name, func(t *testing.T) {
			barB := obsB
			if forming {
				barB.State = "Forming"
				barB.Settlement = time.Now().Add(48 * time.Hour).Unix()
			}
			_, second, third := obsScenario(t, func(in map[string]any) map[string]any {
				return obsRev(obsBody(in, "query_failed", obsT1, obsFlag(obsA, false), obsFlag(barB, true)), 1, 2)
			})
			if second["observed_at"] != obsT1 || second["stale_reason"] != "조회 실패 · 마지막 확인 "+obsT1 {
				t.Errorf("immediate display: %v / %v", second["observed_at"], second["stale_reason"])
			}
			if third["observed_at"] != obsT1 {
				t.Errorf("replay time: %v", third["observed_at"])
			}
			if forming && len(asArray(third["forming_bars"])) != 1 {
				t.Errorf("forming marker lost on replay: %v", third)
			}
		})
	}
}

// 최신 봉의 값·라벨이 바뀌었는데 수신 근거가 없다(A=true 부분 수신, B=false 저장 끝 봉) → 다른 값에 T0 를 물려주지 않는다(시각 미상), 값 자체는 표시·보존.
// 동일 값 배열에 전 행 false 또는 전 행 nil 을 주면 즉시 자기 값은 보이고 503 은 이전 작성자 S0 로 돌아간다.
func TestIndexObservationChangedNewestBarWithoutEvidenceHasNoTime(t *testing.T) {
	changedValue, newLabel := obsBar(3, 999), obsBar(4, 105)
	for name, newest := range map[string]chartCacheBar{"value": changedValue, "label": newLabel} {
		t.Run(name+"_partial_writer", func(t *testing.T) {
			_, second, third := obsScenario(t, func(in map[string]any) map[string]any {
				return obsRev(obsBody(in, "healthy", "", obsFlag(obsA, true), obsFlag(newest, false)), 1, 2)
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
		for _, mode := range []string{"all_false", "all_nil"} {
			t.Run(name+"_"+mode+"_readonly", func(t *testing.T) {
				_, second, third := obsScenario(t, func(in map[string]any) map[string]any {
					if mode == "all_false" {
						return obsRev(obsBody(in, "healthy", "", obsFlag(obsA, false), obsFlag(newest, false)), 1, 2)
					}
					return obsBody(in, "healthy", "", obsA, newest)
				})
				obsSame(t, obsCloses(second, "candles"), 100, parseFloat64Loose(newest.Candle.Close))
				if second["observed_at"] != nil {
					t.Errorf("changed newest bar inherited T0 on immediate read: %v", second["observed_at"])
				}
				obsSame(t, obsCloses(third, "display_bars"), 100, 105)
				if third["observed_at"] != obsT0 {
					t.Errorf("read-only response overwrote S0: %v", third["observed_at"])
				}
			})
		}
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

// 보드 기본 경로(코어 저장 이력): 코어가 최신 봉의 첫 페이지 수신 시각을 말한다 → 응답·캐시 적중·실패 재생이 같은 시각 T1.
// 수신 증거(latest_received)가 없으면 시각을 만들지 않고 시각 미상으로 밝힌다. 다른 키(count)의 시각은 독립.
func TestIndexObservationDefaultPathCarriesCoreReceiptTime(t *testing.T) {
	failing, withEvidence := false, true
	var serial atomic.Uint64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if failing {
			w.WriteHeader(503)
			_, _ = w.Write([]byte(`{"code":"provider_throttled","message":"rate limited"}`))
			return
		}
		var in map[string]any
		json.NewDecoder(r.Body).Decode(&in)
		out := boardBody(in, []map[string]any{boardBar(nyMidnightUTC(2), 100, false, true), boardBar(nyMidnightUTC(1), 105, false, true)}, "healthy", true)
		out["observation_revision"] = map[string]any{"core_epoch": 1, "serial": serial.Add(1)}
		if withEvidence {
			out["latest_received"].(map[string]any)["at"] = obsT1
		} else {
			delete(out, "latest_received")
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	defer server.Close()
	for _, count := range []string{"50", "40"} {
		resetIndexObservation(marketCacheKey("overseas-index-ls", "SPX", "1d", count))
		defer resetIndexObservation(marketCacheKey("overseas-index-ls", "SPX", "1d", count))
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
	first := read("50")
	withEvidence = false
	plain := read("40")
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
		k := marketCacheKey("overseas-index-ls", "SPX", "1d", count)
		entry := marketDataCache.items[k]
		entry.expiresAt = time.Now().Add(-time.Hour)
		marketDataCache.items[k] = entry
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

// Astra R2.3: 같은 라벨의 종가 109@T1(rev 1,2) 응답 뒤에 더 이른 순번의 105@T0(rev 1,1) 응답이 늦게 도착해도
// 정정값과 시각이 되돌아가지 않는다(다음 503 재생이 [100,109]@T1).
func TestIndexObservationLateChangedTailDoesNotOverwriteNewerCorrection(t *testing.T) {
	latest := obsBar(3, 109)
	read, _ := obsHistory(t, func(i int, in map[string]any) (int, map[string]any) {
		switch i {
		case 0:
			return 200, obsRev(obsBody(in, "healthy", obsT1, obsA, latest), 1, 2)
		case 1:
			return 200, obsRev(obsBody(in, "healthy", obsT0, obsA, obsB), 1, 1)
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

// Astra R2.4: 콜드 게이트웨이에서 코어가 [(A,101,받음),(B,105,저장분)] 과 유효 순번을 주면 실제로 받은 이전 봉
// 정정은 스냅숏으로 남고(503 뒤에도 [101,105]) 최신 B 의 시각은 미상이다. 수신 0건 재생은 여전히 스냅숏 없음.
func TestIndexObservationColdEarlierReceiptKeepsTheCorrectionWithUnknownTime(t *testing.T) {
	read, _ := obsHistory(t, func(i int, in map[string]any) (int, map[string]any) {
		if i > 0 {
			return 503, fiber.Map{"error": "fixture"}
		}
		a, b := obsFlag(obsBar(2, 101), true), obsFlag(obsB, false)
		out := obsRev(obsBody(in, "query_failed", "", a, b), 1, 1)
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
//  1. 기본 경로의 60초 TTL 캐시와 실패 스냅숏이 같은 채택 결정을 공유해 옛 응답으로 되돌아가지 않고,
//  2. 초 단위 동률 시각에서도 먼저 시작한 요청이 나중 요청을 덮지 않으며,
//  3. 콜드 history에서 이전 봉 정정이 먼저 도착한 뒤 옛 요청이 늦게 끝나도 A=101 정정을 유지하고
//     동일한 최신 봉(B=105)만 과거 확인 시각을 되찾는다(최신 봉 값이 다르면 시각을 물려주지 않음).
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
					out := obsRev(obsBody(in, "healthy", obsT0, obsA, obsB), 1, 1)
					if i == 2 {
						newest := obsB
						if tc.changedNewestInNew {
							newest = obsBar(3, 108)
						}
						out = obsRev(obsBody(in, "query_failed", "", obsFlag(obsBar(2, 101), true), obsFlag(newest, false)), 1, 2)
					}
					json.NewEncoder(w).Encode(out)
					return
				}
				var in map[string]any
				json.NewDecoder(r.Body).Decode(&in)
				close, at := 105.0, obsT0
				if i == 2 {
					close, at = 109.0, obsT1
				}
				if tc.sameSecond {
					at = obsT0
				}
				out := boardBody(in, []map[string]any{boardBar(nyMidnightUTC(2), 100, false, true), boardBar(nyMidnightUTC(1), close, false, true)}, "healthy", true)
				out["latest_received"].(map[string]any)["at"] = at
				out["observation_revision"] = map[string]any{"core_epoch": 1, "serial": i}
				json.NewEncoder(w).Encode(out)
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

// Astra v2 표 1번(Opus N1 양방향): 순수 재생 P(전 행 false, bars+display_bars 및 display_only)와
// 실제 수신 X([100,109]@T1)가 P->X 및 X->P 어느 순서로 도착해도 P 전후 스냅숏(배열·순번·시각)은
// 불변이며 최종 503은 [100,109]@T1이다.
func TestIndexObservationV2OpusN1ReplayBothOrders(t *testing.T) {
	for _, replayForm := range []string{"bars_and_display", "display_only"} {
		for _, order := range []string{"P_then_X", "X_then_P"} {
			t.Run(replayForm+"_"+order, func(t *testing.T) {
				path := "/index/SPX?timeframe=1d&count=50&from=20250902&to=20250904"
				key := marketCacheKey("overseas-index-history", "SPX", "1d", "20250902", "20250904", "50")
				resetIndexObservation(key)
				t.Cleanup(func() { resetIndexObservation(key) })

				var calls atomic.Int32
				xEntered, releaseX := make(chan struct{}), make(chan struct{})
				core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					i := calls.Add(1)
					if i > 3 {
						http.Error(w, "fixture", http.StatusServiceUnavailable)
						return
					}
					var in map[string]any
					json.NewDecoder(r.Body).Decode(&in)
					w.Header().Set("Content-Type", "application/json")
					switch i {
					case 1:
						json.NewEncoder(w).Encode(obsRev(obsBody(in, "healthy", obsT0, obsA, obsB), 1, 1))
					case 2:
						// Request X started before P; hold X only when testing P_then_X.
						if order == "P_then_X" {
							close(xEntered)
							<-releaseX
						}
						json.NewEncoder(w).Encode(obsRev(obsBody(in, "healthy", obsT1, obsFlag(obsA, false), obsFlag(obsBar(3, 109), true)), 1, 2))
					case 3:
						pA, pB := obsFlag(obsA, false), obsFlag(obsB, false)
						out := obsBody(in, "query_failed", "")
						if replayForm == "bars_and_display" {
							out["bars"] = []chartCacheBar{pA, pB}
						}
						out["display_bars"] = []chartCacheBar{pA, pB}
						json.NewEncoder(w).Encode(out)
					}
				}))
				defer core.Close()

				app := fiber.New()
				app.Get("/index/:code", marketOverseasIndexSeries(&Deps{RustEngine: core.URL}))
				read := func() map[string]any {
					resp, err := app.Test(httptest.NewRequest("GET", path, nil), testWaitLimitMS(t))
					if err != nil {
						t.Fatalf("route error: %v", err)
					}
					defer resp.Body.Close()
					var out map[string]any
					if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
						t.Fatal(err)
					}
					return out
				}

				snap := func() indexSnapshot {
					indexObservations.Lock()
					defer indexObservations.Unlock()
					return indexObservations.items[key]
				}

				// Seed S0 = [100,105]@T0 rev(1,1).
				read()
				if s0 := snap(); s0.revision != (chartObservationRevision{1, 1}) || s0.observedAt != obsT0 {
					t.Fatalf("unexpected S0: %+v", s0)
				}

				if order == "P_then_X" {
					xDone := make(chan map[string]any, 1)
					go func() { xDone <- read() }()
					<-xEntered
					beforeP := snap()
					pResp := read()
					afterP := snap()
					if pResp["observed_at"] != obsT0 {
						t.Errorf("P before X should read known T0 for identical B=105: got %v", pResp["observed_at"])
					}
					if afterP.revision != beforeP.revision || afterP.observedAt != beforeP.observedAt || afterP.latest != beforeP.latest {
						t.Errorf("P mutated S0: before=%+v after=%+v", beforeP, afterP)
					}
					close(releaseX)
					xResp := <-xDone
					if xResp["observed_at"] != obsT1 {
						t.Errorf("X own observed_at=%v want %s", xResp["observed_at"], obsT1)
					}
				} else {
					xResp := read()
					if xResp["observed_at"] != obsT1 {
						t.Errorf("X own observed_at=%v want %s", xResp["observed_at"], obsT1)
					}
					beforeP := snap()
					pResp := read()
					afterP := snap()
					if pResp["observed_at"] != nil {
						t.Errorf("P after X has different newest bar 105 != 109, want nil observed_at, got %v", pResp["observed_at"])
					}
					if afterP.revision != beforeP.revision || afterP.observedAt != beforeP.observedAt || afterP.latest != beforeP.latest {
						t.Errorf("P mutated X snapshot: before=%+v after=%+v", beforeP, afterP)
					}
				}

				down := read()
				obsSame(t, obsCloses(down, "display_bars"), 100, 109)
				if down["observed_at"] != obsT1 || down["stale_reason"] != "조회 실패 · 마지막 확인 "+obsT1 {
					t.Errorf("503 after %s/%s: at=%v reason=%v", replayForm, order, down["observed_at"], down["stale_reason"])
				}
				if final := snap(); final.revision != (chartObservationRevision{1, 2}) {
					t.Errorf("final revision=%+v want {1 2}", final.revision)
				}
			})
		}
	}
}

// Astra v2 표 2번(콜드·구형·비정상): 전 행 nil(provider_bars=0/1, healthy/unverified), 혼합 누락,
// 반대 boolean/시각, 잘못된 ts, 불량 시각, 순번 누락, 순번만 높고 수신 0인 입력 모두 작성 권한 없음.
func TestIndexObservationV2LegacyAndMalformedAreReadOnly(t *testing.T) {
	newB := obsBar(3, 999)
	cases := []struct {
		name      string
		build     func(in map[string]any) map[string]any
		wantNowAt any // expected observed_at on immediate response (nil = absent)
		wantNowC  []float64
	}{
		{
			name: "legacy_all_nil_healthy_provider_bars_1",
			build: func(in map[string]any) map[string]any {
				out := obsBody(in, "healthy", "", obsA, newB)
				out["provider_bars"] = 1
				return out
			},
			wantNowAt: nil, wantNowC: []float64{100, 999},
		},
		{
			name: "legacy_all_nil_unverified_provider_bars_0",
			build: func(in map[string]any) map[string]any {
				out := obsBody(in, "unverified", "", obsA, obsB)
				out["provider_bars"] = 0
				return out
			},
			wantNowAt: obsT0, wantNowC: []float64{100, 105},
		},
		{
			name: "mixed_nil_and_true",
			build: func(in map[string]any) map[string]any {
				return obsRev(obsBody(in, "healthy", "", obsFlag(obsBar(2, 101), true), obsB), 1, 2)
			},
			wantNowAt: obsT0, wantNowC: []float64{101, 105},
		},
		{
			name: "contradictory_false_newest_with_latest_received",
			build: func(in map[string]any) map[string]any {
				out := obsRev(obsBody(in, "healthy", "", obsFlag(obsBar(2, 101), true), obsFlag(obsB, false)), 1, 2)
				out["latest_received"] = map[string]any{"ts": obsB.Candle.Ts, "at": obsT1}
				return out
			},
			wantNowAt: obsT0, wantNowC: []float64{101, 105},
		},
		{
			name: "wrong_ts_in_latest_received",
			build: func(in map[string]any) map[string]any {
				out := obsRev(obsBody(in, "healthy", "", obsFlag(obsBar(2, 101), true), obsFlag(obsB, true)), 1, 2)
				out["latest_received"] = map[string]any{"ts": obsA.Candle.Ts, "at": obsT1}
				return out
			},
			wantNowAt: obsT0, wantNowC: []float64{101, 105},
		},
		{
			name: "malformed_time_in_latest_received",
			build: func(in map[string]any) map[string]any {
				out := obsRev(obsBody(in, "healthy", "", obsFlag(obsBar(2, 101), true), obsFlag(newB, true)), 1, 2)
				out["latest_received"] = map[string]any{"ts": newB.Candle.Ts, "at": "not-a-time"}
				return out
			},
			wantNowAt: nil, wantNowC: []float64{101, 999},
		},
		{
			name: "missing_revision_transitional_shows_own_time_without_writing",
			build: func(in map[string]any) map[string]any {
				out := obsBody(in, "healthy", obsT1, obsFlag(obsA, true), obsFlag(newB, true))
				delete(out, "observation_revision")
				return out
			},
			wantNowAt: obsT1, wantNowC: []float64{100, 999},
		},
		{
			name: "high_revision_with_all_false_rows",
			build: func(in map[string]any) map[string]any {
				return obsRev(obsBody(in, "healthy", "", obsFlag(obsBar(2, 101), false), obsFlag(newB, false)), 1, 99)
			},
			wantNowAt: nil, wantNowC: []float64{101, 999},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, second, third := obsScenario(t, tc.build)
			obsSame(t, obsCloses(second, "candles"), tc.wantNowC...)
			if second["observed_at"] != tc.wantNowAt {
				t.Errorf("immediate observed_at=%v want %v", second["observed_at"], tc.wantNowAt)
			}
			obsSame(t, obsCloses(third, "display_bars"), 100, 105)
			if third["observed_at"] != obsT0 {
				t.Errorf("503 mutated S0: at=%v closes=%v", third["observed_at"], obsCloses(third, "display_bars"))
			}
		})
	}
}

// Astra v2 표 5번(진짜 작성자끼리의 순서): GW 시작 순서(X 먼저, Y 나중)와 무관하게 코어 확정 순번이
// 최종 정정을 결정한다. 두 부분 수신 작성자 모두 끝 봉 시각 근거가 없으며, Y->X 및 X->Y HTTP 전달 순서
// 모두에서 코어가 나중에 확정한 정정이 남고 반대 코어 순서 대조에서는 그 반대가 남는다.
func TestIndexObservationV2RealWritersFollowCoreRevisionNotGatewayOrder(t *testing.T) {
	for _, xAdoptedSecond := range []bool{true, false} {
		for _, releaseOrder := range []string{"Y_then_X", "X_then_Y"} {
			name := "core_Y_then_X_" + releaseOrder
			wantA := 102.0
			wantRev := chartObservationRevision{1, 11}
			if !xAdoptedSecond {
				name = "core_X_then_Y_" + releaseOrder
				wantA = 101.0
			}
			t.Run(name, func(t *testing.T) {
				path := "/index/SPX?timeframe=1d&count=50&from=20250902&to=20250904"
				key := marketCacheKey("overseas-index-history", "SPX", "1d", "20250902", "20250904", "50")
				resetIndexObservation(key)
				t.Cleanup(func() { resetIndexObservation(key) })

				var calls atomic.Int32
				xAtRelay, yAtRelay := make(chan struct{}), make(chan struct{})
				releaseX, releaseY := make(chan struct{}), make(chan struct{})
				core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					i := calls.Add(1)
					if i > 3 {
						http.Error(w, "fixture", http.StatusServiceUnavailable)
						return
					}
					var in map[string]any
					json.NewDecoder(r.Body).Decode(&in)
					w.Header().Set("Content-Type", "application/json")
					if i == 1 {
						json.NewEncoder(w).Encode(obsRev(obsBody(in, "healthy", obsT0, obsA, obsB), 1, 9))
						return
					}
					if i == 2 {
						// X started first at gateway
						close(xAtRelay)
						<-releaseX
						rev := uint64(11)
						if !xAdoptedSecond {
							rev = 10
						}
						json.NewEncoder(w).Encode(obsRev(obsBody(in, "query_failed", "", obsFlag(obsBar(2, 102), true), obsFlag(obsB, false)), 1, rev))
						return
					}
					// Y started second at gateway
					close(yAtRelay)
					<-releaseY
					rev := uint64(10)
					if !xAdoptedSecond {
						rev = 11
					}
					json.NewEncoder(w).Encode(obsRev(obsBody(in, "query_failed", "", obsFlag(obsBar(2, 101), true), obsFlag(obsB, false)), 1, rev))
				}))
				defer core.Close()

				app := fiber.New()
				app.Get("/index/:code", marketOverseasIndexSeries(&Deps{RustEngine: core.URL}))
				read := func() map[string]any {
					resp, err := app.Test(httptest.NewRequest("GET", path, nil), testWaitLimitMS(t))
					if err != nil {
						t.Fatalf("route error: %v", err)
					}
					defer resp.Body.Close()
					var out map[string]any
					json.NewDecoder(resp.Body).Decode(&out)
					return out
				}

				read() // seed S0 rev(1,9)
				xDone, yDone := make(chan map[string]any, 1), make(chan map[string]any, 1)
				go func() { xDone <- read() }()
				<-xAtRelay
				go func() { yDone <- read() }()
				<-yAtRelay

				if releaseOrder == "Y_then_X" {
					close(releaseY)
					<-yDone
					close(releaseX)
					<-xDone
				} else {
					close(releaseX)
					<-xDone
					close(releaseY)
					<-yDone
				}

				down := read()
				obsSame(t, obsCloses(down, "display_bars"), wantA, 105)
				if down["observed_at"] != obsT0 {
					t.Errorf("503 observed_at=%v want %s", down["observed_at"], obsT0)
				}
				indexObservations.Lock()
				gotRev := indexObservations.items[key].revision
				indexObservations.Unlock()
				if gotRev != wantRev {
					t.Errorf("snapshot revision=%+v want %+v", gotRev, wantRev)
				}
			})
		}
	}
}

// Astra v2 표 6번(시각 보강과 배열 순서 독립, 멱등·계약오류 무덮기, 부팅 세대 경계):
// r11 [101,105]@미상 뒤 r10 [100,105]@T0 -> [101,105]@T0·r11 유지(역순도 동일),
// 다른 끝 봉 보강 0, 동일 revision 재전송/다른 배열 두 번째 쓰기 0, 구 부팅 세대(epoch 1)는 신 세대(epoch 2) 보강 0.
func TestIndexObservationV2ClockEnrichmentAndIdempotency(t *testing.T) {
	t.Run("enrichment_both_orders_same_epoch", func(t *testing.T) {
		for _, r11First := range []bool{true, false} {
			key := marketCacheKey("overseas-index-history", "SPX", "v2-enrich", map[bool]string{true: "r11first", false: "r10first"}[r11First])
			resetIndexObservation(key)
			t.Cleanup(func() { resetIndexObservation(key) })

			b105 := indexCandle{Ts: obsB.Candle.Ts, Open: 105, High: 105, Low: 105, Close: 105, Volume: 5}
			r10 := historyObservationInput{
				snapshot: indexSnapshot{candles: []any{obsA.Candle, obsB.Candle}, latest: b105},
				bars:     []chartCacheBar{obsFlag(obsA, true), obsFlag(obsB, true)},
				rawLatestReceived: &struct {
					Ts int64  `json:"ts"`
					At string `json:"at"`
				}{Ts: obsB.Candle.Ts, At: obsT0},
				rawRevision: &chartObservationRevision{CoreEpoch: 1, Serial: 10},
			}
			r11 := historyObservationInput{
				snapshot:    indexSnapshot{candles: []any{obsBar(2, 101).Candle, obsB.Candle}, latest: b105},
				bars:        []chartCacheBar{obsFlag(obsBar(2, 101), true), obsFlag(obsB, false)},
				rawRevision: &chartObservationRevision{CoreEpoch: 1, Serial: 11},
			}
			if r11First {
				o1 := recordHistoryIndexObservation(key, r11)
				if !o1.wrote || o1.observedAt != "" || o1.revision != (chartObservationRevision{1, 11}) {
					t.Fatalf("r11 first: %+v", o1)
				}
				o2 := recordHistoryIndexObservation(key, r10)
				if o2.wrote || !o2.enriched || o2.observedAt != obsT0 || o2.revision != (chartObservationRevision{1, 11}) {
					t.Fatalf("r10 after r11: %+v", o2)
				}
			} else {
				recordHistoryIndexObservation(key, r10)
				o2 := recordHistoryIndexObservation(key, r11)
				if !o2.wrote || o2.observedAt != obsT0 || o2.revision != (chartObservationRevision{1, 11}) {
					t.Fatalf("r11 after r10: %+v", o2)
				}
			}
			down, ok := withLastIndexObservation(key, fiber.Map{})
			if !ok || down["observed_at"] != obsT0 {
				t.Fatalf("final replay: ok=%v down=%v", ok, down)
			}
			raw, _ := json.Marshal(down)
			var decoded map[string]any
			_ = json.Unmarshal(raw, &decoded)
			obsSame(t, obsCloses(decoded, "display_bars"), 101, 105)
		}
	})

	t.Run("older_serial_and_equal_revision_keep_snapshot", func(t *testing.T) {
		key := marketCacheKey("overseas-index-history", "SPX", "v2-idempotent")
		resetIndexObservation(key)
		t.Cleanup(func() { resetIndexObservation(key) })

		var logs bytes.Buffer
		writer := log.Writer()
		log.SetOutput(&logs)
		defer log.SetOutput(writer)

		b109 := obsBar(3, 109)
		seed := historyObservationInput{
			snapshot: indexSnapshot{candles: []any{obsBar(2, 101).Candle, b109.Candle}, latest: indexCandle(b109.Candle)},
			bars:     []chartCacheBar{obsFlag(obsBar(2, 101), true), obsFlag(b109, true)},
			rawLatestReceived: &struct {
				Ts int64  `json:"ts"`
				At string `json:"at"`
			}{Ts: b109.Candle.Ts, At: obsT0},
			rawRevision: &chartObservationRevision{CoreEpoch: 2, Serial: 5},
		}
		if o := recordHistoryIndexObservation(key, seed); !o.wrote || o.observedAt != obsT0 {
			t.Fatalf("seed: %+v", o)
		}

		older := historyObservationInput{
			snapshot: indexSnapshot{candles: []any{obsA.Candle, obsB.Candle}, latest: indexCandle(obsB.Candle)},
			bars:     []chartCacheBar{obsFlag(obsA, true), obsFlag(obsB, true)},
			rawLatestReceived: &struct {
				Ts int64  `json:"ts"`
				At string `json:"at"`
			}{Ts: obsB.Candle.Ts, At: obsT1},
			rawRevision: &chartObservationRevision{CoreEpoch: 2, Serial: 4},
		}
		if o := recordHistoryIndexObservation(key, older); o.wrote || o.enriched || o.revision != *seed.rawRevision {
			t.Fatalf("older serial changed snapshot: %+v", o)
		}

		conflict := seed
		conflict.snapshot.candles = []any{obsA.Candle, b109.Candle}
		conflict.bars = []chartCacheBar{obsFlag(obsA, true), obsFlag(b109, true)}
		laterEvidence := *seed.rawLatestReceived
		laterEvidence.At = obsT1
		conflict.rawLatestReceived = &laterEvidence
		if o := recordHistoryIndexObservation(key, conflict); o.wrote || o.enriched || o.revision != *seed.rawRevision {
			t.Fatalf("conflicting duplicate revision changed snapshot: %+v", o)
		}
		if lines := strings.TrimSpace(logs.String()); strings.Count(lines, "\n") != 0 ||
			!strings.Contains(lines, "contract error: duplicate revision (2,5) with differing bars for key="+key) {
			t.Fatalf("expected one contract warning, got %q", lines)
		}
		logs.Reset()
		if o := recordHistoryIndexObservation(key, seed); o.wrote || o.enriched || logs.Len() != 0 {
			t.Fatalf("idempotent duplicate: outcome=%+v log=%q", o, logs.String())
		}
		down, ok := withLastIndexObservation(key, fiber.Map{})
		if !ok || down["observed_at"] != obsT0 {
			t.Fatalf("unexpected replay after duplicates: %v", down)
		}
		raw, _ := json.Marshal(down)
		var decoded map[string]any
		_ = json.Unmarshal(raw, &decoded)
		obsSame(t, obsCloses(decoded, "display_bars"), 101, 109)

		// The replacement root corrects the earlier bar but did not receive the same newest bar.
		reset := conflict
		reset.bars = []chartCacheBar{obsFlag(obsA, true), obsFlag(b109, false)}
		reset.rawLatestReceived = nil
		reset.rawRevision = &chartObservationRevision{CoreEpoch: 1, Serial: 1}
		if o := recordHistoryIndexObservation(key, reset); !o.wrote || o.enriched || o.revision != *reset.rawRevision || o.observedAt != "" {
			t.Fatalf("epoch reset must replace the snapshot without inheriting the clock: %+v", o)
		}
		down, ok = withLastIndexObservation(key, fiber.Map{})
		if !ok || down["observed_at"] != nil || down["stale_reason"] != "조회 실패 · 마지막 확인 시각 미상" {
			t.Fatalf("unexpected replay after reset: %v", down)
		}
		raw, _ = json.Marshal(down)
		_ = json.Unmarshal(raw, &decoded)
		obsSame(t, obsCloses(decoded, "display_bars"), 100, 109)
	})
}

func TestIndexObservationRevisionErrorStaysInternal(t *testing.T) {
	const diagnostic = "observation_revision_unavailable"
	for _, tc := range []struct {
		health    string
		wantStale string
	}{
		{"query_failed", "조회 실패 · 마지막 확인 시각 미상"},
		{"gap", "시세 캐시 미확보: gap"},
	} {
		t.Run(tc.health, func(t *testing.T) {
			read, _ := obsHistory(t, func(_ int, in map[string]any) (int, map[string]any) {
				out := obsBody(in, tc.health, "", obsFlag(obsA, true))
				delete(out, "reason")
				out["observation_revision_error"] = diagnostic
				return 200, out
			})
			var decoded chartCacheResponse
			wire := `{"health":"` + tc.health + `","observation_revision_error":"` + diagnostic + `"}`
			if err := json.Unmarshal([]byte(wire), &decoded); err != nil || decoded.ObservationRevisionError != diagnostic {
				t.Fatalf("internal diagnostic was not decoded: %+v / %v", decoded, err)
			}
			if note := chartCacheNote(decoded); note != "시세 캐시 미확보: "+tc.health {
				t.Fatalf("chart cache note: %q", note)
			}
			if status, out := read(); status != 200 || out["stale_reason"] != tc.wantStale || out["observation_revision_error"] != nil {
				t.Fatalf("public response: status=%d body=%v", status, out)
			}
		})
	}
}

// Astra v2 표 5번(실제 Rust core-engine + 루프백 중계 + Go 핸들러 종단 시험) 및 7번(코어 재시작·키 격리):
// 실제 core-engine-rust 바이너리를 임시 DATA_ROOT + 루프백 가짜 LS 조정기에 연결하고,
// Go 핸들러와 실제 Rust /api/history-cache 사이에 루프백 중계를 두어
// 1) GW 요청 시작 순서(X 먼저, Y 나중), 2) 코어 permit 확정 순서(Y=101 먼저, X=102 나중),
// 3) HTTP 응답 방출 순서(Y->X 및 X->Y, 반대 코어 순서 대조 포함)를 독립 제어한다.
// 이어서 같은 DATA_ROOT에서의 코어 재기동과 새 DATA_ROOT의 epoch 1 재시작을 검증한다.
func TestIndexObservationV2RealRustCoreAndGatewayRelay(t *testing.T) {
	rustDir, err := filepath.Abs("../../core-engine-rust")
	if err != nil {
		t.Fatal(err)
	}
	// Use the same artifact directory as an isolated prebuild. Cargo still
	// checks freshness before the test starts the real core binary.
	target := os.Getenv("CARGO_TARGET_DIR")
	if !filepath.IsAbs(target) {
		if target == "" {
			target = "target"
		}
		target = filepath.Join(rustDir, target)
	}
	binPath := filepath.Join(target, "debug", "core-engine-rust")
	if cargo, lookErr := exec.LookPath("cargo"); lookErr == nil {
		ctx, cancel := context.WithTimeout(context.Background(), testWaitLimit(t))
		defer cancel()
		cmd := exec.CommandContext(ctx, cargo, "build", "--offline", "--locked", "-j", "4", "--target-dir", target, "--bin", "core-engine-rust")
		cmd.Dir = rustDir
		if out, buildErr := cmd.CombinedOutput(); buildErr != nil {
			t.Fatalf("cargo build core-engine-rust failed: %v\n%s", buildErr, out)
		}
	} else if _, statErr := os.Stat(binPath); statErr != nil {
		t.Skip("core-engine-rust binary and cargo unavailable in this environment")
	}

	tmpDir := t.TempDir()
	dataRoot := filepath.Join(tmpDir, "data")
	if err := os.MkdirAll(dataRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	secretFile := filepath.Join(tmpDir, "ls-secret")
	if err := os.WriteFile(secretFile, bytes.Repeat([]byte("x"), 32), 0o600); err != nil {
		t.Fatal(err)
	}
	policySrc := filepath.Join(rustDir, "..", "contracts", "temporary-order-policy.json")
	policyDst := filepath.Join(tmpDir, "temporary-order-policy.json")
	policyBytes, err := os.ReadFile(policySrc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(policyDst, policyBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	// Fake LS coordinator:
	// phase 0: seed S0 = [20250902:100, 20250903:105] (t3518 prices are scaled x100)
	// phase 1: partial receipt A=101 (page 1 has 20250902@1.01 tr_cont=Y, page 2 returns 503)
	// phase 2: partial receipt A=102 (page 1 has 20250902@1.02 tr_cont=Y, page 2 returns 503)
	// phase 3: partial receipt A=103 (same data root after core restart)
	// phase 4: partial receipt A=104 (new data root after core restart)
	var phase atomic.Int32
	coord := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		json.NewDecoder(r.Body).Decode(&req)
		block := asMap(asMap(req["body"])["t3518InBlock"])
		ctsDate := asString(block["cts_date"])
		p := phase.Load()
		w.Header().Set("Content-Type", "application/json")
		if p == 0 {
			json.NewEncoder(w).Encode(map[string]any{
				"status": 200, "headers": map[string]any{"tr_cont": "N"},
				"payload": map[string]any{
					"rsp_cd": "00000", "t3518OutBlock": map[string]any{"cts_date": ""},
					"t3518OutBlock1": []any{
						map[string]any{"date": "20250903", "open": "1.05", "high": "1.05", "low": "1.05", "price": "1.05", "volume": "5"},
						map[string]any{"date": "20250902", "open": "1.00", "high": "1.00", "low": "1.00", "price": "1.00", "volume": "5"},
					},
				},
				"sent_at": "fixture", "attempts": 1, "result": "success", "outcome_unknown": false, "error": nil,
			})
			return
		}
		if ctsDate != "" {
			json.NewEncoder(w).Encode(map[string]any{
				"status": 503, "headers": map[string]any{}, "payload": map[string]any{"rsp_cd": "99999"},
				"sent_at": "fixture", "attempts": 1, "result": "error", "outcome_unknown": false, "error": "fixture_page2_fail",
			})
			return
		}
		price := map[int32]string{1: "1.01", 2: "1.02", 3: "1.03", 4: "1.04"}[p]
		json.NewEncoder(w).Encode(map[string]any{
			"status": 200, "headers": map[string]any{"tr_cont": "Y", "tr_cont_key": "next"},
			"payload": map[string]any{
				"rsp_cd": "00000", "t3518OutBlock": map[string]any{"cts_date": "20250902", "cts_time": "000001"},
				"t3518OutBlock1": []any{
					map[string]any{"date": "20250902", "open": price, "high": price, "low": price, "price": price, "volume": "5"},
				},
			},
			"sent_at": "fixture", "attempts": 1, "result": "success", "outcome_unknown": false, "error": nil,
		})
	}))
	defer coord.Close()

	startCore := func(name, dataRoot string) (*exec.Cmd, string) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		port := ln.Addr().(*net.TCPAddr).Port
		ln.Close()
		cmd := exec.Command(binPath)
		cmd.Dir = tmpDir
		cmd.Env = []string{
			"PATH=" + os.Getenv("PATH"),
			"DATA_ROOT=" + dataRoot,
			"PORT=" + strconv.Itoa(port),
			"RUST_LOG=warn",
			"TEMPORARY_ORDER_POLICY_FILE=" + policyDst,
			"LS_COORDINATOR_URL=" + coord.URL,
			"LS_COORDINATOR_AUTH_SECRET_FILE=" + secretFile,
			"LS_COORDINATOR_INGESTION_AUTH_SECRET_FILE=" + filepath.Join(tmpDir, "missing"),
			"API_GATEWAY_INTERNAL_URL=http://127.0.0.1:9",
			"CONTEXT_SERVICE_URL=http://127.0.0.1:9",
			"HTTP_PROXY=http://127.0.0.1:9",
			"HTTPS_PROXY=http://127.0.0.1:9",
			"NO_PROXY=127.0.0.1,localhost",
			"TOKIO_WORKER_THREADS=2",
		}
		logFile, err := os.Create(filepath.Join(tmpDir, name+".log"))
		if err != nil {
			t.Fatal(err)
		}
		cmd.Stdout = logFile
		cmd.Stderr = logFile
		if err := cmd.Start(); err != nil {
			logFile.Close()
			t.Fatal(err)
		}
		baseURL := "http://127.0.0.1:" + strconv.Itoa(port)
		t.Cleanup(func() {
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
				_, _ = cmd.Process.Wait()
			}
			logFile.Close()
		})
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			resp, err := http.Get(baseURL + "/health/live")
			if err == nil {
				resp.Body.Close()
				if resp.StatusCode == 200 {
					return cmd, baseURL
				}
			}
			time.Sleep(50 * time.Millisecond)
		}
		logBytes, _ := os.ReadFile(filepath.Join(tmpDir, name+".log"))
		t.Fatalf("core %s did not become ready: %s", name, logBytes)
		return nil, ""
	}

	coreCmd1, coreURL1 := startCore("core1", dataRoot)
	var currentCoreURL atomic.Value
	currentCoreURL.Store(coreURL1)

	forwardToCore := func(rawBody []byte) (int, []byte) {
		req, _ := http.NewRequest(http.MethodPost, currentCoreURL.Load().(string)+"/api/history-cache", bytes.NewReader(rawBody))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return 503, []byte(`{"error":"relay"}`)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, b
	}

	// Run both HTTP response release orders (Y_then_X and X_then_Y) with GW starting X before Y
	// while relay forwards Y to real Rust core first (phase 1 -> A=101, lower rev) and X second (phase 2 -> A=102, higher rev),
	// plus the opposite core adoption order control (X forwarded first -> A=102, Y second -> A=101, so A=101 wins).
	for _, tc := range []struct {
		name           string
		xAdoptedSecond bool
		releaseOrder   string
		wantA          float64
	}{
		{"core_Y_then_X_release_Y_then_X", true, "Y_then_X", 102},
		{"core_Y_then_X_release_X_then_Y", true, "X_then_Y", 102},
		{"core_X_then_Y_opposite_order", false, "Y_then_X", 101},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := "/index/SPX?timeframe=1d&count=50&from=20250902&to=20250903"
			key := marketCacheKey("overseas-index-history", "SPX", "1d", "20250902", "20250903", "50")
			resetIndexObservation(key)
			t.Cleanup(func() { resetIndexObservation(key) })

			var relayCalls atomic.Int32
			xEntered, yEntered := make(chan struct{}), make(chan struct{})
			firstCoreDone := make(chan struct{})
			secondCoreDone := make(chan struct{})
			releaseXResp, releaseYResp := make(chan struct{}), make(chan struct{})
			xReleased, yReleased := false, false
			unlockAll := func() {
				if !xReleased {
					xReleased = true
					close(releaseXResp)
				}
				if !yReleased {
					yReleased = true
					close(releaseYResp)
				}
			}
			var revY, revX chartObservationRevision

			relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				n := relayCalls.Add(1)
				if n > 3 {
					http.Error(w, "down", http.StatusServiceUnavailable)
					return
				}
				if n == 1 {
					phase.Store(0)
					status, out := forwardToCore(raw)
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(status)
					w.Write(out)
					return
				}
				if n == 2 {
					// X started FIRST at gateway.
					close(xEntered)
					if tc.xAdoptedSecond {
						<-firstCoreDone
					}
					phase.Store(2) // A=102
					status, out := forwardToCore(raw)
					var decoded chartCacheResponse
					_ = json.Unmarshal(out, &decoded)
					if decoded.LatestReceived != nil || decoded.ObservationRevision == nil {
						t.Errorf("X partial receipt contract mismatch: latest=%v rev=%v body=%s", decoded.LatestReceived, decoded.ObservationRevision, out)
					} else {
						revX = *decoded.ObservationRevision
					}
					if tc.xAdoptedSecond {
						close(secondCoreDone)
					} else {
						close(firstCoreDone)
						<-secondCoreDone
					}
					<-releaseXResp
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(status)
					w.Write(out)
					return
				}
				// Y started SECOND at gateway.
				close(yEntered)
				if !tc.xAdoptedSecond {
					<-firstCoreDone
				}
				phase.Store(1) // A=101
				status, out := forwardToCore(raw)
				var decoded chartCacheResponse
				_ = json.Unmarshal(out, &decoded)
				if decoded.LatestReceived != nil || decoded.ObservationRevision == nil {
					t.Errorf("Y partial receipt contract mismatch: latest=%v rev=%v body=%s", decoded.LatestReceived, decoded.ObservationRevision, out)
				} else {
					revY = *decoded.ObservationRevision
				}
				if tc.xAdoptedSecond {
					close(firstCoreDone)
					<-secondCoreDone
				} else {
					close(secondCoreDone)
				}
				<-releaseYResp
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(status)
				w.Write(out)
			}))
			defer func() {
				unlockAll()
				relay.Close()
			}()

			app := fiber.New()
			app.Get("/index/:code", marketOverseasIndexSeries(&Deps{RustEngine: relay.URL}))
			read := func() map[string]any {
				resp, err := app.Test(httptest.NewRequest("GET", path, nil), 15000)
				if err != nil {
					t.Fatalf("route error: %v", err)
				}
				defer resp.Body.Close()
				var out map[string]any
				json.NewDecoder(resp.Body).Decode(&out)
				return out
			}

			seed := read()
			seedT0 := asString(seed["observed_at"])
			if seedT0 == "" {
				t.Fatalf("real core seed did not yield observed_at: %v", seed)
			}

			xDone, yDone := make(chan map[string]any, 1), make(chan map[string]any, 1)
			go func() { xDone <- read() }()
			<-xEntered
			go func() { yDone <- read() }()
			<-yEntered
			<-secondCoreDone

			wantRev := revX
			if tc.xAdoptedSecond {
				if cmpObservationRevision(revX, revY) <= 0 {
					t.Fatalf("real core revisions did not follow core Y->X order: revY=%+v revX=%+v", revY, revX)
				}
			} else {
				wantRev = revY
				if cmpObservationRevision(revY, revX) <= 0 {
					t.Fatalf("real core revisions did not follow core X->Y order: revX=%+v revY=%+v", revX, revY)
				}
			}
			if tc.releaseOrder == "Y_then_X" {
				yReleased = true
				close(releaseYResp)
				<-yDone
				xReleased = true
				close(releaseXResp)
				<-xDone
			} else {
				xReleased = true
				close(releaseXResp)
				<-xDone
				yReleased = true
				close(releaseYResp)
				<-yDone
			}

			down := read()
			obsSame(t, obsCloses(down, "display_bars"), tc.wantA, 105)
			if down["observed_at"] != seedT0 {
				t.Errorf("503 observed_at=%v want seedT0=%s", down["observed_at"], seedT0)
			}
			indexObservations.Lock()
			gotRev := indexObservations.items[key].revision
			indexObservations.Unlock()
			if gotRev != wantRev {
				t.Errorf("final revision=%+v want=%+v", gotRev, wantRev)
			}
		})
	}

	// Restart on the same data root first to obtain an epoch-2 snapshot.
	_ = coreCmd1.Process.Kill()
	_, _ = coreCmd1.Process.Wait()
	coreCmd2, coreURL2 := startCore("core2", dataRoot)
	currentCoreURL.Store(coreURL2)

	t.Run("core_restart_with_replacement_data_root_restarts_snapshot", func(t *testing.T) {
		path50 := "/index/SPX?timeframe=1d&count=50&from=20250902&to=20250903"
		path20 := "/index/SPX?timeframe=1d&count=20&from=20250902&to=20250903"
		key50 := marketCacheKey("overseas-index-history", "SPX", "1d", "20250902", "20250903", "50")
		key20 := marketCacheKey("overseas-index-history", "SPX", "1d", "20250902", "20250903", "20")
		resetIndexObservation(key50)
		resetIndexObservation(key20)
		t.Cleanup(func() { resetIndexObservation(key50); resetIndexObservation(key20) })

		var logs bytes.Buffer
		writer := log.Writer()
		log.SetOutput(&logs)
		defer log.SetOutput(writer)

		var n atomic.Int32
		relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch n.Add(1) {
			case 1:
				phase.Store(0) // A=100, B=105, confirmed newest.
			case 2:
				phase.Store(3) // A=103, same epoch and cached B.
			case 3:
				phase.Store(4) // Fresh root receives only A=104.
			default:
				http.Error(w, "down", http.StatusServiceUnavailable)
				return
			}
			raw, _ := io.ReadAll(r.Body)
			status, out := forwardToCore(raw)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			w.Write(out)
		}))
		defer relay.Close()

		app := fiber.New()
		app.Get("/index/:code", marketOverseasIndexSeries(&Deps{RustEngine: relay.URL}))
		read := func(p string) (int, map[string]any) {
			resp, err := app.Test(httptest.NewRequest("GET", p, nil), 15000)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			var out map[string]any
			json.NewDecoder(resp.Body).Decode(&out)
			return resp.StatusCode, out
		}

		status, seed := read(path50)
		seedAt := asString(seed["observed_at"])
		if status != 200 || seedAt == "" {
			t.Fatalf("core2 seed: status=%d body=%v", status, seed)
		}
		obsSame(t, obsCloses(seed, "candles"), 100, 105)
		status, partial := read(path50)
		if status != 200 || partial["observed_at"] != seedAt {
			t.Fatalf("core2 partial: status=%d body=%v", status, partial)
		}
		obsSame(t, obsCloses(partial, "candles"), 103, 105)
		indexObservations.Lock()
		prev := indexObservations.items[key50]
		indexObservations.Unlock()
		if prev.revision != (chartObservationRevision{CoreEpoch: 2, Serial: 2}) {
			t.Fatalf("expected core2 revision (2,2), got %+v", prev.revision)
		}

		_ = coreCmd2.Process.Kill()
		_, _ = coreCmd2.Process.Wait()
		replacementRoot := filepath.Join(tmpDir, "replacement-data")
		if err := os.Mkdir(replacementRoot, 0o700); err != nil {
			t.Fatal(err)
		}
		_, coreURL3 := startCore("core3", replacementRoot)
		currentCoreURL.Store(coreURL3)
		status, fresh := read(path50)
		if status != 200 {
			t.Fatalf("replacement core: status=%d body=%v", status, fresh)
		}
		obsSame(t, obsCloses(fresh, "candles"), 104)

		status, down50 := read(path50)
		obsSame(t, obsCloses(down50, "display_bars"), 104)
		indexObservations.Lock()
		rev50 := indexObservations.items[key50].revision
		indexObservations.Unlock()
		if status != 200 || rev50 != (chartObservationRevision{CoreEpoch: 1, Serial: 1}) {
			t.Fatalf("expected 503 restoration from replacement core (1,1): status=%d rev=%+v body=%v", status, rev50, down50)
		}
		if got := strings.Count(logs.String(), "core epoch reset: key="+key50+" prev=(2,2) next=(1,1)"); got != 1 {
			t.Fatalf("expected one core epoch reset diagnostic, got %d: %q", got, logs.String())
		}
		// Different count key must stay isolated (no snapshot copied from count=50).
		status20, down20 := read(path20)
		if status20 != 503 || len(asArray(down20["display_bars"])) != 0 {
			t.Errorf("count=20 leaked count=50 snapshot: status=%d body=%v", status20, down20)
		}
	})
}
