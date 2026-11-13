package main

// This is the single receiver-fact producer. These are neither writer authority
// nor coverage-through: consumers combine exact current-generation application,
// known discard instrumentation, minute boundaries and their history backfill.
import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync/atomic"
	"time"
)

type subscriptionDiscard struct {
	Count  uint64  `json:"discard_count"`
	LastAt *string `json:"last_discard_at"`
	Reason string  `json:"last_discard_reason,omitempty"`
	Scope  string  `json:"discard_scope,omitempty"`
}
type subscriptionRecordFacts struct {
	ApplicationState    string
	Sink                WriterSink
	OwnerID             string
	RequestedAt         time.Time
	ConfirmedAt         time.Time
	ConfirmationKind    string
	FailureAt           time.Time
	FailureCode         string
	LastFrameReceived   *atomic.Int64
	LastFrameSourceTime subscriptionSourceTimes
	Discard             subscriptionDiscard
}
type subscriptionGenerationFacts struct {
	ShardID              int
	SocketGeneration     uint64
	StartedAt, EndedAt   time.Time
	EndReason            string
	LastRead             *atomic.Int64
	UnavailableRecords   uint64
	ACKHistoryIncomplete bool
	Probe                *socketProbeStats
	Discard              subscriptionDiscard
}
type subscriptionFactWire struct {
	Sink                 WriterSink        `json:"sink"`
	OwnerID              *string           `json:"owner_id"`
	GenerationID         string            `json:"generation_id"`
	RegistrationKey      string            `json:"registration_key"`
	RegistrationRevision uint64            `json:"registration_revision"`
	RequestedAt          *string           `json:"requested_at"`
	WriteStartedAt       *string           `json:"write_started_at"`
	WriteCompletedAt     *string           `json:"write_completed_at"`
	ApplyState           string            `json:"apply_state"`
	ConfirmedAt          *string           `json:"confirmed_at"`
	ConfirmationKind     string            `json:"confirmation_kind,omitempty"`
	FailureAt            *string           `json:"failure_at"`
	FailureCode          string            `json:"failure_code,omitempty"`
	LastFrameSourceTime  map[string]string `json:"last_frame_source_time"`
	LastFrameReceivedAt  *string           `json:"last_frame_received_at"`
	EndedAt              *string           `json:"ended_at"`
	EndReason            string            `json:"end_reason,omitempty"`
	subscriptionDiscard
}
type subscriptionGenerationWire struct {
	subscriptionProbeWire
	GenerationID     string  `json:"generation_id"`
	ProcessBootID    string  `json:"process_boot_id"`
	ShardID          int     `json:"shard_id"`
	SocketGeneration uint64  `json:"socket_generation"`
	StartedAt        *string `json:"started_at"`
	EndedAt          *string `json:"ended_at"`
	EndReason        string  `json:"end_reason,omitempty"`
	LastReadAt       *string `json:"last_read_at"`
	subscriptionDiscard
}
type subscriptionFactsSnapshot struct {
	SchemaVersion                   int                          `json:"schema_version"`
	ObservedAt                      int64                        `json:"observed_at_unix_ms"`
	Complete                        bool                         `json:"complete"`
	RegistrationsComplete           bool                         `json:"registrations_complete"`
	UnavailableRegistrations        uint64                       `json:"unavailable_registrations_in_current_generations"`
	RetentionTruncated              bool                         `json:"retention_truncated"`
	InternalDiscardTrackingComplete bool                         `json:"internal_discard_tracking_complete"`
	UnavailableReason               string                       `json:"unavailable_reason,omitempty"`
	Generations                     []subscriptionGenerationWire `json:"generations"`
	Registrations                   []subscriptionFactWire       `json:"registrations"`
}

