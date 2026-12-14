package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log"
	"math"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// N16-A0 conclusion: registration writes, valid frame receipt, and accepted
// candle persistence are three independent facts. They are retained only as a
// bounded in-process diagnostic and must never be promoted to capture
// completeness or writer authority. Persisting this state, deriving identity by
// slicing tr_key, and serializing on every frame were rejected because each
// would either invent evidence or add work to the realtime path.

const (
	observationSchema          = 1
	observationRecordByteLimit = 8 << 20
	observationHealthByteLimit = 256 << 10
	observationCodeLimit       = 20
	observationTombstoneLimit  = 16384
)

type observationClock func() time.Time

type observationRef struct {
	id     uint64
	state  uint8
	bootID string
}

const (
	observationOwnerNone uint8 = iota
	observationOwnerSingle
	observationOwnerUnknown
	observationOwnerMixed
)

func (r observationRef) single() bool { return r.state == observationOwnerSingle && r.id != 0 }

func mergeObservationOwner(current, incoming observationRef) observationRef {
	if current.state == observationOwnerNone || incoming.state == observationOwnerNone {
		return observationRef{state: observationOwnerUnknown}
	}
	if current.state == observationOwnerMixed || incoming.state == observationOwnerMixed {
		return observationRef{state: observationOwnerMixed}
	}
	if current.state == observationOwnerUnknown || incoming.state == observationOwnerUnknown {
		return observationRef{state: observationOwnerUnknown}
	}
	if current.id == incoming.id && current.bootID == incoming.bootID {
		return current
	}
	return observationRef{state: observationOwnerMixed}
}

// Explicitly limited to payload families covered by the preserved normalization
// fixtures in testdata/observation/ls-frames.json, copied from the local LS
// original specification. Control/status/investor/VI TRs stay unverified.
var verifiedObservationChannels = map[string]string{
	"S3_": "trade", "K3_": "trade", "NS3": "trade", "US3": "trade", "GSC": "trade",
	"H1_": "quote", "HA_": "quote", "NH1": "quote", "UH1": "quote", "GSH": "quote",
	// KIS frames are checked after translation to the same LS body names; the
	// fixtures are in kis_ws_test.go (F1 B).
	kisKRXTradeTR: "trade", kisNXTTradeTR: "trade", kisDomesticTradeTR: "trade", kisOverseasTradeTR: "trade",
	kisKRXQuoteTR: "quote", kisNXTQuoteTR: "quote", kisDomesticQuoteTR: "quote", kisOverseasQuoteTR: "quote",
}

type observationRecord struct {
	facts                  subscriptionRecordFacts
	ID                     uint64
	ProcessBootID          string
	SocketGeneration       uint64
	ShardID                int
	RegistrationRevision   uint64
	Market                 string
	Code                   string
	ListingExchange        string
	FeedAxis               string
	RegistrationKey        string
	TR                     string
	Channel                string
	Status                 string
	WriteStartedAt         time.Time
	WriteCompletedAt       time.Time
	FirstValidReceivedAt   time.Time
	FirstPersistAcceptedAt time.Time
	EndedAt                time.Time
	EndReason              string
	WriteErrorAt           time.Time
	WriteErrorKind         string
	payloadBytes           int
	indexed                bool
}

type observationWireRecord struct {
	ProcessBootID                string  `json:"process_boot_id,omitempty"`
	SocketGeneration             uint64  `json:"socket_generation,omitempty"`
	ShardID                      int     `json:"shard_id"`
	RegistrationRevision         uint64  `json:"registration_revision,omitempty"`
	Market                       string  `json:"market"`
	Code                         string  `json:"code"`
	ListingExchange              string  `json:"listing_exchange,omitempty"`
	FeedAxis                     string  `json:"feed_axis,omitempty"`
	RegistrationKey              string  `json:"registration_key,omitempty"`
	TR                           string  `json:"tr,omitempty"`
	Channel                      string  `json:"channel,omitempty"`
	Status                       string  `json:"status"`
	EvidenceGrade                string  `json:"evidence_grade"`
	WriteStartedAt               *string `json:"write_started_at"`
	WriteCompletedAt             *string `json:"write_completed_at"`
	FirstValidReceivedAt         *string `json:"first_valid_received_at"`
	FirstCandlePersistAcceptedAt *string `json:"first_candle_persist_accepted_at"`
	EndedAt                      *string `json:"ended_at"`
	EndReason                    *string `json:"end_reason"`
	WriteErrorAt                 *string `json:"write_error_at"`
	WriteErrorKind               *string `json:"write_error_kind"`
}

type observationGeneration struct {
	facts subscriptionGenerationFacts
}

