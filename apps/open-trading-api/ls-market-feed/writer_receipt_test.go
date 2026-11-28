package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	fixtureEpochOld  = "11111111-1111-4111-8111-111111111111"
	fixtureEpoch     = "22222222-2222-4222-8222-222222222222"
	fixtureOwner     = "33333333-3333-4333-8333-333333333333"
	fixtureOwnerNext = "44444444-4444-4444-8444-444444444444"
	fixtureBoot      = "55555555-5555-4555-8555-555555555555"
)

func n17TestLedger(bound bool) writerLedger {
	return writerLedger{
		SchemaVersion: writerAuthoritySchema, Namespace: "private-namespace", Counter: 1, RedisSeen: true,
		AuthorityEpochID: fixtureEpoch,
		EpochHistory:     []writerEpochRecord{{EpochID: fixtureEpoch, StartedAt: "2026-09-20T00:00:00Z"}},
		Records: []writerLedgerRecord{{
			Counter: 1, Token: "private-namespace:1", Sink: authorityTestSink("005930"),
			OwnerID: fixtureOwner, AuthorityEpochID: fixtureEpoch, AllocatedAt: "2026-09-20T00:00:00Z",
			Bound: bound, ProcessBootID: fixtureBoot, ShardID: 1, SocketGeneration: 2, RegistrationRevision: 3,
		}},
	}
}

func newN17TestPublisher(t *testing.T, bound bool) *n17ReceiptPublisher {
	t.Helper()
	p := newN17ReceiptPublisher(t.TempDir(), "0123456789abcdef", n17WriterReceiptContractSHA256, n17TestLedger(bound), 10)
	p.publisherBootID = fixtureBoot
	p.bootTransition = nil
	return p
}

func readN17Body(t *testing.T, dir string) n17ReceiptBody {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, writerReceiptBodyName))
	if err != nil {
		t.Fatal(err)
	}
	var body n17ReceiptBody
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	return body
}

func hasN17TruncatedRange(body n17ReceiptBody, kind string, revision uint64) bool {
	for _, marker := range body.TruncatedRanges {
		if marker.Kind == kind && revision >= marker.FromRevision && revision <= marker.ToRevision {
			return true
		}
	}
	return false
}

func TestN17WriterReceiptRevisionIssueAndAppendAreOrdered(t *testing.T) {
	dir := t.TempDir()
	if err := initializeWriterPublicationState(dir); err != nil {
		t.Fatal(err)
	}
	p := newN17ReceiptPublisher(t.TempDir(), "0123456789abcdef", n17WriterReceiptContractSHA256, n17TestLedger(true), 10)
	p.bootTransition = nil
	a := &WriterAuthority{cfg: WriterAuthorityConfig{Dir: dir}, ledger: n17TestLedger(true), publicationRevision: 10, publisher: p}
	firstEntered := make(chan struct{})
	releaseFirst := make(chan struct{})
	secondEntered := make(chan struct{})
	done := make(chan struct{}, 2)
	go func() {
		a.recordWithRevision(func(p *n17ReceiptPublisher, revision uint64) {
			close(firstEntered)
			<-releaseFirst
			p.appendEvent("change", revision, n17ReceiptChange{PublicationRevision: revision, Kind: "activate", OwnerID: fixtureOwner, ActivationOutcome: WriterAccepted, At: "2026-09-20T00:00:01Z"})
		})
		done <- struct{}{}
	}()
	<-firstEntered
	go func() {
		a.recordWithRevision(func(p *n17ReceiptPublisher, revision uint64) {
			close(secondEntered)
			p.appendEvent("change", revision, n17ReceiptChange{PublicationRevision: revision, Kind: "retire", OwnerID: fixtureOwner, ActivationOutcome: WriterAccepted, At: "2026-09-20T00:00:02Z"})
		})
		done <- struct{}{}
	}()
	select {
	case <-secondEntered:
		t.Fatal("revision 12 appended before revision 11 barrier released")
	case <-time.After(30 * time.Millisecond):
	}
	close(releaseFirst)
	<-done
	<-done
	if len(p.events) != 2 || p.events[0].Revision != 11 || p.events[1].Revision != 12 || p.publicationRevision != 12 {
		t.Fatalf("publication order regressed: events=%+v revision=%d", p.events, p.publicationRevision)
	}
}