func subscriptionGenerationID(boot string, shard int, generation uint64) string {
	return fmt.Sprintf("%s/%d/%d", boot, shard, generation)
}
func subscriptionApplyState(r *observationRecord) string {
	state := r.facts.ApplicationState
	if state == "" {
		state = "unconfirmed"
		if !r.WriteErrorAt.IsZero() {
			state = "failed"
		}
	}
	if !r.EndedAt.IsZero() || r.Status == "ambiguous" || r.Status == "unverified_payload" {
		return "unconfirmed"
	}
	return state
}
func subscriptionFactRecord(r *observationRecord) subscriptionFactWire {
	f := r.facts
	state := subscriptionApplyState(r)
	failureAt, code := f.FailureAt, f.FailureCode
	if r.WriteErrorAt.After(failureAt) {
		failureAt, code = r.WriteErrorAt, r.WriteErrorKind
	}
	return subscriptionFactWire{Sink: f.Sink, OwnerID: wireString(f.OwnerID), GenerationID: subscriptionGenerationID(r.ProcessBootID, r.ShardID, r.SocketGeneration), RegistrationKey: r.RegistrationKey, RegistrationRevision: r.RegistrationRevision,
		RequestedAt: wireTime(f.RequestedAt), WriteStartedAt: wireTime(r.WriteStartedAt), WriteCompletedAt: wireTime(r.WriteCompletedAt), ApplyState: state, ConfirmedAt: wireTime(f.ConfirmedAt), ConfirmationKind: f.ConfirmationKind, FailureAt: wireTime(failureAt), FailureCode: code,
		LastFrameSourceTime: f.LastFrameSourceTime.wire(), LastFrameReceivedAt: atomicFactTime(f.LastFrameReceived), EndedAt: wireTime(r.EndedAt), EndReason: r.EndReason, subscriptionDiscard: f.Discard}
}
func (s *observationStore) pruneFactsGenerationsLocked() {
	for len(s.endedFactGenerations) > s.tombstoneLimit {
		key := ""
		var oldest time.Time
		for k, g := range s.endedFactGenerations {
			if key == "" || g.EndedAt.Before(oldest) {
				key, oldest = k, g.EndedAt
			}
		}
		if key == "" {
			return
		}
		delete(s.endedFactGenerations, key)
		s.factsHistoryTruncated = true
	}
}
func (s *observationStore) BindSubscriptionOwner(refs []observationRef, receipt WriterReceipt) {
	if !receipt.valid() {
		return
	}
	for _, ref := range refs {
		s.updateRecord(ref, false, func(r *observationRecord) bool {
			if r.facts.Sink.key() != receipt.Sink.key() {
				return false
			}
			r.facts.OwnerID = receipt.OwnerID
			r.facts.Sink = receipt.Sink
			return true
		})
	}
}

// Only an exact, unambiguous currently requested registration can own an ACK.
// A repeated key within one socket cannot attribute a delayed old-revision ACK.
func (s *observationStore) MarkSubscriptionResponse(shard int, generation uint64, tr, key, rsp string, at time.Time) []observationRef {
	key = strings.TrimSpace(key)
	if s == nil || tr == "" || key == "" || rsp == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	state, ok := s.generations[observationGenerationKey(shard, generation)]
	if !ok || state.facts.ACKHistoryIncomplete {
		return nil
	}
	var found *observationRecord
	ambiguous := false
	for id := range s.registrationRecordsLocked(shard, generation, tr, key, "") {
		r := s.records[id]
		if !r.EndedAt.IsZero() {
			ambiguous = true
			continue
		}
		if found != nil {
			ambiguous = true
		}
		found = r
	}
	if found == nil || ambiguous || found.WriteStartedAt.IsZero() || found.Status != "active" {
		return nil
	}
	before := subscriptionApplyState(found)
	if rsp == registerOK {
		if before != "confirmed" {
			found.facts.ConfirmedAt = at
			found.facts.ConfirmationKind = "attributed_ack"
		}
		found.facts.ApplicationState = "confirmed"
	} else {
		found.facts.ApplicationState = "failed"
		found.facts.FailureAt = at
		found.facts.FailureCode = rsp
	}
	if !s.accountChangedRecordLocked(found) {
		return nil
	}
	if before == subscriptionApplyState(found) {
		return nil
	}
	return []observationRef{{id: found.ID, state: observationOwnerSingle, bootID: s.bootID}}
}

// Raw source clock fields only: no current date, receive time or inferred date
// is substituted for a field absent from the provider frame.
var subscriptionClockFields = []string{"chetime", "hotime", "loctime", "ovsdate", "trdtm", "kordate", "kortm", "kortime"}