type observationReceiveEntry struct {
	id    uint64 // zero means retained intents cannot be distinguished
	users int
}

type observationStore struct {
	mu                                 sync.RWMutex
	bootID                             string
	now                                observationClock
	nextRecordID                       uint64
	nextRevision                       uint64
	nextGenerationByShard              map[int]uint64
	generations                        map[string]observationGeneration
	endedFactGenerations               map[string]subscriptionGenerationFacts
	factsHistoryTruncated              bool
	candleDiscardTrackingReady         bool
	records                            map[uint64]*observationRecord
	receiveIndex                       map[string]observationReceiveEntry
	registrationIndex                  map[subscriptionLookupKey]map[uint64]struct{}
	registrationCodeIndex              map[subscriptionLookupKey]map[uint64]struct{}
	droppedSelectors                   map[string]string
	droppedSelectorOrder               []string
	payloadBytes                       int
	activeRecords                      int
	closedRecords                      int
	droppedRecords                     uint64
	unavailableRecords                 uint64
	pipelineSuccesses                  atomic.Uint64
	pipelineFailures                   atomic.Uint64
	passiveReceiveAccepted             atomic.Uint64
	passiveReceiveAuthorityUnavailable atomic.Uint64
	passiveStoreAccepted               atomic.Uint64
	passiveStoreRejectedRetired        atomic.Uint64
	passiveStoreAuthorityUnavailable   atomic.Uint64
	passiveStoreCommitUnknown          atomic.Uint64
	passiveWriterTerminalErrors        atomic.Uint64
	recordByteLimit                    int
	healthByteLimit                    int
	tombstoneLimit                     int
}

type passiveStoreResult string

const (
	passiveStoreAccepted             passiveStoreResult = "accepted"
	passiveStoreRejectedRetired      passiveStoreResult = "rejected_retired"
	passiveStoreAuthorityUnavailable passiveStoreResult = "authority_unavailable"
	passiveStoreCommitUnknown        passiveStoreResult = "commit_unknown"
)

func (s *observationStore) MarkStoreResult(result passiveStoreResult) {
	if s == nil {
		return
	}
	switch result {
	case passiveStoreAccepted:
		s.passiveStoreAccepted.Add(1)
	case passiveStoreRejectedRetired:
		s.passiveStoreRejectedRetired.Add(1)
	case passiveStoreAuthorityUnavailable:
		s.passiveStoreAuthorityUnavailable.Add(1)
	case passiveStoreCommitUnknown:
		s.passiveStoreCommitUnknown.Add(1)
	}
}

func (s *observationStore) MarkWriterTerminalError() {
	if s != nil {
		s.passiveWriterTerminalErrors.Add(1)
	}
}

func newObservationStore() *observationStore {
	return newObservationStoreWithClock(time.Now)
}

func newObservationStoreWithClock(now observationClock) *observationStore {
	if now == nil {
		now = time.Now
	}
	return &observationStore{
		bootID:                newProcessBootID(),
		now:                   now,
		nextGenerationByShard: make(map[int]uint64),
		generations:           make(map[string]observationGeneration),
		endedFactGenerations:  make(map[string]subscriptionGenerationFacts),
		records:               make(map[uint64]*observationRecord),
		receiveIndex:          make(map[string]observationReceiveEntry),
		registrationIndex:     make(map[subscriptionLookupKey]map[uint64]struct{}),
		registrationCodeIndex: make(map[subscriptionLookupKey]map[uint64]struct{}),
		droppedSelectors:      make(map[string]string),
		recordByteLimit:       observationRecordByteLimit,
		healthByteLimit:       observationHealthByteLimit,
		tombstoneLimit:        observationTombstoneLimit,
	}
}

var observationBootFallbackCounter atomic.Uint64

func newProcessBootID() string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		// Diagnostic identity must not stop the feed if OS entropy is unavailable.
		// Preserve UUID shape and process-instance separation in this rare fallback;
		// neither this value nor the random UUID is durable writer authority.
		seed := strconv.FormatInt(time.Now().UnixNano(), 10) + "|" + strconv.Itoa(os.Getpid()) + "|" + strconv.FormatUint(observationBootFallbackCounter.Add(1), 10)
		digest := sha256.Sum256([]byte(seed))
		copy(raw[:], digest[:16])
	}
	raw[6] = (raw[6] & 0x0f) | 0x40
	raw[8] = (raw[8] & 0x3f) | 0x80
	buf := make([]byte, 36)
	hex.Encode(buf[0:8], raw[0:4])
	buf[8] = '-'
	hex.Encode(buf[9:13], raw[4:6])
	buf[13] = '-'
	hex.Encode(buf[14:18], raw[6:8])
	buf[18] = '-'
	hex.Encode(buf[19:23], raw[8:10])
	buf[23] = '-'
	hex.Encode(buf[24:36], raw[10:16])
	return string(buf)
}

