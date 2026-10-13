package main

import (
	"encoding/json"
	"math/rand"
	"regexp"
	"testing"
	"time"
)

// candleListAfterFlush 는 Lua 스크립트(candleFlushScript)와 **같은 순서**로 규칙을
// 적용하는 시뮬레이터다: 판정(append/update/stale) → 시간 컷오프 → 하드캡.
// Redis 없이 합성 의미를 고정 입력으로 검증하기 위한 것이고, 판정·트림은 실제
// 프로덕션 함수(candleWriteMode / candleTrimIndex / candleCutoff)를 그대로 호출한다.
func candleListAfterFlush(list []minuteBar, bar minuteBar) []minuteBar {
	var tail *int64
	if n := len(list); n > 0 {
		tail = &list[n-1].Ts
	}
	switch candleWriteMode(tail, bar.Ts) {
	case candleWriteStale:
		return list
	case candleWriteUpdate:
		list = append([]minuteBar(nil), list...)
		list[len(list)-1] = bar
	default:
		list = append(append([]minuteBar(nil), list...), bar)
	}
	ts := make([]int64, len(list))
	for i, b := range list {
		ts[i] = b.Ts
	}
	// 시뮬레이터는 "봉이 자기 시각에 도착했다"는 정상 경로를 재현한다(now = bar.Ts).
	// 그래야 컷오프 클램프가 개입하지 않아 창 규약만 검사된다.
	list = list[candleTrimIndex(ts, candleCutoff(bar.Ts, time.Unix(bar.Ts, 0))):]
	if len(list) > candleMaxBars {
		list = list[len(list)-candleMaxBars:]
	}
	return list
}

func barsEveryMinute(start time.Time, n int, sess string) []minuteBar {
	out := make([]minuteBar, 0, n)
	for i := 0; i < n; i++ {
		ts := start.Add(time.Duration(i) * time.Minute).Unix()
		out = append(out, minuteBar{Ts: ts, Open: 1, High: 1, Low: 1, Cls: 1, Vol: 1, Sess: sess})
	}
	return out
}

func tsOf(bars []minuteBar) []int64 {
	out := make([]int64, len(bars))
	for i, b := range bars {
		out[i] = b.Ts
	}
	return out
}

// ── 보관 창이 실제 세션을 덮는가 ────────────────────────────────────────────

// 국장 하루(08:00~19:59 KST = 720분)가 통째로 살아남아야 한다.
// 480봉 캡이던 시절 실측: 005930 이 11:41 부터만 남아 08:00~11:40 이 유실됐다.
func TestRetentionCoversFullKrxSession(t *testing.T) {
	bars := barsEveryMinute(time.Date(2026, 8, 7, 8, 0, 0, 0, kstZone), 720, "regular")
	last := bars[len(bars)-1].Ts
	if got := candleTrimIndex(tsOf(bars), candleCutoff(last, time.Unix(last, 0))); got != 0 {
		t.Fatalf("국장 720분 중 %d봉이 잘렸다 — 아침이 사라진다", got)
	}
	if len(bars) > candleMaxBars {
		t.Fatalf("국장 720봉이 하드캡 %d 을 넘는다", candleMaxBars)
	}
}

// 미장 확장 하루: ET 04:00 프리마켓 개시 → 익일 04:00 주간거래 종료 = 1,440분 연속.
// 480봉 캡이던 시절 실측: AAPL 이 ET 09:46 부터만 남아 **프리마켓 전량**이 유실됐다.
func TestRetentionCoversFullUsExtendedDay(t *testing.T) {
	// ET 04:00 EDT = KST 17:00. 절대 시각으로만 다루므로 어느 존으로 표기하든 같다.
	bars := barsEveryMinute(time.Date(2026, 8, 7, 17, 0, 0, 0, kstZone), 1440, "premarket")
	last := bars[len(bars)-1].Ts
	if got := candleTrimIndex(tsOf(bars), candleCutoff(last, time.Unix(last, 0))); got != 0 {
		t.Fatalf("미장 1,440분 중 %d봉이 잘렸다 — 프리마켓이 사라진다", got)
	}
	if len(bars) > candleMaxBars {
		t.Fatalf("미장 1,440봉이 하드캡 %d 을 넘는다", candleMaxBars)
	}
}

