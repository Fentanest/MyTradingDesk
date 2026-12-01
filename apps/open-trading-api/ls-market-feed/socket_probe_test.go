package main

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

type probeFixture struct {
	store                *observationStore
	shard                *Shard
	probe                *socketProbe
	peer                 *websocket.Conn
	clock                atomic.Int64
	readerDone, peerDone chan struct{}
}

func newProbeFixture(t *testing.T, kis bool, pongs bool, configure ...func(*probeFixture)) *probeFixture {
	t.Helper()
	f := &probeFixture{readerDone: make(chan struct{}), peerDone: make(chan struct{})}
	f.clock.Store(time.Now().UnixNano())
	now := func() time.Time { return time.Unix(0, f.clock.Load()).UTC() }
	f.store = newObservationStoreWithClock(now)
	bus, _ := observationTestBus(t, f.store)
	symbol := Symbol{Market: "kospi", Shcode: "005930"}
	f.shard = NewShard(0, Config{FeedMode: "unified", Subscribe: []string{"trade"}}, "fixture", []Symbol{symbol}, bus, func() string { return "본장" }, false)
	if kis {
		f.shard = NewKISShard(0, Config{}, kisKey{ID: "kis:fixture"}, nil, nil, nil, bus, func() string { return "본장" })
	}
	f.shard.noticeClock = now
	gen := f.store.BeginGeneration(0)
	f.store.PrepareRegistration(0, gen, Sub{"US3", "U005930   "}, "unified", []Symbol{symbol})
	client, peer := observationPair(t)
	f.peer = peer
	if !pongs {
		peer.SetPingHandler(func(string) error { return nil })
	}
	f.probe = f.shard.newSocketProbe(client, gen)
	for _, setup := range configure {
		setup(f)
	}
	go func() {
		defer close(f.peerDone)
		for {
			if _, _, e := peer.ReadMessage(); e != nil {
				return
			}
		}
	}()
	go func() {
		defer close(f.readerDone)
		if kis {
			f.shard.receiveKIS(context.Background(), client, gen, nil, f.probe)
		} else {
			f.shard.receiveWithAuthority(context.Background(), client, gen, nil, f.probe)
		}
	}()
	t.Cleanup(func() {
		peer.Close()
		client.Close()
		select {
		case <-f.readerDone:
		case <-time.After(testWaitLimit(t)):
			t.Error("probe reader did not stop")
		}
		select {
		case <-f.peerDone:
		case <-time.After(testWaitLimit(t)):
			t.Error("fake peer did not stop")
		}
	})
	return f
}
func waitProbe(t *testing.T, fn func() bool) {
	t.Helper()
	for end := time.Now().Add(testWaitLimit(t)); time.Now().Before(end); {
		if fn() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("probe fact did not arrive")
}
func TestSocketProbeQuietBoundaryReadsAndPeriodicPing(t *testing.T) {
	boundary := time.Now().UTC().Truncate(time.Minute).Add(time.Minute)
	var shift atomic.Int64
	var started time.Time
	var anchor sync.Once
	clock := func() time.Time {
		anchor.Do(func() { started = time.Now() })
		return boundary.Add(-100 * time.Millisecond).Add(time.Since(started)).Add(time.Duration(shift.Load()))
	}
	f := newProbeFixture(t, false, true, func(f *probeFixture) { f.store.now = clock; f.shard.noticeClock = clock })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); f.probe.run(ctx) }()
	firstDeadline := time.Now().Add(statusPublishInterval / 2)
	for time.Now().Before(firstDeadline) && f.probe.stats.matched.Load() < 2 {
		time.Sleep(time.Millisecond)
	}
	if f.probe.stats.matched.Load() < 2 {
		cancel()
		<-done
		t.Fatal("minute-boundary ping did not precede the periodic tick")
	}
	first := waitReadFact(t, f.store, boundary.Add(-time.Nanosecond))
	// The first boundary timer fires in milliseconds; a second boundary is still
	// about a minute away. The next actual ping must be the five-second ticker.
	until := time.Now().Add(statusPublishInterval + 2*time.Second)
	for time.Now().Before(until) && f.probe.stats.matched.Load() < 3 {
		time.Sleep(time.Millisecond)
	}
	cancel()
	<-done
	if f.probe.stats.matched.Load() < 3 || first.Before(boundary) || f.probe.stats.missing.Load() != 0 {
		t.Fatal(probeWire(f.probe.stats))
	}
	second := waitReadFact(t, f.store, first)
	if !second.After(first) || f.shard.ticks.Load() != 0 {
		t.Fatal(first, second, f.shard.ticks.Load())
	}
	// With no sender loop running, move to subsequent minute ends before each
	// send and verify actual control replies satisfy each new read gate.
	for minute := 1; minute <= 2; minute++ {
		shift.Store(int64(time.Duration(minute) * time.Minute))
		expected := f.probe.stats.matched.Load() + 1
		f.probe.send()
		waitProbe(t, func() bool { return f.probe.stats.matched.Load() >= expected })
		waitReadFact(t, f.store, boundary.Add(time.Duration(minute)*time.Minute-time.Nanosecond))
	}
}

