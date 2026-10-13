package main

import (
	"testing"
	"time"
)

func TestFeedHealthStatusReflectsCoreShardConnectivity(t *testing.T) {
	cases := []struct {
		name    string
		redisOK bool
		counts  feedCounters
		want    string
	}{
		{"all core shards connected", true, feedCounters{shards: 3, connected: 3}, "ok"},
		{"redis unavailable", false, feedCounters{shards: 3, connected: 3}, "degraded"},
		{"no core shards", true, feedCounters{}, "degraded"},
		{"partial core connection", true, feedCounters{shards: 3, connected: 2}, "degraded"},
		{"investor side channel disconnected", true, feedCounters{shards: 3, connected: 3, investorShards: 1}, "ok"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := feedHealthStatus(tc.redisOK, tc.counts); got != tc.want {
				t.Fatalf("feedHealthStatus=%q want %q", got, tc.want)
			}
		})
	}
}

func TestEphemeralHealthKeysOutliveSeveralPublishIntervals(t *testing.T) {
	if sessionStateTTL < 3*sessionPublishInterval {
		t.Fatalf("session TTL %s is shorter than three publish intervals", sessionStateTTL)
	}
	if feedStatusTTL < 3*statusPublishInterval {
		t.Fatalf("feed status TTL %s is shorter than three publish intervals", feedStatusTTL)
	}
}

func TestSocketStatusesKeepPerShardSubscriptionAndTickFacts(t *testing.T) {
	cfg := Config{Subscribe: []string{"trade", "quote"}}
	shard := NewShard(7, cfg, "token", []Symbol{usSymbol("NAS", "AAPL")}, nil, func() string { return "정규장" }, false)
	shard.quotes.setLive("us:AAPL", true) // trade + orderbook
	shard.connected.Store(true)
	shard.subscribed.Store(2)
	observed := time.Date(2026, 9, 5, 13, 14, 15, 0, time.UTC)
	shard.lastTickAt.Store(observed.UnixMilli())
	shard.reconnects.Store(3)

	got := socketStatuses([]*Shard{shard})
	if len(got) != 1 {
		t.Fatalf("socket statuses=%d, want 1", len(got))
	}
	status := got[0]
	if status.ID != 7 || status.Market != "us" || status.Status != "ok" {
		t.Fatalf("socket identity/status mismatch: %+v", status)
	}
	if status.Subscribed != 2 || status.Total != 2 || status.LastTickAt != observed.Format(time.RFC3339Nano) || status.Reconnects != 3 {
		t.Fatalf("socket counters mismatch: %+v", status)
	}

	shard.subscribed.Store(1)
	if partial := socketStatuses([]*Shard{shard})[0]; partial.Status != "error" {
		t.Fatalf("partial subscription must be red/error: %+v", partial)
	}
}

func TestOneDisconnectedSocketTurnsOnlyItsOwnCellRed(t *testing.T) {
	cfg := Config{Subscribe: []string{"trade"}}
	green := NewShard(1, cfg, "token", []Symbol{usSymbol("NAS", "AAPL")}, nil, func() string { return "정규장" }, false)
	red := NewShard(2, cfg, "token", []Symbol{usSymbol("NAS", "MSFT")}, nil, func() string { return "정규장" }, false)
	green.connected.Store(true)
	green.subscribed.Store(1)
	red.connected.Store(false)
	red.subscribed.Store(0)

	got := socketStatuses([]*Shard{green, red})
	if got[0].Status != "ok" || got[1].Status != "error" {
		t.Fatalf("one disconnect leaked into another socket cell: %+v", got)
	}
}