// ★ 25h 인 이유의 실체: 서머타임 **해제일(fall-back)** 에는 ET 하루가 25 절대시간이다.
// ET 04:00 EDT(UTC-4) → 익일 04:00 EST(UTC-5) 는 25시간이라 1,501봉이 된다.
// 24h 보관이었다면 그날 프리마켓이 통째로 잘렸을 것이다. 경계 봉(ts == cutoff)은
// 남아야 한다.
func TestRetentionCoversDstFallBackDay(t *testing.T) {
	bars := barsEveryMinute(time.Date(2026, 11, 1, 17, 0, 0, 0, kstZone), 25*60+1, "premarket")
	last := bars[len(bars)-1].Ts
	cutoff := candleCutoff(last, time.Unix(last, 0))
	if bars[0].Ts != cutoff {
		t.Fatalf("전제 어긋남: 첫 봉 ts=%d, cutoff=%d", bars[0].Ts, cutoff)
	}
	if got := candleTrimIndex(tsOf(bars), cutoff); got != 0 {
		t.Fatalf("DST 해제일 25시간 중 %d봉이 잘렸다 (경계 봉은 남아야 한다)", got)
	}
	if len(bars) > candleMaxBars {
		t.Fatalf("DST 해제일 %d봉이 하드캡 %d 을 넘는다", len(bars), candleMaxBars)
	}
}

// 보관 창은 키 수명보다 짧아야 한다 — 뒤집히면 마지막 봉이 나이를 먹기 전에 키가 죽는다.
func TestRetentionLessThanKeyTTL(t *testing.T) {
	if candleRetention >= candleKeyTTL {
		t.Fatalf("candleRetention(%s) >= candleKeyTTL(%s)", candleRetention, candleKeyTTL)
	}
	// 미장 하루는 DST 해제일에 25시간까지 늘어난다. 그보다 짧으면 안 된다.
	if candleRetention < 25*time.Hour {
		t.Fatalf("candleRetention(%s) < 25h — DST 해제일 미장 하루를 못 덮는다", candleRetention)
	}
}

// ── 트림 정확도 ──────────────────────────────────────────────────────────

// 전일 240봉 + 당일 720봉에서 cutoff 를 당일 첫 봉에 두면 정확히 240봉만 사라진다.
func TestTrimDropsOnlyStaleBars(t *testing.T) {
	prev := barsEveryMinute(time.Date(2026, 8, 6, 16, 0, 0, 0, kstZone), 240, "regular")
	today := barsEveryMinute(time.Date(2026, 8, 7, 8, 0, 0, 0, kstZone), 720, "regular")
	all := append(append([]minuteBar(nil), prev...), today...)

	got := candleTrimIndex(tsOf(all), today[0].Ts)
	if got != 240 {
		t.Fatalf("trim=%d want 240", got)
	}
	// 경계 봉(ts == cutoff)은 남는다.
	if all[got].Ts != today[0].Ts {
		t.Fatalf("경계 봉이 잘렸다: %d != %d", all[got].Ts, today[0].Ts)
	}
}

// 이분탐색이 "분당 1봉" 가정 없이도 성립하는지 — 점심 공백·세션 공백·저유동 종목의
// 불규칙 gap 에서 선형 스캔과 결과가 같아야 한다.
func TestTrimMatchesLinearScan(t *testing.T) {
	rng := rand.New(rand.NewSource(20260808))
	for iter := 0; iter < 200; iter++ {
		n := rng.Intn(300)
		ts := make([]int64, 0, n)
		cur := int64(1786000000)
		for i := 0; i < n; i++ {
			cur += int64(60 * (1 + rng.Intn(90))) // 1~90분 gap
			ts = append(ts, cur)
		}
		cutoff := int64(1786000000) + int64(rng.Intn(600000))

		want := 0
		for _, v := range ts {
			if v < cutoff {
				want++
			}
		}
		if got := candleTrimIndex(ts, cutoff); got != want {
			t.Fatalf("iter %d: 이분탐색=%d 선형=%d (n=%d cutoff=%d)", iter, got, want, n, cutoff)
		}
	}
}

// cutoff 가 전진하면 버리는 개수도 단조 증가해야 한다(창이 뒤로 새지 않는다).
func TestTrimIsMonotonic(t *testing.T) {
	bars := barsEveryMinute(time.Date(2026, 8, 7, 9, 0, 0, 0, kstZone), 500, "regular")
	ts := tsOf(bars)
	prev := 0
	for i := 0; i < 500; i++ {
		got := candleTrimIndex(ts, ts[0]+int64(i*60))
		if got < prev {
			t.Fatalf("cutoff 전진에 trim 이 되돌아갔다: %d -> %d", prev, got)
		}
		prev = got
	}
}

