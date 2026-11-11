package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The public writer receipt is evidence about N17 decisions, not a second
// allocator. namespace/counter/token stay exclusively in authority-ledger.json.
const (
	writerPublicationStateName  = "publication-revision.json"
	writerReceiptBodyName       = "writer-receipt.body.json"
	writerReceiptEnvelopeName   = "writer-receipt.json"
	writerReceiptBodyLimit      = 4 << 20
	writerReceiptBacklogLimit   = 16 << 20
	writerReceiptBacklogEntries = 65_536
	writerReceiptOwnerRetention = 26 * time.Hour
	writerReceiptDebounce       = 250 * time.Millisecond
	writerReceiptHeartbeat      = 30 * time.Second
)

// Updated together with contracts/n17-writer-receipt-v1.schema.json. Keeping
// this value in the binary avoids depending on a source-tree file at runtime.
const n17WriterReceiptContractSHA256 = "0d9764263652fe07389ec520495172ea65637095b7231b7c4e1d80d2de83ffee"

type writerPublicationState struct {
	SchemaVersion       int    `json:"schema_version"`
	PublicationRevision uint64 `json:"publication_revision"`
}

func writerPublicationStatePath(dir string) string {
	return filepath.Join(dir, writerPublicationStateName)
}

func initializeWriterPublicationState(dir string) error {
	path := writerPublicationStatePath(dir)
	if _, err := os.Stat(path); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return persistWriterPublicationState(dir, 0)
}

func openWriterPublicationState(dir string) (uint64, error) {
	path := writerPublicationStatePath(dir)
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		// v1 ledgers did not have the adjacent durable revision. Creating it is
		// part of the v1 -> v2 migration and uses the same atomic durability.
		if err := persistWriterPublicationState(dir, 0); err != nil {
			return 0, fmt.Errorf("migrate writer publication revision: %w", err)
		}
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var state writerPublicationState
	if json.Unmarshal(raw, &state) != nil || state.SchemaVersion != 1 {
		return 0, errors.New("writer publication revision contract invalid")
	}
	return state.PublicationRevision, nil
}

func persistWriterPublicationState(dir string, revision uint64) error {
	raw, err := json.Marshal(writerPublicationState{SchemaVersion: 1, PublicationRevision: revision})
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	path := writerPublicationStatePath(dir)
	tmp, err := os.OpenFile(path+".tmp", os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		_ = tmp.Close()
		if !ok {
			_ = os.Remove(tmp.Name())
		}
	}()
	if _, err := tmp.Write(raw); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	dirFile, err := os.Open(dir)
	if err != nil {
		return err
	}
	syncErr := dirFile.Sync()
	closeErr := dirFile.Close()
	if syncErr != nil {
		return syncErr
	}
	if closeErr != nil {
		return closeErr
	}
	ok = true
	return nil
}

func (a *WriterAuthority) nextPublicationRevision() (uint64, error) {
	a.publicationMu.Lock()
	defer a.publicationMu.Unlock()
	next := a.publicationRevision + 1
	if err := a.persistPublicationRevision(next); err != nil {
		return 0, err
	}
	a.publicationRevision = next
	return next, nil
}

func (a *WriterAuthority) persistPublicationRevision(revision uint64) error {
	if a.publicationStateWriter != nil {
		return a.publicationStateWriter(a.cfg.Dir, revision)
	}
	return persistWriterPublicationState(a.cfg.Dir, revision)
}

type n17ReceiptOwner struct {
	OwnerID              string     `json:"owner_id"`
	AuthorityEpochID     string     `json:"authority_epoch_id"`
	Sink                 WriterSink `json:"sink"`
	Bound                bool       `json:"bound"`
	ProcessBootID        string     `json:"process_boot_id,omitempty"`
	ShardID              int        `json:"shard_id"`
	SocketGeneration     uint64     `json:"socket_generation,omitempty"`
	RegistrationRevision uint64     `json:"registration_revision,omitempty"`
	AllocatedAt          string     `json:"allocated_at"`
	ActivatedAt          string     `json:"activated_at,omitempty"`
	RetiredAt            string     `json:"retired_at,omitempty"`
}

type n17ReceiptChange struct {
	PublicationRevision uint64              `json:"publication_revision"`
	Kind                string              `json:"kind"`
	OwnerID             string              `json:"owner_id"`
	ActivationOutcome   WriterCommitOutcome `json:"activation_outcome"`
	At                  string              `json:"at"`
}

type n17ReceiptFlush struct {
	OwnerID             string              `json:"owner_id"`
	Sink                WriterSink          `json:"sink"`
	BucketTS            int64               `json:"bucket_ts"`
	Open                float64             `json:"o"`
	High                float64             `json:"h"`
	Low                 float64             `json:"l"`
	Close               float64             `json:"c"`
	Volume              float64             `json:"v"`
	Session             string              `json:"sess,omitempty"`
	Finality            string              `json:"finality,omitempty"`
	Origin              string              `json:"origin"`
	FlushSeq            uint64              `json:"flush_seq"`
	PublicationRevision uint64              `json:"publication_revision"`
	At                  string              `json:"at"`
	Outcome             WriterCommitOutcome `json:"outcome"`
}

