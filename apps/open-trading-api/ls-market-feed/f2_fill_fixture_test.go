package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func f2FeedRedisURL(t *testing.T) string {
	t.Helper()
	raw := os.Getenv("REDIS_TEST_URL")
	if raw == "" {
		t.Skip("REDIS_TEST_URL required for F2 fixture")
	}
	opt, err := redis.ParseURL(raw)
	if err != nil {
		t.Fatal(err)
	}
	host, port, err := net.SplitHostPort(opt.Addr)
	if err != nil || opt.DB != 15 || (host != "localhost" && net.ParseIP(host) == nil) ||
		(host != "localhost" && !net.ParseIP(host).IsLoopback()) || (port != "6379" && port != "6416") {
		t.Fatalf("F2 fixture requires loopback Redis DB 15 at 6379 or 6416: %q", opt.Addr)
	}
	return raw
}

func TestF2FixtureFeedRedisReplayAnd0755Rebuild(t *testing.T) {
	url := f2FeedRedisURL(t)
	for _, provider := range []string{providerLS, providerKIS} {
		t.Run(provider, func(t *testing.T) {
			bus, err := NewRedisBus(url)
			if err != nil {
				t.Fatal(err)
			}
			defer bus.rdb.Close()
			ctx := context.Background()
			if err := bus.rdb.Ping(ctx).Err(); err != nil {
				t.Fatal(err)
			}
			channel, recent, status := "md:fill:"+provider, "md:fill:"+provider+":recent", "md:fill:status:"+provider
			if err := bus.rdb.Del(ctx, recent, status).Err(); err != nil {
				t.Fatal(err)
			}
			defer bus.rdb.Del(ctx, recent, status)
			at := time.Date(2026, 9, 24, 7, 55, 0, 0, time.FixedZone("KST", 9*60*60))
			newShard := func() *Shard {
				if provider == providerLS {
					return NewShard(0, Config{}, "fixture-token", nil, bus, nil, true)
				}
				return NewKISShard(0, Config{KISHTSID: "SYNTHETIC_HTS_SENTINEL"},
					kisKey{ID: kisOrderKeyID, Active: true, SharedWithOrder: true},
					newKISApprovals("http://unused.invalid"), nil, nil, bus, nil)
			}
			trs := append([]string(nil), lsAccountTROrder...)
			if provider == providerKIS {
				trs = []string{"H0STCNI0", "H0GSCNI0"}
			}
			old := newShard()
			old.beginNotices(ctx, at.Add(-time.Minute))
			for _, tr := range trs {
				old.noticeACK(ctx, tr, true, at.Add(-time.Minute))
			}
			oldID := old.noticeStatus()["session_id"]
			old.noticeState(ctx, "closed", at)
			if got := bus.rdb.HGet(ctx, status, "session_state").Val(); got != "closed" {
				t.Fatalf("07:55 old state=%q", got)
			}
			shard := newShard()
			if subs := shard.registrations(); len(subs) < 2 || subs[0].TrCd != trs[0] || subs[1].TrCd != trs[1] {
				t.Fatalf("notice registration was not first: %v", subs)
			}
			shard.beginNotices(ctx, at.Add(time.Second))
			newID := shard.noticeStatus()["session_id"]
			if newID == oldID || bus.rdb.HGet(ctx, status, "session_state").Val() != "reconnecting" {
				t.Fatal("new 07:55 generation was not reconnecting")
			}
			for _, tr := range trs {
				shard.noticeACK(ctx, tr, true, at.Add(2*time.Second))
			}
			if bus.rdb.HGet(ctx, status, "session_state").Val() != "registered" {
				t.Fatal("new 07:55 generation did not register")
			}
			old.noticeState(ctx, "closed", at.Add(3*time.Second))
			if bus.rdb.HGet(ctx, status, "session_id").Val() != newID {
				t.Fatal("old generation overwrote new status")
			}
			pubsub := bus.rdb.Subscribe(ctx, channel)
			defer pubsub.Close()
			if _, err := pubsub.Receive(ctx); err != nil {
				t.Fatal(err)
			}
			var wantBody map[string]any
			for seq := 1; seq <= 3; seq++ {
				// Only the stock fill TRs are published (F2-18); SC0 and the
				// other account TRs never reach md:fill:ls.
				published := trs
				if provider == providerLS {
					published = []string{"SC1", "AS1"}
				}
				tr := published[(seq-1)%len(published)]
				if provider == providerLS {
					wantBody = map[string]any{"accno": "SYNTHETIC_ACCOUNT_SENTINEL", "ordno": fmt.Sprint(seq)}
					if err := shard.handleFrame(ctx, 0, nil, tr, map[string]any{"tr_cd": tr}, wantBody, at.Add(time.Duration(seq+3)*time.Second)); err != nil {
						t.Fatal(err)
					}
				} else {
					tr = trs[0]
					material := kisCipherMaterial{key: "12345678901234567890123456789012", iv: "1234567890abcdef"}
					if seq == 1 {
						ack := fmt.Sprintf(`{"header":{"tr_id":"H0STCNI0","tr_key":"SYNTHETIC_HTS_SENTINEL"},"body":{"rt_cd":"0","msg1":"SUBSCRIBE SUCCESS","output":{"iv":"%s","key":"%s"}}}`, material.iv, material.key)
						if _, _, err := shard.decodeKIS([]byte(ack)); err != nil {
							t.Fatal(err)
						}
					}
					plain := fmt.Sprintf("cust1^SYNTHETIC_ACCOUNT_SENTINEL^%d^0999^02^00^00^00^005930^3^70100^093015^N^2^Y^001^3", seq)
					frames, _, err := shard.decodeKIS([]byte("1|H0STCNI0|001|" + encryptKISNoticeFixture(t, material, plain)))
					if err != nil || len(frames) != 1 {
						t.Fatalf("KIS frame decode: %v", err)
					}
					wantBody = frames[0].body
					if err := shard.handleFrame(ctx, 0, nil, frames[0].trCd, frames[0].header, frames[0].body, at.Add(time.Duration(seq+3)*time.Second)); err != nil {
						t.Fatal(err)
					}
				}
				select {
				case msg := <-pubsub.Channel():
					var notice fillNotice
					if err := json.Unmarshal([]byte(msg.Payload), &notice); err != nil {
						t.Fatal(err)
					}
					if notice.Provider != provider || notice.TrCd != tr || notice.Seq != uint64(seq) || notice.SessionID != newID || !reflect.DeepEqual(notice.Body, wantBody) {
						t.Fatalf("published notice mismatch: provider=%s tr=%s seq=%d session_match=%v body_equal=%v", notice.Provider, notice.TrCd, notice.Seq, notice.SessionID == newID, reflect.DeepEqual(notice.Body, wantBody))
					}
				case <-time.After(testWaitLimit(t)):
					t.Fatal("pub/sub notice not received")
				}
			}
			items, err := bus.rdb.LRange(ctx, recent, 0, -1).Result()
			if err != nil || len(items) != 3 {
				t.Fatalf("recent list size=%d err=%v", len(items), err)
			}
			registrations := bus.rdb.HGet(ctx, status, "registrations").Val()
			if !strings.HasPrefix(registrations, "[") {
				t.Fatalf("producer registrations format changed: %q", registrations)
			}
			t.Logf("provider=%s 07:55 closed->reconnecting->registered first=%v seq=1,2,3 session_changed=true pubsub=3 recent=3", provider, trs)
		})
	}
}