func TestTrimHandlesEmptyAndSingle(t *testing.T) {
	if got := candleTrimIndex(nil, 100); got != 0 {
		t.Fatalf("빈 리스트 trim=%d", got)
	}
	if got := candleTrimIndex([]int64{100}, 100); got != 0 {
		t.Fatalf("경계 단일 봉이 잘렸다: %d", got)
	}
	if got := candleTrimIndex([]int64{99}, 100); got != 1 {
		t.Fatalf("오래된 단일 봉이 안 잘렸다: %d", got)
	}
	all := []int64{1, 2, 3}
	if got := candleTrimIndex(all, 100); got != len(all) {
		t.Fatalf("전부 stale 인데 trim=%d", got)
	}
	if got := candleTrimIndex(all, 0); got != 0 {
		t.Fatalf("전부 fresh 인데 trim=%d", got)
	}
}

// cutoff 는 time.Now() 가 아니라 **새 봉의 ts** 에서 나와야 한다. 피드가 멈췄다
// 재개할 때 과거를 통째로 날리지 않는 성질이 여기서 고정된다.
func TestCutoffDerivesFromBarTsNotWallClock(t *testing.T) {
	barTs := time.Date(2020, 1, 2, 3, 4, 0, 0, kstZone).Unix() // 한참 과거
	now := time.Now()
	if got, want := candleCutoff(barTs, now), barTs-int64(candleRetention/time.Second); got != want {
		t.Fatalf("cutoff=%d want %d", got, want)
	}
	if candleCutoff(barTs, now) > now.Unix() {
		t.Fatal("cutoff 가 현재 시각에 끌려갔다")
	}
}

// ★ 반대 방향: ts 가 **미래**로 오염되면 컷오프가 그만큼 앞으로 튀어 멀쩡한 봉을
// 통째로 지운다(실측: 400봉 중 340봉 LTRIM). 벽시계로 묶어 그 폭을 0으로 만든다.
func TestCutoffNeverRunsAheadOfWallClock(t *testing.T) {
	now := time.Date(2026, 8, 8, 10, 0, 0, 0, kstZone)
	badTs := now.Add(24 * time.Hour).Unix() // 하루 앞선 프레임 시각
	want := now.Unix() - int64(candleRetention/time.Second)
	if got := candleCutoff(badTs, now); got != want {
		t.Fatalf("cutoff=%d want %d — 미래 ts 가 보관 창을 앞으로 끌고 갔다", got, want)
	}
	// 그 창 안에 있어야 할 정상 봉이 살아남는지(하루 전 봉 = 25h 창 안).
	ok := now.Add(-20 * time.Hour).Unix()
	if candleTrimIndex([]int64{ok}, candleCutoff(badTs, now)) != 0 {
		t.Fatal("20시간 전 정상 봉이 미래 ts 때문에 잘렸다")
	}
}

// ★ 회귀 고정(major): 미래 ts 봉은 **쓰기 전에** 거부돼야 한다. 한 개라도 들어가면
// 꼬리 ts 가 미래로 굳어 이후 정상 봉이 전부 stale 로 거부되고, 키 TTL(26h)이
// 만료될 때까지 그 종목만 무음으로 멈춘다.
func TestFutureTsBarIsRejectedBeforeWrite(t *testing.T) {
	now := time.Date(2026, 8, 8, 10, 0, 0, 0, kstZone)
	if !candleTsAcceptable(now.Add(-time.Hour).Unix(), now) {
		t.Fatal("과거 봉이 거부됐다 — 지연/재전송 프레임이 통째로 사라진다")
	}
	// 여유(5분) 안쪽의 시계 오차는 정상 데이터로 받아들인다.
	if !candleTsAcceptable(now.Add(candleFutureSlack-time.Minute).Unix(), now) {
		t.Fatal("허용 오차 안쪽 봉이 거부됐다")
	}
	if candleTsAcceptable(now.Add(candleFutureSlack+time.Minute).Unix(), now) {
		t.Fatal("여유를 넘는 미래 봉이 통과했다 — 이 종목의 봉이 26h 동안 멈춘다")
	}
	if candleTsAcceptable(now.Add(24*time.Hour).Unix(), now) {
		t.Fatal("하루 앞선 봉이 통과했다")
	}
}

