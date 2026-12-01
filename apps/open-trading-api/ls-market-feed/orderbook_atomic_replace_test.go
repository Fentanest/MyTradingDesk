package main

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

type orderbookPipelineHook struct {
	observationRedisHook
	batches [][]string
}

func (h *orderbookPipelineHook) ProcessPipelineHook(redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(_ context.Context, cmds []redis.Cmder) error {
		names := make([]string, 0, len(cmds))
		for _, cmd := range cmds {
			names = append(names, cmd.Name())
		}
		h.batches = append(h.batches, names)
		return nil
	}
}

func TestPublishOrderbookTransaction(t *testing.T) {
	rdb := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"})
	t.Cleanup(func() { _ = rdb.Close() })
	hook := &orderbookPipelineHook{}
	rdb.AddHook(hook)
	bus := &RedisBus{rdb: rdb}
	ctx := context.Background()

	if err := bus.PublishOrderbook(ctx, map[string]string{"shcode": "000660"}); err != nil {
		t.Fatal(err)
	}
	want := []string{"multi", "del", "hset", "expire", "publish", "exec"}
	if len(hook.batches) != 1 || !slices.Equal(hook.batches[0], want) {
		t.Fatalf("command batches = %v, want one transaction %v", hook.batches, want)
	}
	for _, invalid := range []map[string]string{nil, {"shcode": " \t", "hotime": "091913"}} {
		if err := bus.PublishOrderbook(ctx, invalid); err == nil {
			t.Fatalf("invalid snapshot accepted: %v", invalid)
		}
	}
	if len(hook.batches) != 1 {
		t.Fatalf("invalid snapshots reached Redis: %v", hook.batches[1:])
	}
}

