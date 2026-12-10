// Server-global portfolio refresh coordination.
//
// Conclusion: callers with the same mode share one flight and every completed
// mode observes a hard cooldown that no HTTP query flag can bypass. Different
// modes never share results; per-broker serialization remains in Service.
package portfolio

import (
	"context"
	"fmt"
	"sync"
	"time"
)

const (
	FastBalanceCooldown = 30 * time.Second
	DailyFullCooldown   = 5 * time.Minute
)

type CooldownError struct {
	Until time.Time
}

func (err *CooldownError) Error() string {
	return fmt.Sprintf("portfolio refresh is cooling down until %s", err.Until.Format(time.RFC3339))
}

type refreshFlight struct {
	done    chan struct{}
	cache   OverviewCache
	err     error
	waiters int
	cancel  context.CancelFunc
}

type RefreshCoordinator struct {
	service      *Service
	store        *OverviewStore
	now          func() time.Time
	admission    GenerationAdmission
	generationID string

	mu      sync.Mutex
	flights map[RefreshMode]*refreshFlight
	cached  map[RefreshMode]OverviewCache
}

func (c *RefreshCoordinator) BindGenerationAdmission(admission GenerationAdmission, generationID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.admission, c.generationID = admission, generationID
}

func NewRefreshCoordinator(service *Service, store *OverviewStore, now func() time.Time) *RefreshCoordinator {
	if now == nil {
		now = time.Now
	}
	coordinator := &RefreshCoordinator{
		service: service, store: store, now: now,
		flights: make(map[RefreshMode]*refreshFlight),
		cached:  make(map[RefreshMode]OverviewCache),
	}
	if store != nil {
		for _, mode := range []RefreshMode{RefreshFastBalance, RefreshDailyFull} {
			if cache, err := store.Read(mode); err == nil {
				coordinator.cached[mode] = cache
			}
		}
	}
	return coordinator
}

func (c *RefreshCoordinator) Cached(mode RefreshMode) (OverviewCache, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cache, ok := c.cached[mode]
	return cache, ok
}

func (c *RefreshCoordinator) Latest() (OverviewCache, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var latest OverviewCache
	found := false
	for _, cache := range c.cached {
		if !found || cache.CompletedAt.After(latest.CompletedAt) {
			latest, found = cache, true
		}
	}
	return latest, found
}

