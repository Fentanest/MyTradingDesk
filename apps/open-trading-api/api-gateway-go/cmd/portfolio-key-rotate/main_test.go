package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/handlers"
	portfoliomodel "github.com/koreainvestment/open-trading-api/api-gateway-go/portfolio"
	pricingmodel "github.com/koreainvestment/open-trading-api/api-gateway-go/pricing"
)

var (
	cliKey1 = []byte("rotation-cli-fixture-key-A-000000")
	cliKey2 = []byte("rotation-cli-fixture-key-B-111111")
	cliKey3 = []byte("rotation-cli-fixture-key-C-222222")
)

type cliFixture struct {
	root       string
	dataRoot   string
	reports    string
	oldKeyFile string
	newKeyFile string
	mapFile    string
	contract   string
}

func writeJSONFile(t *testing.T, path string, value any, mode os.FileMode) {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	raw = append(raw, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, mode); err != nil {
		t.Fatal(err)
	}
}

func writeSnapshotForCLI(t *testing.T, root string, key []byte, broker, identity, date string) string {
	t.Helper()
	ref := portfoliomodel.OpaqueAccountRef(key, broker, identity)
	now := time.Date(2026, 9, 3, 21, 0, 0, 0, time.UTC)
	store := portfoliomodel.NewStore(root)
	for _, scope := range portfoliomodel.SnapshotScopes {
		nav := 1_000_000.0
		row := portfoliomodel.Snapshot{
			SchemaVersion: portfoliomodel.SchemaVersion, Broker: broker, AccountRef: ref, Scope: scope,
			LogicalDate: date, TS: now, AsOf: now, NAVKRW: &nav,
			NAVBasis: portfoliomodel.NAVBasisCorrectedGross, CashFlows: []portfoliomodel.CashFlow{},
			ExchangeRate: &portfoliomodel.ExchangeRate{MidRate: 1400}, AdjustmentStatus: "adjusted",
		}
		if _, _, err := store.Write(row); err != nil {
			t.Fatal(err)
		}
	}
	return ref
}

func writeLegacyV1ForCLI(t *testing.T, root, broker, ref string) {
	t.Helper()
	raw := []byte(`{"schema_version":1,"broker":"` + broker + `","account_ref":"` + ref + `","scope":"global","logical_date":"2026-09-01","ts":"2026-09-01T21:00:00Z","as_of":"2026-09-01T21:00:00Z","nav_krw":900000}` + "\n")
	path := filepath.Join(root, "portfolio", "snapshots", broker, ref, "global", "2026-09-01.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o640); err != nil {
		t.Fatal(err)
	}
}

func registrationGeneration(t *testing.T, expected []portfoliomodel.Registration) string {
	t.Helper()
	raw, err := json.Marshal(expected)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:])
}

func writeCaptureDayForCLI(t *testing.T, root string, day portfoliomodel.CaptureDayState) {
	t.Helper()
	day.ConfigurationGeneration = registrationGeneration(t, day.Expected)
	writeJSONFile(t, filepath.Join(root, "portfolio", "automation", "days", day.LogicalDate+".json"), day, 0o640)
}

