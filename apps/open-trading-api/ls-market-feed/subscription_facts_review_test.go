package main

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

func TestFactsReviewCapacityAndCompleteness(t *testing.T) {
	t.Run("6000 registrations", func(t *testing.T) {
		s := observationTestStore()
		gen := s.BeginGeneration(0)
		for i := 0; i < 6000; i++ {
			observationRegister(s, 0, gen, fmt.Sprintf("%06d", i), "US3")
		}
		facts := s.SubscriptionFacts()
		if len(facts.Registrations) != 6000 || s.unavailableRecords != 0 || !facts.Complete {
			t.Fatalf("records=%d unavailable=%d complete=%v bytes=%d", len(facts.Registrations), s.unavailableRecords, facts.Complete, s.payloadBytes)
		}
	})
	t.Run("current loss differs from history", func(t *testing.T) {
		s := observationTestStore()
		s.recordByteLimit = 1
		gen := s.BeginGeneration(0)
		observationRegister(s, 0, gen, "000660", "US3")
		facts := s.SubscriptionFacts()
		raw, _ := json.Marshal(facts)
		var wire map[string]any
		json.Unmarshal(raw, &wire)
		if facts.Complete || wire["registrations_complete"] != false || wire["unavailable_reason"] == nil || facts.RetentionTruncated {
			t.Fatal(string(raw))
		}
		s.EndGenerationAt(0, gen, "fixture", time.Now())
		s.BeginGeneration(0)
		facts = s.SubscriptionFacts()
		if !facts.Complete || !facts.RetentionTruncated {
			t.Fatal("current generation must recover; old loss must stay explicit", facts)
		}
	})
}
func TestFactsReviewTransitionDoesNotOverwriteDiagnostics(t *testing.T) {
	rdb := testRedis(t)
	ctx := context.Background()
	s := observationTestStore()
	b := &RedisBus{rdb: rdb, observations: s}
	key := subscriptionStatusKey("GSC", "MSFT")
	rdb.Del(ctx, key)
	t.Cleanup(func() { rdb.Del(ctx, key) })
	diagnostic := map[string]string{"tr_cd": "GSC", "symbol": "MSFT", "kind": "ack", "response_code": registerOK}
	if err := b.PublishSubscriptionStatus(ctx, diagnostic); err != nil {
		t.Fatal(err)
	}
	before := rdb.Get(ctx, key).Val()
	gen := s.BeginGeneration(0)
	ref := s.PrepareRegistration(0, gen, Sub{"GSC", "82MSFT            "}, "unified", []Symbol{{Market: "us-nasdaq", Shcode: "MSFT"}})[0]
	s.MarkSubscriptionFrame(ref, map[string]any{"trdtm": "093001", "ovsdate": "20261113"}, time.Now())
	b.publishSubscriptionTransition(ctx, ref)
	if after := rdb.Get(ctx, key).Val(); after != before {
		t.Fatal("receiver fact overwrote diagnostic", after)
	}
	s.EndGenerationAt(0, gen, "fixture", time.Now())
	if after := rdb.Get(ctx, key).Val(); after != before {
		t.Fatal("ended fact polluted diagnostic", after)
	}
}
func TestFactsReviewRetentionLossStaysVisible(t *testing.T) {
	s := observationTestStore()
	s.tombstoneLimit = 1
	for i := 0; i < 2; i++ {
		gen := s.BeginGeneration(0)
		s.EndGenerationAt(0, gen, "fixture", time.Now())
	}
	if f := s.SubscriptionFacts(); !f.RetentionTruncated || !f.Complete {
		t.Fatal(f)
	}
	if !s.SubscriptionFacts().RetentionTruncated {
		t.Fatal("history-loss marker was cleared")
	}
}