func observationGenerationKey(shardID int, generation uint64) string {
	return strconv.Itoa(shardID) + "|" + strconv.FormatUint(generation, 10)
}

func (s *observationStore) BeginGeneration(shardID int) uint64 {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	s.nextGenerationByShard[shardID]++
	generation := s.nextGenerationByShard[shardID]
	s.generations[observationGenerationKey(shardID, generation)] = observationGeneration{facts: subscriptionGenerationFacts{ShardID: shardID, SocketGeneration: generation, StartedAt: s.now(), LastRead: new(atomic.Int64)}}
	s.pruneFactsGenerationsLocked()
	s.mu.Unlock()
	return generation
}

func observationChannelForTR(tr string) string {
	if channel := verifiedObservationChannels[tr]; channel != "" {
		return channel
	}
	return "unverified_payload"
}

func validHHMMSS(value string) bool {
	value = strings.TrimSpace(value)
	if len(value) != 6 {
		return false
	}
	for _, ch := range value {
		if ch < '0' || ch > '9' {
			return false
		}
	}
	hour, _ := strconv.Atoi(value[:2])
	minute, _ := strconv.Atoi(value[2:4])
	second, _ := strconv.Atoi(value[4:6])
	return hour < 24 && minute < 60 && second < 60
}

func finiteNumber(value string) (float64, bool) {
	n, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
	return n, err == nil && !math.IsNaN(n) && !math.IsInf(n, 0)
}

// These validators only decide whether a normalized frame is strong enough to
// set a diagnostic receive fact. They never reject or rewrite the production
// bus payload.
func validNormalizedTrade(snap map[string]string) bool {
	price, priceOK := finiteNumber(snap["price"])
	volume, volumeOK := finiteNumber(snap["trade_volume"])
	return snap["shcode"] != "" && priceOK && price > 0 && volumeOK && volume >= 0 && validHHMMSS(snap["trade_time"])
}

func validNormalizedQuote(snap map[string]string) bool {
	if snap["shcode"] == "" || !validHHMMSS(snap["hotime"]) {
		return false
	}
	var askPrices, bidPrices, askVolumes, bidVolumes []float64
	if json.Unmarshal([]byte(snap["ask_prices"]), &askPrices) != nil ||
		json.Unmarshal([]byte(snap["bid_prices"]), &bidPrices) != nil ||
		json.Unmarshal([]byte(snap["ask_volumes"]), &askVolumes) != nil ||
		json.Unmarshal([]byte(snap["bid_volumes"]), &bidVolumes) != nil {
		return false
	}
	positivePrice := false
	for _, values := range [][]float64{askPrices, bidPrices, askVolumes, bidVolumes} {
		for _, value := range values {
			if math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
				return false
			}
		}
	}
	for _, value := range append(append([]float64(nil), askPrices...), bidPrices...) {
		positivePrice = positivePrice || value > 0
	}
	return positivePrice
}

// Normalization deliberately tolerates absent or malformed quote levels by
// converting them to zero. That compatibility behavior is not receive evidence:
// validate the original fields too, without changing the published snapshot.
func validObservationPayload(tr string, body map[string]any, snap map[string]string) bool {
	codeField := "shcode"
	if isOverseasTR(tr) {
		codeField = "symbol"
	}
	if strings.TrimSpace(toStr(body[codeField])) != snap["shcode"] {
		return false
	}
	switch observationChannelForTR(tr) {
	case "trade":
		if !validNormalizedTrade(snap) {
			return false
		}
		volumeField, timeField := "cvolume", "chetime"
		if isOverseasTR(tr) {
			volumeField, timeField = "trdq", "trdtm"
		}
		price, priceOK := finiteNumber(toStr(body["price"]))
		volume, volumeOK := finiteNumber(toStr(body[volumeField]))
		return priceOK && price > 0 && volumeOK && volume >= 0 && validHHMMSS(toStr(body[timeField]))
	case "quote":
		if !validNormalizedQuote(snap) {
			return false
		}
		positivePrice, quantityPresent := false, false
		for i := 1; i <= 10; i++ {
			level := strconv.Itoa(i)
			for _, side := range []string{"offer", "bid"} {
				if value, exists := body[side+"ho"+level]; exists {
					n, ok := finiteNumber(toStr(value))
					if !ok || n < 0 {
						return false
					}
					positivePrice = positivePrice || n > 0
				}
				for _, prefix := range []string{"", "krx_", "nxt_", "unt_"} {
					if value, exists := body[prefix+side+"rem"+level]; exists {
						n, ok := finiteNumber(toStr(value))
						if !ok || n < 0 {
							return false
						}
						quantityPresent = true
					}
				}
			}
		}
		return positivePrice && quantityPresent
	}
	return false
}

