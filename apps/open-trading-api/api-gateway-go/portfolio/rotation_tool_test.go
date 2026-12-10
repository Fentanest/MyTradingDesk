package portfolio

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var (
	rotationToolOldKey = []byte("rotation-tool-old-key-000000000000")
	rotationToolNewKey = []byte("rotation-tool-new-key-000000000000")
)

func TestRotationToolGenerationIDRejectsPathEscapes(t *testing.T) {
	for _, id := range []string{"old", "candidate", "forward-2", "restart-old", "gen-20261210T000000Z-abcdef12-12345678"} {
		if !validGenerationID(id) {
			t.Fatalf("valid id rejected: %s", id)
		}
	}
	for _, id := range []string{"", ".", "..", "../x", "a/b", `a\b`, string(make([]byte, 129))} {
		if validGenerationID(id) {
			t.Fatalf("unsafe id accepted: %q", id)
		}
	}
	now := time.Date(2026, 12, 10, 1, 2, 3, 0, time.UTC)
	id, err := NewGenerationID(now, "sha256:0123456789abcdef0123456789abcdef")
	if err != nil || !validGenerationID(id) || !strings.HasPrefix(id, "gen-20261210T010203Z-") || !strings.HasSuffix(id, "-01234567") {
		t.Fatalf("id=%q err=%v", id, err)
	}
	second, err := NewGenerationID(now, "sha256:0123456789abcdef0123456789abcdef")
	if err != nil || second == id {
		t.Fatalf("generation id is not unique: %q %q err=%v", id, second, err)
	}
	if _, err := NewGenerationID(now, "sha256:short"); err == nil {
		t.Fatal("short fingerprint accepted")
	}
}

func TestRotationToolRuntimeLockSharedExclusiveAndProbe(t *testing.T) {
	root := filepath.Join(t.TempDir(), "rotation")
	shared, err := AcquireRuntimeLockShared(root)
	if err != nil {
		t.Fatal(err)
	}
	held, err := ProbeRuntimeLockHeld(root)
	if err != nil || !held {
		t.Fatalf("probe held=%v err=%v", held, err)
	}
	if _, err := AcquireRuntimeLockExclusive(root); err == nil {
		t.Fatal("exclusive lock accepted while a shared holder runs")
	}
	if err := ReleaseFileLock(shared); err != nil {
		t.Fatal(err)
	}
	held, err = ProbeRuntimeLockHeld(root)
	if err != nil || held {
		t.Fatalf("probe after release held=%v err=%v", held, err)
	}
	exclusive, err := AcquireRuntimeLockExclusive(root)
	if err != nil {
		t.Fatal(err)
	}
	_ = ReleaseFileLock(exclusive)
}

func TestRotationToolResumeKeepsPrePublishPointerAndAbortDiscardsOnlyThatRound(t *testing.T) {
	root := t.TempDir()
	old, candidate := n14GGeneration("old"), n14GGeneration("candidate")
	rotation, err := OpenAccountRefRotation(root, old, candidate)
	if err != nil {
		t.Fatal(err)
	}
	if err := rotation.Advance(); err != nil {
		t.Fatal(err)
	}
	// The previous active generation remains the pointer until publication.
	if err := durableJSON(filepath.Join(root, "active-generation.json"), ActiveGenerationPointer{SchemaVersion: 1, RotationGeneration: old}); err != nil {
		t.Fatal(err)
	}
	if err := rotation.Close(); err != nil {
		t.Fatal(err)
	}
	resumed, err := ResumeAccountRefRotation(root)
	if err != nil || resumed.State().Phase != RotationCopying {
		t.Fatalf("resume phase=%s err=%v", resumed.State().Phase, err)
	}
	_ = resumed.Close()
	aborted, err := AbortAccountRefRotation(root)
	if err != nil || aborted.Phase != RotationCopying {
		t.Fatalf("abort=%#v err=%v", aborted, err)
	}
	pointer, err := ReadActiveGenerationPointer(root)
	if err != nil || pointer.ID != old.ID {
		t.Fatalf("pointer=%#v err=%v", pointer, err)
	}
	if _, err := os.Stat(filepath.Join(root, "rotation-state.json")); !os.IsNotExist(err) {
		t.Fatalf("aborted rotation state remained: %v", err)
	}
}

