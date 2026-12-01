package main

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func TestKRIndexNormalizeRejectsInvalidFrame(t *testing.T) {
	for _, tc := range []struct{ name, upcode, key, price, clock string }{
		{"unsupported", "999", "999", "100", "091502"},
		{"mismatched key", "001", "101", "100", "091502"},
		{"empty price", "001", "001", "", "091502"},
		{"zero price", "001", "001", "0", "091502"},
		{"negative price", "001", "001", "-1", "091502"},
		{"NaN price", "001", "001", "NaN", "091502"},
		{"infinite price", "001", "001", "+Inf", "091502"},
		{"excessive price", "001", "001", "1.01e12", "091502"},
		{"short clock", "001", "001", "100", "91502"},
		{"damaged clock", "001", "001", "100", "0x1502"},
		{"out of range clock", "001", "001", "100", "246000"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			header, body := n16c1aFrame(tc.upcode, tc.clock, tc.price, "12")
			header["tr_key"] = tc.key
			if snap, ok := normalizeKRIndex(header, body, time.Now()); ok || snap != nil {
				t.Fatalf("accepted invalid frame: %v", snap)
			}
		})
	}
	header, body := n16c1aFrame("001", "091502", "100", "12")
	delete(header, "tr_key")
	if snap, ok := normalizeKRIndex(header, body, time.Now()); !ok || snap["upcode"] != "001" {
		t.Fatalf("body-only upcode was lost: %v", snap)
	}
}

func TestKRIndexShardPublishesDisplayOnly(t *testing.T) {
	url := os.Getenv("REDIS_TEST_URL")
	if url == "" {
		t.Skip("REDIS_TEST_URL must point to an isolated Redis container")
	}
	options, err := redis.ParseURL(url)
	if err != nil {
		t.Fatal(err)
	}
	host, port, err := net.SplitHostPort(options.Addr)
	if err != nil || options.DB != 15 || !net.ParseIP(host).IsLoopback() || port == "6379" || port == "6416" {
		t.Fatal("test requires an isolated non-default loopback Redis port and DB 15")
	}
	rdb := testRedis(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	const usKey = "md:index:NAS@IXIC"
	channels := []string{"md:indextick:kr:001", "md:indextick:kr:101", "md:indextick:kr:301"}
	keys := []string{usKey, "md:index:kr:001", "md:index:kr:101", "md:index:kr:301"}
	if count, err := rdb.DBSize(ctx).Result(); err != nil || count != 0 {
		t.Fatalf("test requires an empty isolated Redis database: keys=%d err=%v", count, err)
	}
	t.Cleanup(func() { rdb.Del(context.Background(), keys...) })
	usSnapshot := map[string]string{"price": "23000", "xsymbol": "NAS@IXIC"}
	if err := rdb.HSet(ctx, usKey, usSnapshot).Err(); err != nil {
		t.Fatal(err)
	}
	sub := rdb.PSubscribe(ctx, "md:*")
	defer sub.Close()
	if _, err := sub.Receive(ctx); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 1, 9, 15, 2, 123000000, kstZone)
	dir := t.TempDir()
	collector := newIndexObservationCollector(dir, func() time.Time { return now }, "kr-index-test")
	defer func() {
		if collector != nil {
			collector.close()
		}
	}()
	collector.BeginGeneration(0, 1)
	shard := &Shard{
		system: true, bus: &RedisBus{rdb: rdb}, indexObservations: collector,
		domesticSession: func() SessionState { return n16c1aSession("20261201") },
	}
	cases := []struct{ upcode, id, code, price, sign, rawChange, rawPct, change, pct string }{
		{"001", "kospi", "0001", "3821.25", "5", "3.20", "0.08", "-3.20", "-0.08"},
		{"101", "kospi200", "2001", "522.42", "2", "4.10", "0.79", "4.10", "0.79"},
		{"301", "kosdaq", "1001", "924.11", "4", "-2.30", "-0.24", "-2.30", "-0.24"},
	}
	for i, tc := range cases {
		collector.PrepareRegistration(0, 1, Sub{TrCd: indexObservationTR, TrKey: tc.upcode})
		collector.MarkSubscriptionResult(1, tc.upcode, registerOK, "", now.Add(-time.Millisecond))
		header, body := n16c1aFrame(tc.upcode, "091502", tc.price, "1200")
		body["sign"], body["change"], body["drate"] = tc.sign, tc.rawChange, tc.rawPct
		body["openjisu"], body["highjisu"], body["lowjisu"] = "520.00", "600.21", "510.02"
		if err := shard.handleFrame(ctx, 1, nil, indexObservationTR, header, body, now); err != nil {
			t.Fatal(err)
		}

		want := map[string]string{
			"kind": "index", "market": "kr", "upcode": tc.upcode, "index_id": tc.id, "code": tc.code,
			"source": "ls", "tr_cd": "IJ_", "tz": "Asia/Seoul",
			"price": tc.price, "sign": tc.sign, "change": tc.change, "change_pct": tc.pct,
			"open": "520.00", "high": "600.21", "low": "510.02", "cvolume": "1", "volume": "1200", "value": "20",
			"provider_time": "091502", "recv_ts": "1796084102123", "received_at": "2026-12-01T00:15:02.123Z",
		}
		key := keys[i+1]
		if got, err := rdb.HGetAll(ctx, key).Result(); err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("HASH %s = %v, want %v (err=%v)", key, got, want, err)
		}
		if ttl := rdb.TTL(ctx, key).Val(); ttl < snapshotKeyTTL-time.Second || ttl > snapshotKeyTTL {
			t.Fatalf("HASH %s TTL = %v", key, ttl)
		}
		message, err := sub.ReceiveMessage(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]string
		if err := json.Unmarshal([]byte(message.Payload), &got); err != nil || message.Channel != channels[i] || !reflect.DeepEqual(got, want) {
			t.Fatalf("Pub/Sub %s: %v, want %s: %v (err=%v)", message.Channel, got, channels[i], want, err)
		}
		if count := shard.indexticks.Load(); count != int64(i+1) {
			t.Fatalf("indexticks=%d after %d frame(s)", count, i+1)
		}
	}
	// Drain prior messages up to a sentinel on the same pattern subscription.
	if err := rdb.Publish(ctx, "md:kr-index-test-end", "").Err(); err != nil {
		t.Fatal(err)
	}
	if msg, err := sub.ReceiveMessage(ctx); err != nil || msg.Channel != "md:kr-index-test-end" {
		t.Fatalf("unexpected publication after IJ_ frames: %v (err=%v)", msg, err)
	}
	if got, err := rdb.HGetAll(ctx, usKey).Result(); err != nil || !reflect.DeepEqual(got, usSnapshot) {
		t.Fatalf("MK2 snapshot was altered: %v (err=%v)", got, err)
	}
	gotKeys, err := rdb.Keys(ctx, "*").Result()
	sort.Strings(gotKeys)
	sort.Strings(keys)
	if err != nil || !reflect.DeepEqual(gotKeys, keys) || shard.publishErrs.Load() != 0 {
		t.Fatalf("unexpected Redis writes/errors: keys=%v err=%v publishErrs=%d", gotKeys, err, shard.publishErrs.Load())
	}

	collector.close()
	collector = nil
	latest, err := loadLastIndexObservationTicks(filepath.Join(dir, "ticks-v1.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range cases {
		if record := latest[tc.upcode]; record.Jisu != tc.price || !record.RegistrationConfirmedBefore {
			t.Fatalf("missing journal record for %s: %+v", tc.upcode, record)
		}
	}
}