func observationListingExchange(market string) string {
	switch strings.ToLower(strings.TrimSpace(market)) {
	case "kospi":
		return "KOSPI"
	case "kosdaq":
		return "KOSDAQ"
	case "us-nasdaq":
		return "NAS"
	case "us-nyse":
		return "NYS"
	case "us-amex":
		return "AMS"
	default:
		return ""
	}
}

func observationSelector(market, code string) string {
	return strings.ToLower(strings.TrimSpace(market)) + "|" + strings.ToUpper(strings.TrimSpace(code))
}

func observationReceiveKey(shardID int, generation uint64, market, code, tr, channel string) string {
	return observationGenerationKey(shardID, generation) + "|" + observationSelector(market, code) + "|" + tr + "|" + channel
}

func (s *observationStore) PrepareRegistration(shardID int, generation uint64, sub Sub, mode string, symbols []Symbol) []observationRef {
	if s == nil || generation == 0 || len(symbols) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.generations[observationGenerationKey(shardID, generation)]; !ok {
		return nil
	}

	s.nextRevision++
	revision := s.nextRevision
	ambiguous := len(symbols) != 1
	refs := make([]observationRef, 0, len(symbols))
	for _, symbol := range symbols {
		s.nextRecordID++
		sink := writerSinkFor(symbol, sub, mode)
		record := &observationRecord{
			facts:                subscriptionRecordFacts{Sink: sink, RequestedAt: s.now(), LastFrameReceived: new(atomic.Int64)},
			ID:                   s.nextRecordID,
			ProcessBootID:        s.bootID,
			SocketGeneration:     generation,
			ShardID:              shardID,
			RegistrationRevision: revision,
			Market:               strings.ToLower(strings.TrimSpace(symbol.Market)),
			Code:                 strings.ToUpper(strings.TrimSpace(symbol.Shcode)),
			ListingExchange:      observationListingExchange(symbol.Market),
			FeedAxis:             registrationAxis(sub.TrCd, symbol.Market),
			RegistrationKey:      strings.TrimSpace(sub.TrKey),
			TR:                   strings.TrimSpace(sub.TrCd),
			Channel:              observationChannelForTR(strings.TrimSpace(sub.TrCd)),
			Status:               "active",
		}
		if record.Channel == "unverified_payload" {
			record.Status = "unverified_payload"
		}
		if ambiguous {
			record.Status = "ambiguous"
		}
		if !s.retainRecordLocked(record) {
			refs = append(refs, observationRef{state: observationOwnerUnknown, bootID: s.bootID})
			continue
		}
		refs = append(refs, observationRef{id: record.ID, state: observationOwnerSingle, bootID: s.bootID})
		if !ambiguous && record.Channel != "unverified_payload" {
			key := observationReceiveKey(shardID, generation, record.Market, record.Code, record.TR, record.Channel)
			entry, exists := s.receiveIndex[key]
			oldID := entry.id
			entry.users++
			entry.id = record.ID
			if exists {
				entry.id = 0
			}
			record.indexed = true
			s.receiveIndex[key] = entry
			if exists {
				// Two indistinguishable intents must not silently choose the newest.
				if old := s.records[oldID]; old != nil {
					old.Status = "ambiguous"
					s.accountChangedRecordLocked(old)
				}
				record.Status = "ambiguous"
				s.accountChangedRecordLocked(record)
			}
		}
	}
	return refs
}