func TestRotationToolPublishedRotationArchivesAndRefusesAbort(t *testing.T) {
	root := t.TempDir()
	old, candidate := n14GGeneration("old"), n14GGeneration("candidate")
	rotation, err := OpenAccountRefRotation(root, old, candidate)
	if err != nil {
		t.Fatal(err)
	}
	for step := 0; step < 4; step++ {
		if err := rotation.Advance(); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := AbortAccountRefRotation(root); err == nil {
		_ = rotation.Close()
		t.Fatal("abort accepted a published rotation")
	}
	_ = rotation.Close()

	next := n14GGeneration("next")
	if _, err := OpenAccountRefRotationWithOptions(root, candidate, next, RotationOpenOptions{ArchiveCompleted: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "history", candidate.ID+".state.json")); err != nil {
		t.Fatalf("completed rotation was not archived: %v", err)
	}
}

func TestRotationToolSameKeyRemapIsOptIn(t *testing.T) {
	root := t.TempDir()
	old := n14GGeneration("old")
	sameKey := old
	sameKey.ID = "same-key"
	if _, err := OpenAccountRefRotation(root, old, sameKey); err == nil {
		t.Fatal("same key accepted by the historical open contract")
	}
	rotation, err := OpenAccountRefRotationWithOptions(root, old, sameKey, RotationOpenOptions{AllowSameKeyForRemap: true})
	if err != nil {
		t.Fatal(err)
	}
	_ = rotation.Close()
}

func TestRotationToolScanSourceManifestMergesSurfacesAndRejectsBrokerConflict(t *testing.T) {
	root := t.TempDir()
	store := NewStore(root)
	snapshot := twrSnapshot("2026-09-03", 1_000)
	snapshot.Broker, snapshot.AccountRef = "kis", OpaqueAccountRef(rotationToolOldKey, "kis", "fixture-A")
	if _, _, err := store.Write(snapshot); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	overviewStore := NewOverviewStore(root)
	if err := overviewStore.Write(OverviewCache{SchemaVersion: SchemaVersion, Mode: RefreshFastBalance, StartedAt: now, CompletedAt: now, NextRefreshAt: now.Add(time.Hour), Overview: Overview{SchemaVersion: SchemaVersion, AsOf: now, Accounts: []Account{{Broker: "kis", AccountRef: snapshot.AccountRef}}, Errors: []AccountError{}}}); err != nil {
		t.Fatal(err)
	}
	// SaveProfile-only overlay has an empty broker and must inherit the surface broker.
	overlay := `{"schema_version":1,"account_ref":` + jsonQuote(snapshot.AccountRef) + `,"broker":"","overrides":[]}` + "\n"
	overlayPath := filepath.Join(root, "settings", "accounts", snapshot.AccountRef, "cost-pricing-overrides.json")
	if err := os.MkdirAll(filepath.Dir(overlayPath), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(overlayPath, []byte(overlay), 0o640); err != nil {
		t.Fatal(err)
	}
	manifest, err := ScanSourceManifest(root)
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Refs[snapshot.AccountRef] != "kis" || manifest.SourceManifestHash == "" || manifest.SurfaceCounts["snapshots"] == 0 || manifest.SurfaceCounts["overview"] == 0 || manifest.SurfaceCounts["pricing-overrides"] == 0 {
		t.Fatalf("manifest=%#v", manifest)
	}
	// A different known broker on another surface is a conflict.
	conflictPath := filepath.Join(root, "portfolio", "capture-intents", "kiwoom", snapshot.AccountRef, "2026-09-03.json")
	if err := os.MkdirAll(filepath.Dir(conflictPath), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(conflictPath, []byte("{}\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if _, err := ScanSourceManifest(root); err == nil {
		t.Fatal("broker conflict was accepted")
	}
}

func TestRotationToolBuildMappingsRejectsTypoAndKeepsOrphan(t *testing.T) {
	oldRef := OpaqueAccountRef(rotationToolOldKey, "kis", "fixture-A")
	newRef := OpaqueAccountRef(rotationToolNewKey, "kis", "fixture-A")
	orphan := OpaqueAccountRef(rotationToolOldKey, "kiwoom", "fixture-B")
	manifest := SourceManifest{Refs: map[string]string{oldRef: "kis", orphan: "kiwoom"}}
	mappings, err := BuildRotationMappings(rotationToolOldKey, rotationToolNewKey, []AccountIdentityMapping{{Broker: "kis", OldIdentity: "fixture-A"}}, manifest)
	if err != nil {
		t.Fatal(err)
	}
	if len(mappings) != 2 {
		t.Fatalf("mappings=%#v", mappings)
	}
	for _, mapping := range mappings {
		if mapping.OldRef == oldRef && mapping.NewRef != newRef {
			t.Fatal("matching identity did not use the new key")
		}
		if mapping.OldRef == orphan && (!mapping.Orphan || mapping.NewRef != orphan) {
			t.Fatal("orphan ref changed")
		}
	}
	// A configured identity absent from a broker that still has unconfigured refs is a typo.
	if _, err := BuildRotationMappings(rotationToolOldKey, rotationToolNewKey, []AccountIdentityMapping{{Broker: "kis", OldIdentity: "wrong"}}, manifest); err == nil {
		t.Fatal("same-broker remainder accepted a missing identity")
	}
	// Unknown-broker remainders also fail closed.
	manifest.Refs[OpaqueAccountRef(rotationToolOldKey, "toss", "fixture-C")] = ""
	if _, err := BuildRotationMappings(rotationToolOldKey, rotationToolNewKey, []AccountIdentityMapping{{Broker: "ls", OldIdentity: "fixture-D"}}, manifest); err == nil {
		t.Fatal("unknown-broker remainder accepted a missing identity")
	}
}

func TestRotationToolAutomationStateCurrentDayIsRemappedSortedAndPreserved(t *testing.T) {
	source, candidateRoot := t.TempDir(), t.TempDir()
	store := NewStore(source)
	oldRefs := []string{
		OpaqueAccountRef(rotationToolOldKey, "kis", "11112222-01"),
		OpaqueAccountRef(rotationToolOldKey, "kis", "33334444-01"),
	}
	newRefs := []string{
		OpaqueAccountRef(rotationToolNewKey, "kis", "11112222-01"),
		OpaqueAccountRef(rotationToolNewKey, "kis", "33334444-01"),
	}
	mappings := []AccountRefMapping{{OldRef: oldRefs[0], NewRef: newRefs[0], Broker: "kis"}, {OldRef: oldRefs[1], NewRef: newRefs[1], Broker: "kis"}}
	day := CaptureDayState{SchemaVersion: 2, LogicalDate: "2026-09-03", Plan: EvaluationPlan{LogicalDate: "2026-09-03", Status: "ready"}, Status: "complete"}
	inputs := map[string]string{}
	for _, ref := range oldRefs {
		triplet := []Snapshot{}
		for _, scope := range SnapshotScopes {
			row := twrSnapshot("2026-09-03", 1_000)
			row.Broker, row.AccountRef, row.Scope = "kis", ref, scope
			triplet = append(triplet, row)
		}
		captured, err := store.CaptureTriplet(triplet)
		if err != nil {
			t.Fatal(err)
		}
		inputs[ref] = captured.InputGeneration
	}
	// Deliberately reverse the expected order; the copy must restore (Broker, AccountRef) order.
	for index := len(oldRefs) - 1; index >= 0; index-- {
		ref := oldRefs[index]
		day.Expected = append(day.Expected, Registration{Broker: "kis", AccountRef: ref})
		day.Accounts = append(day.Accounts, CaptureAccountState{Registration: Registration{Broker: "kis", AccountRef: ref}, State: "complete", InputGeneration: inputs[ref]})
	}
	_, generation, err := bindRegistration(nil, day.Expected)
	if err != nil {
		t.Fatal(err)
	}
	day.ConfigurationGeneration = generation
	if err := writeCaptureAtomic(filepath.Join(store.dayRoot(), day.LogicalDate+".json"), day); err != nil {
		t.Fatal(err)
	}
	state, err := json.Marshal(map[string]any{
		"schema_version": 2, "current_day": day, "last_success_date": "2026-09-02",
		"result_class": "success", "updated_at": "2026-09-03T00:00:00Z", "custom_keep": "yes",
	})
	if err != nil {
		t.Fatal(err)
	}
	automationRoot := filepath.Join(source, "portfolio", "automation")
	if err := os.WriteFile(filepath.Join(automationRoot, "state.json"), append(state, '\n'), 0o640); err != nil {
		t.Fatal(err)
	}
	ledger := []byte("{\"schema_version\":2,\"phase\":\"result\"}\n")
	if err := os.WriteFile(filepath.Join(automationRoot, "ledger.jsonl"), ledger, 0o640); err != nil {
		t.Fatal(err)
	}
	if _, err := PreparePortfolioGeneration(source, candidateRoot, mappings, n14GGeneration("candidate")); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(candidateRoot, "portfolio", "automation", "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	fields := map[string]json.RawMessage{}
	if err := json.Unmarshal(raw, &fields); err != nil || string(fields["custom_keep"]) != `"yes"` {
		t.Fatalf("state fields=%v err=%v raw=%s", fields, err, raw)
	}
	var copied CaptureDayState
	if err := json.Unmarshal(fields["current_day"], &copied); err != nil {
		t.Fatal(err)
	}
	if len(copied.Expected) != 2 || copied.Expected[0].AccountRef >= copied.Expected[1].AccountRef {
		t.Fatalf("expected not sorted: %#v", copied.Expected)
	}
	for index := range copied.Expected {
		ref := copied.Expected[index].AccountRef
		if ref != newRefs[0] && ref != newRefs[1] {
			t.Fatalf("old ref remained: %s", ref)
		}
		if copied.Accounts[index].AccountRef != ref || copied.Accounts[index].InputGeneration == "" {
			t.Fatalf("account pair/input generation wrong: %#v", copied.Accounts[index])
		}
		// The candidate intent (new ref) must back the written input generation.
		intent, err := readCapture(filepath.Join(candidateRoot, "portfolio", "capture-intents", "kis", ref, copied.LogicalDate+".json"))
		if err != nil || intent.InputGeneration != copied.Accounts[index].InputGeneration {
			t.Fatalf("candidate intent missing for %s: %v", ref, err)
		}
	}
	if _, generation, err := bindRegistration(nil, copied.Expected); err != nil || generation != copied.ConfigurationGeneration {
		t.Fatalf("configuration generation was not recomputed: %s err=%v", copied.ConfigurationGeneration, err)
	}
	copiedLedger, err := os.ReadFile(filepath.Join(candidateRoot, "portfolio", "automation", "ledger.jsonl"))
	if err != nil || !bytes.Equal(copiedLedger, ledger) {
		t.Fatalf("ledger bytes changed: %s err=%v", copiedLedger, err)
	}
}

func TestRotationToolLegacyAliasKeepsPhysicalPathForRepeatRotation(t *testing.T) {
	source, candidate := t.TempDir(), t.TempDir()
	physical, logical := "acct_abcdefghijklmnopqrstuvwx", "acct_ABCDEFGHIJKLMNOPQRSTUVWX"
	raw := []byte(`{"schema_version":1,"broker":"kis","account_ref":"` + physical + `","scope":"global","logical_date":"2026-09-01"}` + "\n")
	path := filepath.Join(source, "portfolio", "snapshots", "kis", physical, "global", "2026-09-01.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o640); err != nil {
		t.Fatal(err)
	}
	manifest := GenerationCopyManifest{SchemaVersion: 1, Generation: n14GGeneration("source"), LegacyAliases: []LegacySnapshotAlias{{Broker: "kis", LogicalRef: logical, PhysicalRef: physical}}}
	if err := durableJSON(filepath.Join(source, "portfolio", generationManifestFilename), manifest); err != nil {
		t.Fatal(err)
	}
	if _, err := PreparePortfolioGeneration(source, candidate, []AccountRefMapping{{OldRef: logical, NewRef: "acct_NEWNEWNEWNEWNEWNEWNEWNEW", Broker: "kis"}}, n14GGeneration("candidate")); err != nil {
		t.Fatal(err)
	}
	copied, err := os.ReadFile(filepath.Join(candidate, "portfolio", "account-ref-generation-manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var candidateManifest GenerationCopyManifest
	if err := json.Unmarshal(copied, &candidateManifest); err != nil || len(candidateManifest.LegacyAliases) != 1 || candidateManifest.LegacyAliases[0].PhysicalRef != physical || candidateManifest.LegacyAliases[0].LogicalRef != "acct_NEWNEWNEWNEWNEWNEWNEWNEW" {
		t.Fatalf("aliases=%#v err=%v", candidateManifest.LegacyAliases, err)
	}
}

func jsonQuote(value string) string {
	raw, _ := json.Marshal(value)
	return string(raw)
}
