package main

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/redis/go-redis/v9"
)

func waitReadFact(t *testing.T, s *observationStore, after time.Time) time.Time {
	t.Helper()
	for deadline := time.Now().Add(testWaitLimit(t)); time.Now().Before(deadline); {
		for _, g := range s.SubscriptionFacts().Generations {
			if g.LastReadAt != nil {
				at, e := time.Parse(time.RFC3339Nano, *g.LastReadAt)
				if e == nil && at.After(after) {
					return at
				}
			}
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("read watermark did not advance")
	return time.Time{}
}
func TestFactsReadIncludesControlOnQuietLSAndKIS(t *testing.T) {
	for _, provider := range []string{"ls", "kis"} {
		t.Run(provider, func(t *testing.T) {
			store := newObservationStore()
			bus, _ := observationTestBus(t, store)
			shard := NewShard(0, Config{}, "fixture", nil, bus, func() string { return "본장" }, false)
			if provider == "kis" {
				shard = NewKISShard(0, Config{}, kisKey{ID: "kis:fixture"}, nil, nil, nil, bus, func() string { return "본장" })
			}
			gen := store.BeginGeneration(0)
			client, peer := observationPair(t)
			done := make(chan error, 1)
			go func() {
				if provider == "kis" {
					done <- shard.receiveKIS(context.Background(), client, gen, nil)
				} else {
					done <- shard.receive(context.Background(), client, gen)
				}
			}()
			if err := peer.WriteControl(websocket.PongMessage, []byte("quiet"), time.Now().Add(time.Second)); err != nil {
				t.Fatal(err)
			}
			first := waitReadFact(t, store, time.Time{})
			if err := peer.WriteControl(websocket.PingMessage, []byte("quiet"), time.Now().Add(time.Second)); err != nil {
				t.Fatal(err)
			}
			waitReadFact(t, store, first)
			if shard.ticks.Load() != 0 {
				t.Fatal("control created a trade")
			}
			peer.Close()
			select {
			case <-done:
			case <-time.After(testWaitLimit(t)):
				t.Fatal("reader did not stop")
			}
		})
	}
}

type factsHandoffBarrier struct {
	entered, release chan struct{}
	once             sync.Once
}

func (h *factsHandoffBarrier) DialHook(next redis.DialHook) redis.DialHook          { return next }
func (h *factsHandoffBarrier) ProcessHook(next redis.ProcessHook) redis.ProcessHook { return next }
func (h *factsHandoffBarrier) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []redis.Cmder) error {
		for _, cmd := range cmds {
			if cmd.Name() == "publish" && strings.HasPrefix(toStr(cmd.Args()[1]), "md:tick:") {
				h.once.Do(func() { close(h.entered); <-h.release })
			}
		}
		return next(ctx, cmds)
	}
}
func TestFactsReadWatermarkFollowsActualTradeHandoff(t *testing.T) {
	store := newObservationStore()
	hook := &observationRedisHook{flushResult: []any{"append", int64(1), int64(0)}}
	barrier := &factsHandoffBarrier{entered: make(chan struct{}), release: make(chan struct{})}
	rdb := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", MaxRetries: -1})
	rdb.AddHook(barrier)
	rdb.AddHook(hook)
	defer rdb.Close()
	bus := &RedisBus{rdb: rdb, observations: store, roller: newMinuteRollerWithObservations(rdb, store)}
	symbol := Symbol{Market: "kospi", Shcode: "005930"}
	shard := NewShard(0, Config{FeedMode: "unified", Subscribe: []string{"trade"}}, "fixture", []Symbol{symbol}, bus, func() string { return "본장" }, false)
	gen := store.BeginGeneration(0)
	store.PrepareRegistration(0, gen, Sub{"US3", "U005930   "}, "unified", []Symbol{symbol})
	client, peer := observationPair(t)
	done := make(chan error, 1)
	go func() { done <- shard.receive(context.Background(), client, gen) }()
	if err := peer.WriteJSON(observationFixture(t, "US3").Response); err != nil {
		t.Fatal(err)
	}
	select {
	case <-barrier.entered:
	case <-time.After(testWaitLimit(t)):
		close(barrier.release)
		t.Fatal("trade did not reach handoff")
	}
	before := store.SubscriptionFacts().Generations[0].LastReadAt
	released := time.Now()
	close(barrier.release)
	readAt := waitReadFact(t, store, time.Time{})
	peer.Close()
	select {
	case <-done:
	case <-time.After(testWaitLimit(t)):
		t.Fatal("reader did not stop")
	}
	if before != nil || readAt.After(released) || shard.ticks.Load() != 1 {
		t.Fatal("read was exposed early or changed to completion time", before, readAt, released, shard.ticks.Load())
	}
}
func TestFactsReadControlInsideFragmentWaitsForMessageHandoff(t *testing.T) {
	store := newObservationStore()
	bus, _ := observationTestBus(t, store)
	shard := NewShard(0, Config{}, "fixture", nil, bus, nil, false)
	gen := store.BeginGeneration(0)
	client, peer := observationPair(t)
	reads := shard.trackSocketReads(client, gen)
	defer reads.restore()
	pong := make(chan struct{})
	var once sync.Once
	peer.SetPongHandler(func(string) error { once.Do(func() { close(pong) }); return nil })
	peerDone := make(chan struct{})
	go func() { defer close(peerDone); peer.ReadMessage() }()
	gotMessage := make(chan time.Time, 1)
	handoff := make(chan struct{})
	readDone := make(chan error, 1)
	go func() {
		_, at, e := reads.readMessage(client)
		if e != nil {
			readDone <- e
			return
		}
		gotMessage <- at
		<-handoff
		reads.handled(at)
		readDone <- nil
	}()
	writer, err := peer.NextWriter(websocket.TextMessage)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = writer.Write([]byte(strings.Repeat("x", 16384))); err != nil {
		t.Fatal(err)
	}
	if err = peer.WriteControl(websocket.PingMessage, []byte("between fragments"), time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-pong:
	case <-time.After(testWaitLimit(t)):
		t.Fatal("fragment control was not processed")
	}
	early := store.SubscriptionFacts().Generations[0].LastReadAt
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-gotMessage:
	case <-time.After(testWaitLimit(t)):
		t.Fatal("fragmented message not completed")
	}
	beforeHandoff := store.SubscriptionFacts().Generations[0].LastReadAt
	close(handoff)
	if err = <-readDone; err != nil {
		t.Fatal(err)
	}
	if early != nil || beforeHandoff != nil || store.SubscriptionFacts().Generations[0].LastReadAt == nil {
		t.Fatal("fragment control bypassed handoff", early, beforeHandoff)
	}
	peer.Close()
	<-peerDone
}
func TestFactsClockJSONSizeChargesActualEscaping(t *testing.T) {
	for _, clock := range []subscriptionSourceTimes{{"093001"}, {strings.Repeat("\x00", 32)}, {"<>&\"\\\n\u2028"}} {
		raw, _ := json.Marshal(clock.wire())
		if clockJSONSize(clock) != len(raw) {
			t.Fatal(clockJSONSize(clock), len(raw), string(raw))
		}
	}
}