// Lua 반환 파싱 규약. 형태가 바뀌면 stale 관측이 조용히 죽으므로 여기서 고정한다.
func TestFlushResultParsing(t *testing.T) {
	mode, llen, trimmed, tail, ok := candleFlushResult([]any{"stale", int64(61), int64(0), int64(1786000000)})
	if !ok || mode != candleWriteStale || llen != 61 || trimmed != 0 || tail != 1786000000 {
		t.Fatalf("stale 반환 파싱 실패: %q %d %d %d %v", mode, llen, trimmed, tail, ok)
	}
	for _, bad := range [][]any{
		nil,
		{"append", int64(1), int64(0)},           // 구 3원소 형태
		{int64(1), int64(1), int64(0), int64(0)}, // mode 가 문자열이 아니다
		{"append", "1", int64(0), int64(0)},
	} {
		if _, _, _, _, ok := candleFlushResult(bad); ok {
			t.Fatalf("잘못된 반환 형태를 통과시켰다: %#v", bad)
		}
	}
}

// ── 쓰기 판정 ────────────────────────────────────────────────────────────

// ★ 핵심 함정: 같은 분을 다시 쓰면 **중복 원소가 아니라 제자리 갱신**이어야 한다.
func TestWriteModeUpdatesSameMinute(t *testing.T) {
	ts := int64(1786000000)
	if got := candleWriteMode(&ts, ts); got != candleWriteUpdate {
		t.Fatalf("같은 분 mode=%q want update", got)
	}
}

// 과거 봉은 거부한다. 샤드 재구성 창에서 구/신 샤드가 같은 심볼을 잠깐 동시에 굴릴 때
// 온다 — ZSET 이면 과거에 조용히 끼어들어 히스토리를 다시 쓴다.
func TestWriteModeRejectsOutOfOrder(t *testing.T) {
	tail := int64(1786000060)
	if got := candleWriteMode(&tail, 1786000000); got != candleWriteStale {
		t.Fatalf("과거 봉 mode=%q want stale", got)
	}
}

// 키가 TTL 로 사라진 뒤 첫 flush 는 append 여야 한다(투자자 시계열의 "LSet no such
// key" 함정이 여기 재현되지 않는다는 확인).
func TestWriteModeAppendsOnEmptyKey(t *testing.T) {
	if got := candleWriteMode(nil, 1786000000); got != candleWriteAppend {
		t.Fatalf("빈 키 mode=%q want append", got)
	}
}

// ── 합성 동작(시뮬레이터) ────────────────────────────────────────────────

// 같은 분을 여러 번 flush 해도 리스트 길이가 늘지 않고 마지막 값이 이긴다.
func TestFlushSameMinuteNeverDuplicates(t *testing.T) {
	base := time.Date(2026, 8, 7, 9, 0, 0, 0, kstZone)
	list := []minuteBar{}
	for i := 1; i <= 5; i++ {
		list = candleListAfterFlush(list, minuteBar{
			Ts: base.Unix(), Open: 100, High: float64(100 + i), Low: 100,
			Cls: float64(100 + i), Vol: float64(i), Sess: "regular",
		})
	}
	if len(list) != 1 {
		t.Fatalf("같은 분이 %d개로 늘었다 — 중복 원소", len(list))
	}
	if list[0].Cls != 105 || list[0].Vol != 5 {
		t.Fatalf("마지막 갱신이 반영되지 않았다: %+v", list[0])
	}
}

// 읽기 순서는 항상 오래된→최신 오름차순이어야 한다(소비자 LRANGE 0 -1 계약).
func TestFlushKeepsAscendingReadOrder(t *testing.T) {
	base := time.Date(2026, 8, 7, 9, 0, 0, 0, kstZone)
	list := []minuteBar{}
	for i := 0; i < 300; i++ {
		list = candleListAfterFlush(list, minuteBar{Ts: base.Add(time.Duration(i) * time.Minute).Unix(), Open: 1, High: 1, Low: 1, Cls: 1, Vol: 1})
	}
	// 순서 역전 봉을 끼워 넣으려 해도 거부돼 순서가 유지된다.
	list = candleListAfterFlush(list, minuteBar{Ts: base.Unix(), Open: 9, High: 9, Low: 9, Cls: 9, Vol: 9})
	if len(list) != 300 {
		t.Fatalf("stale 봉이 끼어들었다: len=%d", len(list))
	}
	for i := 1; i < len(list); i++ {
		if list[i].Ts <= list[i-1].Ts {
			t.Fatalf("순서 역전 at %d: %d <= %d", i, list[i].Ts, list[i-1].Ts)
		}
	}
}