func newCLIFixture(t *testing.T) cliFixture {
	t.Helper()
	root := t.TempDir()
	fixture := cliFixture{
		root: root, dataRoot: filepath.Join(root, "data"), reports: filepath.Join(root, "reports"),
		oldKeyFile: filepath.Join(root, "old-key"), newKeyFile: filepath.Join(root, "new-key"),
		mapFile:  filepath.Join(root, "accounts.json"),
		contract: filepath.Join("..", "..", "..", "contracts", "cost-pricing-defaults.json"),
	}
	if err := os.MkdirAll(fixture.reports, 0o750); err != nil {
		t.Fatal(err)
	}
	for path, key := range map[string][]byte{fixture.oldKeyFile: cliKey1, fixture.newKeyFile: cliKey2} {
		if err := os.WriteFile(path, key, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeJSONFile(t, fixture.mapFile, map[string]any{"accounts": []map[string]string{
		{"broker": "kis", "identity": "11112222-01"},
		{"broker": "kiwoom", "identity": "33334444-01"},
		{"broker": "ls", "identity": "55556666"},
		{"broker": "toss", "identity": "77778888:1"},
	}}, 0o600)

	kisRef := writeSnapshotForCLI(t, fixture.dataRoot, cliKey1, "kis", "11112222-01", "2026-09-03")
	writeSnapshotForCLI(t, fixture.dataRoot, cliKey1, "kiwoom", "33334444-01", "2026-09-03")
	lsRef := writeSnapshotForCLI(t, fixture.dataRoot, cliKey1, "ls", "55556666", "2026-09-03")
	writeSnapshotForCLI(t, fixture.dataRoot, cliKey1, "toss", "77778888:1", "2026-09-03")
	writeLegacyV1ForCLI(t, fixture.dataRoot, "ls", lsRef)
	writeJSONFile(t, filepath.Join(fixture.dataRoot, "audit", "operator-ledger-fixture.jsonl"), map[string]string{"fixture": "audit"}, 0o640)

	now := time.Date(2026, 9, 3, 21, 0, 0, 0, time.UTC)
	accounts := []portfoliomodel.Account{
		{Broker: "kis", AccountRef: kisRef, AsOf: now, ValuationStatus: "complete"},
		{Broker: "kiwoom", AccountRef: portfoliomodel.OpaqueAccountRef(cliKey1, "kiwoom", "33334444-01"), AsOf: now, ValuationStatus: "complete"},
		{Broker: "ls", AccountRef: lsRef, AsOf: now, ValuationStatus: "complete"},
		{Broker: "toss", AccountRef: portfoliomodel.OpaqueAccountRef(cliKey1, "toss", "77778888:1"), AsOf: now, ValuationStatus: "complete"},
	}
	overview := portfoliomodel.NewOverviewStore(fixture.dataRoot)
	if err := overview.Write(portfoliomodel.OverviewCache{SchemaVersion: portfoliomodel.SchemaVersion, Mode: portfoliomodel.RefreshFastBalance, StartedAt: now, CompletedAt: now, NextRefreshAt: now.Add(time.Hour), Overview: portfoliomodel.Overview{SchemaVersion: portfoliomodel.SchemaVersion, AsOf: now, Accounts: accounts, Errors: []portfoliomodel.AccountError{}}}); err != nil {
		t.Fatal(err)
	}
	// SaveProfile-only overlay: empty broker, no other surface, no identity.
	orphanRef := portfoliomodel.OpaqueAccountRef(cliKey1, "orphan", "empty-broker")
	writeJSONFile(t, filepath.Join(fixture.dataRoot, "settings", "accounts", orphanRef, "cost-pricing-overrides.json"),
		map[string]any{"schema_version": 1, "account_ref": orphanRef, "broker": "", "overrides": []any{}}, 0o640)

	partial := portfoliomodel.CaptureDayState{
		SchemaVersion: 2, LogicalDate: "2026-09-05", Status: "partial",
		Expected:  []portfoliomodel.Registration{{Broker: "kis", AccountRef: kisRef}},
		Accounts:  []portfoliomodel.CaptureAccountState{{Registration: portfoliomodel.Registration{Broker: "kis", AccountRef: kisRef}, State: "partial", Reason: "source_unavailable"}},
		Plan:      portfoliomodel.EvaluationPlan{LogicalDate: "2026-09-05", Status: "ready"},
		UpdatedAt: now,
	}
	writeCaptureDayForCLI(t, fixture.dataRoot, partial)
	closed := portfoliomodel.CaptureDayState{
		SchemaVersion: 2, LogicalDate: "2026-09-06", Status: "market_closed",
		Expected: []portfoliomodel.Registration{{Broker: "kis", AccountRef: kisRef}},
		Accounts: []portfoliomodel.CaptureAccountState{{Registration: portfoliomodel.Registration{Broker: "kis", AccountRef: kisRef}, State: "pending"}},
		Plan: portfoliomodel.EvaluationPlan{LogicalDate: "2026-09-06", Status: "closed", Reason: "both_markets_closed", Components: []portfoliomodel.Component{
			{Market: "kr", TradingDate: "2026-09-06", Status: "closed", Holiday: true},
			{Market: "us", TradingDate: "2026-09-06", Status: "closed", Holiday: true},
		}},
		UpdatedAt: now,
	}
	writeCaptureDayForCLI(t, fixture.dataRoot, closed)
	writeJSONFile(t, filepath.Join(fixture.dataRoot, "portfolio", "automation", "state.json"), map[string]any{
		"schema_version": 2, "current_day": partial, "last_success_date": "2026-09-04",
		"result_class": "partial", "updated_at": "2026-09-05T00:00:00Z", "custom_keep": "yes",
	}, 0o640)
	if err := os.WriteFile(filepath.Join(fixture.dataRoot, "portfolio", "automation", "ledger.jsonl"), []byte("{\"schema_version\":2,\"phase\":\"result\"}\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	return fixture
}

func runCLI(t *testing.T, fn func([]string) error, args ...string) error {
	t.Helper()
	return fn(args)
}

func reportPath(fixture cliFixture, name string) string {
	return filepath.Join(fixture.reports, name)
}

func applyArgs(fixture cliFixture, oldKey, newKey, mapFile, report string, allowOrphans bool) []string {
	args := []string{
		"--data-root", fixture.dataRoot,
		"--old-key-file", oldKey,
		"--new-key-file", newKey,
		"--account-map-file", mapFile,
		"--contract-file", fixture.contract,
		"--out-report", reportPath(fixture, report),
	}
	if allowOrphans {
		args = append(args, "--allow-orphans")
	}
	return args
}

func TestRotationCLIEndToEndRotationsRollbackResumeAbortAndLocks(t *testing.T) {
	fixture := newCLIFixture(t)
	keyFile := func(name string, key []byte) string {
		path := filepath.Join(fixture.root, name)
		if err := os.WriteFile(path, key, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	key2 := keyFile("key2", cliKey2)
	key3 := keyFile("key3", cliKey3)
	key1 := fixture.oldKeyFile

	// status/plan
	if err := runCLI(t, runStatus, "--data-root", fixture.dataRoot, "--out-report", reportPath(fixture, "status.json")); err != nil {
		t.Fatal(err)
	}
	if err := runCLI(t, runPlan, "--data-root", fixture.dataRoot, "--old-key-file", key1, "--new-key-file", key2, "--account-map-file", fixture.mapFile, "--contract-file", fixture.contract, "--out-report", reportPath(fixture, "plan.json")); err != nil {
		t.Fatal(err)
	}
	var plan planReport
	readReport(t, reportPath(fixture, "plan.json"), &plan)
	if len(plan.Mappings) != 5 || plan.OrphanCount != 1 {
		t.Fatalf("plan mappings=%#v orphans=%d", plan.Mappings, plan.OrphanCount)
	}

	// First rotation: key1 -> key2.
	if err := runCLI(t, runApply, applyArgs(fixture, key1, key2, fixture.mapFile, "apply1.json", true)...); err != nil {
		t.Fatal(err)
	}
	var apply1 applyReport
	readReport(t, reportPath(fixture, "apply1.json"), &apply1)
	if apply1.Phase != "Published" || !apply1.VerificationOK {
		t.Fatalf("apply1=%#v", apply1)
	}
	if err := runCLI(t, runVerify, applyArgs(fixture, key1, key2, fixture.mapFile, "verify1.json", true)...); err != nil {
		t.Fatal(err)
	}

	// Runtime lock held by the gateway must reject apply/resume/abort.
	shared, err := portfoliomodel.AcquireRuntimeLockShared(rotationRoot(fixture.dataRoot))
	if err != nil {
		t.Fatal(err)
	}
	if err := runCLI(t, runApply, applyArgs(fixture, key2, key3, fixture.mapFile, "apply-locked.json", true)...); err == nil {
		t.Fatal("apply ignored the shared runtime lock")
	}
	if err := runCLI(t, runResume, "--data-root", fixture.dataRoot, "--out-report", reportPath(fixture, "resume-locked.json")); err == nil {
		t.Fatal("resume ignored the shared runtime lock")
	}
	if err := runCLI(t, runAbort, "--data-root", fixture.dataRoot, "--out-report", reportPath(fixture, "abort-locked.json")); err == nil {
		t.Fatal("abort ignored the shared runtime lock")
	}
	if err := portfoliomodel.ReleaseFileLock(shared); err != nil {
		t.Fatal(err)
	}

	// A new account ref after the first rotation changes the manifest hash.
	extraRef := writeSnapshotForCLI(t, filepath.Join(fixture.dataRoot, "portfolio", "generations", apply1.NewGenerationID), cliKey2, "kis", "99990000-01", "2026-09-07")
	if extraRef == "" {
		t.Fatal("extra account ref missing")
	}

	// Second rotation: gen2 -> gen3 must accept the fresh manifest hash and keep v1 aliases.
	if err := runCLI(t, runApply, applyArgs(fixture, key2, key3, fixture.mapFile, "apply2.json", true)...); err != nil {
		t.Fatal(err)
	}
	var apply2 applyReport
	readReport(t, reportPath(fixture, "apply2.json"), &apply2)
	if apply2.Phase != "Published" || !apply2.VerificationOK || apply2.NewGenerationID == apply1.NewGenerationID {
		t.Fatalf("apply2=%#v", apply2)
	}
	expectedH2, err := portfoliomodel.ScanSourceManifest(filepath.Join(fixture.dataRoot, "portfolio", "generations", apply1.NewGenerationID))
	if err != nil {
		t.Fatal(err)
	}
	pointer2, err := portfoliomodel.ReadActiveGenerationPointer(rotationRoot(fixture.dataRoot))
	if err != nil || pointer2.SourceManifestHash != expectedH2.SourceManifestHash {
		t.Fatalf("second rotation recorded a stale manifest hash: pointer=%#v expected=%s err=%v", pointer2, expectedH2.SourceManifestHash, err)
	}
	if err := runCLI(t, runVerify, applyArgs(fixture, key2, key3, fixture.mapFile, "verify2.json", true)...); err != nil {
		t.Fatal(err)
	}

	// Forward rollback: gen3 -> a new generation under key1 (never the old directory).
	if err := runCLI(t, runApply, applyArgs(fixture, key3, key1, fixture.mapFile, "apply3.json", true)...); err != nil {
		t.Fatal(err)
	}
	var apply3 applyReport
	readReport(t, reportPath(fixture, "apply3.json"), &apply3)
	if apply3.Phase != "Published" || apply3.NewGenerationID == apply1.NewGenerationID || apply3.NewGenerationID == apply2.NewGenerationID {
		t.Fatalf("apply3=%#v", apply3)
	}
	if err := runCLI(t, runVerify, applyArgs(fixture, key3, key1, fixture.mapFile, "verify3.json", true)...); err != nil {
		t.Fatal(err)
	}

	// Same-key account-number remap: key1 -> key1 with a changed KIS identity.
	sameKeyMap := filepath.Join(fixture.root, "accounts-same-key.json")
	writeJSONFile(t, sameKeyMap, map[string]any{"accounts": []map[string]string{
		{"broker": "kis", "old_identity": "11112222-01", "new_identity": "99990000-01"},
		{"broker": "kiwoom", "identity": "33334444-01"},
		{"broker": "ls", "identity": "55556666"},
		{"broker": "toss", "identity": "77778888:1"},
	}}, 0o600)
	if err := runCLI(t, runApply, applyArgs(fixture, key1, key1, sameKeyMap, "apply4.json", true)...); err != nil {
		t.Fatal(err)
	}
	var apply4 applyReport
	readReport(t, reportPath(fixture, "apply4.json"), &apply4)
	if apply4.Phase != "Published" || apply4.NewGenerationID == apply3.NewGenerationID {
		t.Fatalf("apply4=%#v", apply4)
	}
	// The changed account now lives under the new identity ref.
	newKISRef := portfoliomodel.OpaqueAccountRef(cliKey1, "kis", "99990000-01")
	history, err := portfoliomodel.NewStore(filepath.Join(fixture.dataRoot, "portfolio", "generations", apply4.NewGenerationID)).History("kis", newKISRef, "global")
	if err != nil || len(history) == 0 {
		t.Fatalf("same-key remapped history=%#v err=%v", history, err)
	}

	// Published rotation cannot be aborted.
	if err := runCLI(t, runAbort, "--data-root", fixture.dataRoot, "--out-report", reportPath(fixture, "abort-published.json")); err == nil {
		t.Fatal("published rotation was aborted")
	}

	// Interrupted unpublished rotation: resume reports, --complete rejects, abort discards only the candidate.
	pointer, err := portfoliomodel.ReadActiveGenerationPointer(rotationRoot(fixture.dataRoot))
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := portfoliomodel.ScanSourceManifest(filepath.Join(fixture.dataRoot, "portfolio", "generations", pointer.ID))
	if err != nil {
		t.Fatal(err)
	}
	interrupted := portfoliomodel.RotationGeneration{
		ID: "gen-cli-interrupted", KeySelector: "rot-interrupted", KeyFingerprint: pricingmodel.KeyFingerprint(cliKey2),
		SourceManifestHash: manifest.SourceManifestHash, AppliedLSN: pointer.AppliedLSN,
	}
	interruptedOld := pointer.RotationGeneration
	interruptedOld.SourceManifestHash = manifest.SourceManifestHash
	rotation, err := portfoliomodel.OpenAccountRefRotationWithOptions(rotationRoot(fixture.dataRoot), interruptedOld, interrupted, portfoliomodel.RotationOpenOptions{ArchiveCompleted: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := rotation.Advance(); err != nil {
		t.Fatal(err)
	}
	if err := rotation.Close(); err != nil {
		t.Fatal(err)
	}
	candidateRoot := filepath.Join(fixture.dataRoot, "portfolio", "generations", interrupted.ID)
	if err := os.MkdirAll(candidateRoot, 0o750); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(candidateRoot, "marker")
	if err := os.WriteFile(marker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runCLI(t, runResume, "--data-root", fixture.dataRoot, "--out-report", reportPath(fixture, "resume.json")); err != nil {
		t.Fatal(err)
	}
	var resume resumeReport
	readReport(t, reportPath(fixture, "resume.json"), &resume)
	if resume.Phase != "Copying" {
		t.Fatalf("resume=%#v", resume)
	}
	if err := runCLI(t, runResume, "--complete", "--data-root", fixture.dataRoot, "--out-report", reportPath(fixture, "resume-complete.json")); err == nil {
		t.Fatal("resume --complete accepted a non-Ready rotation")
	}
	if err := runCLI(t, runAbort, "--data-root", fixture.dataRoot, "--out-report", reportPath(fixture, "abort.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("abort kept the candidate directory: %v", err)
	}
	after, err := portfoliomodel.ReadActiveGenerationPointer(rotationRoot(fixture.dataRoot))
	if err != nil || after.ID != pointer.ID {
		t.Fatalf("abort changed the active pointer: %#v err=%v", after, err)
	}

	// No report or candidate manifest may contain key material or account identities.
	for _, name := range []string{"status.json", "plan.json", "apply1.json", "verify1.json", "apply2.json", "verify2.json", "apply3.json", "verify3.json", "apply4.json", "resume.json", "abort.json"} {
		raw, err := os.ReadFile(reportPath(fixture, name))
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range [][]byte{cliKey1, cliKey2, cliKey3, []byte("11112222-01"), []byte("33334444-01"), []byte("55556666"), []byte("77778888:1")} {
			if bytes.Contains(raw, secret) {
				t.Fatalf("%s leaked secret material", name)
			}
		}
	}
	candidateManifest, err := os.ReadFile(filepath.Join(fixture.dataRoot, "portfolio", "generations", apply4.NewGenerationID, "portfolio", "account-ref-generation-manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range [][]byte{cliKey1, []byte("11112222-01"), []byte("99990000-01")} {
		if bytes.Contains(candidateManifest, secret) {
			t.Fatal("generation manifest leaked account identity or key")
		}
	}
}

func TestRotationCLIReadFingerprintNormalizesLegacyHex(t *testing.T) {
	root := t.TempDir()
	legacy := strings.Repeat("ab", 32)
	writeJSONFile(t, filepath.Join(root, "settings", "pricing-key-fingerprint.json"), map[string]any{"schema_version": 1, "domain": "x", "fingerprint": legacy, "created_at": "2026-01-01T00:00:00Z"}, 0o640)
	metadata, err := readFingerprint(root)
	if err != nil || metadata == nil || metadata.Fingerprint != "sha256:"+legacy {
		t.Fatalf("metadata=%#v err=%v", metadata, err)
	}
}

func readReport(t *testing.T, path string, value any) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, value); err != nil {
		t.Fatalf("report %s: %v", path, err)
	}
}

func TestRotationCLIAppKeyChangeKeepsAccountIdentity(t *testing.T) {
	buildCredentials := func(name, appKey, secret string) string {
		dir := filepath.Join(t.TempDir(), name)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		for file, value := range map[string]string{
			"kis-prod-app":     appKey,
			"kis-prod-sec":     secret,
			"kis-prod-account": "11112222",
		} {
			if err := os.WriteFile(filepath.Join(dir, file), []byte(value), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}
	first, err := collectIdentities(options{credentialsDir: buildCredentials("first", "app-key-one", "secret-one")})
	if err != nil || len(first) != 1 {
		t.Fatalf("first identities=%#v err=%v", first, err)
	}
	second, err := collectIdentities(options{credentialsDir: buildCredentials("second", "app-key-two", "secret-two")})
	if err != nil || len(second) != 1 {
		t.Fatalf("second identities=%#v err=%v", second, err)
	}
	if first[0] != second[0] || first[0].OldIdentity != "11112222-01" {
		t.Fatalf("app key change altered the account identity: %#v %#v", first, second)
	}
	if portfoliomodel.OpaqueAccountRef(cliKey1, first[0].Broker, first[0].OldIdentity) != portfoliomodel.OpaqueAccountRef(cliKey1, second[0].Broker, second[0].OldIdentity) {
		t.Fatal("app key change altered the opaque account ref")
	}
}

func TestRotationCLIResumeReadyRequiresMatchingKeys(t *testing.T) {
	fixture := newCLIFixture(t)
	key2 := filepath.Join(fixture.root, "key2-ready")
	key3 := filepath.Join(fixture.root, "key3-ready")
	for path, key := range map[string][]byte{key2: cliKey2, key3: cliKey3} {
		if err := os.WriteFile(path, key, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := runCLI(t, runApply, applyArgs(fixture, fixture.oldKeyFile, key2, fixture.mapFile, "ready-apply1.json", true)...); err != nil {
		t.Fatal(err)
	}
	pointer, err := portfoliomodel.ReadActiveGenerationPointer(rotationRoot(fixture.dataRoot))
	if err != nil {
		t.Fatal(err)
	}
	activeRoot := filepath.Join(fixture.dataRoot, "portfolio", "generations", pointer.ID)
	manifest, err := portfoliomodel.ScanSourceManifest(activeRoot)
	if err != nil {
		t.Fatal(err)
	}
	identities := []portfoliomodel.AccountIdentityMapping{
		{Broker: "kis", OldIdentity: "11112222-01", NewIdentity: "11112222-01"},
		{Broker: "kiwoom", OldIdentity: "33334444-01", NewIdentity: "33334444-01"},
		{Broker: "ls", OldIdentity: "55556666", NewIdentity: "55556666"},
		{Broker: "toss", OldIdentity: "77778888:1", NewIdentity: "77778888:1"},
	}
	mappings, err := portfoliomodel.BuildRotationMappings(cliKey2, cliKey3, identities, manifest)
	if err != nil {
		t.Fatal(err)
	}
	old := pointer.RotationGeneration
	old.SourceManifestHash = manifest.SourceManifestHash
	candidate := portfoliomodel.RotationGeneration{
		ID: "gen-cli-ready", KeySelector: "rot-ready", KeyFingerprint: pricingmodel.KeyFingerprint(cliKey3),
		SourceManifestHash: manifest.SourceManifestHash, AppliedLSN: old.AppliedLSN,
	}
	rotation, err := portfoliomodel.OpenAccountRefRotationWithOptions(rotationRoot(fixture.dataRoot), old, candidate, portfoliomodel.RotationOpenOptions{ArchiveCompleted: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := rotation.Advance(); err != nil {
		t.Fatal(err)
	}
	candidateRoot := filepath.Join(fixture.dataRoot, "portfolio", "generations", candidate.ID)
	if _, err := portfoliomodel.PreparePortfolioGeneration(activeRoot, candidateRoot, mappings, candidate); err != nil {
		t.Fatal(err)
	}
	pricingMappings := map[string]string{}
	for _, mapping := range mappings {
		pricingMappings[mapping.OldRef] = mapping.NewRef
	}
	if err := pricingmodel.PrepareGeneration(activeRoot, candidateRoot, pricingMappings, candidate.ID, candidate.KeySelector, candidate.KeyFingerprint, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if err := handlers.PrepareAuditGeneration(fixture.dataRoot, candidateRoot); err != nil {
		t.Fatal(err)
	}
	if err := rotation.Advance(); err != nil {
		t.Fatal(err)
	}
	if err := rotation.Advance(); err != nil {
		t.Fatal(err)
	}
	if rotation.State().Phase != portfoliomodel.RotationReady {
		t.Fatalf("prepared phase=%s", rotation.State().Phase)
	}
	if err := rotation.Close(); err != nil {
		t.Fatal(err)
	}

	resumeArgs := func(newKey, report string) []string {
		return []string{"--complete", "--data-root", fixture.dataRoot, "--old-key-file", key2, "--new-key-file", newKey, "--account-map-file", fixture.mapFile, "--contract-file", fixture.contract, "--out-report", reportPath(fixture, report)}
	}
	if err := runCLI(t, runResume, resumeArgs(key2, "ready-wrong.json")...); err == nil {
		t.Fatal("resume --complete accepted a new key that does not match the durable state")
	}
	if err := runCLI(t, runResume, resumeArgs(key3, "ready-complete.json")...); err != nil {
		t.Fatal(err)
	}
	var report resumeReport
	readReport(t, reportPath(fixture, "ready-complete.json"), &report)
	if !report.Completed || report.Phase != "Published" || report.GenerationID != candidate.ID {
		t.Fatalf("resume report=%#v", report)
	}
	after, err := portfoliomodel.ReadActiveGenerationPointer(rotationRoot(fixture.dataRoot))
	if err != nil || after.ID != candidate.ID {
		t.Fatalf("published pointer=%#v err=%v", after, err)
	}
}