func TestPublishOrderbookReplacesRedisSnapshot(t *testing.T) {
	rdb := testRedis(t)
	bus := &RedisBus{rdb: rdb}
	const code = "000660"
	const channel = "md:obtick:000660"
	const key = "md:orderbook:000660"
	t.Cleanup(func() { rdb.Del(context.Background(), key) })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sub := rdb.Subscribe(ctx, channel)
	defer sub.Close()
	if _, err := sub.Receive(ctx); err != nil {
		t.Fatal(err)
	}
	updates := sub.Channel()

	recvAt := time.Date(2026, 12, 1, 0, 12, 0, 0, time.UTC)
	lsBody := map[string]any{
		"offerho1": "55000", "bidho1": "54900", "hotime": "091200",
		"krx_offerrem1": "10", "krx_bidrem1": "12", "krx_totofferrem": "100", "krx_totbidrem": "120",
		"nxt_offerrem1": "20", "nxt_bidrem1": "23", "nxt_totofferrem": "200", "nxt_totbidrem": "230",
		"unt_offerrem1": "30", "unt_bidrem1": "35", "unt_totofferrem": "300", "unt_totbidrem": "350",
		"krx_donsigubun": "0", "nxt_donsigubun": "1",
	}
	ls := normalizeQuoteAt(code, "kospi", lsBody, "unified", recvAt)
	kis := normalizeQuoteAt(code, "kospi", map[string]any{
		"offerho1": "55100", "bidho1": "55000", "hotime": "091913",
		"offerrem1": "40", "bidrem1": "45", "totofferrem": "400", "totbidrem": "450",
	}, "unified", recvAt.Add(7*time.Minute+13*time.Second))
	kis["source"] = "kis"
	lsBody["offerho1"], lsBody["bidho1"], lsBody["hotime"] = "55200", "55100", "092000"
	lsBody["krx_offerrem1"], lsBody["nxt_offerrem1"], lsBody["unt_offerrem1"] = "11", "21", "32"
	lsAgain := normalizeQuoteAt(code, "kospi", lsBody, "unified", recvAt.Add(8*time.Minute))

	checkSnapshot := func(snap, values map[string]string, absent ...string) {
		t.Helper()
		if err := bus.PublishOrderbook(ctx, snap); err != nil {
			t.Fatal(err)
		}
		got, err := rdb.HGetAll(ctx, key).Result()
		if err != nil {
			t.Fatal(err)
		}
		for _, field := range absent {
			if value, ok := got[field]; ok {
				t.Errorf("stale field %s = %q after %s", field, value, snap["hotime"])
			}
		}
		for field, want := range values {
			if got[field] != want {
				t.Errorf("stored %s = %q, want %q", field, got[field], want)
			}
		}
		if !maps.Equal(got, snap) {
			t.Errorf("stored snapshot = %v, want %v", got, snap)
		}
		var msg *redis.Message
		select {
		case msg = <-updates:
			if msg == nil {
				t.Fatal("orderbook subscription closed")
			}
		case <-ctx.Done():
			t.Fatal("timed out waiting for orderbook publication")
		}
		var payload map[string]string
		if err := json.Unmarshal([]byte(msg.Payload), &payload); err != nil {
			t.Fatal(err)
		}
		if msg.Channel != channel || !maps.Equal(payload, snap) {
			t.Errorf("published %s %v, want %s %v", msg.Channel, payload, channel, snap)
		}
	}
	checkSnapshot(ls, map[string]string{
		"axes":            "krx,nxt,unified",
		"hotime":          "091200",
		"krx_ask_volumes": "[10,0,0,0,0,0,0,0,0,0]", "krx_bid_volumes": "[12,0,0,0,0,0,0,0,0,0]",
		"nxt_ask_volumes": "[20,0,0,0,0,0,0,0,0,0]", "nxt_bid_volumes": "[23,0,0,0,0,0,0,0,0,0]",
		"unified_ask_volumes": "[30,0,0,0,0,0,0,0,0,0]", "unified_bid_volumes": "[35,0,0,0,0,0,0,0,0,0]",
		"krx_total_ask_volume": "100", "krx_total_bid_volume": "120",
		"nxt_total_ask_volume": "200", "nxt_total_bid_volume": "230",
		"unified_total_ask_volume": "300", "unified_total_bid_volume": "350",
		"krx_donsigubun": "0", "nxt_donsigubun": "1",
	}, "source")
	checkSnapshot(kis, map[string]string{
		"axes": "unified", "source": "kis", "hotime": "091913",
		"ask_prices": "[55100,0,0,0,0,0,0,0,0,0]", "bid_prices": "[55000,0,0,0,0,0,0,0,0,0]",
		"unified_ask_volumes": "[40,0,0,0,0,0,0,0,0,0]", "unified_bid_volumes": "[45,0,0,0,0,0,0,0,0,0]",
		"unified_total_ask_volume": "400", "unified_total_bid_volume": "450",
	}, "krx_ask_volumes", "krx_bid_volumes", "krx_total_ask_volume", "krx_total_bid_volume",
		"nxt_ask_volumes", "nxt_bid_volumes", "nxt_total_ask_volume", "nxt_total_bid_volume",
		"krx_donsigubun", "nxt_donsigubun")
	checkSnapshot(lsAgain, map[string]string{
		"axes": "krx,nxt,unified", "hotime": "092000",
		"ask_prices": "[55200,0,0,0,0,0,0,0,0,0]", "bid_prices": "[55100,0,0,0,0,0,0,0,0,0]",
		"krx_ask_volumes": "[11,0,0,0,0,0,0,0,0,0]", "krx_bid_volumes": "[12,0,0,0,0,0,0,0,0,0]",
		"nxt_ask_volumes": "[21,0,0,0,0,0,0,0,0,0]", "nxt_bid_volumes": "[23,0,0,0,0,0,0,0,0,0]",
		"unified_ask_volumes": "[32,0,0,0,0,0,0,0,0,0]", "unified_bid_volumes": "[35,0,0,0,0,0,0,0,0,0]",
	}, "source")
	if ttl, err := rdb.TTL(ctx, key).Result(); err != nil || ttl <= 0 || ttl > snapshotKeyTTL {
		t.Fatalf("snapshot TTL = %v, err = %v", ttl, err)
	}

	for _, invalid := range []map[string]string{{}, {"shcode": "  ", "axes": ""}} {
		if err := bus.PublishOrderbook(ctx, invalid); err == nil {
			t.Errorf("invalid snapshot accepted: %v", invalid)
		}
		got, err := rdb.HGetAll(ctx, key).Result()
		if err != nil || !maps.Equal(got, lsAgain) {
			t.Fatalf("invalid snapshot changed stored book: %v, err = %v", got, err)
		}
	}
}