func (s *observationStore) WriterOwnerBinding(refs []observationRef) (writerOwnerBinding, bool) {
	if s == nil || len(refs) != 1 || !refs[0].single() {
		return writerOwnerBinding{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	record := s.records[refs[0].id]
	if record == nil || record.ProcessBootID == "" || record.SocketGeneration == 0 || record.RegistrationRevision == 0 {
		return writerOwnerBinding{}, false
	}
	return writerOwnerBinding{
		ProcessBootID: record.ProcessBootID, ShardID: record.ShardID,
		SocketGeneration: record.SocketGeneration, RegistrationRevision: record.RegistrationRevision,
	}, true
}

func (s *observationStore) retainRecordLocked(record *observationRecord) bool {
	record.payloadBytes = observationRecordSize(record)
	s.evictClosedLocked(record.payloadBytes)
	if s.payloadBytes+record.payloadBytes > s.recordByteLimit {
		s.unavailableRecords++
		s.unavailableSubscriptionLocked(record)
		s.markDroppedSelectorLocked(observationSelector(record.Market, record.Code), "unavailable")
		return false
	}
	s.records[record.ID] = record
	s.indexSubscriptionLocked(record)
	s.activeRecords++
	s.payloadBytes += record.payloadBytes
	return true
}

func (s *observationStore) evictClosedLocked(need int) {
	s.evictClosedExceptLocked(need, 0)
}

func (s *observationStore) evictClosedExceptLocked(need int, excludedID uint64) {
	for s.payloadBytes+need > s.recordByteLimit {
		var oldest *observationRecord
		for _, record := range s.records {
			if record.ID == excludedID || record.EndedAt.IsZero() {
				continue
			}
			if oldest == nil || record.EndedAt.Before(oldest.EndedAt) || (record.EndedAt.Equal(oldest.EndedAt) && record.ID < oldest.ID) {
				oldest = record
			}
		}
		if oldest == nil {
			return
		}
		s.dropRecordLocked(oldest, true)
	}
}

func (s *observationStore) dropRecordLocked(record *observationRecord, countDrop bool) {
	delete(s.records, record.ID)
	s.unindexSubscriptionLocked(record)
	key := observationReceiveKey(record.ShardID, record.SocketGeneration, record.Market, record.Code, record.TR, record.Channel)
	if record.indexed {
		entry := s.receiveIndex[key]
		entry.users--
		if entry.users <= 0 {
			delete(s.receiveIndex, key)
		} else {
			s.receiveIndex[key] = entry
		}
	}
	if record.EndedAt.IsZero() {
		s.activeRecords--
	} else {
		s.closedRecords--
	}
	s.payloadBytes -= record.payloadBytes
	if s.payloadBytes < 0 {
		s.payloadBytes = 0
	}
	status := "unavailable"
	if countDrop {
		status = "not_retained"
	}
	s.markDroppedSelectorLocked(observationSelector(record.Market, record.Code), status)
	if countDrop {
		s.droppedRecords++
	}
}

func (s *observationStore) markDroppedSelectorLocked(selector, status string) {
	// Only canonical market/symbol selectors are retained as loss markers. A
	// malformed giant Symbol must not bypass the payload cap via a tombstone.
	if len(selector) > 128 {
		return
	}
	if _, exists := s.droppedSelectors[selector]; exists {
		s.droppedSelectors[selector] = status
		return
	}
	if s.tombstoneLimit <= 0 {
		return
	}
	if len(s.droppedSelectorOrder) >= s.tombstoneLimit {
		oldest := s.droppedSelectorOrder[0]
		delete(s.droppedSelectors, oldest)
		copy(s.droppedSelectorOrder, s.droppedSelectorOrder[1:])
		s.droppedSelectorOrder = s.droppedSelectorOrder[:len(s.droppedSelectorOrder)-1]
	}
	s.droppedSelectors[selector] = status
	s.droppedSelectorOrder = append(s.droppedSelectorOrder, selector)
}

// Only first facts and lifecycle transitions serialize. The ordinary frame and
// already-recorded persistence paths do not serialize or write diagnostics.
func (s *observationStore) updateRecord(ref observationRef, allowEnded bool, mutate func(*observationRecord) bool) bool {
	if s == nil || !ref.single() || ref.bootID != s.bootID {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	record := s.records[ref.id]
	if record == nil || (!allowEnded && !record.EndedAt.IsZero()) {
		return false
	}
	wasActive := record.EndedAt.IsZero()
	if !mutate(record) {
		return false
	}
	if wasActive && !record.EndedAt.IsZero() {
		s.activeRecords--
		s.closedRecords++
	}
	return s.accountChangedRecordLocked(record)
}

func (s *observationStore) accountChangedRecordLocked(record *observationRecord) bool {
	newSize := observationRecordSize(record)
	delta := newSize - record.payloadBytes
	if delta > 0 {
		s.evictClosedExceptLocked(delta, record.ID)
	}
	if s.payloadBytes+delta > s.recordByteLimit {
		if record.EndedAt.IsZero() {
			s.unavailableSubscriptionLocked(record)
		} else {
			s.factsHistoryTruncated = true
		}
		s.dropRecordLocked(record, false)
		s.unavailableRecords++
		return false
	}
	record.payloadBytes = newSize
	s.payloadBytes += delta
	return true
}

func (s *observationStore) MarkWriteStarted(refs []observationRef) {
	if s == nil {
		return
	}
	at := s.now()
	for _, ref := range refs {
		s.updateRecord(ref, true, func(record *observationRecord) bool {
			if !record.WriteStartedAt.IsZero() {
				return false
			}
			record.WriteStartedAt = at
			return true
		})
	}
}

func (s *observationStore) MarkWriteCompleted(refs []observationRef) {
	if s == nil {
		return
	}
	at := s.now()
	for _, ref := range refs {
		if s.updateRecord(ref, true, func(record *observationRecord) bool {
			if !record.WriteCompletedAt.IsZero() {
				return false
			}
			record.WriteCompletedAt = at
			return true
		}) {
			s.logFact(ref, "registration_write_completed", at)
		}
	}
}

func (s *observationStore) MarkWriteError(refs []observationRef, kind string) {
	if s == nil {
		return
	}
	at := s.now()
	for _, ref := range refs {
		if s.updateRecord(ref, true, func(record *observationRecord) bool {
			if !record.WriteErrorAt.IsZero() {
				return false
			}
			record.WriteErrorAt = at
			record.WriteErrorKind = kind
			record.facts.ApplicationState = "failed"
			return true
		}) {
			s.logFact(ref, "registration_write_error:"+kind, at)
		}
	}
}

func (s *observationStore) MarkValidReceived(shardID int, generation uint64, market, code, tr, channel string, registrationKeys ...string) observationRef {
	if s == nil {
		return observationRef{state: observationOwnerUnknown}
	}
	key := observationReceiveKey(shardID, generation, market, strings.ToUpper(strings.TrimSpace(code)), strings.TrimSpace(tr), channel)
	s.mu.Lock()
	defer s.mu.Unlock()
	id := s.receiveIndex[key].id
	if id == 0 {
		s.passiveReceiveAuthorityUnavailable.Add(1)
		return observationRef{state: observationOwnerUnknown, bootID: s.bootID}
	}
	ref := observationRef{id: id, state: observationOwnerSingle, bootID: s.bootID}
	record := s.records[id]
	_, liveGeneration := s.generations[observationGenerationKey(shardID, generation)]
	if record == nil || !record.EndedAt.IsZero() || !liveGeneration {
		s.passiveReceiveAuthorityUnavailable.Add(1)
		return observationRef{state: observationOwnerUnknown, bootID: s.bootID}
	}
	if len(registrationKeys) > 0 && strings.TrimSpace(registrationKeys[0]) != record.RegistrationKey {
		s.passiveReceiveAuthorityUnavailable.Add(1)
		return observationRef{state: observationOwnerUnknown, bootID: s.bootID}
	}
	s.passiveReceiveAccepted.Add(1)
	if record.FirstValidReceivedAt.IsZero() {
		at := s.now()
		record.FirstValidReceivedAt = at
		if !s.accountChangedRecordLocked(record) {
			return observationRef{state: observationOwnerUnknown, bootID: s.bootID}
		}
		log.Printf("observation fact=first_valid_received process_boot_id=%s shard_id=%d socket_generation=%d registration_revision=%d market=%s code=%s tr=%s channel=%s at=%s evidence_grade=diagnostic_only",
			record.ProcessBootID, record.ShardID, record.SocketGeneration, record.RegistrationRevision,
			record.Market, record.Code, record.TR, record.Channel, at.UTC().Format(time.RFC3339Nano))
	}
	return ref
}

func (s *observationStore) MarkPersistAccepted(ref observationRef) {
	if s == nil {
		return
	}
	at := s.now()
	if s.updateRecord(ref, true, func(record *observationRecord) bool {
		if record.Channel != "trade" || record.FirstValidReceivedAt.IsZero() || !record.FirstPersistAcceptedAt.IsZero() {
			return false
		}
		record.FirstPersistAcceptedAt = at
		return true
	}) {
		s.logFact(ref, "first_candle_persist_accepted", at)
	}
}

func (s *observationStore) MarkPipeline(ok bool) {
	if s == nil {
		return
	}
	if ok {
		s.pipelineSuccesses.Add(1)
	} else {
		s.pipelineFailures.Add(1)
	}
}

func (s *observationStore) EndGeneration(shardID int, generation uint64, reason string) {
	if s != nil {
		s.EndGenerationAt(shardID, generation, reason, s.now())
	}
}
func (s *observationStore) EndGenerationAt(shardID int, generation uint64, reason string, at time.Time) {
	if s == nil || generation == 0 {
		return
	}
	s.mu.Lock()
	key := observationGenerationKey(shardID, generation)
	if _, exists := s.generations[key]; !exists {
		s.mu.Unlock()
		return
	}
	state := s.generations[key]
	if state.facts.UnavailableRecords > 0 {
		s.factsHistoryTruncated = true
	}
	state.facts.EndedAt = at
	state.facts.EndReason = reason
	s.endedFactGenerations[key] = state.facts
	delete(s.generations, key)
	s.pruneFactsGenerationsLocked()
	refs := make([]observationRef, 0)
	ids := make([]uint64, 0)
	// Close the generation and its records under one lock. No new frame can slip
	// between ending the connection and closing the individual registrations.
	for _, record := range s.records {
		if record.ShardID != shardID || record.SocketGeneration != generation || !record.EndedAt.IsZero() {
			continue
		}
		record.EndedAt, record.EndReason = at, reason
		if record.Status == "active" {
			record.Status = "closed"
		}
		s.activeRecords--
		s.closedRecords++
		ids = append(ids, record.ID)
	}
	// Close all records before enforcing retention so map iteration order cannot
	// evict a newer record while an older one from the same close is still active.
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		record := s.records[id]
		if record == nil {
			continue
		}
		if s.accountChangedRecordLocked(record) {
			refs = append(refs, observationRef{id: record.ID, state: observationOwnerSingle, bootID: s.bootID})
		}
	}
	s.mu.Unlock()
	for _, ref := range refs {
		s.logFact(ref, "generation_ended:"+reason, at)
	}
}

func (s *observationStore) logFact(ref observationRef, fact string, at time.Time) {
	s.mu.RLock()
	record := s.records[ref.id]
	if record != nil {
		log.Printf("observation fact=%s process_boot_id=%s shard_id=%d socket_generation=%d registration_revision=%d market=%s code=%s tr=%s channel=%s at=%s evidence_grade=diagnostic_only",
			fact, record.ProcessBootID, record.ShardID, record.SocketGeneration, record.RegistrationRevision,
			record.Market, record.Code, record.TR, record.Channel, at.UTC().Format(time.RFC3339Nano))
	}
	s.mu.RUnlock()
}

func wireTime(t time.Time) *string {
	if t.IsZero() {
		return nil
	}
	v := t.UTC().Format(time.RFC3339Nano)
	return &v
}

func wireString(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}

func observationRecordWire(record *observationRecord) observationWireRecord {
	return observationWireRecord{
		ProcessBootID: record.ProcessBootID, SocketGeneration: record.SocketGeneration,
		ShardID: record.ShardID, RegistrationRevision: record.RegistrationRevision,
		Market: record.Market, Code: record.Code, ListingExchange: record.ListingExchange,
		FeedAxis: record.FeedAxis, RegistrationKey: record.RegistrationKey, TR: record.TR,
		Channel: record.Channel, Status: record.Status, EvidenceGrade: "diagnostic_only",
		WriteStartedAt: wireTime(record.WriteStartedAt), WriteCompletedAt: wireTime(record.WriteCompletedAt),
		FirstValidReceivedAt:         wireTime(record.FirstValidReceivedAt),
		FirstCandlePersistAcceptedAt: wireTime(record.FirstPersistAcceptedAt),
		EndedAt:                      wireTime(record.EndedAt), EndReason: wireString(record.EndReason),
		WriteErrorAt: wireTime(record.WriteErrorAt), WriteErrorKind: wireString(record.WriteErrorKind),
	}
}

func observationRecordSize(record *observationRecord) int {
	payload, _ := json.Marshal(observationRecordWire(record))
	wire := subscriptionFactRecord(record)
	facts, _ := json.Marshal(wire)
	received, _ := json.Marshal(wire.LastFrameReceivedAt)
	// Charge the actual raw clock JSON. Only receive time has a fixed, exact
	// UTC RFC3339Nano maximum; raw clock growth is accounted when its size changes.
	return len(payload) + len(facts) - len(received) + subscriptionReceiveTimeReserve + 1
}

type observationQuery struct {
	detailed bool
	valid    bool
	market   string
	codes    []string
}

func parseObservationQuery(values url.Values) observationQuery {
	if !values.Has("observations") {
		return observationQuery{valid: true}
	}
	q := observationQuery{detailed: true}
	if values.Get("observations") != "1" || len(values["observations"]) != 1 || len(values["market"]) != 1 || len(values["codes"]) != 1 {
		return q
	}
	q.market = strings.ToLower(strings.TrimSpace(values.Get("market")))
	switch q.market {
	case "kospi", "kosdaq", "us-nasdaq", "us-nyse", "us-amex":
	default:
		return q
	}
	// Bound parsing allocations as well as the returned records. This is far
	// above twenty canonical symbols, including whitespace and duplicates.
	rawCodes := values.Get("codes")
	if len(rawCodes) > 4096 {
		return q
	}
	seen := make(map[string]bool)
	for _, raw := range strings.Split(rawCodes, ",") {
		code := strings.ToUpper(strings.TrimSpace(raw))
		if code == "" || seen[code] {
			continue
		}
		if len(code) > 64 || len(q.codes) == observationCodeLimit {
			return q
		}
		seen[code] = true
		q.codes = append(q.codes, code)
	}
	q.valid = len(q.codes) > 0
	return q
}

func observationRecordLess(a, b *observationRecord) bool {
	for _, pair := range [][2]string{{a.Market, b.Market}, {a.Code, b.Code}, {a.ListingExchange, b.ListingExchange}, {a.FeedAxis, b.FeedAxis}, {a.RegistrationKey, b.RegistrationKey}, {a.TR, b.TR}, {a.Channel, b.Channel}, {a.ProcessBootID, b.ProcessBootID}} {
		if pair[0] != pair[1] {
			return pair[0] < pair[1]
		}
	}
	if a.ShardID != b.ShardID {
		return a.ShardID < b.ShardID
	}
	if a.SocketGeneration != b.SocketGeneration {
		return a.SocketGeneration < b.SocketGeneration
	}
	if a.RegistrationRevision != b.RegistrationRevision {
		return a.RegistrationRevision < b.RegistrationRevision
	}
	return a.ID < b.ID
}

// DroppedRecords is the same count Health reports as dropped_records.
func (s *observationStore) DroppedRecords() uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.droppedRecords
}

func (s *observationStore) Health(values url.Values) map[string]any {
	q := parseObservationQuery(values)
	s.mu.RLock()
	defer s.mu.RUnlock()
	result := map[string]any{
		"observation_schema": observationSchema,
		"active_records":     s.activeRecords, "closed_records": s.closedRecords,
		"dropped_records": s.droppedRecords, "unavailable_records": s.unavailableRecords,
		"observation_record_payload_bytes": s.payloadBytes,
		"pipeline_successes":               s.pipelineSuccesses.Load(), "pipeline_failures": s.pipelineFailures.Load(),
		"passive_transport": map[string]any{
			"receive": map[string]uint64{"accepted": s.passiveReceiveAccepted.Load(), "authority_unavailable": s.passiveReceiveAuthorityUnavailable.Load()},
			"store":   map[string]uint64{"accepted": s.passiveStoreAccepted.Load(), "rejected_retired": s.passiveStoreRejectedRetired.Load(), "authority_unavailable": s.passiveStoreAuthorityUnavailable.Load(), "commit_unknown": s.passiveStoreCommitUnknown.Load()},
			"writer":  map[string]uint64{"terminal_errors": s.passiveWriterTerminalErrors.Load()},
		},
	}
	if !q.detailed {
		return result
	}
	result["observation_status"] = "invalid_query"
	result["observations"] = []json.RawMessage{}
	result["matched"], result["returned"], result["truncated"] = 0, 0, false
	// A fresh process cannot certify anything about a previous process. Missing
	// current-boot intent is not_observed; previous-boot history is not_retained.
	result["previous_process_records"] = "not_retained"
	if !q.valid {
		return result
	}
	result["observation_status"] = "ok"
	selected := make(map[string]bool, len(q.codes))
	for _, code := range q.codes {
		selected[code] = false
	}
	// Only pointers are collected before sorting: no unbounded health wire copy.
	records := make([]*observationRecord, 0)
	for _, record := range s.records {
		if _, ok := selected[record.Code]; ok && record.Market == q.market {
			records = append(records, record)
			selected[record.Code] = true
		}
	}
	for code, found := range selected {
		// Include a bounded loss marker even if a newer generation is retained.
		status, lost := s.droppedSelectors[observationSelector(q.market, code)]
		if found && !lost {
			continue
		}
		if !lost {
			status = "not_observed"
			// Tombstone history is bounded too; once lost, never claim absence.
			if s.droppedRecords > 0 || s.unavailableRecords > 0 {
				status = "not_retained"
			}
		}
		records = append(records, &observationRecord{Market: q.market, Code: code, Status: status})
	}
	sort.Slice(records, func(i, j int) bool { return observationRecordLess(records[i], records[j]) })
	result["matched"] = len(records)
	// Reserve the largest counter spelling before measuring the entire added
	// area, not just the array. Each selected record is serialized at most once.
	result["returned"], result["truncated"] = len(records), false
	metadata, _ := json.Marshal(result)
	used := len(metadata)
	returned := make([]json.RawMessage, 0)
	for _, record := range records {
		raw, _ := json.Marshal(observationRecordWire(record))
		comma := 0
		if len(returned) > 0 {
			comma = 1
		}
		if used+len(raw)+comma > s.healthByteLimit {
			break
		}
		returned = append(returned, raw)
		used += len(raw) + comma
	}
	result["observations"] = returned
	result["returned"] = len(returned)
	result["truncated"] = len(returned) < len(records)
	return result
}
