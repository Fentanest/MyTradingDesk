package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func n7WaitUsers(t *testing.T, key string, count int) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		chartMinuteCache.Lock()
		f := chartMinuteCache.flights[key]
		got := 0
		if f != nil {
			got = f.users
		}
		chartMinuteCache.Unlock()
		if got == count {
			return
		}
		select {
		case <-deadline:
			t.Fatalf("attached readers=%d want %d", got, count)
		case <-time.After(time.Millisecond):
		}
	}
}
func n7Reply(in chartSeriesRequest, health string, verified bool) chartCacheResponse {
	out := chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: chartSeriesPolicies[in.Key.Market].provider, Health: health, Verified: verified, Bars: []chartCacheBar{}}
	if health == "unverified" {
		out.Reason = "history_backfill_in_progress"
	}
	if health == "query_failed" {
		out.Reason = "provider_query_failed"
	}
	b := chartCacheBar{State: "Closed"}
	at, _ := time.Parse(time.RFC3339, in.AsOf)
	b.Candle.Ts = (at.Unix()/60 - 1) * 60
	b.Candle.Open = 100
	b.Candle.High = 102
	b.Candle.Low = 99
	b.Candle.Close = 101
	b.Candle.Volume = 10
	b.Settlement = b.Candle.Ts + 60
	out.Bars = append(out.Bars, b)
	return out
}
func TestN7ColdMissSharesActualSuccessPartialAndFailure(t *testing.T) {
	old := chartMinuteCacheTTL
	chartMinuteCacheTTL = 20 * time.Second
	defer func() { chartMinuteCacheTTL = old }()
	for _, market := range []string{"kr", "us"} {
		for _, mode := range []string{"healthy", "unverified", "query_failed", "transport"} {
			t.Run(market+"/"+mode, func(t *testing.T) {
				entered, release := make(chan struct{}), make(chan struct{})
				var hits atomic.Int32
				core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if hits.Add(1) == 1 {
						close(entered)
						<-release
					}
					var in chartSeriesRequest
					_ = json.NewDecoder(r.Body).Decode(&in)
					if mode == "transport" {
						w.WriteHeader(500)
						return
					}
					_ = json.NewEncoder(w).Encode(n7Reply(in, mode, mode == "healthy"))
				}))
				defer func() {
					select {
					case <-release:
					default:
						close(release)
					}
					core.Close()
				}()
				now := time.Date(2026, 11, 12, 18, 0, 10, 0, time.UTC)
				key := chartCacheKey{Market: market, Axis: "J", Symbol: "005930", Timeframe: "1m", Session: "J"}
				if market == "us" {
					key.Axis = "NAS"
					key.Symbol = "AAPL"
					key.Session = "regular"
				}
				day := now
				if market == "kr" {
					day, _ = time.Parse("2006-01-02", now.In(kstZone).Format("2006-01-02"))
				}
				in := planChartRequest(context.Background(), key, day, day, now)
				deps := &Deps{RustEngine: core.URL}
				type result struct {
					out     chartCacheResponse
					failure string
				}
				done := make(chan result, 2)
				read := func() { out, f := serveChartSeriesCached(context.Background(), deps, in, now); done <- result{out, f} }
				go read()
				<-entered
				go read()
				n7WaitUsers(t, chartSeriesCacheKey(deps, in, now), 2)
				close(release)
				a, b := <-done, <-done
				if hits.Load() != 1 {
					t.Fatalf("cold duplicate acquired twice: %d", hits.Load())
				}
				if mode == "transport" {
					if a.failure == "" || b.failure == "" || len(a.out.Bars) != 0 || chartSeriesHTTPStatus(a.failure, "query_failed", 0) != 502 {
						t.Fatal("missing acquisition became success")
					}
				} else {
					if a.failure != "" || b.failure != "" || a.out.Health != mode || b.out.Health != mode || a.out.Verified != (mode == "healthy") || len(a.out.Bars) != 1 || a.out.Reason != b.out.Reason {
						t.Fatalf("shared result lost rows/reason: %+v %+v", a, b)
					}
					a.out.Bars[0].Candle.Close = 7
					if b.out.Bars[0].Candle.Close != 101 {
						t.Fatal("readers share mutable rows")
					}
				}
				_, _ = serveChartSeriesCached(context.Background(), deps, in, now)
				want := int32(2)
				if mode == "healthy" {
					want = 1
				}
				if hits.Load() != want {
					t.Fatalf("failed/partial response cached: calls=%d want=%d", hits.Load(), want)
				}
			})
		}
	}
}
func TestN7LeaderCancelDoesNotCancelJoinedControlledReader(t *testing.T) {
	old := chartMinuteCacheTTL
	chartMinuteCacheTTL = 20 * time.Second
	defer func() { chartMinuteCacheTTL = old }()
	now := time.Now().UTC()
	sessions := &WebSessions{now: func() time.Time { return now }}
	session := &WebSession{minuteOwner: minuteID()}
	a, _ := minuteRegister(sessions, session, minuteInput{RequestID: minuteID()}, false)
	b, _ := minuteRegister(sessions, session, minuteInput{RequestID: minuteID()}, false)
	ca := context.WithValue(a.ctx, minuteContextKey{}, a)
	cb := context.WithValue(b.ctx, minuteContextKey{}, b)
	entered, release := make(chan minuteWire, 1), make(chan struct{})
	var hits atomic.Int32
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in chartSeriesRequest
		_ = json.NewDecoder(r.Body).Decode(&in)
		hits.Add(1)
		entered <- *in.Control
		<-release
		_ = json.NewEncoder(w).Encode(n7Reply(in, "healthy", true))
	}))
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
		core.Close()
	}()
	deps := &Deps{RustEngine: core.URL}
	key := chartCacheKey{"kr", "J", "005930", "1m", false, "J"}
	day, _ := time.Parse("2006-01-02", now.In(kstZone).Format("2006-01-02"))
	ia := planChartRequest(ca, key, day, day, now)
	ib := planChartRequest(cb, key, day, day, now)
	doneA, doneB := make(chan string, 1), make(chan chartCacheResponse, 1)
	go func() { _, f := serveChartSeriesCached(ca, deps, ia, now); doneA <- f }()
	producer := <-entered
	go func() { out, _ := serveChartSeriesCached(cb, deps, ib, now); doneB <- out }()
	n7WaitUsers(t, chartSeriesCacheKey(deps, ia, now), 2)
	if producer.RequestID == a.wire.RequestID || producer.RequestID == b.wire.RequestID || producer.Started != a.wire.Started || producer.Deadline != a.wire.Deadline || producer.Deadline-producer.Started != 20000 {
		t.Fatal("producer borrowed/extended consumer lifetime", producer)
	}
	a.stop()
	if <-doneA == "" {
		t.Fatal("cancelled reader returned success")
	}
	a.mu.Lock()
	waiter := a.chartWaiter
	a.mu.Unlock()
	handled, err := waiter.confirmCancel(context.Background())
	if handled || err != nil {
		t.Fatal("one reader stopped shared producer", handled, err)
	}
	minuteRegistry.Lock()
	server := minuteRegistry.entries[minuteKey(producer)]
	minuteRegistry.Unlock()
	if server == nil || server.ctx.Err() != nil {
		t.Fatal("leader cancellation closed other reader's send gate")
	}
	close(release)
	out := <-doneB
	if hits.Load() != 1 || !out.Verified || len(out.Bars) != 1 {
		t.Fatalf("joined read lost data/called again: %d %+v", hits.Load(), out)
	}
}
func TestN7LastControlledReaderConfirmsProducerStopOnce(t *testing.T) {
	old := chartMinuteCacheTTL
	chartMinuteCacheTTL = 20 * time.Second
	defer func() { chartMinuteCacheTTL = old }()
	now := time.Now().UTC()
	sessions := &WebSessions{now: func() time.Time { return now }}
	e, _ := minuteRegister(sessions, &WebSession{minuteOwner: minuteID()}, minuteInput{RequestID: minuteID()}, false)
	ctx := context.WithValue(e.ctx, minuteContextKey{}, e)
	entered := make(chan minuteWire, 1)
	cancelled := make(chan minuteWire, 1)
	var hits, cancels atomic.Int32
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/history-cache/cancel" {
			var wire minuteWire
			_ = json.NewDecoder(r.Body).Decode(&wire)
			cancels.Add(1)
			cancelled <- wire
			_ = json.NewEncoder(w).Encode(map[string]bool{"cancelled": true})
			return
		}
		var in chartSeriesRequest
		_ = json.NewDecoder(r.Body).Decode(&in)
		hits.Add(1)
		entered <- *in.Control
		<-r.Context().Done()
	}))
	defer core.Close()
	deps := &Deps{RustEngine: core.URL}
	day, _ := time.Parse("2006-01-02", now.In(kstZone).Format("2006-01-02"))
	in := planChartRequest(ctx, chartCacheKey{"kr", "J", "005930", "1m", false, "J"}, day, day, now)
	done := make(chan string, 1)
	go func() { _, f := serveChartSeriesCached(ctx, deps, in, now); done <- f }()
	producer := <-entered
	e.stop()
	if <-done == "" {
		t.Fatal("cancelled reader became successful")
	}
	e.mu.Lock()
	waiter := e.chartWaiter
	e.mu.Unlock()
	ackCtx, stop := context.WithTimeout(context.Background(), time.Second)
	defer stop()
	for i := 0; i < 2; i++ {
		handled, err := waiter.confirmCancel(ackCtx)
		if !handled || err != nil {
			t.Fatalf("producer cancel unconfirmed: %v %v", handled, err)
		}
	}
	if wire := <-cancelled; wire != producer {
		t.Fatal("cancel did not reach actual producer", wire, producer)
	}
	if hits.Load() != 1 || cancels.Load() != 1 {
		t.Fatal("duplicate acquisition/cancel", hits.Load(), cancels.Load())
	}
	minuteRegistry.Lock()
	server := minuteRegistry.entries[minuteKey(producer)]
	minuteRegistry.Unlock()
	if server != nil {
		if _, err := server.send(func() (*http.Response, error) { t.Error("send after confirmed stop"); return nil, nil }); err == nil {
			t.Fatal("producer gate stayed open")
		}
	}
}