func TestN17WriterReceiptRevisionPersistenceFailurePreservesEvent(t *testing.T) {
	dir := t.TempDir()
	p := newN17ReceiptPublisher(t.TempDir(), "0123456789abcdef", n17WriterReceiptContractSHA256, n17TestLedger(true), 10)
	p.bootTransition = nil
	a := &WriterAuthority{cfg: WriterAuthorityConfig{Dir: dir}, ledger: n17TestLedger(true), publicationRevision: 10, publisher: p}
	fail := true
	a.publicationStateWriter = func(dir string, revision uint64) error {
		if fail {
			fail = false
			return errors.New("injected publication state failure")
		}
		return persistWriterPublicationState(dir, revision)
	}
	a.recordActivation(WriterReceipt{Namespace: "private-namespace", Counter: 1, Token: "private-namespace:1", Sink: authorityTestSink("005930"), OwnerID: fixtureOwner}, WriterCommitUnknown)
	a.recordInvalidation(WriterReceipt{Namespace: "private-namespace", Counter: 1, Token: "private-namespace:1", Sink: authorityTestSink("005930"), OwnerID: fixtureOwner})
	if err := p.PublishNow(); err != nil {
		t.Fatal(err)
	}
	body := readN17Body(t, p.dir)
	if len(body.Changes) != 2 || body.Changes[0].PublicationRevision != 11 || body.Changes[1].PublicationRevision != 12 {
		t.Fatalf("persistence failure dropped or reordered events: %+v", body.Changes)
	}
}

func TestN17WriterReceiptRestartRestoresPublishedHistoryAndOwners(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 9, 20, 1, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	first := newN17ReceiptPublisherWithClock(dir, "0123456789abcdef", n17WriterReceiptContractSHA256, n17TestLedger(true), 10, clock)
	first.publisherBootID = fixtureBoot
	first.bootTransition = nil
	first.appendEvent("change", 11, n17ReceiptChange{PublicationRevision: 11, Kind: "activate", OwnerID: fixtureOwner, ActivationOutcome: WriterAccepted, At: now.Format(time.RFC3339Nano)})
	first.appendEvent("failure", 12, n17ReceiptFailure{OwnerID: fixtureOwner, Sink: authorityTestSink("005930"), Stage: "flush", BucketFrom: 1, BucketTo: 1, Outcome: WriterCommitUnknown, PublicationRevision: 12, At: now.Format(time.RFC3339Nano)})
	if err := first.PublishNow(); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	rotated := n17TestLedger(true)
	rotated.Records = nil
	rotated.PreviousEpochID = &rotated.AuthorityEpochID
	rotated.AuthorityEpochID = "77777777-7777-4777-8777-777777777777"
	second := newN17ReceiptPublisherWithClock(dir, "0123456789abcdef", n17WriterReceiptContractSHA256, rotated, 12, clock)
	second.BeginBoot(13)
	if err := second.PublishNow(); err != nil {
		t.Fatal(err)
	}
	body := readN17Body(t, dir)
	if len(body.Changes) != 1 || len(body.Failures) != 1 || len(body.Owners) != 1 || body.Owners[0].OwnerID != fixtureOwner {
		t.Fatalf("restart did not restore published history: owners=%+v changes=%+v failures=%+v", body.Owners, body.Changes, body.Failures)
	}
	if body.BootTransition == nil || body.BootTransition.LastPublishedRevision == nil || *body.BootTransition.LastPublishedRevision != 12 {
		t.Fatalf("restart transition missing after restore: %+v", body.BootTransition)
	}
}

