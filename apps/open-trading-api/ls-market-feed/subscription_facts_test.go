package main

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/redis/go-redis/v9"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func factsFor(t *testing.T, s *observationStore, revision uint64) subscriptionFactWire {
	t.Helper()
	for _, f := range s.SubscriptionFacts().Registrations {
		if f.RegistrationRevision == revision {
			return f
		}
	}
	t.Fatal("fact missing", revision)
	return subscriptionFactWire{}
}
func TestSubscriptionFactsWritesAndGlobalConnectionAreNotApplication(t *testing.T) {
	s := observationTestStore()
	gen := s.BeginGeneration(7)
	ref := observationRegister(s, 7, gen, "000660", "US3")
	s.MarkWriteStarted([]observationRef{ref})
	s.MarkWriteCompleted([]observationRef{ref})
	q := factsFor(t, s, 1)
	if q.ApplyState != "unconfirmed" || q.ConfirmedAt != nil || q.WriteCompletedAt == nil {
		t.Fatal(q)
	}
	at := time.Now()
	for _, key := range []string{"", "005930"} {
		if refs := s.MarkSubscriptionResponse(7, gen, "US3", key, registerOK, at); len(refs) != 0 {
			t.Fatal("unattributed ACK confirmed", key)
		}
	}
	if q = factsFor(t, s, 1); q.ApplyState != "unconfirmed" {
		t.Fatal(q)
	}
	if refs := s.MarkSubscriptionResponse(7, gen, "US3", "000660", "10003", at); len(refs) != 1 {
		t.Fatal(refs)
	}
	if q = factsFor(t, s, 1); q.ApplyState != "failed" || q.FailureAt == nil || q.FailureCode != "10003" {
		t.Fatal(q)
	}
	// Same clock resolution still respects observed processing order.
	owner := s.MarkValidReceived(7, gen, "kospi", "000660", "US3", "trade", "000660")
	if !s.MarkSubscriptionFrame(owner, map[string]any{"chetime": "153011"}, at) {
		t.Fatal("actual frame did not recover")
	}
	q = factsFor(t, s, 1)
	if q.ApplyState != "confirmed" || q.ConfirmationKind != "frame" || q.LastFrameSourceTime["chetime"] != "153011" {
		t.Fatal(q)
	}
}
func TestSubscriptionFactsExactACKAndNewGenerationAndReleasedKey(t *testing.T) {
	s := observationTestStore()
	gen := s.BeginGeneration(0)
	ref := observationRegister(s, 0, gen, "000660", "US3")
	s.MarkWriteStarted([]observationRef{ref})
	now := time.Now()
	if len(s.MarkSubscriptionResponse(0, gen, "US3", "000660", registerOK, now)) != 1 {
		t.Fatal("attributed ACK not confirmed")
	}
	if q := factsFor(t, s, 1); q.ApplyState != "confirmed" || q.ConfirmationKind != "attributed_ack" {
		t.Fatal(q)
	}
	s.EndSubscription(0, gen, Sub{"US3", "000660"}, now.Add(time.Second))
	newRef := observationRegister(s, 0, gen, "000660", "US3")
	s.MarkWriteStarted([]observationRef{newRef})
	if len(s.MarkSubscriptionResponse(0, gen, "US3", "000660", registerOK, now.Add(2*time.Second))) != 0 {
		t.Fatal("late old revision ACK guessed")
	}
	if q := factsFor(t, s, 2); q.ApplyState != "unconfirmed" {
		t.Fatal(q)
	}
	frame := s.MarkValidReceived(0, gen, "kospi", "000660", "US3", "trade", "000660")
	s.MarkSubscriptionFrame(frame, map[string]any{"chetime": "100000"}, now.Add(3*time.Second))
	if q := factsFor(t, s, 2); q.ApplyState != "confirmed" {
		t.Fatal(q)
	}
	s.EndGenerationAt(0, gen, "read_error", now.Add(4*time.Second))
	next := s.BeginGeneration(0)
	observationRegister(s, 0, next, "000660", "US3")
	if s.MarkSubscriptionFrame(frame, map[string]any{"chetime": "100001"}, now.Add(5*time.Second)) {
		t.Fatal("old generation revived")
	}
	q := factsFor(t, s, 3)
	if q.ApplyState != "unconfirmed" || q.GenerationID == factsFor(t, s, 2).GenerationID {
		t.Fatal(q)
	}
	facts := s.SubscriptionFacts()
	if len(facts.Generations) != 2 || facts.Generations[0].EndedAt == nil || facts.Generations[1].EndedAt != nil {
		t.Fatal(facts.Generations)
	}
}
func TestSubscriptionFactsNativeKRAndUSFramesKeepRawClockAndOwner(t *testing.T) {
	for _, tr := range []string{"US3", "UH1", "GSC", "GSH"} {
		t.Run(tr, func(t *testing.T) {
			s := observationTestStore()
			bus, _ := observationTestBus(t, s)
			frame := observationFixture(t, tr)
			code := codeFromFrame(tr, frame.Response.Header, frame.Response.Body)
			market := "kospi"
			if tr == "GSC" || tr == "GSH" {
				market = "us-nasdaq"
			}
			cfg := Config{FeedMode: "unified", Subscribe: []string{"trade", "quote"}}
			shard := NewShard(0, cfg, "fixture", []Symbol{{Market: market, Shcode: code}}, bus, func() string { return "본장" }, false)
			gen := s.BeginGeneration(0)
			key := toStr(frame.Response.Header["tr_key"])
			refs := s.PrepareRegistration(0, gen, Sub{tr, key}, "unified", []Symbol{{Market: market, Shcode: code}})
			s.MarkWriteStarted(refs)
			s.MarkWriteCompleted(refs)
			if tr == "US3" || tr == "GSC" {
				sink := writerSinkFor(Symbol{Market: market, Shcode: code}, Sub{tr, key}, "unified")
				s.BindSubscriptionOwner(refs, WriterReceipt{Namespace: "fixture", Counter: 1, Token: "allocator-private-token", OwnerID: "public-owner", Sink: sink})
			}
			now := time.Now()
			if err := shard.handleFrame(context.Background(), gen, nil, tr, frame.Response.Header, frame.Response.Body, now); err != nil {
				t.Fatal(err)
			}
			facts := s.SubscriptionFacts()
			if len(facts.Registrations) != 1 {
				t.Fatal(facts)
			}
			q := facts.Registrations[0]
			if q.ApplyState != "confirmed" || q.ConfirmationKind != "frame" || q.LastFrameReceivedAt == nil || *q.LastFrameReceivedAt != now.UTC().Format(time.RFC3339Nano) {
				t.Fatal(q)
			}
			if tr == "GSH" {
				if q.LastFrameSourceTime["loctime"] == "" || q.LastFrameSourceTime["date"] != "" {
					t.Fatal("invented date or lost raw loctime", q)
				}
			}
			raw, _ := json.Marshal(facts)
			if strings.Contains(string(raw), "allocator-private-token") || strings.Contains(string(raw), "fixture-token") {
				t.Fatal("private data published")
			}
			if (tr == "US3" || tr == "GSC") && (q.OwnerID == nil || *q.OwnerID != "public-owner") {
				t.Fatal(q)
			}
		})
	}
}
func TestSubscriptionFactsLossScopeAndNoSilentFiveHundredLimit(t *testing.T) {
	s := observationTestStore()
	gen := s.BeginGeneration(2)
	var first observationRef
	for i := 0; i < 650; i++ {
		ref := observationRegister(s, 2, gen, fmt.Sprintf("%06d", i), "US3")
		if i == 0 {
			first = ref
		}
	}
	if facts := s.SubscriptionFacts(); !facts.Complete || len(facts.Registrations) != 650 || facts.InternalDiscardTrackingComplete {
		t.Fatal("partial list or false no-discard guarantee", len(facts.Registrations))
	}
	s.MarkCandleDiscardTrackingReady()
	at := time.Now()
	s.MarkFrameDiscard(first, WriterReceipt{}, at, "future_tick")
	facts := s.SubscriptionFacts()
	if !facts.InternalDiscardTrackingComplete || facts.Registrations[0].Count != 1 || facts.Registrations[0].Scope != "key" || facts.Generations[0].Count != 0 {
		t.Fatal("wrong loss scope", facts.Registrations[0], facts.Generations)
	}
	s.MarkShardDiscard(2, gen, at.Add(time.Second), "malformed_json")
	if g := s.SubscriptionFacts().Generations[0]; g.Count != 1 || g.Scope != "shard" {
		t.Fatal(g)
	}
}
func TestSubscriptionFactsPublisherDoesNotCreateOrRenewGlobalLiveness(t *testing.T) {
	rdb := testRedis(t)
	ctx := context.Background()
	key := "md:feed:status"
	rdb.Del(ctx, key)
	t.Cleanup(func() { rdb.Del(ctx, key) })
	s := observationTestStore()
	b := &RedisBus{rdb: rdb, observations: s}
	if err := b.PublishSubscriptionFacts(ctx); err == nil || rdb.Exists(ctx, key).Val() != 0 {
		t.Fatal("created global liveness", err)
	}
	if err := b.SetStatus(ctx, map[string]string{"observed_at_unix_ms": "123"}); err != nil {
		t.Fatal(err)
	}
	before := rdb.PTTL(ctx, key).Val()
	if err := b.PublishSubscriptionFacts(ctx); err != nil {
		t.Fatal(err)
	}
	after := rdb.PTTL(ctx, key).Val()
	if after <= 0 || after > before || rdb.HGet(ctx, key, "observed_at_unix_ms").Val() != "123" {
		t.Fatal("renewed global clock/TTL", before, after)
	}
	var facts subscriptionFactsSnapshot
	if err := json.Unmarshal([]byte(rdb.HGet(ctx, key, "subscription_facts").Val()), &facts); err != nil || facts.SchemaVersion != 1 || !facts.Complete || facts.ObservedAt == 0 {
		t.Fatal(facts, err)
	}
}

