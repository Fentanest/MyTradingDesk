package portfolio

// Refresh coordinator regressions.
//
// Conclusion: restart cache, same-mode singleflight, cross-mode separation, and
// hard cooldown are tested without any broker network. Per-broker serialization
// may queue different modes, but it must never make them share one result.

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type countingRefreshSource struct {
	calls   atomic.Int32
	started chan RefreshMode
	release <-chan struct{}
}

func (source *countingRefreshSource) Broker() string { return "fixture" }
func (source *countingRefreshSource) Fetch(ctx context.Context, request Request) (SourceAccount, error) {
	source.calls.Add(1)
	if source.started != nil {
		source.started <- request.Mode
	}
	if source.release != nil {
		select {
		case <-ctx.Done():
			return SourceAccount{}, ctx.Err()
		case <-source.release:
		}
	}
	return fixtureAccount("fixture-account"), nil
}

func TestRefreshCoordinatorPersistsColdStartOverview(t *testing.T) {
	now := time.Date(2026, 9, 4, 20, 11, 0, 0, time.UTC)
	store := NewOverviewStore(t.TempDir())
	source := &countingRefreshSource{}
	service := NewService([]Source{source}, []byte("0123456789abcdef0123456789abcdef"), func() time.Time { return now })
	coordinator := NewRefreshCoordinator(service, store, func() time.Time { return now })

	cache, err := coordinator.Refresh(context.Background(), RefreshFastBalance, Request{})
	if err != nil {
		t.Fatal(err)
	}
	if cache.Mode != RefreshFastBalance || len(cache.Overview.Accounts) != 1 {
		t.Fatalf("cache=%#v", cache)
	}

	restarted := NewRefreshCoordinator(service, store, func() time.Time { return now })
	restored, ok := restarted.Latest()
	if !ok || restored.CompletedAt != now || len(restored.Overview.Accounts) != 1 {
		t.Fatalf("cold-start cache=%#v ok=%v", restored, ok)
	}
}

func TestRefreshCoordinatorSharesSameModeFlightAndEnforcesCooldown(t *testing.T) {
	now := time.Date(2026, 9, 4, 20, 11, 0, 0, time.UTC)
	release := make(chan struct{})
	source := &countingRefreshSource{started: make(chan RefreshMode, 2), release: release}
	service := NewService([]Source{source}, []byte("0123456789abcdef0123456789abcdef"), func() time.Time { return now })
	coordinator := NewRefreshCoordinator(service, NewOverviewStore(t.TempDir()), func() time.Time { return now })

	var wg sync.WaitGroup
	errorsSeen := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := coordinator.Refresh(context.Background(), RefreshFastBalance, Request{})
			errorsSeen <- err
		}()
	}
	if mode := <-source.started; mode != RefreshFastBalance {
		t.Fatalf("mode=%s", mode)
	}
	time.Sleep(20 * time.Millisecond)
	if calls := source.calls.Load(); calls != 1 {
		t.Fatalf("same-mode calls=%d", calls)
	}
	close(release)
	wg.Wait()
	close(errorsSeen)
	for err := range errorsSeen {
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err := coordinator.Refresh(context.Background(), RefreshFastBalance, Request{})
	var cooldown *CooldownError
	if !errors.As(err, &cooldown) || !cooldown.Until.Equal(now.Add(FastBalanceCooldown)) {
		t.Fatalf("cooldown=%v", err)
	}
	if calls := source.calls.Load(); calls != 1 {
		t.Fatalf("cooldown bypass calls=%d", calls)
	}
}

func TestRefreshCoordinatorNeverJoinsFastBalanceToDailyFull(t *testing.T) {
	now := time.Date(2026, 9, 4, 20, 11, 0, 0, time.UTC)
	source := &countingRefreshSource{started: make(chan RefreshMode, 2)}
	service := NewService([]Source{source}, []byte("0123456789abcdef0123456789abcdef"), func() time.Time { return now })
	coordinator := NewRefreshCoordinator(service, NewOverviewStore(t.TempDir()), func() time.Time { return now })

	var wg sync.WaitGroup
	for _, mode := range []RefreshMode{RefreshFastBalance, RefreshDailyFull} {
		mode := mode
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := coordinator.Refresh(context.Background(), mode, Request{}); err != nil {
				t.Errorf("Refresh(%s): %v", mode, err)
			}
		}()
	}
	wg.Wait()
	close(source.started)
	modes := map[RefreshMode]int{}
	for mode := range source.started {
		modes[mode]++
	}
	if source.calls.Load() != 2 || modes[RefreshFastBalance] != 1 || modes[RefreshDailyFull] != 1 {
		t.Fatalf("calls=%d modes=%v", source.calls.Load(), modes)
	}
}

