package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
	"time"
)

func fixtureRoot() string {
	return filepath.Join("..", "contracts", "fixtures", "n17-writer-receipt-v1")
}

const fixtureMetadataName = "fixture-meta.json"

type fixtureFiles struct {
	bodyRaw     []byte
	envelopeRaw []byte
}

type fixtureMetadata struct {
	Source        string `json:"source"`
	DerivedFrom   string `json:"derived_from,omitempty"`
	MutationField string `json:"mutation_field,omitempty"`
}

func fixtureJSON(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return append(raw, '\n')
}

func fixturePublisher(t *testing.T, configure func(*n17ReceiptPublisher)) fixtureFiles {
	t.Helper()
	ledger := n17TestLedger(true)
	ledger.Records = append(ledger.Records, writerLedgerRecord{
		Counter: 2, Token: "private-namespace:2", Sink: authorityTestSink("005930"), OwnerID: fixtureOwnerNext,
		AuthorityEpochID: fixtureEpoch, AllocatedAt: "2026-09-20T00:00:00Z", Bound: true,
		ProcessBootID: fixtureBoot, ShardID: 2, SocketGeneration: 2, RegistrationRevision: 4,
	})
	return fixturePublisherWithLedger(t, ledger, configure)
}

func fixturePublisherWithLedger(t *testing.T, ledger writerLedger, configure func(*n17ReceiptPublisher)) fixtureFiles {
	t.Helper()
	dir := t.TempDir()
	now := time.Date(2026, 9, 20, 0, 0, 30, 0, time.UTC)
	p := newN17ReceiptPublisherWithClock(dir, "0123456789abcdef", n17WriterReceiptContractSHA256, ledger, 9, func() time.Time { return now })
	p.publisherBootID = fixtureBoot
	p.bootTransition = nil
	p.appendEvent("flush", 10, n17ReceiptFlush{
		OwnerID: fixtureOwner, Sink: authorityTestSink("005930"), BucketTS: 1_758_326_400,
		Open: 70000, High: 70100, Low: 69900, Close: 70050, Volume: 12,
		Session: "regular", Finality: "final", Origin: "observed", FlushSeq: 1,
		PublicationRevision: 10, At: now.Format(time.RFC3339Nano), Outcome: WriterAccepted,
	})
	if configure != nil {
		configure(p)
	}
	if err := p.PublishNow(); err != nil {
		t.Fatal(err)
	}
	bodyRaw, err := os.ReadFile(filepath.Join(dir, writerReceiptBodyName))
	if err != nil {
		t.Fatal(err)
	}
	envelopeRaw, err := os.ReadFile(filepath.Join(dir, writerReceiptEnvelopeName))
	if err != nil {
		t.Fatal(err)
	}
	return fixtureFiles{bodyRaw: bodyRaw, envelopeRaw: envelopeRaw}
}

func appendFixtureFailure(p *n17ReceiptPublisher, revision uint64, owner, stage string, outcome WriterCommitOutcome, applied *bool) {
	p.appendEvent("failure", revision, n17ReceiptFailure{
		OwnerID: owner, Sink: authorityTestSink("005930"), Stage: stage,
		BucketFrom: 1_758_326_400, BucketTo: 1_758_326_400, Outcome: outcome,
		ObserveApplied: applied, PublicationRevision: revision, At: p.now().UTC().Format(time.RFC3339Nano),
	})
}

func appendFixtureFlush(p *n17ReceiptPublisher, revision uint64, owner, origin string, volume float64, outcome WriterCommitOutcome) {
	p.appendEvent("flush", revision, n17ReceiptFlush{
		OwnerID: owner, Sink: authorityTestSink("005930"), BucketTS: 1_758_326_400,
		Open: 70000, High: 70100, Low: 69900, Close: 70050, Volume: volume,
		Session: "regular", Finality: "final", Origin: origin, FlushSeq: 1,
		PublicationRevision: revision, At: p.now().UTC().Format(time.RFC3339Nano), Outcome: outcome,
	})
}

func pointerString(value string) *string { return &value }

func differentFixtureSHA(value string) string {
	prefix := "0"
	if len(value) > 0 && value[0] == '0' {
		prefix = "1"
	}
	return prefix + value[1:]
}

