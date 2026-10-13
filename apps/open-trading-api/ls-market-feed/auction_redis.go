package main

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/redis/go-redis/v9"
	"time"
)

// Ownership replacement, conditional value replacement, and invalidation each
// form one Redis transaction. Late A writes/deletes cannot damage new owner B.
var auctionStartScript = redis.NewScript(`
redis.call('SET',KEYS[1],ARGV[1],'PX',ARGV[3])
redis.call('DEL',KEYS[2])
local f=cjson.decode(ARGV[2]); for k,v in pairs(f) do redis.call('HSET',KEYS[2],k,v) end
redis.call('PEXPIRE',KEYS[2],ARGV[3]);redis.call('PUBLISH',KEYS[3],ARGV[2]);return 1
`)
var auctionWriteScript = redis.NewScript(`
if redis.call('GET',KEYS[1])~=ARGV[1] then return 0 end
local f=cjson.decode(ARGV[2])
local revision=tonumber(redis.call('HGET',KEYS[2],'lifecycle_revision') or '0')
if revision>tonumber(f.lifecycle_revision or '0') then return 0 end
local old=redis.call('HGET',KEYS[2],'source_time')
if old and f.source_time and old>f.source_time then return 0 end
redis.call('DEL',KEYS[2]);for k,v in pairs(f) do redis.call('HSET',KEYS[2],k,v) end
redis.call('PEXPIRE',KEYS[1],ARGV[3]);redis.call('PEXPIRE',KEYS[2],ARGV[3])
redis.call('PUBLISH',KEYS[3],ARGV[2]);return 1
`)
var auctionRetireScript = redis.NewScript(`
if redis.call('GET',KEYS[1])~=ARGV[1] then return 0 end
redis.call('DEL',KEYS[1],KEYS[2]);redis.call('PUBLISH',KEYS[3],ARGV[2]);return 1
`)

func auctionRedisKeys(fields map[string]string) []string {
	venue, code := fields["venue"], fields["symbol"]
	return []string{"md:auction-indication:active:" + venue + ":" + code, auctionIndicationRedisKey(venue, code), auctionIndicationTopic(venue, code)}
}

var auctionRenewScript = redis.NewScript(`
if redis.call('GET',KEYS[1])~=ARGV[1] then return 0 end
return redis.call('PEXPIRE',KEYS[1],ARGV[2])
`)

func (b *RedisBus) renewAuction(ctx context.Context, fields map[string]string) error {
	return auctionRenewScript.Run(ctx, b.rdb, auctionRedisKeys(fields)[:1], fields["activation_id"], auctionTTL.Milliseconds()).Err()
}
func (b *RedisBus) startAuction(ctx context.Context, fields map[string]string) error {
	raw, _ := json.Marshal(fields)
	return auctionStartScript.Run(ctx, b.rdb, auctionRedisKeys(fields), fields["activation_id"], string(raw), auctionTTL.Milliseconds()).Err()
}
func (b *RedisBus) writeAuction(ctx context.Context, fields map[string]string) error {
	raw, _ := json.Marshal(fields)
	written, err := auctionWriteScript.Run(ctx, b.rdb, auctionRedisKeys(fields), fields["activation_id"], string(raw), auctionTTL.Milliseconds()).Int()
	if err == nil && written != 1 {
		return fmt.Errorf("auction activation superseded")
	}
	return err
}
func (b *RedisBus) retireAuction(ctx context.Context, fields map[string]string, reason string) error {
	event := map[string]string{"schema_version": "1", "symbol": fields["symbol"], "venue": fields["venue"], "state": "invalidated", "reason": reason}
	raw, _ := json.Marshal(event)
	return auctionRetireScript.Run(ctx, b.rdb, auctionRedisKeys(fields), fields["activation_id"], string(raw)).Err()
}
func (s *Shard) runAuctionClock(ctx context.Context, generation uint64) {
	for {
		now := time.Now()
		delay := time.Second
		s.auction.mu.Lock()
		for _, v := range s.auction.active {
			if d := v.Window.End.Sub(now); d > 0 && d < delay {
				delay = d
			}
		}
		s.auction.mu.Unlock()
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case now := <-timer.C:
			s.maintainAuctions(ctx, now)
		}
	}
}
