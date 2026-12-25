package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

// LS registration ACKs carry no tr_key (broker spec §12.1). The 2026-09-23
// deployment activated receipts only from the ACK, so every shard died on its
// first trade frame with "no active receipt" and reconnected in a loop, growing
// the authority ledger toward its cap. The first data frame must activate.
func TestWriterAuthorityKeylessAckActivatesOnFirstTradeFrame(t *testing.T) {
	for _, tc := range []struct {
		tr  string
		sym Symbol
	}{
		{"US3", Symbol{Shcode: "005930", Market: "kospi"}},
		{"GSC", Symbol{Shcode: "SOXL", Market: "us-amex", RealtimeKey: padRight("81SOXL", 18), TradeTR: overseasTradeTR, QuoteTR: overseasQuoteTR}},
	} {
		t.Run(tc.tr, func(t *testing.T) {
			rdb := testRedis(t)
			ctx := context.Background()
			authority := openTestAuthority(t, rdb, lastKey(tc.sym.Shcode))
			store := newObservationStore()
			bus := &RedisBus{rdb: rdb, roller: newMinuteRollerWithObservations(rdb, store), observations: store}
			bus.AttachWriterAuthority(authority)
			bus.defaultRealtime.axis.Store("unified")
			shard := NewShard(0, Config{Subscribe: []string{"trade"}, FeedMode: "unified"}, "fixture", []Symbol{tc.sym}, bus, func() string { return "본장" }, false)
			writers, err := newWriterGeneration(ctx, authority, shard)
			if err != nil {
				t.Fatal(err)
			}
			frame := observationFixture(t, tc.tr).Response
			key := toStr(frame.Header["tr_key"])
			if _, ok := writers.find(tc.tr, key, tc.sym.Shcode, false); !ok {
				t.Fatal("fixture registration has no allocated receipt")
			}

			client, peer := observationPair(t)
			done := make(chan error, 1)
			go func() { done <- shard.receiveWithAuthority(ctx, client, 1, writers) }()
			ack := map[string]any{"header": map[string]string{"tr_cd": tc.tr, "rsp_cd": "00000"}}
			if err := peer.WriteJSON(ack); err != nil {
				t.Fatal(err)
			}
			if err := peer.WriteJSON(frame); err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(testWaitLimit(t))
			for time.Now().Before(deadline) {
				if _, ok := writers.find(tc.tr, key, tc.sym.Shcode, true); ok {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			_ = peer.Close()
			var recvErr error
			select {
			case recvErr = <-done:
			case <-time.After(testWaitLimit(t)):
				t.Fatal("receive did not stop")
			}
			if recvErr != nil && strings.Contains(recvErr.Error(), "no active receipt") {
				t.Fatalf("keyless ACK left the receipt inactive: %v", recvErr)
			}
			if _, ok := writers.find(tc.tr, key, tc.sym.Shcode, true); !ok {
				t.Fatal("first trade frame did not activate the receipt")
			}
			if shard.ticks.Load() != 1 {
				t.Fatalf("tick was not published: ticks=%d err=%v", shard.ticks.Load(), recvErr)
			}
		})
	}
}
