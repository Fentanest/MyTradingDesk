package main

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

// Exercise the roller's actual Redis payloads: sparse observations stay sparse,
// while a received zero-volume row retains its price and source identity.
func TestMinuteRollerPublishesOnlyObservedMinutes(t *testing.T) {
	for _, symbol := range []string{"005930", "AAPL"} {
		t.Run(symbol, func(t *testing.T) {
			hook := &observationRedisHook{flushResult: []any{"append", int64(0), int64(0), int64(0)}}
			rdb := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", MaxRetries: -1})
			rdb.AddHook(hook)
			defer rdb.Close()
			roller := NewMinuteRoller(rdb)
			at := time.Now().Add(-10 * time.Minute).Truncate(time.Minute)
			roller.Observe(context.Background(), symbol, 100, 3, at, "regular")
			roller.Observe(context.Background(), symbol, 999, 0, at.Add(5*time.Minute), "regular")
			roller.Observe(context.Background(), symbol, 110, 7, at.Add(6*time.Minute), "after")
			bars := map[int64]minuteBar{}
			for _, args := range hook.flushes {
				var row minuteBar
				if err := json.Unmarshal(args[4].([]byte), &row); err != nil {
					t.Fatal(err)
				}
				bars[row.Ts] = row
			}
			if len(bars) != 3 {
				t.Fatalf("generated missing minutes: %+v", bars)
			}
			for _, want := range []minuteBar{
				{Ts: at.Unix(), Cls: 100, Vol: 3, Sess: "regular", Finality: "final"},
				{Ts: at.Add(5 * time.Minute).Unix(), Cls: 999, Vol: 0, Sess: "regular", Finality: "final"},
				{Ts: at.Add(6 * time.Minute).Unix(), Cls: 110, Vol: 7, Sess: "after", Finality: "forming"},
			} {
				got, ok := bars[want.Ts]
				if !ok || got.Open != want.Cls || got.High != want.Cls || got.Low != want.Cls || got.Cls != want.Cls || got.Vol != want.Vol || got.Sess != want.Sess || got.Finality != want.Finality || got.Origin != "observed" {
					t.Fatalf("received row changed: got %+v want %+v", got, want)
				}
			}
		})
	}
}
