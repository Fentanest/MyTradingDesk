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
		for _, active := range SubscriptionsFor(tc.s, []string{"trade", "quote"}, tc.mode) {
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
	tests := []struct {
		value        string
		want, budget int
	}{
		{"", 1, 190},        // unset defaults on
		{"on", 1, 190},      // explicit on
		{"off", 0, 195},     // explicit kill-switch
		{"invalid", 0, 195}, // unknown values fail closed
	}
	for _, tc := range tests {
		t.Run(tc.value, func(t *testing.T) {
			t.Setenv("FEED_AUCTION_INDICATION", tc.value)
			cfg := LoadConfig()
			if cfg.AuctionIndication != (tc.want == 1) {
				t.Fatal("switch contract", tc.value)
			}
			shard := NewShard(0, cfg, "", []Symbol{{Shcode: "005930", Market: "kospi"}}, nil, nil, true)
			shard.setAuctionDemand(map[string]time.Time{"kr:005930|krx": time.Now().Add(time.Minute)})
			count := 0
			for _, sub := range shard.registrations() {
				if auctionIndicationTRs[sub.TrCd] {
					count++
				}
			}
			if count != tc.want || shard.subscriptionBudget() != tc.budget {
				t.Fatal(tc.value, count, shard.subscriptionBudget())
			}
			if tc.budget+lsDeskOrderbookSlots+count > lsSessionSubscriptionCap {
				t.Fatal("capacity exceeded")
			}
		})
	}
}
