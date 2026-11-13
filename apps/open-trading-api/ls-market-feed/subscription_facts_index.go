package main

import (
	"strings"
	"time"
)

// Indexes contain only retained records, so the existing record cap bounds them.
// Losing any key history makes ACK attribution conservative for that generation.
type subscriptionLookupKey struct {
	shard        int
	generation   uint64
	tr, selector string
}

func subscriptionRecordKey(r *observationRecord, code bool) subscriptionLookupKey {
	selector := r.RegistrationKey
	if code {
		selector = r.Code
	}
	return subscriptionLookupKey{r.ShardID, r.SocketGeneration, r.TR, selector}
}
func addSubscriptionIndex(index map[subscriptionLookupKey]map[uint64]struct{}, key subscriptionLookupKey, id uint64) {
	ids := index[key]
	if ids == nil {
		ids = map[uint64]struct{}{}
		index[key] = ids
	}
	ids[id] = struct{}{}
}
func dropSubscriptionIndex(index map[subscriptionLookupKey]map[uint64]struct{}, key subscriptionLookupKey, id uint64) {
	ids := index[key]
	delete(ids, id)
	if len(ids) == 0 {
		delete(index, key)
	}
}
func (s *observationStore) indexSubscriptionLocked(r *observationRecord) {
	addSubscriptionIndex(s.registrationIndex, subscriptionRecordKey(r, false), r.ID)
	addSubscriptionIndex(s.registrationCodeIndex, subscriptionRecordKey(r, true), r.ID)
}
func (s *observationStore) unindexSubscriptionLocked(r *observationRecord) {
	dropSubscriptionIndex(s.registrationIndex, subscriptionRecordKey(r, false), r.ID)
	dropSubscriptionIndex(s.registrationCodeIndex, subscriptionRecordKey(r, true), r.ID)
	key := observationGenerationKey(r.ShardID, r.SocketGeneration)
	if g, ok := s.generations[key]; ok {
		g.facts.ACKHistoryIncomplete = true
		s.generations[key] = g
	}
}
func (s *observationStore) unavailableSubscriptionLocked(r *observationRecord) {
	key := observationGenerationKey(r.ShardID, r.SocketGeneration)
	if g, ok := s.generations[key]; ok {
		g.facts.UnavailableRecords++
		g.facts.ACKHistoryIncomplete = true
		s.generations[key] = g
	} else {
		s.factsHistoryTruncated = true
	}
}
func (s *observationStore) registrationRecordsLocked(shard int, generation uint64, tr, key, code string) map[uint64]struct{} {
	if key = strings.TrimSpace(key); key != "" {
		return s.registrationIndex[subscriptionLookupKey{shard, generation, tr, key}]
	}
	if code != "" {
		return s.registrationCodeIndex[subscriptionLookupKey{shard, generation, tr, code}]
	}
	return nil
}

func decimalDigits(v uint64) int {
	n := 1
	for v >= 10 {
		v /= 10
		n++
	}
	return n
}
func (s *observationStore) markRecordDiscardLocked(r *observationRecord, at time.Time, reason, scope string) {
	before := r.facts.Discard
	markSubscriptionDiscard(&r.facts.Discard, at, reason, scope)
	after := r.facts.Discard
	timeSize := func(v *string) int {
		if v == nil {
			return 4
		}
		return clockJSONStringSize(*v)
	}
	if decimalDigits(before.Count) != decimalDigits(after.Count) || before.Reason != after.Reason || before.Scope != after.Scope || timeSize(before.LastAt) != timeSize(after.LastAt) {
		s.accountChangedRecordLocked(r)
	}
}