// 오래된 봉은 정리되고 창 안의 봉은 남는다.
func TestFlushTrimsBarsOlderThanRetention(t *testing.T) {
	base := time.Date(2026, 8, 7, 9, 0, 0, 0, kstZone)
	list := barsEveryMinute(base, 600, "regular")
	// 마지막 봉보다 26시간 뒤 봉을 넣으면 기존 600봉은 전부 창 밖이다.
	newTs := list[len(list)-1].Ts + int64(26*time.Hour/time.Second)
	list = candleListAfterFlush(list, minuteBar{Ts: newTs, Open: 1, High: 1, Low: 1, Cls: 1, Vol: 1})
	if len(list) != 1 || list[0].Ts != newTs {
		t.Fatalf("오래된 봉이 안 잘렸다: len=%d", len(list))
	}
}

// ts 가 오염돼도 하드캡이 길이를 묶는다.
func TestHardCapBoundsLength(t *testing.T) {
	list := []minuteBar{}
	ts := int64(1786000000)
	for i := 0; i < candleMaxBars+200; i++ {
		ts += 1 // 1초 간격 — 컷오프가 절대 걸리지 않는 오염 상황
		list = candleListAfterFlush(list, minuteBar{Ts: ts, Open: 1, High: 1, Low: 1, Cls: 1, Vol: 1})
	}
	if len(list) != candleMaxBars {
		t.Fatalf("하드캡이 안 걸렸다: len=%d want %d", len(list), candleMaxBars)
	}
}

// ── 기존 LIST 키 호환 ────────────────────────────────────────────────────

// candleTsPattern 은 Lua 의 `string.match(raw, '"ts":(%-?%d+)')` 와 같은 규약이다.
// 스크립트가 **배포 이전에 쌓인 엔트리**(세션 필드 `s` 가 없는 구 페이로드)의 ts 도
// 읽어낼 수 있어야 시간 컷오프가 성립한다.
var candleTsPattern = regexp.MustCompile(`"ts":(-?\d+)`)

func TestLegacyBarPayloadStaysReadable(t *testing.T) {
	// 세션 미상 봉은 `s` 를 생략한다 — 구 페이로드와 **바이트 단위로 동일**해야
	// 배포/롤백 어느 방향에서도 소비자가 깨지지 않는다.
	legacy, err := json.Marshal(minuteBar{Ts: 1786100280, Open: 1, High: 2, Low: 3, Cls: 4, Vol: 5})
	if err != nil {
		t.Fatal(err)
	}
	if string(legacy) != `{"ts":1786100280,"o":1,"h":2,"l":3,"c":4,"v":5}` {
		t.Fatalf("구 페이로드 형태가 바뀌었다: %s", legacy)
	}
	withSess, err := json.Marshal(minuteBar{Ts: 1786100280, Open: 1, High: 2, Low: 3, Cls: 4, Vol: 5, Sess: "regular"})
	if err != nil {
		t.Fatal(err)
	}
	for _, payload := range []string{string(legacy), string(withSess)} {
		m := candleTsPattern.FindStringSubmatch(payload)
		if len(m) != 2 || m[1] != "1786100280" {
			t.Fatalf("Lua ts 추출 규약이 깨졌다: %s -> %v", payload, m)
		}
	}
	// 구 소비자(api-gateway BatchCandles)는 모르는 필드를 무시한다.
	var bar minuteBar
	if err := json.Unmarshal(withSess, &bar); err != nil || bar.Ts != 1786100280 || bar.Cls != 4 {
		t.Fatalf("신 페이로드 역직렬화 실패: %+v (%v)", bar, err)
	}
}

// 배포 순간 시나리오: 기존 키에 480봉(8시간)이 있고 새 코드가 첫 flush 를 한다.
// **한 봉도 잘리면 안 되고**, 그 자리에서 계속 자라야 한다.
func TestExistingKeySurvivesFirstFlushAfterDeploy(t *testing.T) {
	base := time.Date(2026, 8, 7, 12, 0, 0, 0, kstZone)
	legacy := barsEveryMinute(base, 480, "") // 구 봉에는 세션 필드가 없다
	next := minuteBar{Ts: base.Add(480 * time.Minute).Unix(), Open: 1, High: 1, Low: 1, Cls: 1, Vol: 1, Sess: "regular"}

	got := candleListAfterFlush(legacy, next)
	if len(got) != 481 {
		t.Fatalf("배포 첫 flush 에서 %d봉으로 줄었다 — 기존 봉이 잘렸다", len(got))
	}
	if got[0].Ts != legacy[0].Ts {
		t.Fatalf("가장 오래된 봉이 사라졌다: %d != %d", got[0].Ts, legacy[0].Ts)
	}
	if got[0].Sess != "" {
		t.Fatalf("구 봉에 세션을 지어냈다: %q", got[0].Sess)
	}
}