// SeedCachePinned applies an already durable generation-WAL replay to the
// in-memory cache. The caller owns the generation publication/admission lock.
func (c *RefreshCoordinator) SeedCachePinned(cache OverviewCache) {
	if c == nil || !validRefreshMode(cache.Mode) {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cached[cache.Mode] = cache
}

func (c *RefreshCoordinator) Refresh(ctx context.Context, mode RefreshMode, request Request) (OverviewCache, error) {
	if c != nil && c.admission != nil {
		if err := c.admission.CheckGeneration(c.generationID); err != nil {
			return OverviewCache{}, err
		}
	}
	return c.RefreshPinned(ctx, mode, request)
}

// RefreshPinned is for a request that already owns its bundle lease.
func (c *RefreshCoordinator) RefreshPinned(ctx context.Context, mode RefreshMode, request Request) (OverviewCache, error) {
	if c == nil || c.service == nil || c.store == nil {
		return OverviewCache{}, fmt.Errorf("portfolio refresh runtime unavailable")
	}
	if c.admission != nil {
		if err := c.admission.CheckGeneration(c.generationID); err != nil {
			return OverviewCache{}, err
		}
	}
	if !validRefreshMode(mode) {
		return OverviewCache{}, fmt.Errorf("invalid portfolio refresh mode")
	}
	if err := ctx.Err(); err != nil {
		return OverviewCache{}, err
	}
	c.mu.Lock()
	if flight := c.flights[mode]; flight != nil {
		// A cancelled caller must not fail the shared broker read for everyone
		// else waiting on this flight.
		flight.waiters++
		c.mu.Unlock()
		return c.awaitFlight(ctx, mode, flight)
	}
	now := c.now().UTC()
	if cache, ok := c.cached[mode]; ok && now.Before(cache.NextRefreshAt) {
		c.mu.Unlock()
		return cache, &CooldownError{Until: cache.NextRefreshAt}
	}
	// The broker read is owned by the flight, not by any one caller, so the
	// last waiter can cancel it while a disconnect does not abort the others.
	flightCtx, flightCancel := context.WithCancel(context.Background())
	flight := &refreshFlight{done: make(chan struct{}), waiters: 1, cancel: flightCancel}
	c.flights[mode] = flight
	c.mu.Unlock()

	request.Mode = mode
	startedAt := c.now().UTC()
	go c.runFlight(flightCtx, mode, flight, request, startedAt)
	return c.awaitFlight(ctx, mode, flight)
}

func (c *RefreshCoordinator) awaitFlight(ctx context.Context, mode RefreshMode, flight *refreshFlight) (OverviewCache, error) {
	select {
	case <-flight.done:
		return flight.cache, flight.err
	case <-ctx.Done():
		c.mu.Lock()
		flight.waiters--
		last := flight.waiters == 0
		if last && c.flights[mode] == flight {
			delete(c.flights, mode)
		}
		c.mu.Unlock()
		if !last {
			// Other callers still own the broker read; leave it running.
			return OverviewCache{}, ctx.Err()
		}
		// Last waiter: cancel the broker read and wait for the flight to close so
		// no generation lease outlives this caller.
		flight.cancel()
		<-flight.done
		// A paged broker read reports progress instead of failing when its
		// request budget ends (Kiwoom walks continue in the background). The page
		// still has to show that in-progress result, so return what the flight
		// produced; only a flight with no result keeps the caller's cause.
		if flight.err == nil {
			return flight.cache, nil
		}
		return OverviewCache{}, ctx.Err()
	}
}

func (c *RefreshCoordinator) runFlight(ctx context.Context, mode RefreshMode, flight *refreshFlight, request Request, startedAt time.Time) {
	overview, err := c.service.Fetch(ctx, request)
	completedAt := c.now().UTC()
	// A canceled read must not replace the published cache, except for the paged
	// broker progress contract: an in-progress page is the documented result and
	// keeps the cooldown so the next tab shows progress instead of restarting a
	// broker walk.
	if err == nil && ctx.Err() != nil && !overviewInProgress(overview) {
		err = ctx.Err()
	}
	var cache OverviewCache
	if err == nil {
		cache = OverviewCache{
			SchemaVersion: SchemaVersion, Mode: mode, StartedAt: startedAt,
			CompletedAt: completedAt, NextRefreshAt: completedAt.Add(refreshCooldown(mode)),
			Overview: overview,
		}
		if writeErr := c.store.Write(cache); writeErr != nil {
			err = writeErr
		}
	}
	c.mu.Lock()
	if err == nil {
		flight.cache = cache
		c.cached[mode] = cache
	}
	flight.err = err
	if c.flights[mode] == flight {
		delete(c.flights, mode)
	}
	close(flight.done)
	c.mu.Unlock()
}

// overviewInProgress reports the "broker paged read still running" result: no
// account yet and only in_progress errors.
func overviewInProgress(overview Overview) bool {
	if len(overview.Accounts) != 0 || len(overview.Errors) == 0 {
		return false
	}
	for _, item := range overview.Errors {
		if item.ErrorClass != "in_progress" {
			return false
		}
	}
	return true
}

func refreshCooldown(mode RefreshMode) time.Duration {
	if mode == RefreshDailyFull {
		return DailyFullCooldown
	}
	return FastBalanceCooldown
}

func (c *RefreshCoordinator) RegisteredBrokers() []string {
	if c == nil {
		return nil
	}
	return c.service.RegisteredBrokers()
}