// Done exposes the point where the new reader has chosen to join the old
// flight or wait for its retirement. It does not cancel that reader.
type n7JoinDecisionContext struct {
	context.Context
	reached chan struct{}
	once    sync.Once
}

func (c *n7JoinDecisionContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.reached) })
	return c.Context.Done()
}

func TestN7LastReaderRetirementCannotCancelLateJoiner(t *testing.T) {
	oldTTL := chartMinuteCacheTTL
	chartMinuteCacheTTL = 20 * time.Second
	defer func() { chartMinuteCacheTTL = oldTTL }()
	entered, stopEntered, allowStop := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var hits atomic.Int32
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in chartSeriesRequest
		_ = json.NewDecoder(r.Body).Decode(&in)
		if hits.Add(1) == 1 {
			close(entered)
			<-r.Context().Done()
			return
		}
		_ = json.NewEncoder(w).Encode(n7Reply(in, "healthy", true))
	}))
	a, cancelA := context.WithCancel(context.Background())
	b, cancelB := context.WithCancel(context.Background())
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(allowStop) }) }
	t.Cleanup(func() { release(); cancelA(); cancelB(); core.Close() })
	await := func(ch <-chan struct{}, point string) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(2 * time.Second):
			t.Fatalf("missing synchronization point: %s", point)
		}
	}
	now := time.Date(2026, 11, 12, 18, 0, 10, 0, time.UTC)
	day, _ := time.Parse("2006-01-02", now.In(kstZone).Format("2006-01-02"))
	in := planChartRequest(a, chartCacheKey{"kr", "J", "005930", "1m", false, "J"}, day, day, now)
	deps := &Deps{RustEngine: core.URL}
	doneA := make(chan struct{})
	go func() { _, _ = serveChartSeriesCached(a, deps, in, now); close(doneA) }()
	await(entered, "first producer entered Core")
	chartMinuteCache.Lock()
	flight := chartMinuteCache.flights[chartSeriesCacheKey(deps, in, now)]
	if flight == nil {
		chartMinuteCache.Unlock()
		t.Fatal("first flight was not registered")
	}
	originalCancel := flight.cancel
	var pauseOnce sync.Once
	// Freeze cancellation after leave's retirement decision. Unlike a sleep,
	// this guarantees B makes its join/wait decision before the real signal.
	flight.cancel = func() { pauseOnce.Do(func() { close(stopEntered); <-allowStop }); originalCancel() }
	chartMinuteCache.Unlock()
	cancelA()
	await(stopEntered, "last reader decided to stop")
	probe := &n7JoinDecisionContext{Context: b, reached: make(chan struct{})}
	type result struct {
		out     chartCacheResponse
		failure string
	}
	doneB := make(chan result, 1)
	go func() { out, failure := serveChartSeriesCached(probe, deps, in, now); doneB <- result{out, failure} }()
	await(probe.reached, "late reader chose join or retirement wait")
	release()
	await(doneA, "first reader left")
	select {
	case got := <-doneB:
		if b.Err() != nil || got.failure != "" || !got.out.Verified || len(got.out.Bars) != 1 || got.out.Bars[0].Candle.Close != 101 {
			t.Fatalf("uncancelled late reader inherited another reader's stop: context=%v failure=%q out=%+v", b.Err(), got.failure, got.out)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("late reader never obtained its own live result")
	}
	if hits.Load() != 2 {
		t.Fatalf("retired producer must be replaced once: Core calls=%d", hits.Load())
	}
}
