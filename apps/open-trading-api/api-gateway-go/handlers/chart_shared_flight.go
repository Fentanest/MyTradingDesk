package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"sync"
	"time"
)

const chartCoreTimeout = 30 * time.Second

// A flight publishes the actual result to its attached readers, including a
// partial or failed result. Only the existing completed-result cache has a TTL.
type chartMinuteFlight struct {
	done      chan struct{}
	users     int
	out       chartCacheResponse
	failure   string
	finished  bool
	retiring  bool // Guarded by chartMinuteCache; new readers must wait for done.
	ctx       context.Context
	cancel    context.CancelFunc
	server    *minuteEntry
	deps      *Deps
	stopOnce  sync.Once
	stopped   chan struct{}
	stopError error
}
type chartFlightWaiter struct {
	flight *chartMinuteFlight
	left   bool
}

func newChartMinuteFlight(ctx context.Context, d *Deps, in chartSeriesRequest) (*chartMinuteFlight, chartSeriesRequest, error) {
	// Fiber strings may borrow its request buffer; the producer outlives a reader.
	raw, err := json.Marshal(in)
	if err != nil {
		return nil, in, err
	}
	var owned chartSeriesRequest
	if err = json.Unmarshal(raw, &owned); err != nil {
		return nil, in, err
	}
	deadline := time.Now().Add(chartCoreTimeout)
	var server *minuteEntry
	if in.Control != nil {
		wire := minuteWire{RequestID: minuteID(), OwnerID: minuteID(), Started: in.Control.Started, Deadline: in.Control.Deadline}
		if wire.RequestID == "" || wire.OwnerID == "" {
			return nil, in, fmt.Errorf("producer identity unavailable")
		}
		deadline = time.UnixMilli(wire.Deadline)
		server = &minuteEntry{wire: wire}
		owned.Control = &server.wire
	}
	shared, cancel := context.WithDeadline(context.WithoutCancel(ctx), deadline)
	f := &chartMinuteFlight{done: make(chan struct{}), ctx: shared, cancel: cancel, server: server, deps: d, stopped: make(chan struct{})}
	if server != nil {
		server.cancel = cancel
		server.ctx = context.WithValue(shared, minuteContextKey{}, server)
		minuteRegistry.Lock()
		minuteRegistry.entries[minuteKey(server.wire)] = server
		minuteRegistry.Unlock()
		f.ctx = server.ctx
	}
	return f, owned, nil
}
func (f *chartMinuteFlight) stop() {
	f.stopOnce.Do(func() {
		f.cancel()
		if f.server == nil {
			close(f.stopped)
			return
		}
		f.server.stop()
		go func() {
			f.stopError = confirmMinuteCancel(f.deps, f.server.wire)
			if f.stopError != nil {
				log.Printf("chart shared producer cancel unconfirmed request_id=%q error=%q", f.server.wire.RequestID, f.stopError.Error())
			}
			close(f.stopped)
		}()
	})
}
func (w *chartFlightWaiter) leave() {
	chartMinuteCache.Lock()
	if !w.left {
		w.left = true
		w.flight.users--
	}
	stop := w.flight.users == 0 && !w.flight.finished
	if stop {
		// Publish retirement with the last departure, before cancellation can block.
		w.flight.retiring = true
	}
	chartMinuteCache.Unlock()
	if stop {
		w.flight.stop()
	}
}

// A consumer's close barrier is independent of the producer's barrier. The
// last consumer confirms the producer stop; other consumers keep their work.
func (w *chartFlightWaiter) confirmCancel(ctx context.Context) (bool, error) {
	w.leave()
	f := w.flight
	chartMinuteCache.Lock()
	last := f.users == 0
	completed := f.finished && f.failure == ""
	chartMinuteCache.Unlock()
	if !last || completed || f.server == nil {
		return false, nil
	}
	f.stop()
	select {
	case <-f.stopped:
		return true, f.stopError
	case <-ctx.Done():
		return true, ctx.Err()
	}
}
func (f *chartMinuteFlight) run(key string, in chartSeriesRequest, now time.Time) {
	out, failure := serveChartSeries(f.ctx, f.deps, in, now)
	storeChartSeriesResult(f.ctx, f.deps, in, now, out, failure)
	chartMinuteCache.Lock()
	f.out, f.failure, f.finished = out, failure, true
	if chartMinuteCache.flights[key] == f {
		delete(chartMinuteCache.flights, key)
	}
	close(f.done)
	chartMinuteCache.Unlock()
	f.cancel()
	if f.server != nil {
		f.server.stop()
		minuteRegistry.Lock()
		delete(minuteRegistry.entries, minuteKey(f.server.wire))
		minuteRegistry.Unlock()
	}
}
func copyChartResult(out chartCacheResponse) chartCacheResponse {
	if out.Bars != nil {
		out.Bars = append(make([]chartCacheBar, 0, len(out.Bars)), out.Bars...)
	}
	for i := range out.Bars {
		out.Bars[i].observedAt = copyChartString(out.Bars[i].observedAt)
		out.Bars[i].QuotedAt = copyChartString(out.Bars[i].QuotedAt)
	}
	out.CacheObservedAt = copyChartString(out.CacheObservedAt)
	if out.BackfillBars != nil {
		n := *out.BackfillBars
		out.BackfillBars = &n
	}
	out.DeskChartResponse = append(json.RawMessage(nil), out.DeskChartResponse...)
	out.MinuteDisplay = append(json.RawMessage(nil), out.MinuteDisplay...)
	out.Continuity = append([]chartCacheContinuity(nil), out.Continuity...)
	if out.Acquisition != nil {
		a := *out.Acquisition
		a.Rows = append(json.RawMessage(nil), a.Rows...)
		a.Continuation = copyChartString(a.Continuation)
		out.Acquisition = &a
	}
	return out
}
func copyChartString(p *string) *string {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}
