package main

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

// candleFlushScript(Lua)를 **실제 Redis 에서** 검증한다. 순수 함수 테스트
// (candles_retention_test.go)는 판정 규약을 고정하지만, Lua 구현이 그 규약과 같은지는
// 여기서만 증명된다. REDIS_TEST_URL 이 없으면 skip 한다 — CI 에 Redis 가 없어도
// 순수 테스트가 규약을 덮는다.
//
//	REDIS_TEST_URL=redis://127.0.0.1:6379/15 go test ./...
//
// 반드시 **운영 DB 가 아닌 번호**(예 15)를 쓴다. 이 테스트는 자기가 만든 키만 지우고
// FLUSHDB/SCRIPT FLUSH 는 절대 하지 않는다.
func testRedis(t *testing.T) *redis.Client {
	t.Helper()
	url := os.Getenv("REDIS_TEST_URL")
	if url == "" {
		t.Skip("REDIS_TEST_URL 미설정 — 순수 함수 테스트가 규약을 덮는다")
	}
	opt, err := redis.ParseURL(url)
	if err != nil {
		t.Fatalf("REDIS_TEST_URL 파싱 실패: %v", err)
	}
	rdb := redis.NewClient(opt)
	if err := rdb.Ping(context.Background()).Err(); err != nil {
		t.Fatalf("Redis 연결 실패: %v", err)
	}
	t.Cleanup(func() { _ = rdb.Close() })
	return rdb
}

// runFlush 는 스크립트를 직접 돌려 {mode, llen, trimmed} 를 돌려준다.
//
// 컷오프의 `now` 는 **봉 자기 시각**으로 고정한다(정상 경로). 여기서 time.Now() 를
// 쓰면 기대값을 따로 계산하는 테스트와 두 번 읽은 시각이 갈려 플래키해진다.
func runFlush(t *testing.T, rdb *redis.Client, key string, bar minuteBar) (string, int64, int64) {
	t.Helper()
	payload, err := json.Marshal(bar)
	if err != nil {
		t.Fatal(err)
	}
	res, err := candleFlushScript.Run(context.Background(), rdb, []string{key},
		payload, bar.Ts, candleCutoff(bar.Ts, time.Unix(bar.Ts, 0)),
		int64(candleKeyTTL/time.Second), candleMaxBars).Slice()
	if err != nil {
		t.Fatalf("flush script: %v", err)
	}
	mode, llen, trimmed, _, ok := candleFlushResult(res)
	if !ok {
		t.Fatalf("스크립트 반환 형태가 다르다: %#v", res)
	}
	return mode, llen, trimmed
}

func candleTestKey(t *testing.T, rdb *redis.Client, name string) string {
	t.Helper()
	key := candleKey("__test_" + name)
	ctx := context.Background()
	_ = rdb.Del(ctx, key).Err()
	t.Cleanup(func() { _ = rdb.Del(context.Background(), key).Err() })
	return key
}