type n17ReceiptFailure struct {
	OwnerID             string              `json:"owner_id"`
	Sink                WriterSink          `json:"sink"`
	Stage               string              `json:"stage"`
	BucketFrom          int64               `json:"bucket_from"`
	BucketTo            int64               `json:"bucket_to"`
	Outcome             WriterCommitOutcome `json:"outcome"`
	ObserveApplied      *bool               `json:"observe_applied,omitempty"`
	PublicationRevision uint64              `json:"publication_revision"`
	At                  string              `json:"at"`
}

type n17BootTransition struct {
	PreviousPublisherBootID string  `json:"previous_publisher_boot_id,omitempty"`
	LastPublishedRevision   *uint64 `json:"last_published_revision"`
	FirstRevisionOfThisBoot uint64  `json:"first_revision_of_this_boot"`
}

type n17RevisionRange struct {
	FromRevision   uint64 `json:"from_revision"`
	ToRevision     uint64 `json:"to_revision,omitempty"`
	EntriesDropped uint64 `json:"entries_dropped"`
}

type n17TruncatedRange struct {
	FromRevision uint64 `json:"from_revision"`
	ToRevision   uint64 `json:"to_revision"`
	Kind         string `json:"kind"`
	FirstAt      string `json:"first_at"`
	LastAt       string `json:"last_at"`
	// At is accepted only while restoring the short-lived v0.6 draft shape.
	// New snapshots never emit it.
	At string `json:"at,omitempty"`
}

type n17ReceiptBody struct {
	SchemaVersion        int                 `json:"schema_version"`
	ProducerRevision     string              `json:"producer_revision"`
	AuthorityEpochID     string              `json:"authority_epoch_id"`
	PreviousEpochID      *string             `json:"previous_epoch_id"`
	PublicationRevision  uint64              `json:"publication_revision"`
	RetainedFromRevision uint64              `json:"retained_from_revision"`
	PublishedAt          string              `json:"published_at"`
	BootTransition       *n17BootTransition  `json:"boot_transition,omitempty"`
	EpochHistory         []writerEpochRecord `json:"epoch_history"`
	Owners               []n17ReceiptOwner   `json:"owners"`
	Changes              []n17ReceiptChange  `json:"changes"`
	Flushes              []n17ReceiptFlush   `json:"flushes"`
	Failures             []n17ReceiptFailure `json:"failures"`
	TruncatedRanges      []n17TruncatedRange `json:"truncated_ranges"`
	// Legacy single markers remain readable during the v0.5 -> v0.6 rollout.
	LogTruncated     *n17RevisionRange `json:"log_truncated,omitempty"`
	BacklogTruncated *n17RevisionRange `json:"backlog_truncated,omitempty"`
	BacklogOverflow  *n17RevisionRange `json:"backlog_overflow,omitempty"`
}

type n17ReceiptIdentity struct {
	SchemaVersion    int    `json:"schema_version"`
	ProducerRevision string `json:"producer_revision"`
	SharedFileSHA256 string `json:"shared_file_sha256"`
	SourceKind       string `json:"source_kind"`
	StreamGeneration string `json:"stream_generation"`
	StoreRevision    uint64 `json:"store_revision"`
	WholeByteCount   uint64 `json:"whole_byte_count"`
}

type n17ReceiptEnvelope struct {
	Receipt          n17ReceiptIdentity `json:"receipt"`
	Outcome          string             `json:"outcome"`
	BodyFile         string             `json:"body_file"`
	ContractSHA256   string             `json:"contract_sha256"`
	AuthorityEpochID string             `json:"authority_epoch_id"`
	PublisherBootID  string             `json:"publisher_boot_id"`
	HeartbeatAt      string             `json:"heartbeat_at"`
}

type n17ReceiptLogEntry struct {
	Kind      string
	Revision  uint64
	At        time.Time
	Raw       json.RawMessage
	Published bool
	// Raw is the immutable append/restore snapshot and still accounts for the
	// backlog limit. Decode it once, then reuse the same values in later
	// publications and size-limit trials (all under publisher.mu).
	change     *n17ReceiptChange
	flush      *n17ReceiptFlush
	failure    *n17ReceiptFailure
	encodedLen int // canonical typed JSON length; Raw may use different escaping/number spelling.
}

type n17ReceiptPublisher struct {
	dir              string
	producerRevision string
	contractSHA256   string
	publisherBootID  string

	mu                   sync.Mutex
	authorityEpochID     string
	previousEpochID      *string
	epochHistory         []writerEpochRecord
	owners               map[string]n17ReceiptOwner
	publicationRevision  uint64
	bootTransition       *n17BootTransition
	events               []n17ReceiptLogEntry
	pendingBytes         int
	pendingEntries       int
	overflow             *n17RevisionRange
	retainedFromRevision uint64
	truncatedRanges      []n17TruncatedRange
	lastEnvelope         *n17ReceiptEnvelope
	lastBody             []byte
	stepHook             func(string) error
	now                  func() time.Time
	lastSizeWarning      time.Time

	wake      chan struct{}
	stop      chan struct{}
	done      chan struct{}
	startOnce sync.Once
	closeOnce sync.Once
	started   bool
}

