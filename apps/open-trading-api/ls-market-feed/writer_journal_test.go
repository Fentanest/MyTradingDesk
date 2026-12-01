package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func journalTestBinding(generation uint64) writerOwnerBinding {
	return writerOwnerBinding{ProcessBootID: "boot-1", ShardID: 2, SocketGeneration: generation, RegistrationRevision: 7}
}

// Every hot-path mutation is one journal line; the snapshot is not rewritten,
// and a reopening process recovers the same ledger and starts from a fresh
// snapshot.
func TestWriterJournalKeepsMutationsDurableWithoutRewritingTheSnapshot(t *testing.T) {
	rdb := testRedis(t)
	ctx := context.Background()
	cleanupAuthorityRedis(t, rdb)
	cfg := authorityTestConfig(t)
	if err := InitializeWriterAuthority(cfg); err != nil {
		t.Fatal(err)
	}
	authority, err := OpenWriterAuthority(ctx, cfg, rdb)
	if err != nil {
		t.Fatal(err)
	}
	snapshotPath := filepath.Join(cfg.Dir, writerAuthorityLedgerName)
	before, err := os.Stat(snapshotPath)
	if err != nil {
		t.Fatal(err)
	}
	sinks := make([]WriterSink, 0, 50)
	for i := 0; i < 50; i++ {
		sinks = append(sinks, authorityTestSink(fmt.Sprintf("__j%03d__", i)))
	}
	receipts, err := authority.AllocateBatch(sinks)
	if err != nil {
		t.Fatal(err)
	}
	for _, receipt := range receipts {
		if err := authority.BindOwner(receipt, journalTestBinding(1)); err != nil {
			t.Fatal(err)
		}
	}
	if err := authority.Activate(ctx, receipts[0]); err != nil {
		t.Fatal(err)
	}
	if !authority.Retire(ctx, receipts[0]) {
		t.Fatal("retire failed")
	}
	after, err := os.Stat(snapshotPath)
	if err != nil {
		t.Fatal(err)
	}
	if !after.ModTime().Equal(before.ModTime()) || after.Size() != before.Size() {
		t.Fatal("hot-path mutations must not rewrite the snapshot")
	}
	lines, err := writerJournalLines(filepath.Join(cfg.Dir, writerAuthorityJournalName))
	if err != nil || lines != 1+50+1+1 {
		t.Fatalf("journal lines=%d err=%v (allocate + 50 bind + activate + retire)", lines, err)
	}
	durable, err := readDurableWriterLedger(cfg.Dir)
	if err != nil || len(durable.Records) != 50 || !durable.Records[0].Bound || durable.Records[0].ActivatedAt == "" ||
		durable.Records[0].RetiredAt == "" || durable.Records[49].SocketGeneration != 1 {
		t.Fatalf("durable ledger: records=%d err=%v first=%+v", len(durable.Records), err, durable.Records)
	}
	authority.Close()

	reopened, err := OpenWriterAuthority(ctx, cfg, rdb)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	// The open-time sweep keeps only the activated owner (retired); the 49 that
	// never activated belonged to the closed process and are dropped.
	if len(reopened.ledger.Records) != 1 || reopened.ledger.Records[0].OwnerID != receipts[0].OwnerID ||
		reopened.ledger.Counter != receipts[49].Counter {
		t.Fatalf("reopen: records=%d counter=%d", len(reopened.ledger.Records), reopened.ledger.Counter)
	}
	if _, err := os.Stat(filepath.Join(cfg.Dir, writerAuthorityJournalName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("open must fold the journal into a snapshot: %v", err)
	}
	snapshot, err := readWriterLedger(snapshotPath)
	if err != nil || len(snapshot.Records) != 1 {
		t.Fatalf("snapshot after open: %d %v", len(snapshot.Records), err)
	}
}

// An owner retired without ever activating cannot be named by any bar, flush or
// failure, so it leaves the ledger and the receipt owner snapshot at once; an
// activated owner keeps the 26h retention.
func TestWriterAuthorityDropsNeverActivatedOwners(t *testing.T) {
	rdb := testRedis(t)
	ctx := context.Background()
	cleanupAuthorityRedis(t, rdb)
	cfg := authorityTestConfig(t)
	cfg.ReceiptDir, cfg.ProducerRevision = t.TempDir(), "w-f1-journal"
	if err := InitializeWriterAuthority(cfg); err != nil {
		t.Fatal(err)
	}
	authority, err := OpenWriterAuthority(ctx, cfg, rdb)
	if err != nil {
		t.Fatal(err)
	}
	defer authority.Close()
	receipts, err := authority.AllocateBatch([]WriterSink{authorityTestSink("__drop_a__"), authorityTestSink("__drop_b__")})
	if err != nil {
		t.Fatal(err)
	}
	for _, receipt := range receipts {
		if err := authority.BindOwner(receipt, journalTestBinding(1)); err != nil {
			t.Fatal(err)
		}
	}
	if err := authority.Activate(ctx, receipts[1]); err != nil {
		t.Fatal(err)
	}
	authority.InvalidateOwner(receipts[0])
	if !authority.Retire(ctx, receipts[1]) {
		t.Fatal("retire failed")
	}
	if len(authority.ledger.Records) != 1 || authority.ledger.Records[0].OwnerID != receipts[1].OwnerID {
		t.Fatalf("records=%+v", authority.ledger.Records)
	}
	authority.publisher.mu.Lock()
	_, droppedPublished := authority.publisher.owners[receipts[0].OwnerID]
	_, keptPublished := authority.publisher.owners[receipts[1].OwnerID]
	authority.publisher.mu.Unlock()
	if droppedPublished || !keptPublished {
		t.Fatalf("published owners: dropped=%v kept=%v", droppedPublished, keptPublished)
	}
	durable, err := readDurableWriterLedger(authority.cfg.Dir)
	if err != nil || len(durable.Records) != 1 {
		t.Fatalf("durable records=%d err=%v", len(durable.Records), err)
	}
}

func TestWriterJournalReplayIsIdempotentAndDropsOnlyATornTail(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, writerAuthorityJournalName)
	record := writerLedgerRecord{Counter: 1, Token: "ns:1", Sink: authorityTestSink("__r__"), OwnerID: "o1", AuthorityEpochID: "e1", AllocatedAt: "2026-09-24T00:00:00Z"}
	lines := []string{
		`{"op":"allocate","counter":1,"records":[` + mustJSON(t, record) + `]}`,
		`{"op":"bind","token":"ns:1","owner_id":"o1","process_boot_id":"b","shard_id":1,"socket_generation":3,"registration_revision":4}`,
		`{"op":"activate","token":"ns:1","owner_id":"o1","at":"2026-09-24T00:00:01Z"}`,
	}
	content := strings.Join(lines, "\n") + "\n" + `{"op":"retire","token":"ns:1","ow`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	ledger := writerLedger{SchemaVersion: writerAuthoritySchema, Namespace: "ns", AuthorityEpochID: "e1"}
	if _, err := replayWriterJournal(&ledger, path); err != nil {
		t.Fatal(err)
	}
	if len(ledger.Records) != 1 || !ledger.Records[0].Bound || ledger.Records[0].ActivatedAt == "" || ledger.Records[0].RetiredAt != "" {
		t.Fatalf("replay: %+v", ledger.Records)
	}
	// A snapshot written after these entries replays them again unchanged.
	again := ledger
	again.Records = append([]writerLedgerRecord(nil), ledger.Records...)
	if _, err := replayWriterJournal(&again, path); err != nil || len(again.Records) != 1 || again.Counter != 1 {
		t.Fatalf("second replay: %+v err=%v", again.Records, err)
	}
	corrupt := lines[0] + "\n" + "{not json}\n" + lines[2] + "\n"
	if err := os.WriteFile(path, []byte(corrupt), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := replayWriterJournal(&writerLedger{}, path); err == nil {
		t.Fatal("a corrupt line before the tail must fail the open closed")
	}
}

func TestGenerationEndReasonSeparatesAuthorityFromSocketFailures(t *testing.T) {
	ctx := context.Background()
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	cases := []struct {
		ctx  context.Context
		err  error
		want string
	}{
		{canceled, errors.New("x"), "context_canceled"},
		{ctx, nil, "receive_ended"},
		{ctx, errors.New("websocket: close 1006"), "read_error"},
		{ctx, &socketProbeError{reason: "probe_timeout"}, "probe_timeout"},
		{ctx, &socketProbeError{reason: "probe_write_error"}, "probe_write_error"},
		{ctx, os.ErrDeadlineExceeded, "read_timeout"},
		{ctx, &registrationWriteError{Kind: "authority_unavailable", Stage: "authority", Err: errors.New("cap")}, "authority_error"},
		{ctx, &registrationWriteError{Kind: "authority_unavailable", Stage: "websocket_write", Err: errors.New("broken pipe")}, "write_error"},
		{ctx, fmt.Errorf("wrapped: %w", &authorityFailure{errors.New("no active receipt")}), "authority_error"},
	}
	for _, tc := range cases {
		if got := generationEndReason(tc.ctx, tc.err); got != tc.want {
			t.Fatalf("%v -> %q want %q", tc.err, got, tc.want)
		}
	}
}

func mustJSON(t *testing.T, value any) string {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// The 9/24 production ledger held 19,646 unretired records of dead processes
// that could never expire. Open closes them.
func TestOpenSweepsRecordsOfEarlierProcesses(t *testing.T) {
	sink := authorityTestSink("__sweep__")
	ledger := writerLedger{Counter: 4, Records: []writerLedgerRecord{
		{Counter: 1, Token: "n:1", Sink: sink, OwnerID: "a", AuthorityEpochID: "e"},
		{Counter: 2, Token: "n:2", Sink: sink, OwnerID: "b", AuthorityEpochID: "e", RetiredAt: "2026-09-23T00:00:00Z"},
		{Counter: 3, Token: "n:3", Sink: sink, OwnerID: "c", AuthorityEpochID: "e", ActivatedAt: "2026-09-23T00:00:00Z"},
		{Counter: 4, Token: "n:4", Sink: sink, OwnerID: "d", AuthorityEpochID: "e", ActivatedAt: "2026-09-23T00:00:00Z", RetiredAt: "2026-09-23T01:00:00Z"},
	}}
	now := time.Date(2026, 9, 24, 0, 0, 0, 0, time.UTC)
	if !sweepPreviousProcessRecords(&ledger, now) {
		t.Fatal("sweep must report a change")
	}
	if len(ledger.Records) != 2 || ledger.Records[0].OwnerID != "c" || ledger.Records[0].RetiredAt != now.Format(time.RFC3339Nano) ||
		ledger.Records[1].RetiredAt != "2026-09-23T01:00:00Z" {
		t.Fatalf("records=%+v", ledger.Records)
	}
	if sweepPreviousProcessRecords(&ledger, now) {
		t.Fatal("a swept ledger is stable")
	}
}
