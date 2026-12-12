package handlers

import (
	"context"
	"testing"
	"time"
)

type blockingReconcileSource struct {
	started chan struct{}
	release chan struct{}
}

func (b blockingReconcileSource) Fetch(context.Context, string, string, string, string) (ReconcileFetchResult, error) {
	close(b.started)
	<-b.release
	return ReconcileFetchResult{}, nil
}

func TestReconcileRunnerCloseWaitsForInFlightAndBlocksNewTriggers(t *testing.T) {
	svc := NewOrderReconcileService(t.TempDir())
	src := blockingReconcileSource{started: make(chan struct{}), release: make(chan struct{})}
	svc.runner.SetSource(src)
	svc.runner.TriggerAsync("kis", "prod", "ref", "KR")
	<-src.started

	closed := make(chan struct{})
	go func() { svc.Close(); close(closed) }()
	select {
	case <-closed:
		t.Fatal("Close returned while a round was in flight")
	case <-time.After(50 * time.Millisecond):
	}
	close(src.release)
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return after the round finished")
	}

	svc.runner.TriggerAsync("kis", "prod", "other", "KR")
	svc.runner.mu.Lock()
	n := len(svc.runner.flights)
	svc.runner.mu.Unlock()
	if n != 0 {
		t.Fatalf("TriggerAsync started a round after Close: %d flights", n)
	}
	if err := svc.runner.Trigger(context.Background(), "kis", "prod", "other", "KR"); err == nil {
		t.Fatal("Trigger after Close must fail")
	}
	svc.Close() // idempotent
}

// WTS #144: the runner must not read live ledger operations after releasing
// s.mu while Register/RecordResult mutate them. Run with -race.
func TestReconcileRunnerRoundDoesNotRaceConcurrentLedgerWrites(t *testing.T) {
	svc := NewOrderReconcileService(t.TempDir())
	t.Cleanup(svc.Close)
	svc.runner.SetSource(&fakeReconcileSource{})
	if err := reconcileReg(t, svc, "op-race-0", reconcileOperationNew, "005930"); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			_, _ = svc.RecordResult(ReconcileResultInput{OperationID: "op-race-0", SendState: "unknown", C1Outcome: "unknown", RawEvidenceError: "evidence_write_failed"})
			_ = reconcileReg(t, svc, "op-race-"+string(rune('a'+i%20)), reconcileOperationNew, "000660")
		}
	}()
	for i := 0; i < 30; i++ {
		_ = svc.runner.Trigger(context.Background(), "kis", "prod", "a1b2c3d4e5f60708", "kr")
	}
	close(stop)
	<-done
}