func TestSocketProbeNoPongKeepsConnectionAndFrameRead(t *testing.T) {
	var unhealthy atomic.Int64
	f := newProbeFixture(t, false, false, func(f *probeFixture) {
		f.probe.onUnhealthy = func(error) { unhealthy.Add(1) }
	})
	base := time.Unix(0, f.clock.Load()).UTC()
	miss := func() {
		f.probe.send()
		f.clock.Add(int64(socketControlWriteWait))
		f.probe.expire(f.shard.noticeNow())
	}
	miss()
	miss()
	generation := f.store.SubscriptionFacts().Generations[0]
	if generation.LastReadAt != nil || generation.EndedAt != nil || generation.PongMissingCount != 2 || unhealthy.Load() != 0 || f.shard.reconnects.Load() != 0 {
		t.Fatal(generation)
	}
	// The same socket still receives actual market data after a missed pong.
	if e := f.peer.WriteJSON(observationFixture(t, "US3").Response); e != nil {
		t.Fatal(e)
	}
	waitProbe(t, func() bool { return f.shard.ticks.Load() == 1 })
	waitReadFact(t, f.store, base)
	miss()
	miss()
	generation = f.store.SubscriptionFacts().Generations[0]
	if generation.EndedAt != nil || generation.PongRepliesMatched != 0 || generation.PongMissingCount != 4 || unhealthy.Load() != 0 || f.shard.reconnects.Load() != 0 {
		t.Fatal(generation)
	}
}
func TestSocketProbeServerKISHeartbeatIsReadWithoutControlPong(t *testing.T) {
	f := newProbeFixture(t, true, false)
	base := time.Unix(0, f.clock.Load()).UTC()
	f.clock.Store(base.Add(time.Second).UnixNano())
	if e := f.peer.WriteJSON(map[string]any{"header": map[string]any{"tr_id": "PINGPONG"}}); e != nil {
		t.Fatal(e)
	}
	waitReadFact(t, f.store, base)
	if f.probe.stats.lastPongReceived.Load() != 0 || f.shard.ticks.Load() != 0 {
		t.Fatal("server JSON heartbeat invented a control reply/trade")
	}
}
func TestSocketProbeWriteDoesNotHoldReceiverStateLock(t *testing.T) {
	f := newProbeFixture(t, false, false)
	var first string
	f.probe.sendControl = func(raw []byte, _ time.Time) error { first = string(raw); return nil }
	f.probe.send()
	entered, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var once sync.Once
	f.probe.sendControl = func([]byte, time.Time) error { once.Do(func() { close(entered) }); <-release; return nil }
	go func() { defer close(done); f.probe.send() }()
	<-entered
	if !f.probe.mu.TryLock() {
		close(release)
		<-done
		t.Fatal("probe write holds the receiver state mutex")
	}
	f.probe.mu.Unlock()
	if e := f.peer.WriteControl(websocket.PongMessage, []byte(first), time.Now().Add(time.Second)); e != nil {
		close(release)
		t.Fatal(e)
	}
	if e := f.peer.WriteJSON(observationFixture(t, "US3").Response); e != nil {
		close(release)
		t.Fatal(e)
	}
	end := time.Now().Add(testWaitLimit(t))
	for time.Now().Before(end) && f.shard.ticks.Load() != 1 {
		time.Sleep(time.Millisecond)
	}
	ticks := f.shard.ticks.Load()
	close(release)
	<-done
	if ticks != 1 || f.probe.stats.matched.Load() != 1 {
		t.Fatal("probe write blocked control/trade processing", ticks, f.probe.stats.matched.Load())
	}
}

func TestSocketProbeLatePongIsObservedWithoutErasingMiss(t *testing.T) {
	f := newProbeFixture(t, false, false)
	original := f.probe.sendControl
	var nonce string
	f.probe.sendControl = func(raw []byte, deadline time.Time) error { nonce = string(raw); return original(raw, deadline) }
	f.probe.send()
	f.clock.Add(int64(socketControlWriteWait))
	f.probe.expire(f.shard.noticeNow())
	if e := f.peer.WriteControl(websocket.PongMessage, []byte(nonce), time.Now().Add(time.Second)); e != nil {
		t.Fatal(e)
	}
	waitProbe(t, func() bool { return f.probe.stats.lastPongReceived.Load() != 0 })
	if f.probe.stats.missing.Load() != 1 || f.probe.stats.matched.Load() != 0 {
		t.Fatal(probeWire(f.probe.stats))
	}
}
func TestServeConnStartsAndStopsControlProbe(t *testing.T) {
	boundary := time.Now().UTC().Truncate(time.Minute).Add(time.Minute)
	var anchor sync.Once
	var started time.Time
	clock := func() time.Time {
		anchor.Do(func() { started = time.Now() })
		return boundary.Add(-100 * time.Millisecond).Add(time.Since(started))
	}
	store := newObservationStoreWithClock(clock)
	bus, _ := observationTestBus(t, store)
	shard := NewShard(0, Config{FeedMode: "unified"}, "fixture", nil, bus, nil, false)
	shard.noticeClock = clock
	client, peer := observationPair(t)
	peerDone := make(chan struct{})
	go func() {
		defer close(peerDone)
		for {
			if _, _, e := peer.ReadMessage(); e != nil {
				return
			}
		}
	}()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- shard.serveConn(ctx, client) }()
	waitProbe(t, func() bool {
		f := store.SubscriptionFacts()
		return len(f.Generations) == 1 && f.Generations[0].PongRepliesMatched > 0 && f.Generations[0].LastReadAt != nil
	})
	cancel()
	select {
	case <-done:
	case <-time.After(testWaitLimit(t)):
		t.Fatal("probe prevented socket shutdown")
	}
	peer.Close()
	<-peerDone
	f := store.SubscriptionFacts()
	if len(f.Generations) != 1 || f.Generations[0].EndedAt == nil || shard.reconnects.Load() != 0 {
		t.Fatal(f.Generations)
	}
}