func fixtureRestartPublisher(t *testing.T) fixtureFiles {
	t.Helper()
	dir := t.TempDir()
	now := time.Date(2026, 9, 20, 0, 0, 30, 0, time.UTC)
	clock := func() time.Time { return now }
	ledger := n17TestLedger(true)
	first := newN17ReceiptPublisherWithClock(dir, "0123456789abcdef", n17WriterReceiptContractSHA256, ledger, 9, clock)
	first.publisherBootID = "66666666-6666-4666-8666-666666666666"
	first.bootTransition = nil
	appendFixtureFlush(first, 10, fixtureOwner, "observed", 12, WriterAccepted)
	if err := first.PublishNow(); err != nil {
		t.Fatal(err)
	}
	// The torn body contains an accepted revision that falls inside the next
	// boot_transition range. That lets the Rust counterfactual prove the marker,
	// rather than a missing flush, is the reason for authority_unverified.
	appendFixtureFlush(first, 11, fixtureOwner, "observed", 12, WriterAccepted)
	first.stepHook = func(step string) error {
		if step == "envelope_rename" {
			return errors.New("injected envelope crash")
		}
		return nil
	}
	if err := first.PublishNow(); err == nil {
		t.Fatal("crash fixture publication unexpectedly succeeded")
	}
	now = now.Add(time.Second)
	second := newN17ReceiptPublisherWithClock(dir, "0123456789abcdef", n17WriterReceiptContractSHA256, ledger, 11, clock)
	second.publisherBootID = fixtureBoot
	second.BeginBoot(12)
	if err := second.PublishNow(); err != nil {
		t.Fatal(err)
	}
	bodyRaw, err := os.ReadFile(filepath.Join(dir, writerReceiptBodyName))
	if err != nil {
		t.Fatal(err)
	}
	envelopeRaw, err := os.ReadFile(filepath.Join(dir, writerReceiptEnvelopeName))
	if err != nil {
		t.Fatal(err)
	}
	return fixtureFiles{bodyRaw: bodyRaw, envelopeRaw: envelopeRaw}
}

func writeFixtureFiles(t *testing.T, name string, files fixtureFiles, metadata fixtureMetadata, omitBody bool) {
	t.Helper()
	dir := filepath.Join(fixtureRoot(), name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	bodyPath := filepath.Join(dir, writerReceiptBodyName)
	if omitBody {
		if err := os.Remove(bodyPath); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	} else if err := os.WriteFile(bodyPath, files.bodyRaw, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, writerReceiptEnvelopeName), files.envelopeRaw, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, fixtureMetadataName), fixtureJSON(t, metadata), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writePublisherFixture(t *testing.T, name string, files fixtureFiles) {
	t.Helper()
	writeFixtureFiles(t, name, files, fixtureMetadata{Source: "publisher"}, false)
	for _, item := range []struct {
		name string
		want []byte
	}{{writerReceiptBodyName, files.bodyRaw}, {writerReceiptEnvelopeName, files.envelopeRaw}} {
		got, err := os.ReadFile(filepath.Join(fixtureRoot(), name, item.name))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, item.want) {
			t.Fatalf("publisher fixture %s/%s was rewritten", name, item.name)
		}
	}
}

func writeDerivedRejectionFixture(t *testing.T, name, mutationField string, source fixtureFiles, omitBody bool, mutateEnvelope func(map[string]any)) {
	t.Helper()
	var envelope map[string]any
	if err := json.Unmarshal(source.envelopeRaw, &envelope); err != nil {
		t.Fatal(err)
	}
	var original map[string]any
	if err := json.Unmarshal(source.envelopeRaw, &original); err != nil {
		t.Fatal(err)
	}
	if mutateEnvelope != nil {
		mutateEnvelope(envelope)
	}
	changed := fixtureMutationFields(original, envelope, "")
	if omitBody {
		if mutationField != "$file.writer-receipt.body.json" || len(changed) != 0 {
			t.Fatalf("fixture %s file mutation changed envelope fields %v", name, changed)
		}
	} else if len(changed) != 1 || changed[0] != mutationField {
		t.Fatalf("fixture %s mutation fields=%v want=[%s]", name, changed, mutationField)
	}
	derived := fixtureFiles{bodyRaw: append([]byte(nil), source.bodyRaw...), envelopeRaw: fixtureJSON(t, envelope)}
	writeFixtureFiles(t, name, derived, fixtureMetadata{
		Source: "derived_rejection", DerivedFrom: "normal_observed", MutationField: mutationField,
	}, omitBody)
}

