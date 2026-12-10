package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	portfoliomodel "github.com/koreainvestment/open-trading-api/api-gateway-go/portfolio"
	pricingmodel "github.com/koreainvestment/open-trading-api/api-gateway-go/pricing"
)

func rotationOpsFixture(t *testing.T) (*Deps, []byte, []byte, []portfoliomodel.AccountRefMapping, portfoliomodel.RotationGeneration) {
	t.Helper()
	deps, _, oldRef := pricingFixtureDeps(t)
	oldKey := []byte("0123456789abcdef0123456789abcdef")
	newKey := []byte("fedcba9876543210fedcba9876543210")
	if want := portfoliomodel.OpaqueAccountRef(oldKey, "kiwoom", "fixture-account"); oldRef != want {
		t.Fatalf("fixture ref=%s want=%s", oldRef, want)
	}
	if _, err := deps.PricingSettings.SavePatch(oldRef, "kiwoom", "kiwoom.kr.stock.krx", map[string]string{"/notional_rate": "0.0003"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	logicalDate := portfoliomodel.SnapshotLogicalDateAt(now)
	triplet := []portfoliomodel.Snapshot{}
	for _, snapshotScope := range portfoliomodel.SnapshotScopes {
		row := portfoliomodel.Snapshot{
			SchemaVersion: portfoliomodel.SchemaVersion, Broker: "kiwoom", AccountRef: oldRef, Scope: snapshotScope,
			LogicalDate: logicalDate, TS: now, AsOf: now, NAVKRW: finitePortfolioPointer(1_000_000),
			NAVBasis: portfoliomodel.NAVBasisCorrectedGross, CashFlows: []portfoliomodel.CashFlow{},
			ExchangeRate: &portfoliomodel.ExchangeRate{MidRate: 1400}, AdjustmentStatus: "adjusted",
		}
		triplet = append(triplet, row)
	}
	if _, err := deps.PortfolioSnapshots.CaptureTriplet(triplet); err != nil {
		t.Fatal(err)
	}
	cache, ok := deps.PortfolioRefresh.Latest()
	if !ok {
		t.Fatal("fixture overview cache is missing")
	}
	plan := portfoliomodel.EvaluationPlan{LogicalDate: logicalDate, Status: "manual", Eligible: true}
	captured, err := deps.PortfolioSnapshots.CaptureDay(cache, plan, portfoliomodel.ExchangeRate{}, []string{"kiwoom"}, now)
	if err != nil || captured.Day.Status != "complete" {
		t.Fatalf("capture day status=%s err=%v", captured.Day.Status, err)
	}
	auditPath := filepath.Join(deps.DataRoot, "audit", "operator-ledger-rotation.jsonl")
	if err := os.MkdirAll(filepath.Dir(auditPath), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(auditPath, []byte("{\"fixture\":\"audit\"}\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	manifest, err := portfoliomodel.ScanSourceManifest(deps.DataRoot)
	if err != nil {
		t.Fatal(err)
	}
	mappings, err := portfoliomodel.BuildRotationMappings(oldKey, newKey, []portfoliomodel.AccountIdentityMapping{{Broker: "kiwoom", OldIdentity: "fixture-account"}}, manifest)
	if err != nil || len(mappings) != 1 {
		t.Fatalf("mappings=%#v err=%v", mappings, err)
	}
	candidate := portfoliomodel.RotationGeneration{
		ID: "gen-verify-candidate", KeySelector: "rot-fixture", KeyFingerprint: pricingmodel.KeyFingerprint(newKey),
		SourceManifestHash: manifest.SourceManifestHash,
	}
	return deps, oldKey, newKey, mappings, candidate
}

func prepareCandidateForTest(t *testing.T, deps *Deps, mappings []portfoliomodel.AccountRefMapping, candidate portfoliomodel.RotationGeneration) string {
	t.Helper()
	candidateRoot := filepath.Join(deps.DataRoot, "portfolio", "generations", candidate.ID)
	if _, err := portfoliomodel.PreparePortfolioGeneration(deps.DataRoot, candidateRoot, mappings, candidate); err != nil {
		t.Fatal(err)
	}
	pricingMappings := map[string]string{}
	for _, mapping := range mappings {
		pricingMappings[mapping.OldRef] = mapping.NewRef
	}
	if err := pricingmodel.PrepareGeneration(deps.DataRoot, candidateRoot, pricingMappings, candidate.ID, candidate.KeySelector, candidate.KeyFingerprint, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if err := prepareAuditGeneration(deps.DataRoot, candidateRoot); err != nil {
		t.Fatal(err)
	}
	return candidateRoot
}

func publishPointerForTest(t *testing.T, deps *Deps, candidate portfoliomodel.RotationGeneration) {
	t.Helper()
	manifest, err := portfoliomodel.ScanSourceManifest(deps.DataRoot)
	if err != nil {
		t.Fatal(err)
	}
	old := portfoliomodel.RotationGeneration{
		ID: "gen-publish-source", KeySelector: "startup", KeyFingerprint: deps.PricingSettings.KeyFingerprint(),
		SourceManifestHash: manifest.SourceManifestHash,
	}
	rotationRoot := filepath.Join(deps.DataRoot, "portfolio", "rotation")
	rotation, err := portfoliomodel.OpenAccountRefRotation(rotationRoot, old, candidate)
	if err != nil {
		t.Fatal(err)
	}
	for step := 0; step < 4; step++ {
		if err := rotation.Advance(); err != nil {
			t.Fatal(err)
		}
	}
	if err := rotation.Close(); err != nil {
		t.Fatal(err)
	}
}

func writeKeyFile(t *testing.T, directory string, key []byte) string {
	t.Helper()
	path := filepath.Join(directory, "portfolio-account-hmac-key")
	if err := os.WriteFile(path, key, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRotationVerifyComparesEverySurfaceAndReportsNoSecrets(t *testing.T) {
	deps, oldKey, newKey, mappings, candidate := rotationOpsFixture(t)
	candidateRoot := prepareCandidateForTest(t, deps, mappings, candidate)
	contractPath, err := filepath.Abs("../../contracts/cost-pricing-defaults.json")
	if err != nil {
		t.Fatal(err)
	}
	report, err := VerifyPortfolioKeyRotation(deps.DataRoot, candidateRoot, deps.DataRoot, contractPath, oldKey, newKey, mappings)
	if err != nil || !report.OK {
		t.Fatalf("report=%#v err=%v", report, err)
	}
	if len(report.Checks) < 9 {
		t.Fatalf("checks=%#v", report.Checks)
	}
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range [][]byte{oldKey, newKey, []byte("fixture-account")} {
		if bytes.Contains(raw, secret) {
			t.Fatalf("verification report leaked secret material")
		}
	}

	// A candidate-only snapshot date must fail closed.
	store := portfoliomodel.NewStore(candidateRoot)
	history, err := store.History("kiwoom", mappings[0].NewRef, "global")
	if err != nil || len(history) != 1 {
		t.Fatalf("history=%#v err=%v", history, err)
	}
	tampered := history[0]
	tampered.LogicalDate = "2099-01-03"
	tampered.NAVKRW = finitePortfolioPointer(9_999_999)
	if _, _, err := store.Write(tampered); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyPortfolioKeyRotation(deps.DataRoot, candidateRoot, deps.DataRoot, contractPath, oldKey, newKey, mappings); err == nil {
		t.Fatal("tampered candidate passed verification")
	}
}

func TestConfigurePortfolioBindsActiveGenerationAndLocksWritesOnKeyMismatch(t *testing.T) {
	deps, oldKey, newKey, mappings, candidate := rotationOpsFixture(t)
	contractPath, err := filepath.Abs("../../contracts/cost-pricing-defaults.json")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PRICING_CONTRACT_FILE", contractPath)
	candidateRoot := prepareCandidateForTest(t, deps, mappings, candidate)
	publishPointerForTest(t, deps, candidate)

	keyDir := t.TempDir()
	newKeyFile := writeKeyFile(t, keyDir, newKey)
	if err := ConfigurePortfolio(deps, newKeyFile); err != nil {
		t.Fatal(err)
	}
	handle, release, err := deps.PortfolioGeneration.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if handle.DataRoot != candidateRoot || handle.Generation.ID != candidate.ID {
		t.Fatalf("active root=%s generation=%s", handle.DataRoot, handle.Generation.ID)
	}
	release()
	if _, err := portfoliomodel.AcquireRuntimeLockExclusive(filepath.Join(deps.DataRoot, "portfolio", "rotation")); err == nil {
		t.Fatal("offline writer acquired the lock while the gateway held it")
	}
	if err := deps.PortfolioGeneration.CheckGeneration(candidate.ID); err != nil {
		t.Fatalf("matching key was locked: %v", err)
	}
	if err := deps.PortfolioGeneration.Close(); err != nil {
		t.Fatal(err)
	}
	exclusive, err := portfoliomodel.AcquireRuntimeLockExclusive(filepath.Join(deps.DataRoot, "portfolio", "rotation"))
	if err != nil {
		t.Fatalf("runtime lock was not released: %v", err)
	}
	_ = portfoliomodel.ReleaseFileLock(exclusive)

	oldKeyFile := filepath.Join(keyDir, "old-key")
	if err := os.WriteFile(oldKeyFile, oldKey, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ConfigurePortfolio(deps, oldKeyFile); err != nil {
		t.Fatal(err)
	}
	defer deps.PortfolioGeneration.Close()
	if err := deps.PortfolioGeneration.CheckGeneration(candidate.ID); !errors.Is(err, pricingmodel.ErrKeyFingerprintMismatch) {
		t.Fatalf("wrong key was not locked: %v", err)
	}
	snapshot := portfoliomodel.Snapshot{
		SchemaVersion: portfoliomodel.SchemaVersion, Broker: "kiwoom", AccountRef: mappings[0].NewRef, Scope: "global",
		LogicalDate: "2099-01-02", TS: time.Now().UTC(), AsOf: time.Now().UTC(), NAVKRW: finitePortfolioPointer(1),
		NAVBasis: portfoliomodel.NAVBasisCorrectedGross, CashFlows: []portfoliomodel.CashFlow{}, AdjustmentStatus: "adjusted",
	}
	if _, _, err := deps.PortfolioSnapshots.Write(snapshot); !errors.Is(err, pricingmodel.ErrKeyFingerprintMismatch) {
		t.Fatalf("locked snapshot write was admitted: %v", err)
	}
	if _, err := deps.PortfolioSnapshots.History("kiwoom", mappings[0].NewRef, "global"); err != nil {
		t.Fatalf("read path was blocked: %v", err)
	}

	if err := deps.PortfolioGeneration.Close(); err != nil {
		t.Fatal(err)
	}
	deps.PortfolioGeneration = nil
	pointerPath := filepath.Join(deps.DataRoot, "portfolio", "rotation", "active-generation.json")
	if err := os.WriteFile(pointerPath, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ConfigurePortfolio(deps, newKeyFile); err == nil {
		_ = deps.PortfolioGeneration.Close()
		t.Fatal("damaged pointer fell back to the pre-rotation root")
	}
}
