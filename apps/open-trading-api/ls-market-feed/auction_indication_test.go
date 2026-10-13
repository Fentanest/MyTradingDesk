package main

import (
	"testing"
	"time"
)

func TestN13U10OfficialSubscriptionKeysAndDefaultOff(t *testing.T) {
	tests := []struct {
		s             Symbol
		mode, tr, key string
	}{
		{Symbol{Shcode: "005930", Market: "kospi"}, "krx", "YS3", "005930"},
		{Symbol{Shcode: "035720", Market: "kosdaq"}, "krx", "YK3", "035720"},
		{Symbol{Shcode: "005930", Market: "kospi"}, "unified", "UYS", "U005930   "},
	}
	for _, tc := range tests {
		sub, ok := auctionIndicationSubscriptionFor(tc.s, tc.mode)
		if !ok || sub.TrCd != tc.tr || sub.TrKey != tc.key {
			t.Fatalf("%s: got %#v/%v", tc.mode, sub, ok)
		}
		for _, active := range SubscriptionsFor(tc.s, []string{"trade", "quote", "vi"}, tc.mode) {
			if auctionIndicationTRs[active.TrCd] {
				t.Fatalf("auction TR activated without lifecycle policy: %#v", active)
			}
		}
	}
	if _, ok := auctionIndicationSubscriptionFor(Symbol{Shcode: "005930", Market: "kospi"}, "nxt"); ok {
		t.Fatal("unverified NYS enabled")
	}
	blocked := auctionIndicationBlocked("005930", "krx")
	if blocked["state"] != "unavailable" || blocked["reason"] != auctionBlockedWhy {
		t.Fatalf("blocked contract = %#v", blocked)
	}
}

func TestN13U10SwitchDefaultAndExplicitModes(t *testing.T) {
	for _, value := range []string{"", "off", "on"} {
		t.Run(value, func(t *testing.T) {
			t.Setenv("FEED_AUCTION_INDICATION", value)
			cfg := LoadConfig()
			if cfg.AuctionIndication != (value == "on") {
				t.Fatal("switch contract", value)
			}
			shard := NewShard(0, cfg, "", []Symbol{{Shcode: "005930", Market: "kospi"}}, nil, nil, true)
			shard.setAuctionDemand(map[string]time.Time{"kr:005930|krx": time.Now().Add(time.Minute)})
			count := 0
			for _, sub := range shard.registrations() {
				if auctionIndicationTRs[sub.TrCd] {
					count++
				}
			}
			want, budget := 0, 195
			if value == "on" {
				want, budget = 1, 190
			}
			if count != want || shard.subscriptionBudget() != budget {
				t.Fatal(value, count, shard.subscriptionBudget())
			}
			if budget+lsDeskOrderbookSlots+count > lsSessionSubscriptionCap {
				t.Fatal("capacity exceeded")
			}
		})
	}
}