const subscriptionReceiveTimeReserve = len("2006-01-02T15:04:05.999999999Z") + 2

type subscriptionSourceTimes [8]string

func subscriptionClockValues(body map[string]any) (result subscriptionSourceTimes) {
	for i, key := range subscriptionClockFields {
		if value := toStr(body[key]); value != "" && len(value) <= 32 {
			result[i] = value
		}
	}
	return
}
func (v subscriptionSourceTimes) wire() map[string]string {
	result := map[string]string{}
	for i, key := range subscriptionClockFields {
		if v[i] != "" {
			result[key] = v[i]
		}
	}
	return result
}
func subscriptionSourceClock(body map[string]any) map[string]string {
	return subscriptionClockValues(body).wire()
}
func clockJSONSize(v subscriptionSourceTimes) int {
	size := 2
	count := 0
	for i, value := range v {
		if value == "" {
			continue
		}
		count++
		size += len(subscriptionClockFields[i]) + 3 + clockJSONStringSize(value)
	}
	if count > 0 {
		size += count - 1
	}
	return size
}
func clockJSONStringSize(v string) int {
	n := 2
	for i := 0; i < len(v); i++ {
		c := v[i]
		switch c {
		case '"', '\\', '\b', '\f', '\n', '\r', '\t':
			n += 2
		case '<', '>', '&':
			n += 6
		default:
			if c < 0x20 {
				n += 6
			} else if c >= 0x80 {
				raw, _ := json.Marshal(v)
				return len(raw)
			} else {
				n++
			}
		}
	}
	return n
}
func atomicFactTime(v *atomic.Int64) *string {
	if v == nil || v.Load() == 0 {
		return nil
	}
	return wireTime(time.Unix(0, v.Load()).UTC())
}
func (s *observationStore) MarkSubscriptionFrame(ref observationRef, body map[string]any, at time.Time) bool {
	if s == nil || !ref.single() || ref.bootID != s.bootID {
		return false
	}
	clock := subscriptionClockValues(body)
	s.mu.RLock()
	r := s.records[ref.id]
	if r == nil || !r.EndedAt.IsZero() {
		s.mu.RUnlock()
		return false
	}
	if r.facts.ApplicationState == "confirmed" && r.facts.LastFrameSourceTime == clock && r.facts.LastFrameReceived != nil {
		if !at.IsZero() {
			r.facts.LastFrameReceived.Store(at.UnixNano())
		}
		s.mu.RUnlock()
		return false
	}
	s.mu.RUnlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	r = s.records[ref.id]
	if r == nil || !r.EndedAt.IsZero() {
		return false
	}
	before := subscriptionApplyState(r)
	oldSize := clockJSONSize(r.facts.LastFrameSourceTime)
	if before != "confirmed" {
		r.facts.ConfirmedAt = at
		r.facts.ConfirmationKind = "frame"
	}
	r.facts.ApplicationState = "confirmed"
	if r.facts.LastFrameReceived == nil {
		r.facts.LastFrameReceived = new(atomic.Int64)
	}
	if !at.IsZero() {
		r.facts.LastFrameReceived.Store(at.UnixNano())
	}
	r.facts.LastFrameSourceTime = clock
	changed := before != subscriptionApplyState(r)
	if (changed || oldSize != clockJSONSize(clock)) && !s.accountChangedRecordLocked(r) {
		return false
	}
	return changed
}
func (s *observationStore) EndSubscription(shard int, generation uint64, sub Sub, at time.Time) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := map[uint64]struct{}{}
	if generation != 0 {
		ids = s.registrationRecordsLocked(shard, generation, sub.TrCd, sub.TrKey, "")
	} else {
		for _, g := range s.generations {
			if g.facts.ShardID == shard {
				for id := range s.registrationRecordsLocked(shard, g.facts.SocketGeneration, sub.TrCd, sub.TrKey, "") {
					ids[id] = struct{}{}
				}
			}
		}
	}
	for id := range ids {
		r := s.records[id]
		if r.ShardID == shard && (generation == 0 || r.SocketGeneration == generation) && r.TR == sub.TrCd && r.RegistrationKey == strings.TrimSpace(sub.TrKey) && r.EndedAt.IsZero() {
			r.EndedAt = at
			r.EndReason = "demand_released"
			s.activeRecords--
			s.closedRecords++
			if r.indexed {
				key := observationReceiveKey(r.ShardID, r.SocketGeneration, r.Market, r.Code, r.TR, r.Channel)
				entry := s.receiveIndex[key]
				entry.users--
				if entry.users <= 0 {
					delete(s.receiveIndex, key)
				} else {
					s.receiveIndex[key] = entry
				}
				r.indexed = false
			}
			s.accountChangedRecordLocked(r)
		}
	}
}
func markSubscriptionDiscard(d *subscriptionDiscard, at time.Time, reason, scope string) {
	reason = strings.TrimSpace(reason)
	if len(reason) > 64 {
		reason = "unclassified_internal_discard"
	}
	d.Count++
	d.LastAt = wireTime(at)
	d.Reason = reason
	d.Scope = scope
}
func (s *observationStore) MarkShardDiscard(shard int, generation uint64, at time.Time, reason string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	key := observationGenerationKey(shard, generation)
	state, ok := s.generations[key]
	if !ok {
		return
	}
	markSubscriptionDiscard(&state.facts.Discard, at, reason, "shard")
	s.generations[key] = state
}

