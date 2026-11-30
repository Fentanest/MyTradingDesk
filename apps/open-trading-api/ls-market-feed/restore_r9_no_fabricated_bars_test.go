package main

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

// 요구 9(복원): 실제 체결이 없는 곳에 가짜 봉을 만들지 않는다 — 세션 미상, 야간 공백 포함.
// 원문: ca442703^ candles_gapfill_test.go TestGapFillersSkipsUnknownSession / RefusesOvernightGap.
// 폐지된 gapFillers 대신 roller 가 실제로 Redis 에 쓰는 본문(관측한 분만)을 검사한다.
func TestRestoreR9RollerWritesOnlyObservedBarsForUnknownSessionAndOvernightGap(t *testing.T) {
	for name, tc := range map[string]struct {
		session string
		gap     time.Duration
	}{
		"unknown_session": {"", 10 * time.Minute},
		"overnight":       {"regular", 15 * time.Hour},
	} {
		t.Run(name, func(t *testing.T) {
			hook := &observationRedisHook{flushResult: []any{"append", int64(0), int64(0), int64(0)}}
			rdb := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", MaxRetries: -1})
			rdb.AddHook(hook)
			defer rdb.Close()
			roller := NewMinuteRoller(rdb)
			at := time.Now().Add(-30 * time.Hour).Truncate(time.Minute)
			roller.Observe(context.Background(), "005930", 100, 3, at, tc.session)
			roller.Observe(context.Background(), "005930", 105, 4, at.Add(tc.gap), tc.session)
			// 닫는 쪽 flush 를 한 번 더 밀어 마지막 봉까지 쓰게 한다.
			roller.Observe(context.Background(), "005930", 106, 1, at.Add(tc.gap+time.Minute), tc.session)
			seen := map[int64]minuteBar{}
			for _, args := range hook.flushes {
				var row minuteBar
				if err := json.Unmarshal(args[4].([]byte), &row); err != nil {
					t.Fatal(err)
				}
				seen[row.Ts] = row
			}
			for ts, row := range seen {
				if ts != at.Unix() && ts != at.Add(tc.gap).Unix() && ts != at.Add(tc.gap+time.Minute).Unix() {
					t.Fatalf("fabricated bar at %d: %+v", ts, row)
				}
				if row.Vol == 0 || row.Origin != "observed" {
					t.Fatalf("non-observed row written: %+v", row)
				}
			}
			if len(seen) < 2 {
				t.Fatalf("observed bars missing: %+v", seen)
			}
		})
	}
}