func TestN17WriterReceiptRestartRecoversTornBodyForRepublish(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 9, 20, 1, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	first := newN17ReceiptPublisherWithClock(dir, "0123456789abcdef", n17WriterReceiptContractSHA256, n17TestLedger(true), 10, clock)
	first.publisherBootID = fixtureBoot
	first.bootTransition = nil
	first.appendEvent("flush", 11, n17ReceiptFlush{OwnerID: fixtureOwner, Sink: authorityTestSink("005930"), BucketTS: 1, Open: 1, High: 1, Low: 1, Close: 1, Volume: 1, Origin: "observed", FlushSeq: 1, PublicationRevision: 11, At: now.Format(time.RFC3339Nano), Outcome: WriterAccepted})
	if err := first.PublishNow(); err != nil {
		t.Fatal(err)
	}
	first.appendEvent("failure", 12, n17ReceiptFailure{OwnerID: fixtureOwner, Sink: authorityTestSink("005930"), Stage: "flush", BucketFrom: 1, BucketTo: 1, Outcome: WriterCommitUnknown, PublicationRevision: 12, At: now.Format(time.RFC3339Nano)})
	first.stepHook = func(step string) error {
		if step == "envelope_rename" {
			return errors.New("injected torn publication")
		}
		return nil
	}
	if err := first.PublishNow(); err == nil {
		t.Fatal("torn publication injection passed")
	}
	now = now.Add(time.Minute)
	second := newN17ReceiptPublisherWithClock(dir, "0123456789abcdef", n17WriterReceiptContractSHA256, n17TestLedger(true), 12, clock)
	second.BeginBoot(13)
	if err := second.PublishNow(); err != nil {
		t.Fatal(err)
	}
	body := readN17Body(t, dir)
	if len(body.Flushes) != 1 || len(body.Failures) != 1 || body.Failures[0].PublicationRevision != 12 {
		t.Fatalf("torn body history was not republished: flushes=%+v failures=%+v", body.Flushes, body.Failures)
	}
}