func TestFactsControlReadKeepsArrivalClockAcrossDelayedHandler(t *testing.T) {
	for _, kind := range []string{"ping", "pong"} {
		t.Run(kind, func(t *testing.T) {
			store := newObservationStore()
			bus, _ := observationTestBus(t, store)
			shard := NewShard(0, Config{}, "fixture", nil, bus, nil, false)
			gen := store.BeginGeneration(0)
			client, peer := observationPair(t)
			entered := make(chan struct{})
			release := make(chan struct{})
			handler := func(string) error { close(entered); <-release; return nil }
			if kind == "ping" {
				client.SetPingHandler(handler)
			} else {
				client.SetPongHandler(handler)
			}
			done := make(chan error, 1)
			go func() { done <- shard.receive(context.Background(), client, gen) }()
			messageType := websocket.PingMessage
			if kind == "pong" {
				messageType = websocket.PongMessage
			}
			if err := peer.WriteControl(messageType, []byte("delayed handler"), time.Now().Add(time.Second)); err != nil {
				t.Fatal(err)
			}
			select {
			case <-entered:
			case <-time.After(testWaitLimit(t)):
				close(release)
				t.Fatal("control handler not reached")
			}
			early := store.SubscriptionFacts().Generations[0].LastReadAt
			released := time.Now()
			close(release)
			readAt := waitReadFact(t, store, time.Time{})
			peer.Close()
			select {
			case <-done:
			case <-time.After(testWaitLimit(t)):
				t.Fatal("reader did not stop")
			}
			if early != nil || !readAt.Before(released) {
				t.Fatal("control arrival clock replaced by handler completion", early, readAt, released)
			}

		})
	}
}
