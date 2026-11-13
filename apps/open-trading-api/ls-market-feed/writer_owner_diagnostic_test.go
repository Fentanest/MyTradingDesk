package main

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"strings"
	"testing"
	"time"
)

func TestCandleRejectionDiagnosticHasGenerationsWithoutTokens(t *testing.T) {
	for _, mismatch := range []string{"token", "namespace", "incarnation"} {
		t.Run(mismatch, func(t *testing.T) {
			rdb := testRedis(t)
			ctx := context.Background()
			code := "__owner_diagnostic__"
			authority := openTestAuthority(t, rdb, candleKey(code))
			sink := authorityTestSink(code)
			old := allocateAuthorityReceipt(t, authority, sink)
			if err := authority.BindOwner(old, writerOwnerBinding{ProcessBootID: "old-boot", ShardID: 0, SocketGeneration: 1, RegistrationRevision: 1}); err != nil {
				t.Fatal(err)
			}
			if err := authority.Activate(ctx, old); err != nil {
				t.Fatal(err)
			}
			if !authority.Retire(ctx, old) {
				t.Fatal("fixture old owner not retired")
			}
			newer := allocateAuthorityReceipt(t, authority, sink)
			if err := authority.BindOwner(newer, writerOwnerBinding{ProcessBootID: "new-boot", ShardID: 1, SocketGeneration: 2, RegistrationRevision: 3}); err != nil {
				t.Fatal(err)
			}
			if err := authority.Activate(ctx, newer); err != nil {
				t.Fatal(err)
			}
			const original = `{"ts":100,"o":777,"h":777,"l":777,"c":777,"v":1}`
			if err := rdb.RPush(ctx, candleKey(code), original).Err(); err != nil {
				t.Fatal(err)
			}
			switch mismatch {
			case "namespace":
				if err := rdb.Set(ctx, writerAuthorityRedisRoot, "different-namespace", 0).Err(); err != nil {
					t.Fatal(err)
				}
			case "incarnation":
				if err := rdb.Set(ctx, writerAuthorityRedisIncarnation, "different-incarnation", 0).Err(); err != nil {
					t.Fatal(err)
				}
			}
			roller := newMinuteRollerWithObservations(rdb, newObservationStore())
			roller.authority = authority
			configureTestLegacyCandleDefault(roller)
			bucket := minuteTsKST(time.Now())
			bar := minuteBar{Ts: bucket, Open: 100, High: 103, Low: 100, Cls: 103, Vol: 2, authority: old, observedTrade: true}
			var logs bytes.Buffer
			previous := log.Writer()
			log.SetOutput(&logs)
			defer log.SetOutput(previous)
			authority.transition.RLock()
			roller.flush(ctx, code, &bar)
			authority.transition.RUnlock()
			line := logs.String()
			for _, want := range []string{"mode=rejected_retired", "sink=" + sink.key(), fmt.Sprintf("bucket=%d", bucket), "old_owner=" + old.OwnerID + "@old-boot/0/1/1", "current_owner=" + newer.OwnerID + "@new-boot/1/2/3", "mismatch=" + mismatch} {
				if !strings.Contains(line, want) {
					t.Fatalf("diagnostic missing public field %q", want)
				}
			}
			if strings.Contains(line, old.Token) || strings.Contains(line, newer.Token) || strings.Contains(line, " token=") {
				t.Fatal("private writer token leaked")
			}
			if rows, err := rdb.LRange(ctx, candleKey(code), 0, -1).Result(); err != nil || len(rows) != 1 || rows[0] != original {
				t.Fatal("diagnostic changed the rejected-write fence")
			}
			t.Logf("mismatch=%s sink/bucket/old-current-generation=true raw_token=false write=fenced", mismatch)
		})
	}
}
