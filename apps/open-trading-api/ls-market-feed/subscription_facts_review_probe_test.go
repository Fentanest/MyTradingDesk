package main

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

func TestZZSizeProbe(t *testing.T) {
	s := observationTestStore()
	gen := s.BeginGeneration(0)
	n := 6000
	var ref observationRef
	for i := 0; i < n; i++ {
		ref = observationRegister(s, 0, gen, fmt.Sprintf("%06d", i), "US3")
	}
	s.mu.RLock()
	var r *observationRecord
	for _, x := range s.records {
		r = x
		break
	}
	old, _ := json.Marshal(observationRecordWire(r))
	fmt.Println("PROBE old_size", len(old)+1, "new_size", observationRecordSize(r), "limit", s.recordByteLimit, "dropped", s.droppedRecords, "records", len(s.records), "bytes", s.payloadBytes)
	s.mu.RUnlock()
	_ = ref
	t0 := time.Now()
	snap := s.SubscriptionFacts()
	t1 := time.Now()
	raw, _ := json.Marshal(snap)
	t2 := time.Now()
	fmt.Println("PROBE facts n", len(snap.Registrations), "snapshot", t1.Sub(t0), "marshal", t2.Sub(t1), "bytes", len(raw), "complete", snap.Complete)
	// hot path costs
	t3 := time.Now()
	for i := 0; i < 20000; i++ {
		s.MarkRegistrationDiscard(0, gen, "US3", "000010", "000010", t3, "released_registration_frame")
	}
	fmt.Println("PROBE 20000 discards at n=6000 records", time.Since(t3))
	t4 := time.Now()
	f := s.MarkValidReceived(0, gen, "kospi", "000100", "US3", "trade", "000100")
	for i := 0; i < 200000; i++ {
		s.MarkSubscriptionFrame(f, map[string]any{"chetime": "100000", "price": "1"}, t4)
	}
	fmt.Println("PROBE 200000 frames MarkSubscriptionFrame", time.Since(t4))
}