type factsBlockFirstEval struct {
	redis.Hook
	entered, release chan struct{}
	once             sync.Once
}

func (h *factsBlockFirstEval) DialHook(next redis.DialHook) redis.DialHook { return next }
func (h *factsBlockFirstEval) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}
func (h *factsBlockFirstEval) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		if cmd.Name() == "eval" {
			h.once.Do(func() { close(h.entered); <-h.release })
		}
		return next(ctx, cmd)
	}
}
func TestSubscriptionFactsPublisherSerializesSnapshotTimeWithWrite(t *testing.T) {
	rdb := testRedis(t)
	ctx := context.Background()
	rdb.Del(ctx, "md:feed:status")
	t.Cleanup(func() { rdb.Del(ctx, "md:feed:status") })
	rdb.HSet(ctx, "md:feed:status", "observed_at_unix_ms", "1")
	var clocks atomic.Int64
	s := newObservationStoreWithClock(func() time.Time { return time.UnixMilli(1000 + clocks.Add(1)) })
	b := &RedisBus{rdb: rdb, observations: s}
	hook := &factsBlockFirstEval{entered: make(chan struct{}), release: make(chan struct{})}
	rdb.AddHook(hook)
	done := make(chan error, 2)
	go func() { done <- b.PublishSubscriptionFacts(ctx) }()
	<-hook.entered
	go func() { done <- b.PublishSubscriptionFacts(ctx) }()
	time.Sleep(10 * time.Millisecond)
	if clocks.Load() != 1 {
		t.Fatal("new caller captured before old write completed")
	}
	close(hook.release)
	for i := 0; i < 2; i++ {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	var facts subscriptionFactsSnapshot
	if err := json.Unmarshal([]byte(rdb.HGet(ctx, "md:feed:status", "subscription_facts").Val()), &facts); err != nil || facts.ObservedAt != 1002 {
		t.Fatal(facts, err)
	}
}