// append / update / stale 3분기 + TTL + 인코딩을 한 번에 확인한다.
func TestCandleFlushScriptWriteModesAgainstRedis(t *testing.T) {
	rdb := testRedis(t)
	ctx := context.Background()
	key := candleTestKey(t, rdb, "modes")
	base := time.Date(2026, 8, 7, 9, 0, 0, 0, kstZone)

	// 1) 빈 키 → append
	if mode, llen, _ := runFlush(t, rdb, key, minuteBar{Ts: base.Unix(), Open: 1, High: 1, Low: 1, Cls: 1, Vol: 1, Sess: "regular"}); mode != candleWriteAppend || llen != 1 {
		t.Fatalf("빈 키: mode=%q llen=%d", mode, llen)
	}

	// 2) ★ 같은 분 재기록 → update. 중복 원소가 생기면 안 된다.
	if mode, llen, _ := runFlush(t, rdb, key, minuteBar{Ts: base.Unix(), Open: 1, High: 9, Low: 1, Cls: 9, Vol: 9, Sess: "regular"}); mode != candleWriteUpdate || llen != 1 {
		t.Fatalf("같은 분: mode=%q llen=%d (중복 원소)", mode, llen)
	}
	tail, err := rdb.LIndex(ctx, key, -1).Result()
	if err != nil {
		t.Fatal(err)
	}
	var got minuteBar
	if err := json.Unmarshal([]byte(tail), &got); err != nil {
		t.Fatal(err)
	}
	if got.Cls != 9 || got.Vol != 9 {
		t.Fatalf("제자리 갱신이 반영되지 않았다: %+v", got)
	}

	// 3) 다음 분 → append
	if mode, llen, _ := runFlush(t, rdb, key, minuteBar{Ts: base.Add(time.Minute).Unix(), Open: 2, High: 2, Low: 2, Cls: 2, Vol: 2, Sess: "regular"}); mode != candleWriteAppend || llen != 2 {
		t.Fatalf("다음 분: mode=%q llen=%d", mode, llen)
	}

	// 4) 과거 봉 → stale, 리스트 불변
	if mode, llen, _ := runFlush(t, rdb, key, minuteBar{Ts: base.Add(-time.Minute).Unix(), Open: 7, High: 7, Low: 7, Cls: 7, Vol: 7}); mode != candleWriteStale || llen != 2 {
		t.Fatalf("과거 봉: mode=%q llen=%d (끼어들었다)", mode, llen)
	}

	// TTL 과 인코딩
	ttl, err := rdb.TTL(ctx, key).Result()
	if err != nil {
		t.Fatal(err)
	}
	if ttl <= 0 || ttl > candleKeyTTL {
		t.Fatalf("TTL=%s want (0, %s]", ttl, candleKeyTTL)
	}
	enc, err := rdb.ObjectEncoding(ctx, key).Result()
	if err != nil {
		t.Fatal(err)
	}
	if enc != "quicklist" && enc != "listpack" {
		t.Fatalf("인코딩=%q — LIST 가 아니다", enc)
	}
}

// 시간 컷오프가 Go 쪽 순수 함수(candleTrimIndex)와 **같은 개수**를 자르는지.
// 두 구현이 갈리면 여기서 잡힌다.
func TestCandleFlushScriptTrimMatchesPureFunction(t *testing.T) {
	rdb := testRedis(t)
	ctx := context.Background()
	key := candleTestKey(t, rdb, "trim")
	base := time.Date(2026, 8, 7, 9, 0, 0, 0, kstZone)

	seeded := barsEveryMinute(base, 300, "regular")
	pipe := rdb.Pipeline()
	for _, b := range seeded {
		payload, _ := json.Marshal(b)
		pipe.RPush(ctx, key, payload)
	}
	if _, err := pipe.Exec(ctx); err != nil {
		t.Fatal(err)
	}

	// 마지막 봉보다 25h + 100분 뒤 봉 → cutoff = base + 100분.
	newBar := minuteBar{Ts: base.Add(candleRetention + 100*time.Minute).Unix(), Open: 1, High: 1, Low: 1, Cls: 1, Vol: 1, Sess: "after"}
	mode, llen, trimmed := runFlush(t, rdb, key, newBar)

	all := append(append([]minuteBar(nil), seeded...), newBar)
	wantTrim := candleTrimIndex(tsOf(all), candleCutoff(newBar.Ts, time.Unix(newBar.Ts, 0)))
	if mode != candleWriteAppend {
		t.Fatalf("mode=%q want append", mode)
	}
	if int(trimmed) != wantTrim {
		t.Fatalf("Lua trimmed=%d, 순수 함수=%d — 두 구현이 갈렸다", trimmed, wantTrim)
	}
	if int(llen) != len(all)-wantTrim {
		t.Fatalf("llen=%d want %d", llen, len(all)-wantTrim)
	}

	// 남은 첫 봉은 정확히 cutoff 경계 봉이어야 한다(경계 포함).
	first, err := rdb.LIndex(ctx, key, 0).Result()
	if err != nil {
		t.Fatal(err)
	}
	var fb minuteBar
	if err := json.Unmarshal([]byte(first), &fb); err != nil {
		t.Fatal(err)
	}
	if want := candleCutoff(newBar.Ts, time.Unix(newBar.Ts, 0)); fb.Ts != want {
		t.Fatalf("첫 봉 ts=%d want cutoff %d", fb.Ts, want)
	}

	// 읽기는 오름차순이어야 한다(소비자 LRANGE 0 -1 계약).
	rows, err := rdb.LRange(ctx, key, 0, -1).Result()
	if err != nil {
		t.Fatal(err)
	}
	var prev int64
	for i, row := range rows {
		var b minuteBar
		if err := json.Unmarshal([]byte(row), &b); err != nil {
			t.Fatalf("row %d: %v", i, err)
		}
		if i > 0 && b.Ts <= prev {
			t.Fatalf("순서 역전 at %d: %d <= %d", i, b.Ts, prev)
		}
		prev = b.Ts
	}
}