// A discarded receiver frame can still name a retired registration. Keep its
// loss on that exact key rather than attributing it to unrelated active keys.
func (s *observationStore) MarkRegistrationDiscard(shard int, generation uint64, tr, key, code string, at time.Time, reason string) {
	key = strings.TrimSpace(key)
	if s == nil {
		return
	}
	s.mu.Lock()
	matched := false
	for id := range s.registrationRecordsLocked(shard, generation, tr, key, code) {
		r := s.records[id]
		s.markRecordDiscardLocked(r, at, reason, "key")
		matched = true
	}
	s.mu.Unlock()
	if !matched {
		s.MarkShardDiscard(shard, generation, at, reason)
	}
}

// Called by receiver and roller drop sites. A receipt's public sink remains an
// exact key scope even when the older observation record is no longer retained.
func (s *observationStore) MarkFrameDiscard(owner observationRef, receipt WriterReceipt, at time.Time, reason string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var record *observationRecord
	if owner.single() && owner.bootID == s.bootID {
		record = s.records[owner.id]
	}
	if record == nil && receipt.OwnerID != "" {
		for _, r := range s.records {
			if r.facts.OwnerID == receipt.OwnerID && r.facts.Sink.key() == receipt.Sink.key() {
				record = r
				break
			}
		}
	}
	if record == nil {
		for key, g := range s.generations {
			markSubscriptionDiscard(&g.facts.Discard, at, "unattributed_"+reason, "receiver_shards")
			s.generations[key] = g
		}
		return
	} // exact owner absent: conservative range is every current receiver shard
	s.markRecordDiscardLocked(record, at, reason, "key")
}