func ownerFromLedgerRecord(record writerLedgerRecord) n17ReceiptOwner {
	return n17ReceiptOwner{
		OwnerID: record.OwnerID, AuthorityEpochID: record.AuthorityEpochID, Sink: record.Sink,
		Bound: record.Bound, ProcessBootID: record.ProcessBootID, ShardID: record.ShardID,
		SocketGeneration: record.SocketGeneration, RegistrationRevision: record.RegistrationRevision,
		AllocatedAt: record.AllocatedAt, ActivatedAt: record.ActivatedAt, RetiredAt: record.RetiredAt,
	}
}

func newN17ReceiptPublisher(dir, producerRevision, contractSHA256 string, ledger writerLedger, revision uint64) *n17ReceiptPublisher {
	return newN17ReceiptPublisherWithClock(dir, producerRevision, contractSHA256, ledger, revision, time.Now)
}

func newN17ReceiptPublisherWithClock(dir, producerRevision, contractSHA256 string, ledger writerLedger, revision uint64, now func() time.Time) *n17ReceiptPublisher {
	bootID, _ := newAuthorityUUID()
	p := &n17ReceiptPublisher{
		dir: dir, producerRevision: strings.TrimSpace(producerRevision), contractSHA256: contractSHA256,
		publisherBootID: bootID, authorityEpochID: ledger.AuthorityEpochID,
		previousEpochID: ledger.PreviousEpochID, epochHistory: append([]writerEpochRecord(nil), ledger.EpochHistory...),
		owners: make(map[string]n17ReceiptOwner), publicationRevision: revision,
		now: now, wake: make(chan struct{}, 1), stop: make(chan struct{}), done: make(chan struct{}),
	}
	p.restorePublishedSnapshot()
	for _, record := range ledger.Records {
		p.owners[record.OwnerID] = ownerFromLedgerRecord(record)
	}
	if p.lastEnvelope != nil {
		last := p.lastEnvelope.Receipt.StoreRevision
		p.bootTransition = &n17BootTransition{
			PreviousPublisherBootID: p.lastEnvelope.PublisherBootID, LastPublishedRevision: &last,
		}
	} else {
		p.bootTransition = &n17BootTransition{}
	}
	return p
}

func parseReceiptTime(value string) (time.Time, bool) {
	parsed, err := time.Parse(time.RFC3339Nano, value)
	return parsed, err == nil
}

func (p *n17ReceiptPublisher) restorePublishedSnapshot() {
	envelopeRaw, err := os.ReadFile(filepath.Join(p.dir, writerReceiptEnvelopeName))
	if err != nil {
		return
	}
	var envelope n17ReceiptEnvelope
	if json.Unmarshal(envelopeRaw, &envelope) != nil || envelope.BodyFile != writerReceiptBodyName {
		return
	}
	bodyRaw, err := os.ReadFile(filepath.Join(p.dir, writerReceiptBodyName))
	if err != nil {
		return
	}
	var body n17ReceiptBody
	if json.Unmarshal(bodyRaw, &body) != nil || body.SchemaVersion != 1 || body.ProducerRevision != envelope.Receipt.ProducerRevision ||
		body.PublicationRevision < envelope.Receipt.StoreRevision {
		return
	}
	digestMatches := uint64(len(bodyRaw)) == envelope.Receipt.WholeByteCount && receiptDigest(bodyRaw) == envelope.Receipt.SharedFileSHA256 &&
		body.PublicationRevision == envelope.Receipt.StoreRevision && body.AuthorityEpochID == envelope.AuthorityEpochID
	cutoff := p.now().UTC().Add(-writerReceiptOwnerRetention)
	named := map[string]bool{}
	for _, flush := range body.Flushes {
		named[flush.OwnerID] = true
	}
	for _, failure := range body.Failures {
		named[failure.OwnerID] = true
	}
	for _, owner := range body.Owners {
		if retired, ok := parseReceiptTime(owner.RetiredAt); ok && retired.Before(cutoff) {
			continue
		}
		// A never-activated owner that no restored flush or failure names can
		// never be looked up; restoring it only fills the 4 MiB body (F1 §3.8).
		if owner.ActivatedAt == "" && !named[owner.OwnerID] {
			continue
		}
		p.owners[owner.OwnerID] = owner
	}
	appendRestored := func(kind string, revision uint64, at string, value any) {
		eventAt, ok := parseReceiptTime(at)
		if !ok || eventAt.Before(cutoff) {
			return
		}
		raw, marshalErr := json.Marshal(value)
		if marshalErr == nil {
			p.events = append(p.events, n17ReceiptLogEntry{
				Kind: kind, Revision: revision, At: eventAt, Raw: raw,
				Published: digestMatches || revision <= envelope.Receipt.StoreRevision,
			})
		}
	}
	for _, change := range body.Changes {
		appendRestored("change", change.PublicationRevision, change.At, change)
	}
	for _, flush := range body.Flushes {
		appendRestored("flush", flush.PublicationRevision, flush.At, flush)
	}
	for _, failure := range body.Failures {
		appendRestored("failure", failure.PublicationRevision, failure.At, failure)
	}
	sort.SliceStable(p.events, func(i, j int) bool { return p.events[i].Revision < p.events[j].Revision })
	p.retainedFromRevision = body.RetainedFromRevision
	for _, marker := range body.TruncatedRanges {
		marker = normalizeTruncatedRange(marker)
		markerAt, ok := parseReceiptTime(marker.LastAt)
		if !ok || !markerAt.Before(cutoff) {
			p.truncatedRanges = append(p.truncatedRanges, marker)
		}
	}
	p.restoreLegacyRange(body.LogTruncated, "log_truncated", body.PublishedAt, cutoff)
	p.restoreLegacyRange(body.BacklogTruncated, "backlog_truncated", body.PublishedAt, cutoff)
	p.restoreLegacyRange(body.BacklogOverflow, "backlog_overflow", body.PublishedAt, cutoff)
	if body.PublicationRevision > p.publicationRevision {
		p.publicationRevision = body.PublicationRevision
	}
	p.lastEnvelope = &envelope
	if digestMatches {
		p.lastBody = append([]byte(nil), bodyRaw...)
	}
}