// ★ 배포 시나리오: 기존 키에 **세션 필드 없는 구 페이로드**가 480봉 있고 새 코드가
// 첫 flush 를 한다. WRONGTYPE 이 나서도, 기존 봉이 잘려서도 안 된다.
func TestCandleFlushScriptPreservesPreDeployList(t *testing.T) {
	rdb := testRedis(t)
	ctx := context.Background()
	key := candleTestKey(t, rdb, "legacy")
	base := time.Date(2026, 8, 7, 12, 0, 0, 0, kstZone)

	// 구 코드가 쓰던 형태 그대로(세션 필드 없음) + 구 트림 정책(LTRIM -480 -1).
	pipe := rdb.Pipeline()
	for _, b := range barsEveryMinute(base, 480, "") {
		payload, _ := json.Marshal(b)
		pipe.RPush(ctx, key, payload)
	}
	pipe.LTrim(ctx, key, -480, -1)
	pipe.Expire(ctx, key, candleKeyTTL)
	if _, err := pipe.Exec(ctx); err != nil {
		t.Fatal(err)
	}

	next := minuteBar{Ts: base.Add(480 * time.Minute).Unix(), Open: 1, High: 1, Low: 1, Cls: 1, Vol: 1, Sess: "regular"}
	mode, llen, trimmed := runFlush(t, rdb, key, next)
	if mode != candleWriteAppend {
		t.Fatalf("mode=%q want append", mode)
	}
	if trimmed != 0 {
		t.Fatalf("배포 첫 flush 에서 구 봉 %d개가 잘렸다", trimmed)
	}
	if llen != 481 {
		t.Fatalf("llen=%d want 481", llen)
	}

	// 구 봉이 그대로 읽히고 세션이 지어내지지 않았는지.
	first, err := rdb.LIndex(ctx, key, 0).Result()
	if err != nil {
		t.Fatal(err)
	}
	var fb minuteBar
	if err := json.Unmarshal([]byte(first), &fb); err != nil {
		t.Fatal(err)
	}
	if fb.Ts != base.Unix() || fb.Sess != "" {
		t.Fatalf("구 봉이 손상됐다: %+v", fb)
	}
}

// 하드캡이 길이를 묶는지(ts 오염 상황). MinuteRoller.flush 프로덕션 경로로 돈다.
func TestCandleFlushHardCapAgainstRedis(t *testing.T) {
	rdb := testRedis(t)
	ctx := context.Background()
	key := candleTestKey(t, rdb, "cap")
	roller := NewMinuteRoller(rdb)

	// 1초 간격 — 컷오프가 절대 걸리지 않으므로 하드캡만이 방어선이다.
	ts := time.Date(2026, 8, 7, 9, 0, 0, 0, kstZone).Unix()
	for i := 0; i < candleMaxBars+50; i++ {
		ts++
		roller.flush(ctx, "__test_cap", &minuteBar{Ts: ts, Open: 1, High: 1, Low: 1, Cls: 1, Vol: 1})
	}
	llen, err := rdb.LLen(ctx, key).Result()
	if err != nil {
		t.Fatal(err)
	}
	if llen != candleMaxBars {
		t.Fatalf("llen=%d want %d (하드캡 미작동)", llen, candleMaxBars)
	}
}

