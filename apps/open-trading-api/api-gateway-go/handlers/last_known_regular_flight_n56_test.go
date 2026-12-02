package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
)

const n56ClosePrice = 1110000

func n56CloseFixture(t *testing.T, onClose func(*http.Request, string)) *Deps {
	t.Helper()
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in chartSeriesRequest
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		out := chartCacheResponse{Key: in.Key, AsOf: in.AsOf, Source: "KIS", Health: "healthy", Verified: true}
		switch in.Key.Timeframe {
		case "30m":
			onClose(r, in.Key.Symbol)
			out.Bars = []chartCacheBar{preopenBar("2026-11-27T06:30:00Z", n56ClosePrice, 300)}
		case "D":
			out.Bars = []chartCacheBar{preopenBar("2026-11-27T00:00:00Z", 1111000, 3000)}
		default:
			t.Errorf("unexpected timeframe %s", in.Key.Timeframe)
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(core.Close)
	return &Deps{RustEngine: core.URL, projectionCloses: &projectionCloseCache{}, OrderAuthority: &OrderAuthority{
		Now: func() time.Time { return time.Date(2026, 11, 29, 12, 0, 0, 0, kstZone) }, Calendar: closedDisplayCalendar(),
	}}
}

func TestN56BatchWaitsForRegularCloseSlots(t *testing.T) {
	var calls, inflight, peak atomic.Int32
	firstFour := make(chan struct{})
	d := n56CloseFixture(t, func(r *http.Request, _ string) {
		active := inflight.Add(1)
		defer inflight.Add(-1)
		for previous := peak.Load(); active > previous; previous = peak.Load() {
			if peak.CompareAndSwap(previous, active) {
				break
			}
		}
		if calls.Add(1) == 4 {
			close(firstFour)
		}
		// Keep all four slots occupied together before the simulated core delay.
		select {
		case <-firstFour:
		case <-r.Context().Done():
			return
		}
		time.Sleep(25 * time.Millisecond)
	})
	app := fiber.New()
	app.Get("/prices", marketRedisPrices(d))
	codes := "005930,009150,035420,079550,086520,000660"
	resp, err := app.Test(httptest.NewRequest("GET", "/prices?market=J&include_stale=true&codes="+codes, nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body struct{ Quotes []lastKnownPriceDTO }
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK || len(body.Quotes) != 6 {
		t.Fatalf("status=%d, quotes=%d, want 200 and 6 quotes", resp.StatusCode, len(body.Quotes))
	}
	for _, row := range body.Quotes {
		if row.Source != "daily_close" || row.Price == nil || *row.Price != n56ClosePrice {
			t.Fatalf("%s: source=%q price=%v reason=%q, want daily_close at %d",
				row.Symbol, row.Source, row.Price, row.DailyCloseReason, n56ClosePrice)
		}
	}
	if peak.Load() != 4 || calls.Load() != 6 || len(regularCloseSlots) != 0 {
		t.Fatalf("core peak=%d calls=%d slots still held=%d, want 4, 6, 0",
			peak.Load(), calls.Load(), len(regularCloseSlots))
	}
}

const n56WaitingSymbol = "000660"

func n56OccupyRegularCloseSlots(t *testing.T, onWaitingSymbol func(*http.Request)) (*Deps, func(), <-chan error) {
	t.Helper()
	started := make(chan struct{}, 4)
	block := make(chan struct{})
	release := sync.OnceFunc(func() { close(block) })
	d := n56CloseFixture(t, func(r *http.Request, symbol string) {
		if symbol == n56WaitingSymbol {
			onWaitingSymbol(r)
			return
		}
		started <- struct{}{}
		<-block
	})
	ctx, cancel := context.WithTimeout(context.Background(), testWaitLimit(t))
	t.Cleanup(cancel)
	t.Cleanup(release)
	results := make(chan error, 4)
	for _, symbol := range []string{"005930", "009150", "035420", "079550"} {
		go func() { results <- n56ReadClose(ctx, d, symbol) }()
	}
	for range 4 {
		n56Wait(t, ctx, started)
	}
	return d, release, results
}

func n56ReadClose(ctx context.Context, d *Deps, symbol string) error {
	now := d.OrderAuthority.now()
	closeAt := time.Date(2026, 11, 27, 15, 30, 0, 0, kstZone)
	price, _, reason := awaitRegularClose(ctx, d, symbol, closeAt, now, true)
	if price == nil || *price != n56ClosePrice || reason != "" {
		return fmt.Errorf("%s: price=%v reason=%q, want close at %d", symbol, price, reason, n56ClosePrice)
	}
	return nil
}

func n56Wait[T any](t *testing.T, ctx context.Context, ch <-chan T) T {
	t.Helper()
	select {
	case result := <-ch:
		return result
	case <-ctx.Done():
		t.Fatal(ctx.Err())
		var zero T
		return zero
	}
}

func TestN56RegularCloseSlotWaitExpiresWithoutCoreLookup(t *testing.T) {
	var calls atomic.Int32
	d, release, occupied := n56OccupyRegularCloseSlots(t, func(*http.Request) { calls.Add(1) })
	request, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()
	closeAt := time.Date(2026, 11, 27, 15, 30, 0, 0, kstZone)
	price, quoted, reason := awaitRegularClose(request, d, n56WaitingSymbol, closeAt, d.OrderAuthority.now(), true)
	if request.Err() != context.DeadlineExceeded || price != nil || quoted != nil || reason != regularClosePending {
		t.Fatalf("ctx=%v price=%v quoted=%v reason=%q, want deadline and pending", request.Err(), price, quoted, reason)
	}
	release()
	ctx, stop := context.WithTimeout(context.Background(), testWaitLimit(t))
	defer stop()
	for range 4 {
		if err := n56Wait(t, ctx, occupied); err != nil {
			t.Error(err)
		}
	}
	if calls.Load() != 0 || len(regularCloseSlots) != 0 {
		t.Fatalf("expired symbol reached Core %d times, slots still held=%d", calls.Load(), len(regularCloseSlots))
	}
}

// Done is evaluated once on entry to the slot select and again on entry
// to the flight result select.
type n56WaitingContext struct {
	context.Context
	waiting chan struct{}
}

func (c n56WaitingContext) Done() <-chan struct{} {
	c.waiting <- struct{}{}
	return c.Context.Done()
}

func TestN56RegularCloseWaitersJoinOneFlight(t *testing.T) {
	var calls atomic.Int32
	block := make(chan struct{})
	releaseTarget := sync.OnceFunc(func() { close(block) })
	d, release, occupied := n56OccupyRegularCloseSlots(t, func(r *http.Request) {
		calls.Add(1)
		select {
		case <-block:
		case <-r.Context().Done():
		}
	})
	defer releaseTarget()
	ctx, cancel := context.WithTimeout(context.Background(), testWaitLimit(t))
	defer cancel()
	waiting := make(chan struct{}, 4)
	results := make(chan error, 2)
	for range 2 {
		go func() { results <- n56ReadClose(n56WaitingContext{ctx, waiting}, d, n56WaitingSymbol) }()
	}
	for range 2 {
		n56Wait(t, ctx, waiting)
	}
	release()
	for range 2 {
		n56Wait(t, ctx, waiting)
	}
	closeAt := time.Date(2026, 11, 27, 15, 30, 0, 0, kstZone)
	key := regularCloseKey(n56WaitingSymbol, closeAt, d.OrderAuthority.now())
	key.day = ""
	d.projectionCloses.mu.Lock()
	waiters := 0
	if flight := d.projectionCloses.regularFlights[key]; flight != nil {
		waiters = flight.waiters
	}
	d.projectionCloses.mu.Unlock()
	if waiters != 2 {
		t.Fatalf("active flight has %d waiters, want 2", waiters)
	}
	releaseTarget()
	for range 2 {
		if err := n56Wait(t, ctx, results); err != nil {
			t.Error(err)
		}
	}
	for range 4 {
		if err := n56Wait(t, ctx, occupied); err != nil {
			t.Error(err)
		}
	}
	if calls.Load() != 1 || len(regularCloseSlots) != 0 {
		t.Fatalf("duplicate symbol Core calls=%d, slots still held=%d, want 1 and 0", calls.Load(), len(regularCloseSlots))
	}
}