func (p *n17ReceiptPublisher) restoreLegacyRange(marker *n17RevisionRange, kind, at string, cutoff time.Time) {
	if marker == nil {
		return
	}
	markerAt, ok := parseReceiptTime(at)
	if !ok || markerAt.Before(cutoff) {
		return
	}
	p.truncatedRanges = addTruncatedRange(p.truncatedRanges, marker.FromRevision, marker.ToRevision, kind, markerAt)
}

func (p *n17ReceiptPublisher) Start() {
	p.startOnce.Do(func() {
		p.started = true
		go p.loop()
	})
}

func (p *n17ReceiptPublisher) BeginBoot(revision uint64) {
	p.mu.Lock()
	p.publicationRevision = revision
	p.bootTransition.FirstRevisionOfThisBoot = revision
	p.mu.Unlock()
}

func (p *n17ReceiptPublisher) trigger() {
	if p == nil {
		return
	}
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

func (p *n17ReceiptPublisher) loop() {
	defer close(p.done)
	heartbeat := time.NewTicker(writerReceiptHeartbeat)
	defer heartbeat.Stop()
	var timer *time.Timer
	var timerC <-chan time.Time
	for {
		select {
		case <-p.wake:
			if timer == nil {
				timer = time.NewTimer(writerReceiptDebounce)
				timerC = timer.C
			}
		case <-timerC:
			if err := p.PublishNow(); err != nil {
				log.Printf("writer receipt publication_lag: %v", err)
			}
			timer = nil
			timerC = nil
		case <-heartbeat.C:
			if err := p.publishHeartbeat(); err != nil {
				log.Printf("writer receipt heartbeat lag: %v", err)
			}
		case <-p.stop:
			if timer != nil {
				timer.Stop()
			}
			if err := p.PublishNow(); err != nil {
				log.Printf("writer receipt shutdown publication_lag: %v", err)
			}
			return
		}
	}
}

func (p *n17ReceiptPublisher) Close() {
	if p == nil {
		return
	}
	p.closeOnce.Do(func() {
		if !p.started {
			_ = p.PublishNow()
			return
		}
		close(p.stop)
		<-p.done
	})
}

func (p *n17ReceiptPublisher) syncLedger(ledger writerLedger) {
	p.mu.Lock()
	p.authorityEpochID = ledger.AuthorityEpochID
	p.previousEpochID = ledger.PreviousEpochID
	p.epochHistory = append([]writerEpochRecord(nil), ledger.EpochHistory...)
	for _, record := range ledger.Records {
		p.owners[record.OwnerID] = ownerFromLedgerRecord(record)
	}
	p.mu.Unlock()
	p.trigger()
}

func (p *n17ReceiptPublisher) appendEvent(kind string, revision uint64, value any) {
	raw, err := json.Marshal(value)
	if err != nil {
		return
	}
	p.mu.Lock()
	if revision > p.publicationRevision {
		p.publicationRevision = revision
	}
	if p.retainedFromRevision == 0 || revision < p.retainedFromRevision {
		p.retainedFromRevision = revision
	}
	entryBytes := len(raw) + 32
	if p.pendingEntries >= writerReceiptBacklogEntries || p.pendingBytes+entryBytes > writerReceiptBacklogLimit {
		if p.overflow == nil {
			p.overflow = &n17RevisionRange{FromRevision: revision, ToRevision: revision, EntriesDropped: 1}
		} else {
			p.overflow.ToRevision = revision
			p.overflow.EntriesDropped++
		}
		p.truncatedRanges = addTruncatedRange(p.truncatedRanges, revision, revision, "backlog_overflow", p.now().UTC())
		p.mu.Unlock()
		p.trigger()
		return
	}
	p.events = append(p.events, n17ReceiptLogEntry{Kind: kind, Revision: revision, At: p.now().UTC(), Raw: raw})
	p.pendingBytes += entryBytes
	p.pendingEntries++
	p.mu.Unlock()
	p.trigger()
}

func (a *WriterAuthority) recordWithRevision(record func(*n17ReceiptPublisher, uint64)) {
	if a == nil || strings.TrimSpace(a.cfg.Dir) == "" {
		return
	}
	// Issuance and append share this lock: a later shard cannot append revision
	// N+1 before revision N has reached the publisher queue.
	a.publicationMu.Lock()
	defer a.publicationMu.Unlock()
	revision := a.publicationRevision + 1
	err := a.persistPublicationRevision(revision)
	a.publicationRevision = revision
	if a.publisher != nil {
		record(a.publisher, revision)
	}
	if err != nil {
		// The event remains queued in memory and will be included in the next
		// successful snapshot. Existing bounded overflow/truncation markers
		// describe any later detail loss rather than silently dropping it here.
		log.Printf("writer receipt publication_lag revision=%d: %v", revision, err)
	}
}

func (a *WriterAuthority) recordOwnerAllocation(receipt WriterReceipt) {
	a.recordWithRevision(func(p *n17ReceiptPublisher, revision uint64) {
		p.syncLedger(a.ledger)
		p.appendEvent("change", revision, n17ReceiptChange{
			PublicationRevision: revision, Kind: "allocate", OwnerID: receipt.OwnerID,
			ActivationOutcome: WriterAccepted, At: p.now().UTC().Format(time.RFC3339Nano),
		})
	})
}

func (a *WriterAuthority) recordOwnerBinding(receipt WriterReceipt, _ writerOwnerBinding) {
	a.recordWithRevision(func(p *n17ReceiptPublisher, revision uint64) {
		p.syncLedger(a.ledger)
		p.appendEvent("change", revision, n17ReceiptChange{
			PublicationRevision: revision, Kind: "bind", OwnerID: receipt.OwnerID,
			ActivationOutcome: WriterAccepted, At: p.now().UTC().Format(time.RFC3339Nano),
		})
	})
}

func (a *WriterAuthority) recordActivation(receipt WriterReceipt, outcome WriterCommitOutcome) {
	a.recordWithRevision(func(p *n17ReceiptPublisher, revision uint64) {
		p.syncLedger(a.ledger)
		p.appendEvent("change", revision, n17ReceiptChange{
			PublicationRevision: revision, Kind: "activate", OwnerID: receipt.OwnerID,
			ActivationOutcome: outcome, At: p.now().UTC().Format(time.RFC3339Nano),
		})
		if outcome != WriterAccepted {
			p.appendEvent("failure", revision, n17ReceiptFailure{
				OwnerID: receipt.OwnerID, Sink: receipt.Sink, Stage: "activation", Outcome: outcome,
				PublicationRevision: revision, At: p.now().UTC().Format(time.RFC3339Nano),
			})
		}
	})
}

func (a *WriterAuthority) recordRetirement(receipt WriterReceipt, outcome WriterCommitOutcome) {
	a.recordWithRevision(func(p *n17ReceiptPublisher, revision uint64) {
		p.syncLedger(a.ledger)
		p.appendEvent("change", revision, n17ReceiptChange{
			PublicationRevision: revision, Kind: "retire", OwnerID: receipt.OwnerID,
			ActivationOutcome: outcome, At: p.now().UTC().Format(time.RFC3339Nano),
		})
	})
}

// dropPublishedOwner removes a never-activated owner from the receipt owner
// snapshot; syncLedger only adds owners, so a dropped ledger record would
// otherwise stay published for the full retention.
func (a *WriterAuthority) dropPublishedOwner(ownerID string) {
	if a.publisher == nil {
		return
	}
	a.publisher.mu.Lock()
	delete(a.publisher.owners, ownerID)
	a.publisher.mu.Unlock()
	a.publisher.trigger()
}

func (a *WriterAuthority) recordInvalidation(receipt WriterReceipt) {
	a.recordWithRevision(func(p *n17ReceiptPublisher, revision uint64) {
		p.syncLedger(a.ledger)
		p.appendEvent("change", revision, n17ReceiptChange{
			PublicationRevision: revision, Kind: "invalidate", OwnerID: receipt.OwnerID,
			ActivationOutcome: WriterAccepted, At: p.now().UTC().Format(time.RFC3339Nano),
		})
	})
}

func (a *WriterAuthority) RecordTickFailure(receipt WriterReceipt, bucket int64, outcome WriterCommitOutcome) {
	if outcome == WriterAccepted {
		return
	}
	a.recordWithRevision(func(p *n17ReceiptPublisher, revision uint64) {
		applied := false
		p.appendEvent("failure", revision, n17ReceiptFailure{
			OwnerID: receipt.OwnerID, Sink: receipt.Sink, Stage: "tick_commit", BucketFrom: bucket,
			BucketTo: bucket, Outcome: outcome, ObserveApplied: &applied,
			PublicationRevision: revision, At: p.now().UTC().Format(time.RFC3339Nano),
		})
	})
}

func (a *WriterAuthority) RecordFlush(receipt WriterReceipt, bar minuteBar, outcome WriterCommitOutcome) {
	a.recordWithRevision(func(p *n17ReceiptPublisher, revision uint64) {
		p.appendEvent("flush", revision, n17ReceiptFlush{
			OwnerID: receipt.OwnerID, Sink: receipt.Sink, BucketTS: bar.Ts,
			Open: bar.Open, High: bar.High, Low: bar.Low, Close: bar.Cls, Volume: bar.Vol,
			Session: bar.Sess, Finality: bar.Finality, Origin: bar.Origin, FlushSeq: bar.FlushSeq,
			PublicationRevision: revision, At: p.now().UTC().Format(time.RFC3339Nano), Outcome: outcome,
		})
		if outcome != WriterAccepted {
			p.appendEvent("failure", revision, n17ReceiptFailure{
				OwnerID: receipt.OwnerID, Sink: receipt.Sink, Stage: "flush", BucketFrom: bar.Ts,
				BucketTo: bar.Ts, Outcome: outcome, PublicationRevision: revision,
				At: p.now().UTC().Format(time.RFC3339Nano),
			})
		}
	})
}

func (a *WriterAuthority) openReceiptPublisher() error {
	producerRevision := strings.TrimSpace(a.cfg.ProducerRevision)
	if producerRevision == "" || producerRevision == "unversioned" {
		log.Printf("writer receipt disabled: producer_revision=%q", producerRevision)
		return nil
	}
	contractSHA := strings.TrimSpace(a.cfg.ContractSHA256)
	if contractSHA == "" {
		contractSHA = n17WriterReceiptContractSHA256
	}
	p := newN17ReceiptPublisher(a.cfg.ReceiptDir, producerRevision, contractSHA, a.ledger, a.publicationRevision)
	a.publisher = p
	if p.publicationRevision > a.publicationRevision {
		a.publicationRevision = p.publicationRevision
	}
	revision, err := a.nextPublicationRevision()
	if err != nil {
		a.publisher = nil
		return err
	}
	p.BeginBoot(revision)
	if err := p.PublishNow(); err != nil {
		log.Printf("writer receipt initial publication_lag: %v", err)
	}
	p.Start()
	return nil
}

func addTruncatedRange(ranges []n17TruncatedRange, from, to uint64, kind string, at time.Time) []n17TruncatedRange {
	if to == 0 {
		to = from
	}
	at = at.UTC()
	if count := len(ranges); count > 0 {
		last := &ranges[count-1]
		if last.Kind == kind && from <= last.ToRevision+1 {
			*last = normalizeTruncatedRange(*last)
			if from < last.FromRevision {
				last.FromRevision = from
			}
			if to > last.ToRevision {
				last.ToRevision = to
			}
			if firstAt, ok := parseReceiptTime(last.FirstAt); !ok || at.Before(firstAt) {
				last.FirstAt = at.Format(time.RFC3339Nano)
			}
			if lastAt, ok := parseReceiptTime(last.LastAt); !ok || at.After(lastAt) {
				last.LastAt = at.Format(time.RFC3339Nano)
			}
			return ranges
		}
	}
	formattedAt := at.Format(time.RFC3339Nano)
	return append(ranges, n17TruncatedRange{
		FromRevision: from, ToRevision: to, Kind: kind, FirstAt: formattedAt, LastAt: formattedAt,
	})
}

func normalizeTruncatedRange(marker n17TruncatedRange) n17TruncatedRange {
	if marker.FirstAt == "" {
		marker.FirstAt = marker.At
	}
	if marker.LastAt == "" {
		marker.LastAt = marker.At
	}
	marker.At = ""
	return marker
}

func retainedFromRevision(events []n17ReceiptLogEntry, ranges []n17TruncatedRange, fallback uint64) uint64 {
	retained := uint64(0)
	for _, event := range events {
		if retained == 0 || event.Revision < retained {
			retained = event.Revision
		}
	}
	for _, marker := range ranges {
		if retained == 0 || marker.FromRevision < retained {
			retained = marker.FromRevision
		}
	}
	if retained == 0 {
		return fallback
	}
	return retained
}

func (p *n17ReceiptPublisher) pruneRetentionLocked(now time.Time) {
	cutoff := now.Add(-writerReceiptOwnerRetention)
	keptEvents := p.events[:0]
	for _, event := range p.events {
		if !event.Published || !event.At.Before(cutoff) {
			keptEvents = append(keptEvents, event)
		}
	}
	p.events = keptEvents
	keptRanges := p.truncatedRanges[:0]
	for _, marker := range p.truncatedRanges {
		marker = normalizeTruncatedRange(marker)
		markerAt, ok := parseReceiptTime(marker.LastAt)
		if !ok || !markerAt.Before(cutoff) {
			keptRanges = append(keptRanges, marker)
		}
	}
	p.truncatedRanges = keptRanges
}

// baseSize is a metadata-only body with retained_from_revision=0 and empty
// event/marker arrays. This computes the exact standard-JSON length, including
// the newline, without serializing the full event arrays for size trials.
func n17ReceiptBodySize(baseSize, eventBytes int, counts [3]int, retained uint64, ranges []n17TruncatedRange) (int, error) {
	markers, err := json.Marshal(append([]n17TruncatedRange{}, ranges...))
	if err != nil {
		return 0, err
	}
	commas := 0
	for _, count := range counts {
		if count > 0 {
			commas += count - 1
		}
	}
	return baseSize + eventBytes + commas + len(strconv.FormatUint(retained, 10)) - 1 + len(markers) - 2 + 1, nil
}

func (p *n17ReceiptPublisher) bodyLocked(now time.Time) ([]byte, []n17ReceiptLogEntry, []n17TruncatedRange, error) {
	p.pruneRetentionLocked(now)
	owners := make([]n17ReceiptOwner, 0, len(p.owners))
	for id, owner := range p.owners {
		if owner.RetiredAt != "" {
			retired, err := time.Parse(time.RFC3339Nano, owner.RetiredAt)
			if err == nil && now.Sub(retired) > writerReceiptOwnerRetention {
				delete(p.owners, id)
				continue
			}
		}
		owners = append(owners, owner)
	}
	sort.Slice(owners, func(i, j int) bool { return owners[i].OwnerID < owners[j].OwnerID })
	events := append([]n17ReceiptLogEntry(nil), p.events...)
	baseRanges := append([]n17TruncatedRange(nil), p.truncatedRanges...)
	body := n17ReceiptBody{
		SchemaVersion: 1, ProducerRevision: p.producerRevision, AuthorityEpochID: p.authorityEpochID, PreviousEpochID: p.previousEpochID,
		PublicationRevision: p.publicationRevision, PublishedAt: now.Format(time.RFC3339Nano), BootTransition: p.bootTransition,
		EpochHistory: append([]writerEpochRecord(nil), p.epochHistory...), Owners: owners,
		Changes: []n17ReceiptChange{}, Flushes: []n17ReceiptFlush{}, Failures: []n17ReceiptFailure{}, TruncatedRanges: []n17TruncatedRange{},
	}
	baseRaw, err := json.Marshal(body) // metadata/owners only; never a trial event body.
	if err != nil {
		return nil, nil, nil, err
	}
	baseSize := len(baseRaw)
	type eventSize struct {
		bytes  int
		counts [3]int
	}
	prefix := make([]eventSize, len(events)+1)
	for index := range events {
		entry := &events[index]
		prefix[index+1] = prefix[index]
		kind := -1
		var value any
		switch entry.Kind {
		case "change":
			if entry.change == nil {
				var decoded n17ReceiptChange
				if err := json.Unmarshal(entry.Raw, &decoded); err != nil {
					return nil, nil, nil, err
				}
				entry.change = &decoded
			}
			body.Changes = append(body.Changes, *entry.change)
			kind = 0
			value = entry.change
		case "flush":
			if entry.flush == nil {
				var decoded n17ReceiptFlush
				if err := json.Unmarshal(entry.Raw, &decoded); err != nil {
					return nil, nil, nil, err
				}
				entry.flush = &decoded
			}
			body.Flushes = append(body.Flushes, *entry.flush)
			kind = 1
			value = entry.flush
		case "failure":
			if entry.failure == nil {
				var decoded n17ReceiptFailure
				if err := json.Unmarshal(entry.Raw, &decoded); err != nil {
					return nil, nil, nil, err
				}
				entry.failure = &decoded
			}
			body.Failures = append(body.Failures, *entry.failure)
			kind = 2
			value = entry.failure
		}
		if kind < 0 {
			continue
		}
		if entry.encodedLen == 0 {
			encoded, err := json.Marshal(value)
			if err != nil {
				return nil, nil, nil, err
			}
			entry.encodedLen = len(encoded)
		}
		prefix[index+1].bytes += entry.encodedLen
		prefix[index+1].counts[kind]++
	}
	sizeForDrop := func(drop int, ranges []n17TruncatedRange) (int, error) {
		total, removed := prefix[len(events)], prefix[drop]
		counts := [3]int{}
		for kind := range counts {
			counts[kind] = total.counts[kind] - removed.counts[kind]
		}
		retained := retainedFromRevision(events[drop:], ranges, p.publicationRevision)
		return n17ReceiptBodySize(baseSize, total.bytes-removed.bytes, counts, retained, ranges)
	}
	size, err := sizeForDrop(0, baseRanges)
	if err != nil {
		return nil, nil, nil, err
	}
	drop := 0
	if size > writerReceiptBodyLimit && len(events) > 0 {
		rangesForDrop := func(count int) []n17TruncatedRange {
			ranges := append([]n17TruncatedRange(nil), baseRanges...)
			for _, dropped := range events[:count] {
				kind := "backlog_truncated"
				if dropped.Published {
					kind = "log_truncated"
				}
				ranges = addTruncatedRange(ranges, dropped.Revision, dropped.Revision, kind, now)
			}
			return ranges
		}
		low, high := 1, len(events)
		for low < high {
			mid := low + (high-low)/2
			trialSize, sizeErr := sizeForDrop(mid, rangesForDrop(mid))
			if sizeErr != nil {
				return nil, nil, nil, sizeErr
			}
			if trialSize <= writerReceiptBodyLimit {
				high = mid
			} else {
				low = mid + 1
			}
		}
		drop = low
		baseRanges = rangesForDrop(drop)
		size, err = sizeForDrop(drop, baseRanges)
		if err != nil {
			return nil, nil, nil, err
		}
	}
	if size > writerReceiptBodyLimit {
		return nil, nil, nil, errors.New("writer receipt owner snapshot exceeds 4 MiB")
	}
	removed := prefix[drop]
	body.Changes = body.Changes[removed.counts[0]:]
	body.Flushes = body.Flushes[removed.counts[1]:]
	body.Failures = body.Failures[removed.counts[2]:]
	body.TruncatedRanges = append([]n17TruncatedRange{}, baseRanges...)
	body.RetainedFromRevision = retainedFromRevision(events[drop:], baseRanges, p.publicationRevision)
	raw, err := json.Marshal(body) // exactly one full, final body; same encoder and field order.
	if err != nil {
		return nil, nil, nil, err
	}
	raw = append(raw, '\n')
	if len(raw) != size {
		return nil, nil, nil, errors.New("writer receipt serialized length mismatch")
	}
	if len(raw) > writerReceiptBodyLimit*3/4 && now.Sub(p.lastSizeWarning) >= time.Hour {
		fixedSize, fixedErr := sizeForDrop(len(events), baseRanges)
		if fixedErr == nil && fixedSize > writerReceiptBodyLimit*3/4 {
			p.lastSizeWarning = now
			log.Printf("TERMINAL WARNING: writer receipt owners take %d bytes (%d owners), over 75%% of the 4 MiB limit; frequent reconnects keep activated owners for 26h", fixedSize, len(owners))
		}
	}
	return raw, events[drop:], baseRanges, nil
}

func (p *n17ReceiptPublisher) step(name string) error {
	if p.stepHook != nil {
		return p.stepHook(name)
	}
	return nil
}

func (p *n17ReceiptPublisher) atomicReplace(name string, raw []byte, prefix string) error {
	if err := p.step(prefix + "_temp"); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(p.dir, "."+name+".*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	ok := false
	defer func() {
		_ = tmp.Close()
		if !ok {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o644); err != nil {
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		return err
	}
	if err := p.step(prefix + "_fsync"); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := p.step(prefix + "_rename"); err != nil {
		return err
	}
	if err := os.Rename(tmpName, filepath.Join(p.dir, name)); err != nil {
		return err
	}
	if err := p.step(prefix + "_dir_fsync"); err != nil {
		return err
	}
	dir, err := os.Open(p.dir)
	if err != nil {
		return err
	}
	syncErr := dir.Sync()
	closeErr := dir.Close()
	if syncErr != nil {
		return syncErr
	}
	if closeErr != nil {
		return closeErr
	}
	ok = true
	return nil
}

func receiptDigest(raw []byte) string {
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:])
}

func (p *n17ReceiptPublisher) envelopeFor(body []byte, now time.Time) n17ReceiptEnvelope {
	return n17ReceiptEnvelope{
		Receipt: n17ReceiptIdentity{
			SchemaVersion: 1, ProducerRevision: p.producerRevision, SharedFileSHA256: receiptDigest(body),
			SourceKind: "equity", StreamGeneration: p.publisherBootID + "/0",
			StoreRevision: p.publicationRevision, WholeByteCount: uint64(len(body)),
		},
		Outcome: "accepted", BodyFile: writerReceiptBodyName, ContractSHA256: p.contractSHA256,
		AuthorityEpochID: p.authorityEpochID, PublisherBootID: p.publisherBootID,
		HeartbeatAt: now.Format(time.RFC3339Nano),
	}
}

func (p *n17ReceiptPublisher) PublishNow() error {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now().UTC()
	body, kept, keptRanges, err := p.bodyLocked(now)
	if err != nil {
		return err
	}
	envelope := p.envelopeFor(body, now)
	envelopeRaw, err := json.Marshal(envelope)
	if err != nil {
		return err
	}
	envelopeRaw = append(envelopeRaw, '\n')
	if err := p.atomicReplace(writerReceiptBodyName, body, "body"); err != nil {
		return err
	}
	if err := p.atomicReplace(writerReceiptEnvelopeName, envelopeRaw, "envelope"); err != nil {
		return err
	}
	for index := range kept {
		kept[index].Published = true
	}
	p.events = kept
	p.truncatedRanges = keptRanges
	p.pendingBytes = 0
	p.pendingEntries = 0
	p.overflow = nil
	p.bootTransition = nil
	p.lastBody = append(p.lastBody[:0], body...)
	p.lastEnvelope = &envelope
	p.pruneRetentionLocked(now)
	p.retainedFromRevision = retainedFromRevision(p.events, p.truncatedRanges, p.publicationRevision)
	return nil
}

func (p *n17ReceiptPublisher) publishHeartbeat() error {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.lastEnvelope == nil || len(p.lastBody) == 0 {
		return errors.New("writer receipt has no published body for heartbeat")
	}
	envelope := *p.lastEnvelope
	envelope.HeartbeatAt = p.now().UTC().Format(time.RFC3339Nano)
	raw, err := json.Marshal(envelope)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	if err := p.atomicReplace(writerReceiptEnvelopeName, raw, "envelope"); err != nil {
		return err
	}
	p.lastEnvelope = &envelope
	return nil
}