// C calls this only when its actual roller discard sites are connected to the
// single producer above. Old/partial binaries must not turn a missing hook into zero loss.
func (s *observationStore) MarkCandleDiscardTrackingReady() {
	if s != nil {
		s.mu.Lock()
		s.candleDiscardTrackingReady = true
		s.mu.Unlock()
	}
}
func (s *observationStore) SubscriptionFacts() subscriptionFactsSnapshot {
	out := subscriptionFactsSnapshot{SchemaVersion: 1, Complete: false, Generations: []subscriptionGenerationWire{}, Registrations: []subscriptionFactWire{}}
	if s == nil {
		out.ObservedAt = time.Now().UnixMilli()
		out.UnavailableReason = "receiver_facts_unavailable"
		return out
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out.ObservedAt = s.now().UnixMilli()
	out.Complete = true
	out.RegistrationsComplete = true
	out.RetentionTruncated = s.factsHistoryTruncated || s.droppedRecords > 0
	out.InternalDiscardTrackingComplete = s.candleDiscardTrackingReady
	for _, g := range s.generations {
		f := g.facts
		out.UnavailableRegistrations += f.UnavailableRecords
		out.Generations = append(out.Generations, subscriptionGenerationWire{GenerationID: subscriptionGenerationID(s.bootID, f.ShardID, f.SocketGeneration), ProcessBootID: s.bootID, ShardID: f.ShardID, SocketGeneration: f.SocketGeneration, StartedAt: wireTime(f.StartedAt), EndedAt: wireTime(f.EndedAt), EndReason: f.EndReason, LastReadAt: atomicFactTime(f.LastRead), subscriptionDiscard: f.Discard, subscriptionProbeWire: probeWire(f.Probe)})
	}
	for _, f := range s.endedFactGenerations {
		out.Generations = append(out.Generations, subscriptionGenerationWire{GenerationID: subscriptionGenerationID(s.bootID, f.ShardID, f.SocketGeneration), ProcessBootID: s.bootID, ShardID: f.ShardID, SocketGeneration: f.SocketGeneration, StartedAt: wireTime(f.StartedAt), EndedAt: wireTime(f.EndedAt), EndReason: f.EndReason, LastReadAt: atomicFactTime(f.LastRead), subscriptionDiscard: f.Discard, subscriptionProbeWire: probeWire(f.Probe)})
	}
	for _, r := range s.records {
		if r.Channel == "trade" || r.Channel == "quote" {
			f := subscriptionFactRecord(r)

			out.Registrations = append(out.Registrations, f)
		}
	}
	if out.UnavailableRegistrations > 0 {
		out.Complete = false
		out.RegistrationsComplete = false
		out.UnavailableReason = "current_generation_records_unavailable"
	}
	sort.Slice(out.Generations, func(i, j int) bool { return out.Generations[i].GenerationID < out.Generations[j].GenerationID })
	sort.Slice(out.Registrations, func(i, j int) bool {
		a, b := out.Registrations[i], out.Registrations[j]
		if a.GenerationID != b.GenerationID {
			return a.GenerationID < b.GenerationID
		}
		return a.RegistrationRevision < b.RegistrationRevision
	})
	return out
}
func (s *observationStore) subscriptionFactEvent(ref observationRef) map[string]string {
	if s == nil || !ref.single() {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	r := s.records[ref.id]
	if r == nil || ref.bootID != s.bootID {
		return nil
	}
	f := subscriptionFactRecord(r)
	event := map[string]string{"schema_version": "1", "event_kind": "receiver_fact", "tr_cd": r.TR, "symbol": r.Code, "market": f.Sink.Market, "feed_axis": f.Sink.FeedAxis, "channel": r.Channel, "generation_id": f.GenerationID, "apply_state": f.ApplyState}
	raw, _ := json.Marshal(f)
	event["subscription_fact"] = string(raw)
	return event
}
func (b *RedisBus) publishSubscriptionTransition(ctx context.Context, ref observationRef) {
	if b != nil {
		if event := b.observations.subscriptionFactEvent(ref); event != nil {
			_ = b.PublishSubscriptionStatus(ctx, event)
		}
	}
}

// Both periodic and boundary callers use this one serialized publisher. It
// cannot create/renew the global liveness hash or advance its global clock.
func (b *RedisBus) PublishSubscriptionFacts(ctx context.Context) error {
	if b == nil || b.rdb == nil {
		return fmt.Errorf("receiver status unavailable")
	}
	b.factsPublishMu.Lock()
	defer b.factsPublishMu.Unlock()
	snapshot := b.observations.SubscriptionFacts()
	raw, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	if len(raw) > observationRecordByteLimit {
		snapshot.Complete = false
		snapshot.RegistrationsComplete = false
		snapshot.UnavailableReason = "facts_byte_limit"
		snapshot.Generations = []subscriptionGenerationWire{}
		snapshot.Registrations = []subscriptionFactWire{}
		raw, _ = json.Marshal(snapshot)
	}
	result, err := b.rdb.Eval(ctx, `if redis.call('EXISTS',KEYS[1])==0 then return 0 end redis.call('HSET',KEYS[1],'subscription_facts',ARGV[1]) return 1`, []string{"md:feed:status"}, string(raw)).Int()
	if err != nil {
		return err
	}
	if result != 1 {
		return fmt.Errorf("receiver liveness status absent")
	}
	return nil
}