func TestN17WriterReceiptLedgerMigrationAndTokenPrivacy(t *testing.T) {
	rdb := testRedis(t)
	cleanupAuthorityRedis(t, rdb)
	cfg := authorityTestConfig(t)
	if err := os.WriteFile(filepath.Join(cfg.Dir, writerAuthorityLockName), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	v1 := map[string]any{
		"schema_version": 1, "namespace": "legacy-private", "counter": 1, "redis_seen": false,
		"records": []any{map[string]any{
			"counter": 1, "token": "legacy-private:1", "sink": authorityTestSink("005930"),
			// Activated, so the open-time sweep of earlier processes keeps it (retired).
			"allocated_at": "2026-09-20T00:00:00Z", "activated_at": "2026-09-20T00:00:01Z",
		}},
	}
	raw, _ := json.Marshal(v1)
	if err := os.WriteFile(filepath.Join(cfg.Dir, writerAuthorityLedgerName), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	authority, err := OpenWriterAuthority(context.Background(), cfg, rdb)
	if err != nil {
		t.Fatal(err)
	}
	authority.Close()
	ledger, err := readWriterLedger(filepath.Join(cfg.Dir, writerAuthorityLedgerName))
	if err != nil {
		t.Fatal(err)
	}
	if ledger.SchemaVersion != 2 || ledger.AuthorityEpochID == "" || ledger.Records[0].OwnerID == "" || ledger.Records[0].AuthorityEpochID != ledger.AuthorityEpochID {
		t.Fatalf("legacy ledger was not fully migrated: %+v", ledger)
	}
	if _, err := os.Stat(writerPublicationStatePath(cfg.Dir)); err != nil {
		t.Fatalf("publication revision state was not migrated: %v", err)
	}

	p := newN17TestPublisher(t, true)
	p.appendEvent("change", 11, n17ReceiptChange{PublicationRevision: 11, Kind: "activate", OwnerID: fixtureOwner, ActivationOutcome: WriterAccepted, At: "2026-09-20T00:00:01Z"})
	if err := p.PublishNow(); err != nil {
		t.Fatal(err)
	}
	shared, err := os.ReadFile(filepath.Join(p.dir, writerReceiptBodyName))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"private-namespace", "private-namespace:1", `"counter"`, `"namespace"`, `"token"`} {
		if strings.Contains(string(shared), secret) {
			t.Fatalf("shared receipt exposed private allocator material %q", secret)
		}
	}
}

func TestN17WriterReceiptSameNamespaceRestartBootTransition(t *testing.T) {
	rdb := testRedis(t)
	cleanupAuthorityRedis(t, rdb)
	cfg := authorityTestConfig(t)
	cfg.ReceiptDir = t.TempDir()
	cfg.ProducerRevision = "0123456789abcdef"
	cfg.ContractSHA256 = n17WriterReceiptContractSHA256
	if err := InitializeWriterAuthority(cfg); err != nil {
		t.Fatal(err)
	}
	first, err := OpenWriterAuthority(context.Background(), cfg, rdb)
	if err != nil {
		t.Fatal(err)
	}
	namespace := first.Namespace()
	firstBoot := first.publisher.publisherBootID
	firstRevision := first.publisher.lastEnvelope.Receipt.StoreRevision
	first.Close()
	second, err := OpenWriterAuthority(context.Background(), cfg, rdb)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if second.Namespace() != namespace {
		t.Fatal("retained Redis epoch unexpectedly changed namespace")
	}
	body := readN17Body(t, cfg.ReceiptDir)
	if body.BootTransition == nil || body.BootTransition.PreviousPublisherBootID != firstBoot ||
		body.BootTransition.LastPublishedRevision == nil || *body.BootTransition.LastPublishedRevision != firstRevision {
		t.Fatalf("restart boot transition missing: %+v", body.BootTransition)
	}
}

func TestN17WriterReceiptEpochHistoryOrderAndTruncation(t *testing.T) {
	dir := t.TempDir()
	ledger := n17TestLedger(true)
	a := &WriterAuthority{cfg: WriterAuthorityConfig{Dir: dir}, ledger: ledger}
	if err := a.persistLedger(); err != nil {
		t.Fatal(err)
	}
	for index := 0; index < 10; index++ {
		before := a.ledger.AuthorityEpochID
		if err := a.rotateEpochLocked(); err != nil {
			t.Fatal(err)
		}
		if a.ledger.PreviousEpochID == nil || *a.ledger.PreviousEpochID != before {
			t.Fatal("epoch transition did not point to its predecessor")
		}
	}
	if len(a.ledger.EpochHistory) != 8 {
		t.Fatalf("epoch history len=%d want=8", len(a.ledger.EpochHistory))
	}
	for index := 1; index < len(a.ledger.EpochHistory); index++ {
		if previous := a.ledger.EpochHistory[index].PreviousEpochID; previous == nil || *previous != a.ledger.EpochHistory[index-1].EpochID {
			t.Fatalf("epoch history is reversed or disconnected at %d", index)
		}
	}
}

func TestN17WriterReceiptDebounceFailurePreservesEvents(t *testing.T) {
	p := newN17TestPublisher(t, true)
	p.appendEvent("change", 11, n17ReceiptChange{PublicationRevision: 11, Kind: "activate", OwnerID: fixtureOwner, ActivationOutcome: WriterCommitUnknown, At: "2026-09-20T00:00:01Z"})
	p.stepHook = func(step string) error {
		if step == "envelope_rename" {
			return errors.New("injected rename failure")
		}
		return nil
	}
	if err := p.PublishNow(); err == nil {
		t.Fatal("injected envelope publication failure passed")
	}
	p.appendEvent("change", 12, n17ReceiptChange{PublicationRevision: 12, Kind: "activate", OwnerID: fixtureOwner, ActivationOutcome: WriterAccepted, At: "2026-09-20T00:00:02Z"})
	p.stepHook = nil
	if err := p.PublishNow(); err != nil {
		t.Fatal(err)
	}
	body := readN17Body(t, p.dir)
	if len(body.Changes) != 2 || body.Changes[0].ActivationOutcome != WriterCommitUnknown || body.Changes[1].ActivationOutcome != WriterAccepted {
		t.Fatalf("publication retry lost debounced events: %+v", body.Changes)
	}
	if writerReceiptDebounce > time.Second {
		t.Fatalf("debounce exceeds contract: %s", writerReceiptDebounce)
	}
}

func TestN17WriterReceiptBacklogTruncatedAtFourMiB(t *testing.T) {
	p := newN17TestPublisher(t, true)
	for revision := uint64(11); p.pendingBytes < 5<<20; revision++ {
		p.appendEvent("change", revision, n17ReceiptChange{
			PublicationRevision: revision, Kind: "activate", OwnerID: fixtureOwner,
			ActivationOutcome: WriterAccepted, At: "2026-09-20T00:00:01.123456789Z",
		})
	}
	if p.pendingEntries >= writerReceiptBacklogEntries {
		t.Fatalf("5 MiB fixture unexpectedly reached entry cap: %d", p.pendingEntries)
	}
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	if err := p.PublishNow(); err != nil {
		t.Fatal(err)
	}
	// 9/24 production: a trimmed change log filled the body with 226 owners and
	// the size warning blamed the owners. Only owners count toward it.
	if strings.Contains(logged.String(), "TERMINAL WARNING") {
		t.Fatalf("a full change log with one owner must not warn: %s", logged.String())
	}
	raw, err := os.ReadFile(filepath.Join(p.dir, writerReceiptBodyName))
	if err != nil {
		t.Fatal(err)
	}
	body := readN17Body(t, p.dir)
	if len(raw) > writerReceiptBodyLimit || !hasN17TruncatedRange(body, "backlog_truncated", 11) {
		t.Fatalf("4 MiB precedence not enforced: bytes=%d markers=%+v", len(raw), body.TruncatedRanges)
	}
}

func TestN17WriterReceiptBacklogOverflowMarker(t *testing.T) {
	p := newN17TestPublisher(t, true)
	p.pendingEntries = writerReceiptBacklogEntries
	p.appendEvent("change", 11, n17ReceiptChange{PublicationRevision: 11, Kind: "activate", OwnerID: fixtureOwner, ActivationOutcome: WriterAccepted, At: "2026-09-20T00:00:01Z"})
	if p.overflow == nil || p.overflow.FromRevision != 11 || p.overflow.EntriesDropped != 1 {
		t.Fatalf("entry cap did not create overflow marker: %+v", p.overflow)
	}
	if err := p.PublishNow(); err != nil {
		t.Fatal(err)
	}
	body := readN17Body(t, p.dir)
	if !hasN17TruncatedRange(body, "backlog_overflow", 11) {
		t.Fatalf("overflow marker was not published: %+v", body.TruncatedRanges)
	}
	if err := p.PublishNow(); err != nil {
		t.Fatal(err)
	}
	body = readN17Body(t, p.dir)
	if !hasN17TruncatedRange(body, "backlog_overflow", 11) {
		t.Fatalf("overflow marker did not persist to the next snapshot: %+v", body.TruncatedRanges)
	}
}

func TestN17WriterReceiptContinuousLossKeepsRecentTail(t *testing.T) {
	started := time.Date(2026, 9, 20, 0, 0, 0, 0, time.UTC)
	p := newN17TestPublisher(t, true)
	p.truncatedRanges = addTruncatedRange(nil, 11, 11, "backlog_overflow", started)
	p.truncatedRanges = addTruncatedRange(p.truncatedRanges, 12, 35, "backlog_overflow", started.Add(25*time.Hour))

	p.pruneRetentionLocked(started.Add(26*time.Hour + time.Second))
	if len(p.truncatedRanges) != 1 {
		t.Fatalf("continuous loss range with a recent tail was pruned: %+v", p.truncatedRanges)
	}
	marker := p.truncatedRanges[0]
	if marker.FromRevision != 11 || marker.ToRevision != 35 || marker.FirstAt != started.Format(time.RFC3339Nano) ||
		marker.LastAt != started.Add(25*time.Hour).Format(time.RFC3339Nano) {
		t.Fatalf("continuous loss bounds/times=%+v", marker)
	}
}

func TestN17WriterReceiptContinuousLossExpiresFromLastAt(t *testing.T) {
	started := time.Date(2026, 9, 20, 0, 0, 0, 0, time.UTC)
	lastLoss := started.Add(25 * time.Hour)
	p := newN17TestPublisher(t, true)
	p.truncatedRanges = addTruncatedRange(nil, 11, 11, "backlog_overflow", started)
	p.truncatedRanges = addTruncatedRange(p.truncatedRanges, 12, 35, "backlog_overflow", lastLoss)

	p.pruneRetentionLocked(lastLoss.Add(27 * time.Hour))
	if len(p.truncatedRanges) != 0 {
		t.Fatalf("loss range survived 27h after its last loss: %+v", p.truncatedRanges)
	}
}

func TestN17WriterReceiptNotReadyActivationRecordsFailure(t *testing.T) {
	dir := t.TempDir()
	receiptDir := t.TempDir()
	ledger := n17TestLedger(true)
	p := newN17ReceiptPublisher(receiptDir, "0123456789abcdef", n17WriterReceiptContractSHA256, ledger, 10)
	p.bootTransition = nil
	a := &WriterAuthority{cfg: WriterAuthorityConfig{Dir: dir}, ledger: ledger, publicationRevision: 10, publisher: p}
	receipt := WriterReceipt{Namespace: ledger.Namespace, Counter: 1, Token: ledger.Records[0].Token, Sink: ledger.Records[0].Sink, OwnerID: ledger.Records[0].OwnerID}
	if err := a.Activate(context.Background(), receipt); !errors.Is(err, errWriterAuthorityUnavailable) {
		t.Fatalf("not-ready activation error=%v", err)
	}
	if err := p.PublishNow(); err != nil {
		t.Fatal(err)
	}
	body := readN17Body(t, receiptDir)
	if len(body.Failures) != 1 || body.Failures[0].Stage != "activation" || body.Failures[0].Outcome != WriterAuthorityUnavailable {
		t.Fatalf("not-ready activation failure hook missing: %+v", body.Failures)
	}
}

func TestN17WriterReceiptTickFailureSurvivesLaterFlush(t *testing.T) {
	p := newN17TestPublisher(t, true)
	applied := false
	p.appendEvent("failure", 11, n17ReceiptFailure{
		OwnerID: fixtureOwner, Sink: authorityTestSink("005930"), Stage: "tick_commit",
		BucketFrom: 1_758_326_400, BucketTo: 1_758_326_400, Outcome: WriterCommitUnknown,
		ObserveApplied: &applied, PublicationRevision: 11, At: "2026-09-20T00:00:01Z",
	})
	p.appendEvent("flush", 12, n17ReceiptFlush{
		OwnerID: fixtureOwner, Sink: authorityTestSink("005930"), BucketTS: 1_758_326_400,
		Open: 1, High: 1, Low: 1, Close: 1, Volume: 1, Origin: "observed", FlushSeq: 1,
		PublicationRevision: 12, At: "2026-09-20T00:00:02Z", Outcome: WriterAccepted,
	})
	if err := p.PublishNow(); err != nil {
		t.Fatal(err)
	}
	body := readN17Body(t, p.dir)
	if len(body.Failures) != 1 || len(body.Flushes) != 1 || body.Failures[0].ObserveApplied == nil || *body.Failures[0].ObserveApplied {
		t.Fatalf("later success erased tick failure: failures=%+v flushes=%+v", body.Failures, body.Flushes)
	}
}

func TestN17WriterReceiptOwnerSequenceOriginAndUnbound(t *testing.T) {
	rdb := testRedis(t)
	ctx := context.Background()
	authority := openTestAuthority(t, rdb, candleKey("__n17_owner_sequence__"))
	first := allocateAuthorityReceipt(t, authority, authorityTestSink("__n17_owner_sequence__"))
	if err := authority.Activate(ctx, first); err != nil {
		t.Fatal(err)
	}
	roller := newMinuteRollerWithObservations(rdb, nil)
	roller.authority = authority
	configureTestLegacyCandleDefault(roller)
	firstBar := minuteBar{Ts: time.Now().Add(-time.Minute).Truncate(time.Minute).Unix(), Open: 1, High: 1, Low: 1, Cls: 1, Vol: 0, Finality: "final", observedTrade: true, authority: first}
	roller.flush(ctx, first.Sink.Symbol, &firstBar)
	if !authority.Retire(ctx, first) {
		t.Fatal("first owner retirement failed")
	}
	second := allocateAuthorityReceipt(t, authority, first.Sink)
	if err := authority.Activate(ctx, second); err != nil {
		t.Fatal(err)
	}
	secondBar := firstBar
	secondBar.authority = second
	secondBar.observedTrade = false
	secondBar.Origin = "filler"
	roller.flush(ctx, second.Sink.Symbol, &secondBar)
	raw, err := rdb.LIndex(ctx, candleKey(first.Sink.Symbol), -1).Bytes()
	if err != nil {
		t.Fatal(err)
	}
	var stored minuteBar
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatal(err)
	}
	if stored.OwnerID != second.OwnerID || stored.FlushSeq != 1 || stored.Origin != "filler" || first.OwnerID == second.OwnerID {
		t.Fatalf("owner instance fields not preserved: first=%s second=%s stored=%+v", first.OwnerID, second.OwnerID, stored)
	}

	p := newN17TestPublisher(t, false)
	if err := p.PublishNow(); err != nil {
		t.Fatal(err)
	}
	body := readN17Body(t, p.dir)
	if len(body.Owners) != 1 || body.Owners[0].Bound {
		t.Fatalf("unbound owner was not represented: %+v", body.Owners)
	}
}