func fixtureMutationFields(before, after map[string]any, prefix string) []string {
	keys := make(map[string]struct{}, len(before)+len(after))
	for key := range before {
		keys[key] = struct{}{}
	}
	for key := range after {
		keys[key] = struct{}{}
	}
	var changed []string
	for key := range keys {
		path := key
		if prefix != "" {
			path = prefix + "." + key
		}
		beforeMap, beforeIsMap := before[key].(map[string]any)
		afterMap, afterIsMap := after[key].(map[string]any)
		if beforeIsMap && afterIsMap {
			changed = append(changed, fixtureMutationFields(beforeMap, afterMap, path)...)
			continue
		}
		if !reflect.DeepEqual(before[key], after[key]) {
			changed = append(changed, path)
		}
	}
	sort.Strings(changed)
	return changed
}

func generateN17Fixtures(t *testing.T) {
	base := fixturePublisher(t, nil)
	writePublisherFixture(t, "normal_observed", base)
	writeDerivedRejectionFixture(t, "old_schema", "receipt.schema_version", base, false, func(envelope map[string]any) {
		envelope["receipt"].(map[string]any)["schema_version"] = 0
	})
	writeDerivedRejectionFixture(t, "old_contract", "contract_sha256", base, false, func(envelope map[string]any) {
		envelope["contract_sha256"] = differentFixtureSHA(n17WriterReceiptContractSHA256)
	})
	writeDerivedRejectionFixture(t, "unversioned", "receipt.producer_revision", base, false, func(envelope map[string]any) {
		envelope["receipt"].(map[string]any)["producer_revision"] = "unversioned"
	})
	writeDerivedRejectionFixture(t, "retired", "outcome", base, false, func(envelope map[string]any) { envelope["outcome"] = "rejected_retired" })
	writeDerivedRejectionFixture(t, "unsupported_index", "receipt.source_kind", base, false, func(envelope map[string]any) {
		envelope["receipt"].(map[string]any)["source_kind"] = "index"
	})
	writeDerivedRejectionFixture(t, "partial_capture", "receipt.whole_byte_count", base, false, func(envelope map[string]any) {
		envelope["receipt"].(map[string]any)["whole_byte_count"] = 1
	})
	writeDerivedRejectionFixture(t, "missing_digest", "receipt.shared_file_sha256", base, false, func(envelope map[string]any) {
		receipt := envelope["receipt"].(map[string]any)
		receipt["shared_file_sha256"] = differentFixtureSHA(receipt["shared_file_sha256"].(string))
	})
	writeDerivedRejectionFixture(t, "missing_identity", "receipt.stream_generation", base, false, func(envelope map[string]any) {
		envelope["receipt"].(map[string]any)["stream_generation"] = ""
	})
	writeDerivedRejectionFixture(t, "missing_revision", "receipt.store_revision", base, false, func(envelope map[string]any) {
		envelope["receipt"].(map[string]any)["store_revision"] = nil
	})
	writeDerivedRejectionFixture(t, "missing_file", "$file.writer-receipt.body.json", base, true, nil)
	writeDerivedRejectionFixture(t, "stale", "heartbeat_at", base, false, func(envelope map[string]any) { envelope["heartbeat_at"] = "2026-09-19T23:00:00Z" })
	writeDerivedRejectionFixture(t, "outcome_authority_unavailable", "outcome", base, false, func(envelope map[string]any) { envelope["outcome"] = "authority_unavailable" })
	writeDerivedRejectionFixture(t, "outcome_commit_unknown", "outcome", base, false, func(envelope map[string]any) { envelope["outcome"] = "commit_unknown" })
	writeDerivedRejectionFixture(t, "rollback_tombstone", "outcome", base, false, func(envelope map[string]any) { envelope["outcome"] = "retired_by_rollback" })

	generated := fixturePublisher(t, func(p *n17ReceiptPublisher) {
		appendFixtureFlush(p, 11, fixtureOwner, "filler", 12, WriterAccepted)
	})
	writePublisherFixture(t, "generated_filler", generated)

	applied := false
	for _, scenario := range []struct {
		name, stage string
		outcome     WriterCommitOutcome
		applied     *bool
	}{
		{"tick_commit_unknown", "tick_commit", WriterCommitUnknown, &applied},
		{"tick_authority_unavailable", "tick_commit", WriterAuthorityUnavailable, &applied},
		{"retired_fenced", "flush", WriterRejectedRetired, nil},
		{"flush_commit_unknown", "flush", WriterCommitUnknown, nil},
		{"flush_authority_unavailable", "flush", WriterAuthorityUnavailable, nil},
	} {
		files := fixturePublisher(t, func(p *n17ReceiptPublisher) {
			appendFixtureFailure(p, 11, fixtureOwner, scenario.stage, scenario.outcome, scenario.applied)
		})
		writePublisherFixture(t, scenario.name, files)
	}
	multipleFailure := fixturePublisher(t, func(p *n17ReceiptPublisher) {
		appendFixtureFailure(p, 11, fixtureOwner, "tick_commit", WriterCommitUnknown, &applied)
		appendFixtureFailure(p, 12, fixtureOwner, "flush", WriterRejectedRetired, nil)
	})
	writePublisherFixture(t, "multiple_failure_priority", multipleFailure)

	unboundLedger := n17TestLedger(false)
	unbound := fixturePublisherWithLedger(t, unboundLedger, nil)
	writePublisherFixture(t, "unbound_owner", unbound)

	overflow := fixturePublisher(t, func(p *n17ReceiptPublisher) {
		appendFixtureFlush(p, 11, fixtureOwner, "observed", 12, WriterAccepted)
		p.pendingEntries = writerReceiptBacklogEntries
		p.appendEvent("change", 11, n17ReceiptChange{PublicationRevision: 11, Kind: "activate", OwnerID: fixtureOwner, ActivationOutcome: WriterAccepted, At: p.now().UTC().Format(time.RFC3339Nano)})
	})
	writePublisherFixture(t, "backlog_overflow", overflow)
	backlog := fixturePublisher(t, func(p *n17ReceiptPublisher) {
		for revision := uint64(11); p.pendingBytes < 5<<20; revision++ {
			p.appendEvent("change", revision, n17ReceiptChange{PublicationRevision: revision, Kind: "activate", OwnerID: fixtureOwner, ActivationOutcome: WriterAccepted, At: p.now().UTC().Format(time.RFC3339Nano)})
		}
		// Keep a matching flush with a revision also covered by the dropped
		// prefix, so marker removal is a meaningful counterfactual.
		appendFixtureFlush(p, 10, fixtureOwner, "observed", 12, WriterAccepted)
	})
	writePublisherFixture(t, "backlog_truncated", backlog)
	logTruncated := fixturePublisher(t, func(p *n17ReceiptPublisher) {
		if err := p.PublishNow(); err != nil {
			t.Fatal(err)
		}
		for revision := uint64(11); p.pendingBytes < 5<<20; revision++ {
			p.appendEvent("change", revision, n17ReceiptChange{PublicationRevision: revision, Kind: "activate", OwnerID: fixtureOwner, ActivationOutcome: WriterAccepted, At: p.now().UTC().Format(time.RFC3339Nano)})
		}
		appendFixtureFlush(p, 10, fixtureOwner, "observed", 12, WriterAccepted)
	})
	writePublisherFixture(t, "log_truncated", logTruncated)

	bootCrash := fixtureRestartPublisher(t)
	writePublisherFixture(t, "boot_crash", bootCrash)
	writePublisherFixture(t, "same_value_different_owner", base)

	epochLedger := n17TestLedger(true)
	epochLedger.PreviousEpochID = pointerString(fixtureEpochOld)
	epochLedger.EpochHistory = []writerEpochRecord{
		{EpochID: fixtureEpochOld, StartedAt: "2026-09-19T00:00:00Z"},
		{EpochID: fixtureEpoch, PreviousEpochID: pointerString(fixtureEpochOld), StartedAt: "2026-09-20T00:00:00Z"},
	}
	epochLedger.Records[0].AuthorityEpochID = fixtureEpochOld
	epochHistory := fixturePublisherWithLedger(t, epochLedger, nil)
	writePublisherFixture(t, "epoch_historical", epochHistory)
	reversedLedger := epochLedger
	reversedLedger.EpochHistory = []writerEpochRecord{epochLedger.EpochHistory[1], epochLedger.EpochHistory[0]}
	reversed := fixturePublisherWithLedger(t, reversedLedger, nil)
	writePublisherFixture(t, "epoch_reversed", reversed)
	cutLedger := epochLedger
	cutParent := "88888888-8888-4888-8888-888888888888"
	cutLedger.PreviousEpochID = pointerString(cutParent)
	cutLedger.EpochHistory = []writerEpochRecord{{EpochID: fixtureEpoch, PreviousEpochID: pointerString(cutParent), StartedAt: "2026-09-20T00:00:00Z"}}
	cut := fixturePublisherWithLedger(t, cutLedger, nil)
	writePublisherFixture(t, "epoch_history_truncated", cut)

	newOwner := fixturePublisher(t, func(p *n17ReceiptPublisher) {
		appendFixtureFailure(p, 11, fixtureOwner, "flush", WriterRejectedRetired, nil)
		appendFixtureFlush(p, 12, fixtureOwnerNext, "observed", 12, WriterAccepted)
	})
	writePublisherFixture(t, "retired_old_new_success", newOwner)

	zeroObserved := fixturePublisher(t, func(p *n17ReceiptPublisher) {
		appendFixtureFlush(p, 11, fixtureOwner, "observed", 0, WriterAccepted)
	})
	writePublisherFixture(t, "zero_volume_observed", zeroObserved)
	zeroFiller := fixturePublisher(t, func(p *n17ReceiptPublisher) {
		appendFixtureFlush(p, 11, fixtureOwner, "filler", 0, WriterAccepted)
	})
	writePublisherFixture(t, "zero_volume_filler", zeroFiller)
	writeDerivedRejectionFixture(t, "identity_mismatch", "authority_epoch_id", base, false, func(envelope map[string]any) {
		envelope["authority_epoch_id"] = fixtureEpochOld
	})
	manifest := n17FixtureManifest(t)
	if err := os.WriteFile(filepath.Join(fixtureRoot(), "SHA256SUMS"), manifest, 0o644); err != nil {
		t.Fatal(err)
	}
}