func waitFlightWaiters(t *testing.T, coordinator *RefreshCoordinator, mode RefreshMode, want int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		coordinator.mu.Lock()
		flight := coordinator.flights[mode]
		got := 0
		if flight != nil {
			got = flight.waiters
		}
		coordinator.mu.Unlock()
		if got == want {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("flight waiters never reached %d", want)
}

// A tab that disconnects must not fail the other tab waiting on the same flight.
func TestRefreshCoordinatorCancelledWaiterDoesNotFailSharedFlight(t *testing.T) {
	now := time.Date(2026, 9, 4, 20, 11, 0, 0, time.UTC)
	release := make(chan struct{})
	source := &countingRefreshSource{started: make(chan RefreshMode, 2), release: release}
	service := NewService([]Source{source}, []byte("0123456789abcdef0123456789abcdef"), func() time.Time { return now })
	coordinator := NewRefreshCoordinator(service, NewOverviewStore(t.TempDir()), func() time.Time { return now })

	ctxA, cancelA := context.WithCancel(context.Background())
	ctxB, cancelB := context.WithCancel(context.Background())
	defer cancelA()
	defer cancelB()
	aDone := make(chan error, 1)
	bDone := make(chan error, 1)
	go func() {
		_, err := coordinator.Refresh(ctxA, RefreshFastBalance, Request{})
		aDone <- err
	}()
	if mode := <-source.started; mode != RefreshFastBalance {
		t.Fatalf("mode=%s", mode)
	}
	go func() {
		cache, err := coordinator.Refresh(ctxB, RefreshFastBalance, Request{})
		if err == nil && len(cache.Overview.Accounts) != 1 {
			err = errors.New("joined flight returned no accounts")
		}
		bDone <- err
	}()
	waitFlightWaiters(t, coordinator, RefreshFastBalance, 2)

	cancelA()
	select {
	case err := <-aDone:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled waiter err=%v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled waiter did not return")
	}
	// The broker read must still be owned by B.
	if source.calls.Load() != 1 {
		t.Fatalf("same-flight broker calls=%d, want 1", source.calls.Load())
	}
	close(release)
	select {
	case err := <-bDone:
		if err != nil {
			t.Fatalf("surviving waiter failed: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("surviving waiter did not complete")
	}
	if source.calls.Load() != 1 {
		t.Fatalf("broker calls=%d, want 1", source.calls.Load())
	}
}

type blockingCancelSource struct {
	started  chan struct{}
	canceled chan struct{}
	calls    atomic.Int32
	once     sync.Once
}

func (source *blockingCancelSource) Broker() string { return "fixture" }
func (source *blockingCancelSource) Fetch(ctx context.Context, _ Request) (SourceAccount, error) {
	source.calls.Add(1)
	source.once.Do(func() { close(source.started) })
	<-ctx.Done()
	close(source.canceled)
	return SourceAccount{}, ctx.Err()
}

// Once the last waiter is gone, the flight must cancel the broker read instead
// of letting it run out the request budget.
func TestRefreshCoordinatorLastWaiterCancelsSource(t *testing.T) {
	now := time.Date(2026, 9, 4, 20, 11, 0, 0, time.UTC)
	source := &blockingCancelSource{started: make(chan struct{}), canceled: make(chan struct{})}
	service := NewService([]Source{source}, []byte("0123456789abcdef0123456789abcdef"), func() time.Time { return now })
	coordinator := NewRefreshCoordinator(service, NewOverviewStore(t.TempDir()), func() time.Time { return now })

	ctxA, cancelA := context.WithCancel(context.Background())
	ctxB, cancelB := context.WithCancel(context.Background())
	aDone := make(chan error, 1)
	bDone := make(chan error, 1)
	go func() {
		_, err := coordinator.Refresh(ctxA, RefreshFastBalance, Request{})
		aDone <- err
	}()
	<-source.started
	go func() {
		_, err := coordinator.Refresh(ctxB, RefreshFastBalance, Request{})
		bDone <- err
	}()
	waitFlightWaiters(t, coordinator, RefreshFastBalance, 2)

	cancelA()
	select {
	case err := <-aDone:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("first waiter err=%v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("first waiter did not return")
	}
	select {
	case <-source.canceled:
		t.Fatal("broker read cancelled while another waiter remained")
	default:
	}

	cancelB()
	select {
	case <-bDone:
	case <-time.After(5 * time.Second):
		t.Fatal("last waiter did not return")
	}
	select {
	case <-source.canceled:
	case <-time.After(5 * time.Second):
		t.Fatal("last waiter did not cancel the broker read")
	}
	if source.calls.Load() != 1 {
		t.Fatalf("broker calls=%d, want 1", source.calls.Load())
	}
}