func TestN17WriterReceiptOwnerBindingAndRetireCleanup(t *testing.T) {
	rdb := testRedis(t)
	cleanupAuthorityRedis(t, rdb)
	cfg := authorityTestConfig(t)
	cfg.ReceiptDir = t.TempDir()
	cfg.ProducerRevision = "0123456789abcdef"
	cfg.ContractSHA256 = n17WriterReceiptContractSHA256
	if err := InitializeWriterAuthority(cfg); err != nil {
		t.Fatal(err)
	}
	authority, err := OpenWriterAuthority(context.Background(), cfg, rdb)
	if err != nil {
		t.Fatal(err)
	}
	defer authority.Close()
	receipt := allocateAuthorityReceipt(t, authority, authorityTestSink("__n17_bound_owner__"))
	binding := writerOwnerBinding{ProcessBootID: fixtureBoot, ShardID: 7, SocketGeneration: 9, RegistrationRevision: 11}
	if err := authority.BindOwner(receipt, binding); err != nil {
		t.Fatal(err)
	}
	if err := authority.BindOwner(receipt, writerOwnerBinding{ProcessBootID: fixtureBoot, ShardID: 8, SocketGeneration: 9, RegistrationRevision: 11}); err == nil {
		t.Fatal("immutable owner binding accepted a different shard")
	}
	if err := authority.Activate(context.Background(), receipt); err != nil {
		t.Fatal(err)
	}
	if err := authority.publisher.PublishNow(); err != nil {
		t.Fatal(err)
	}
	body := readN17Body(t, cfg.ReceiptDir)
	var owner *n17ReceiptOwner
	for index := range body.Owners {
		if body.Owners[index].OwnerID == receipt.OwnerID {
			owner = &body.Owners[index]
			break
		}
	}
	if owner == nil || !owner.Bound || owner.ProcessBootID != binding.ProcessBootID || owner.ShardID != binding.ShardID ||
		owner.SocketGeneration != binding.SocketGeneration || owner.RegistrationRevision != binding.RegistrationRevision {
		t.Fatalf("owner four-axis binding missing: %+v", owner)
	}
	generation := &writerGeneration{
		authority: authority, receipts: map[Sub]WriterReceipt{{TrCd: receipt.Sink.TR, TrKey: "key"}: receipt},
		active: map[string]bool{receipt.Token: true},
	}
	generation.retireAll(context.Background(), nil, time.Now())
	if len(generation.active) != 0 {
		t.Fatalf("retireAll left active owners: %+v", generation.active)
	}
	if err := authority.publisher.PublishNow(); err != nil {
		t.Fatal(err)
	}
	body = readN17Body(t, cfg.ReceiptDir)
	for _, current := range body.Owners {
		if current.OwnerID == receipt.OwnerID && current.RetiredAt == "" {
			t.Fatal("retired owner lost its 26h retention timestamp")
		}
	}
}