// ★ 회귀 고정(major): 미래로 튄 프레임 타임스탬프 하나가 그 종목의 봉 리스트를
// 잘라내고 이후 모든 정상 봉을 stale 로 영구 거부하던 경로.
//
// 종전 실측(REDIS_TEST_URL=…/15): 정상 400봉에 ts=+24h 봉 하나를 넣자 LTRIM 으로
// 340봉이 삭제되고(LLEN 400→61), 뒤이은 정상 봉이 전부 stale 로 거부됐다. stale 은
// Lua 의 정상 반환값이라 에러 로그도 없었고, EXPIRE 도 안 타서 키가 TTL(26h)로
// 사라질 때까지 그 종목만 무음으로 멈췄다.
func TestCandleFlushRejectsFutureTsAndKeepsWriting(t *testing.T) {
	rdb := testRedis(t)
	ctx := context.Background()
	key := candleTestKey(t, rdb, "future_ts")
	roller := NewMinuteRoller(rdb)

	// "방금까지 정상 동작한 피드" 상태를 만든다 — 가드가 벽시계를 보므로 고정
	// 날짜가 아니라 현재 시각 기준으로 쌓아야 실제 경로가 재현된다.
	base := time.Now().Add(-400 * time.Minute).Truncate(time.Minute)
	pipe := rdb.Pipeline()
	for _, b := range barsEveryMinute(base, 400, "regular") {
		payload, _ := json.Marshal(b)
		pipe.RPush(ctx, key, payload)
	}
	if _, err := pipe.Exec(ctx); err != nil {
		t.Fatal(err)
	}

	// 시각이 하루 앞선 봉 하나. 리스트를 건드리지 못해야 한다.
	bad := minuteBar{Ts: base.Add(400*time.Minute + 24*time.Hour).Unix(), Open: 1, High: 1, Low: 1, Cls: 1, Vol: 1, Sess: "regular"}
	roller.flush(ctx, "__test_future_ts", &bad)
	llen, err := rdb.LLen(ctx, key).Result()
	if err != nil {
		t.Fatal(err)
	}
	if llen != 400 {
		t.Fatalf("미래 ts 봉 하나에 llen 400 → %d — 정상 봉이 잘렸다", llen)
	}

	// 그리고 이후 정상 봉이 계속 append 돼야 한다(종전에는 전부 stale 이었다).
	for i := 0; i < 3; i++ {
		nb := minuteBar{Ts: base.Add(time.Duration(400+i) * time.Minute).Unix(), Open: 2, High: 2, Low: 2, Cls: 2, Vol: 2, Sess: "regular"}
		roller.flush(ctx, "__test_future_ts", &nb)
	}
	llen, err = rdb.LLen(ctx, key).Result()
	if err != nil {
		t.Fatal(err)
	}
	if llen != 403 {
		t.Fatalf("llen=%d want 403 — 미래 ts 이후 정상 봉이 거부됐다", llen)
	}
}

// 꼬리가 이미 오염된 키(구 바이너리가 쓴 미래 ts)에서 스크립트가 stale 과 함께
// **꼬리 ts** 를 돌려주는지. Go 쪽 무음 실패를 로그로 드러내는 근거값이다.
func TestCandleFlushScriptReportsTailTsOnStale(t *testing.T) {
	rdb := testRedis(t)
	ctx := context.Background()
	key := candleTestKey(t, rdb, "stale_tail")

	poisoned := minuteBar{Ts: time.Now().Add(24 * time.Hour).Unix(), Open: 1, High: 1, Low: 1, Cls: 1, Vol: 1}
	payload, _ := json.Marshal(poisoned)
	if err := rdb.RPush(ctx, key, payload).Err(); err != nil {
		t.Fatal(err)
	}

	normal := minuteBar{Ts: time.Now().Truncate(time.Minute).Unix(), Open: 2, High: 2, Low: 2, Cls: 2, Vol: 2}
	body, _ := json.Marshal(normal)
	res, err := candleFlushScript.Run(ctx, rdb, []string{key},
		body, normal.Ts, candleCutoff(normal.Ts, time.Now()),
		int64(candleKeyTTL/time.Second), candleMaxBars).Slice()
	if err != nil {
		t.Fatalf("flush script: %v", err)
	}
	mode, _, _, tailTs, ok := candleFlushResult(res)
	if !ok || mode != candleWriteStale {
		t.Fatalf("mode=%q ok=%v want stale", mode, ok)
	}
	if tailTs != poisoned.Ts {
		t.Fatalf("tailTs=%d want %d — 무음 실패의 원인을 로그로 못 가린다", tailTs, poisoned.Ts)
	}
}