func n17FixtureManifest(t *testing.T) []byte {
	t.Helper()
	entries, err := os.ReadDir(fixtureRoot())
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		for _, name := range []string{writerReceiptBodyName, writerReceiptEnvelopeName, fixtureMetadataName} {
			relative := filepath.ToSlash(filepath.Join(entry.Name(), name))
			raw, err := os.ReadFile(filepath.Join(fixtureRoot(), relative))
			if os.IsNotExist(err) && entry.Name() == "missing_file" && name == writerReceiptBodyName {
				continue
			}
			if err != nil {
				t.Fatal(err)
			}
			digest := sha256.Sum256(raw)
			lines = append(lines, hex.EncodeToString(digest[:])+"  "+relative)
		}
	}
	sort.Strings(lines)
	var output bytes.Buffer
	for _, line := range lines {
		output.WriteString(line)
		output.WriteByte('\n')
	}
	return output.Bytes()
}

func TestN17WriterReceiptRoundTripFixtures(t *testing.T) {
	if os.Getenv("UPDATE_N17_FIXTURES") == "1" {
		generateN17Fixtures(t)
	}
	entries, err := os.ReadDir(fixtureRoot())
	if err != nil {
		t.Fatal(err)
	}
	directoryCount := 0
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		directoryCount++
		for _, name := range []string{writerReceiptBodyName, writerReceiptEnvelopeName, fixtureMetadataName} {
			if entry.Name() == "missing_file" && name == writerReceiptBodyName {
				if _, err := os.Stat(filepath.Join(fixtureRoot(), entry.Name(), name)); !os.IsNotExist(err) {
					t.Fatalf("fixture %s/%s should be absent: %v", entry.Name(), name, err)
				}
				continue
			}
			if info, err := os.Stat(filepath.Join(fixtureRoot(), entry.Name(), name)); err != nil || info.Size() == 0 {
				t.Fatalf("fixture %s/%s missing or empty: %v", entry.Name(), name, err)
			}
		}
		metadataRaw, err := os.ReadFile(filepath.Join(fixtureRoot(), entry.Name(), fixtureMetadataName))
		if err != nil {
			t.Fatal(err)
		}
		var metadata fixtureMetadata
		if err := json.Unmarshal(metadataRaw, &metadata); err != nil {
			t.Fatal(err)
		}
		if metadata.Source == "derived_rejection" {
			if metadata.DerivedFrom != "normal_observed" || metadata.MutationField == "" {
				t.Fatalf("derived fixture %s lacks mutation provenance: %+v", entry.Name(), metadata)
			}
		} else if metadata.Source != "publisher" || metadata.DerivedFrom != "" || metadata.MutationField != "" {
			t.Fatalf("publisher fixture %s has invalid provenance: %+v", entry.Name(), metadata)
		}
	}
	if directoryCount != 35 {
		t.Fatalf("fixture case count=%d want=35", directoryCount)
	}
	wantManifest := n17FixtureManifest(t)
	gotManifest, err := os.ReadFile(filepath.Join(fixtureRoot(), "SHA256SUMS"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotManifest, wantManifest) {
		t.Fatal("fixture SHA256SUMS is stale; run UPDATE_N17_FIXTURES=1")
	}
}