func TestN17WriterReceiptAtomicOrderAndDirFsyncFailure(t *testing.T) {
	p := newN17TestPublisher(t, true)
	var steps []string
	p.stepHook = func(step string) error { steps = append(steps, step); return nil }
	if err := p.PublishNow(); err != nil {
		t.Fatal(err)
	}
	want := []string{"body_temp", "body_fsync", "body_rename", "body_dir_fsync", "envelope_temp", "envelope_fsync", "envelope_rename", "envelope_dir_fsync"}
	if strings.Join(steps, ",") != strings.Join(want, ",") {
		t.Fatalf("publication order=%v want=%v", steps, want)
	}

	p = newN17TestPublisher(t, true)
	p.stepHook = func(step string) error {
		if step == "body_dir_fsync" {
			return errors.New("injected dir fsync failure")
		}
		return nil
	}
	if err := p.PublishNow(); err == nil {
		t.Fatal("dir fsync failure was ignored")
	}
	if _, err := os.Stat(filepath.Join(p.dir, writerReceiptEnvelopeName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("envelope appeared after body dir fsync failure: %v", err)
	}
}

func TestN17WriterReceiptUnversionedDoesNotPublish(t *testing.T) {
	rdb := testRedis(t)
	cleanupAuthorityRedis(t, rdb)
	cfg := authorityTestConfig(t)
	cfg.ReceiptDir = t.TempDir()
	cfg.ProducerRevision = "unversioned"
	if err := InitializeWriterAuthority(cfg); err != nil {
		t.Fatal(err)
	}
	authority, err := OpenWriterAuthority(context.Background(), cfg, rdb)
	if err != nil {
		t.Fatal(err)
	}
	authority.Close()
	if authority.publisher != nil {
		t.Fatal("unversioned binary created a publisher")
	}
	if _, err := os.Stat(filepath.Join(cfg.ReceiptDir, writerReceiptEnvelopeName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unversioned binary published an envelope: %v", err)
	}
}

func TestN17WriterReceiptContractAndBuildRevision(t *testing.T) {
	schemaPath := filepath.Join("..", "contracts", "n17-writer-receipt-v1.schema.json")
	raw, err := os.ReadFile(schemaPath)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(raw)
	if got := hex.EncodeToString(digest[:]); got != n17WriterReceiptContractSHA256 {
		t.Fatalf("contract digest=%s want=%s", got, n17WriterReceiptContractSHA256)
	}
	var schema map[string]any
	if err := json.Unmarshal(raw, &schema); err != nil || schema["$schema"] == nil || schema["examples"] == nil {
		t.Fatalf("contract schema/examples invalid: %v", err)
	}
	dockerfile, err := os.ReadFile("Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	for _, required := range []string{`ARG VCS_REF="unversioned"`, `-ldflags "-X main.buildRevision=${VCS_REF}"`} {
		if !strings.Contains(string(dockerfile), required) {
			t.Fatalf("Dockerfile build revision contract missing %q", required)
		}
	}
}

// Tripwire Raw bytes prove old retained events are not decoded by every publish.
// Production Raw never changes after append/restore; only this test corrupts it.
func TestN17WriterReceiptReusesDecodedEventsWithIdenticalBytes(t *testing.T) {
	p := newN17TestPublisher(t, true)
	now := time.Date(2026, 11, 12, 0, 0, 0, 0, time.UTC)
	p.now = func() time.Time { return now }
	p.appendEvent("change", 11, n17ReceiptChange{PublicationRevision: 11, Kind: "activate", OwnerID: fixtureOwner, ActivationOutcome: WriterAccepted, At: now.Format(time.RFC3339Nano)})
	p.appendEvent("flush", 12, n17ReceiptFlush{OwnerID: fixtureOwner, Sink: authorityTestSink("005930"), Close: 123, PublicationRevision: 12, At: now.Format(time.RFC3339Nano), Outcome: WriterAccepted})
	p.appendEvent("failure", 13, n17ReceiptFailure{OwnerID: fixtureOwner, Stage: "flush", PublicationRevision: 13, At: now.Format(time.RFC3339Nano), Outcome: WriterCommitUnknown})
	if err := p.PublishNow(); err != nil {
		t.Fatal(err)
	}
	body, _ := os.ReadFile(filepath.Join(p.dir, writerReceiptBodyName))
	envelope, _ := os.ReadFile(filepath.Join(p.dir, writerReceiptEnvelopeName))
	change, flush, failure := p.events[0].change, p.events[1].flush, p.events[2].failure
	if change == nil || flush == nil || failure == nil {
		t.Fatal("decoded event cache missing")
	}
	for i := range p.events {
		p.events[i].Raw = json.RawMessage(`invalid JSON tripwire`)
	}
	if err := p.PublishNow(); err != nil {
		t.Fatalf("retained events decoded again: %v", err)
	}
	actualBody, _ := os.ReadFile(filepath.Join(p.dir, writerReceiptBodyName))
	actualEnvelope, _ := os.ReadFile(filepath.Join(p.dir, writerReceiptEnvelopeName))
	if !bytes.Equal(body, actualBody) || !bytes.Equal(envelope, actualEnvelope) {
		t.Fatal("cached publication changed bytes")
	}
	if p.events[0].change != change || p.events[1].flush != flush || p.events[2].failure != failure {
		t.Fatal("cached values replaced")
	}
}

func TestN17WriterReceiptNewMalformedRawStillFails(t *testing.T) {
	p := newN17TestPublisher(t, true)
	p.events = append(p.events, n17ReceiptLogEntry{Kind: "flush", Revision: 11, At: time.Now(), Raw: json.RawMessage(`invalid new event`)})
	if err := p.PublishNow(); err == nil {
		t.Fatal("invalid new event was hidden by cache")
	}
	if _, err := os.Stat(filepath.Join(p.dir, writerReceiptBodyName)); !os.IsNotExist(err) {
		t.Fatal("invalid body published")
	}
}
