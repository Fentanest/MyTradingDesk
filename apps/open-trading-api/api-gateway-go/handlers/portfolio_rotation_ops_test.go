package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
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
	lockedHandle, releaseLocked, err := deps.PortfolioGeneration.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer releaseLocked()
	lockedNow := time.Now().UTC()
	triplet := []portfoliomodel.Snapshot{}
	for _, snapshotScope := range portfoliomodel.SnapshotScopes {
		row := snapshot
		row.Scope, row.LogicalDate = snapshotScope, "2099-01-04"
		triplet = append(triplet, row)
	}
	if _, err := lockedHandle.Snapshots.CaptureTriplet(triplet); !errors.Is(err, pricingmodel.ErrKeyFingerprintMismatch) {
		t.Fatalf("locked CaptureTriplet was admitted: %v", err)
	}
	if err := lockedHandle.Snapshots.PrepareCaptureDay("2099-01-05", []string{"kiwoom"}, lockedNow); !errors.Is(err, pricingmodel.ErrKeyFingerprintMismatch) {
		t.Fatalf("locked PrepareCaptureDay was admitted: %v", err)
	}
	cache, ok := lockedHandle.Refresh.Latest()
	if !ok {
		t.Fatal("locked fixture overview is missing")
	}
	if err := lockedHandle.Overview.Write(cache); !errors.Is(err, pricingmodel.ErrKeyFingerprintMismatch) {
		t.Fatalf("locked OverviewStore.Write was admitted: %v", err)
	}
	if _, err := lockedHandle.Refresh.RefreshPinned(context.Background(), portfoliomodel.RefreshFastBalance, portfoliomodel.Request{}); !errors.Is(err, pricingmodel.ErrKeyFingerprintMismatch) {
		t.Fatalf("locked RefreshPinned was admitted: %v", err)
	}
	if err := lockedHandle.AutomationStore.writeState(portfolioAutomationState{SchemaVersion: 2, UpdatedAt: lockedNow}); !errors.Is(err, pricingmodel.ErrKeyFingerprintMismatch) {
		t.Fatalf("locked automation state write was admitted: %v", err)
	}
	if err := lockedHandle.AutomationStore.appendLedger(portfolioAutomationLedgerRecord{SchemaVersion: 2, At: lockedNow, LogicalDate: "2099-01-04", Phase: "result", ResultClass: "partial"}); !errors.Is(err, pricingmodel.ErrKeyFingerprintMismatch) {
		t.Fatalf("locked automation ledger write was admitted: %v", err)
	}
	if _, err := lockedHandle.PricingSettings.SavePatch(mappings[0].NewRef, "kiwoom", "kiwoom.kr.stock.krx", map[string]string{"/notional_rate": "0.0002"}); !errors.Is(err, pricingmodel.ErrKeyFingerprintMismatch) {
		t.Fatalf("locked pricing save was admitted: %v", err)
	}
	if _, _, err := lockedHandle.PricingSettings.Read(mappings[0].NewRef); err != nil {
		t.Fatalf("pricing read path was blocked: %v", err)
	}
	if _, err := lockedHandle.Overview.Read(portfoliomodel.RefreshFastBalance); err != nil {
		t.Fatalf("overview read path was blocked: %v", err)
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

func performRequest(t *testing.T, app *fiber.App, method, path, body string) (int, []byte) {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	request := httptest.NewRequest(method, path, reader)
	if body != "" {
		request.Header.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
	}
	response, err := app.Test(request, -1)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, raw
}

func scrubVolatile(value any) {
	switch typed := value.(type) {
	case map[string]any:
		for _, key := range []string{"as_of", "next_refresh_at", "valuation_generation", "holding_generation", "calculated_at", "stale", "recalc_identity", "observed_at", "quoted_at", "next_revaluation_at", "projection_as_of"} {
			delete(typed, key)
		}
		for _, child := range typed {
			scrubVolatile(child)
		}
	case []any:
		for _, child := range typed {
			scrubVolatile(child)
		}
	}
}

func normalizedResponseData(t *testing.T, raw []byte, oldRef, newRef string) map[string]any {
	t.Helper()
	if oldRef != "" && newRef != "" {
		raw = bytes.ReplaceAll(raw, []byte(oldRef), []byte(newRef))
	}
	var envelope struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		t.Fatalf("response envelope: %v body=%s", err, raw)
	}
	scrubVolatile(envelope.Data)
	return envelope.Data
}

func TestRotationRoutesKeepPerformancePricingAndScheduleAcrossNewKey(t *testing.T) {
	deps, _, newKey, mappings, candidate := rotationOpsFixture(t)
	control, _ := newTestOperatorControl(t)
	deps.Operator = control
	app := fiber.New()
	RegisterPortfolioPublic(app.Group("/api/portfolio"), deps)
	RegisterPortfolio(app.Group("/api/portfolio", control.RequireOperator), deps)
	oldRef, newRef := mappings[0].OldRef, mappings[0].NewRef
	type endpoint struct {
		name, path, body string
	}
	preEndpoints := []endpoint{
		{name: "performance", path: "/api/portfolio/performance"},
		{name: "public", path: "/api/portfolio/public-performance"},
		{name: "pricing", path: "/api/portfolio/pricing/settings?account_ref=" + oldRef},
		{name: "projection", path: "/api/portfolio/projection", body: `{"account_ref":"` + oldRef + `","venue_axis":"KRX","prices":[]}`},
		{name: "schedule", path: "/api/portfolio/pricing/order-schedule?broker=kiwoom&market=kr&symbols=005930"},
	}
	before := map[string]map[string]any{}
	for _, item := range preEndpoints {
		status, raw := performRequest(t, app, http.MethodGet, item.path, "")
		if item.body != "" {
			status, raw = performRequest(t, app, http.MethodPost, item.path, item.body)
		}
		if status != http.StatusOK {
			t.Fatalf("pre %s status=%d body=%s", item.name, status, raw)
		}
		before[item.name] = normalizedResponseData(t, raw, oldRef, newRef)
		if item.name == "pricing" && before[item.name]["writes_locked"] != false {
			t.Fatalf("pre pricing writes_locked=%v", before[item.name]["writes_locked"])
		}
	}

	contractPath, err := filepath.Abs("../../contracts/cost-pricing-defaults.json")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PRICING_CONTRACT_FILE", contractPath)
	prepareCandidateForTest(t, deps, mappings, candidate)
	publishPointerForTest(t, deps, candidate)
	keyFile := writeKeyFile(t, t.TempDir(), newKey)
	if err := ConfigurePortfolio(deps, keyFile); err != nil {
		t.Fatal(err)
	}
	defer deps.PortfolioGeneration.Close()

	postEndpoints := []endpoint{
		{name: "performance", path: "/api/portfolio/performance"},
		{name: "public", path: "/api/portfolio/public-performance"},
		{name: "pricing", path: "/api/portfolio/pricing/settings?account_ref=" + newRef},
		{name: "projection", path: "/api/portfolio/projection", body: `{"account_ref":"` + newRef + `","venue_axis":"KRX","prices":[]}`},
		{name: "schedule", path: "/api/portfolio/pricing/order-schedule?broker=kiwoom&market=kr&symbols=005930"},
	}
	for _, item := range postEndpoints {
		status, raw := performRequest(t, app, http.MethodGet, item.path, "")
		if item.body != "" {
			status, raw = performRequest(t, app, http.MethodPost, item.path, item.body)
		}
		if status != http.StatusOK {
			t.Fatalf("post %s status=%d body=%s", item.name, status, raw)
		}
		after := normalizedResponseData(t, raw, oldRef, newRef)
		if !reflect.DeepEqual(before[item.name], after) {
			t.Fatalf("%s differs across rotation:\nbefore=%#v\nafter=%#v", item.name, before[item.name], after)
		}
		if item.name == "pricing" && after["writes_locked"] != false {
			t.Fatalf("post pricing writes_locked=%v", after["writes_locked"])
		}
	}

	// A write on the new key must be accepted (writes_locked=false).
	rowID := "kiwoom.kr.stock.krx"
	binding := OperatorBinding{OperationClass: "pricing_settings_update", Scope: OperatorScope{RequestID: "pricing:" + newRef + ":" + rowID}, IdempotencyKey: "rotation-route-patch-001"}
	challenge, err := control.IssueChallenge(operatorPrincipal, binding)
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(pricingMutationBody{IdempotencyKey: binding.IdempotencyKey, ChallengeID: challenge.ID, Patch: map[string]string{"/notional_rate": "0.0002"}})
	request := httptest.NewRequest(http.MethodPatch, "/api/portfolio/pricing/settings/"+newRef+"/rows/"+rowID, bytes.NewReader(payload))
	request.Header.Set(fiber.HeaderAuthorization, "Bearer "+strings.Repeat("a", 64))
	request.Header.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
	response, err := app.Test(request, -1)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("post rotation pricing patch status=%d body=%s", response.StatusCode, body)
	}
	overlay, _, err := deps.PricingSettings.Read(newRef)
	if err != nil || len(overlay.Overrides) == 0 {
		t.Fatalf("post rotation overlay=%#v err=%v", overlay, err)
	}
}

func TestOrderScheduleFailsClosedOnCorruptRotationPointer(t *testing.T) {
	dataRoot := t.TempDir()
	deps := &Deps{DataRoot: dataRoot}
	contractPath, err := filepath.Abs("../../contracts/cost-pricing-defaults.json")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PRICING_CONTRACT_FILE", contractPath)
	rotationRoot := filepath.Join(dataRoot, "portfolio", "rotation")
	if err := os.MkdirAll(rotationRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rotationRoot, "active-generation.json"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	keyFile := writeKeyFile(t, t.TempDir(), []byte("0123456789abcdef0123456789abcdef"))
	if err := ConfigurePortfolio(deps, keyFile); err == nil {
		_ = deps.PortfolioGeneration.Close()
		t.Fatal("corrupt rotation pointer was accepted")
	}
	if deps.PortfolioGeneration != nil {
		t.Fatal("corrupt rotation pointer left a portfolio generation")
	}
	app := fiber.New()
	RegisterPortfolioPublic(app.Group("/api/portfolio"), deps)
	status, body := performRequest(t, app, http.MethodGet, "/api/portfolio/pricing/order-schedule?broker=kis&market=kr&symbols=005930", "")
	if status != http.StatusServiceUnavailable {
		t.Fatalf("schedule status=%d body=%s", status, body)
	}
}

func TestVerifyLegacyV1RequiresCandidateAlias(t *testing.T) {
	root := t.TempDir()
	sourceRoot := filepath.Join(root, "source")
	candidateRoot := filepath.Join(root, "candidate")
	oldRef := "acct_abcdefghijklmnopqrstuvwx"
	newRef := "acct_ABCDEFGHIJKLMNOPQRSTUVWX"
	raw := []byte(`{"schema_version":1,"broker":"kis","account_ref":"` + oldRef + `","scope":"global","logical_date":"2026-09-01"}` + "\n")
	for _, base := range []string{sourceRoot, candidateRoot} {
		path := filepath.Join(base, "portfolio", "snapshots", "kis", oldRef, "global", "2026-09-01.json")
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, raw, 0o640); err != nil {
			t.Fatal(err)
		}
	}
	newByOld := map[string]string{oldRef: newRef}
	if ok, _, err := verifyRotationLegacyV1(sourceRoot, candidateRoot, portfoliomodel.NewStore(sourceRoot), portfoliomodel.NewStore(candidateRoot), newByOld); err == nil && ok {
		t.Fatal("missing candidate manifest/alias passed legacy verification")
	}
	manifest := portfoliomodel.GenerationCopyManifest{SchemaVersion: 1, LegacyAliases: []portfoliomodel.LegacySnapshotAlias{{Broker: "kis", LogicalRef: newRef, PhysicalRef: oldRef}}}
	manifestRaw, _ := json.Marshal(manifest)
	if err := os.WriteFile(filepath.Join(candidateRoot, "portfolio", "account-ref-generation-manifest.json"), append(manifestRaw, '\n'), 0o640); err != nil {
		t.Fatal(err)
	}
	if ok, detail, err := verifyRotationLegacyV1(sourceRoot, candidateRoot, portfoliomodel.NewStore(sourceRoot), portfoliomodel.NewStore(candidateRoot), newByOld); err != nil || !ok {
		t.Fatalf("legacy verification detail=%s err=%v", detail, err)
	}
}

func TestConfigurePortfolioRejectsMissingGenerationFingerprint(t *testing.T) {
	deps, _, newKey, mappings, candidate := rotationOpsFixture(t)
	contractPath, err := filepath.Abs("../../contracts/cost-pricing-defaults.json")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PRICING_CONTRACT_FILE", contractPath)
	candidateRoot := prepareCandidateForTest(t, deps, mappings, candidate)
	publishPointerForTest(t, deps, candidate)
	if err := os.Remove(filepath.Join(candidateRoot, "settings", "pricing-key-fingerprint.json")); err != nil {
		t.Fatal(err)
	}
	keyFile := writeKeyFile(t, t.TempDir(), newKey)
	if err := ConfigurePortfolio(deps, keyFile); err == nil {
		_ = deps.PortfolioGeneration.Close()
		t.Fatal("missing generation fingerprint was recreated and accepted")
	}
	if deps.PortfolioGeneration != nil {
		t.Fatal("failed configuration left a portfolio generation")
	}
}

func TestRotationVerifyPricingAcceptsLegacyNullAndOrphanOverrides(t *testing.T) {
	cases := map[string]struct {
		overlay       func(ref string) string
		wantWarnings  []string
		wantOverrides int
	}{
		"legacy-null": {
			overlay: func(ref string) string {
				return `{"schema_version":1,"account_ref":"` + ref + `","broker":"kiwoom","overrides":null}`
			},
			wantOverrides: 0,
		},
		"orphan-override": {
			overlay: func(ref string) string {
				return `{"schema_version":1,"account_ref":"` + ref + `","broker":"kiwoom","overrides":[` +
					`{"row_id":"deprecated.kr.fee","patch":{"/notional_rate":"0.001"}},` +
					`{"row_id":"kiwoom.kr.stock.krx","patch":{"/notional_rate":"0.0003"}}]}`
			},
			wantWarnings:  []string{"orphan_override:deprecated.kr.fee"},
			wantOverrides: 1,
		},
	}
	for name, testCase := range cases {
		t.Run(name, func(t *testing.T) {
			deps, oldKey, newKey, mappings, candidate := rotationOpsFixture(t)
			oldRef, newRef := mappings[0].OldRef, mappings[0].NewRef
			overlayPath := filepath.Join(deps.DataRoot, "settings", "accounts", oldRef, "cost-pricing-overrides.json")
			if err := os.WriteFile(overlayPath, []byte(testCase.overlay(oldRef)+"\n"), 0o640); err != nil {
				t.Fatal(err)
			}
			// An empty account directory is not an overlay and must not change the count.
			if err := os.MkdirAll(filepath.Join(deps.DataRoot, "settings", "accounts", "acct_ZZZZZZZZZZZZZZZZZZZZZZZZ"), 0o750); err != nil {
				t.Fatal(err)
			}
			contractPath, err := filepath.Abs("../../contracts/cost-pricing-defaults.json")
			if err != nil {
				t.Fatal(err)
			}
			candidateRoot := prepareCandidateForTest(t, deps, mappings, candidate)
			report, err := VerifyPortfolioKeyRotation(deps.DataRoot, candidateRoot, deps.DataRoot, contractPath, oldKey, newKey, mappings)
			if err != nil || !report.OK {
				t.Fatalf("report=%#v err=%v", report, err)
			}
			contract, err := pricingmodel.LoadFile(contractPath)
			if err != nil {
				t.Fatal(err)
			}
			srcSettings, err := pricingmodel.NewStore(deps.DataRoot, contract, oldKey, nil)
			if err != nil {
				t.Fatal(err)
			}
			candSettings, err := pricingmodel.NewStoreForGeneration(candidateRoot, contract, newKey, candidate.ID, candidate.KeySelector, nil)
			if err != nil {
				t.Fatal(err)
			}
			srcOverlay, srcWarnings, err := srcSettings.Read(oldRef)
			if err != nil {
				t.Fatal(err)
			}
			candOverlay, candWarnings, err := candSettings.Read(newRef)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(srcWarnings, candWarnings) || len(srcWarnings) != len(testCase.wantWarnings) {
				t.Fatalf("warnings src=%v cand=%v want=%v", srcWarnings, candWarnings, testCase.wantWarnings)
			}
			for index := range testCase.wantWarnings {
				if srcWarnings[index] != testCase.wantWarnings[index] {
					t.Fatalf("warnings src=%v want=%v", srcWarnings, testCase.wantWarnings)
				}
			}
			if !reflect.DeepEqual(srcOverlay.Overrides, candOverlay.Overrides) || len(candOverlay.Overrides) != testCase.wantOverrides {
				t.Fatalf("overrides src=%#v cand=%#v", srcOverlay.Overrides, candOverlay.Overrides)
			}
			srcRevision, err := srcSettings.Revision(oldRef)
			if err != nil {
				t.Fatal(err)
			}
			candRevision, err := candSettings.Revision(newRef)
			if err != nil || srcRevision != candRevision {
				t.Fatalf("revision src=%s cand=%s err=%v", srcRevision, candRevision, err)
			}
		})
	}
}

func TestRotationVerifyPricingRejectsTamperedCandidateOverlay(t *testing.T) {
	deps, oldKey, newKey, mappings, candidate := rotationOpsFixture(t)
	contractPath, err := filepath.Abs("../../contracts/cost-pricing-defaults.json")
	if err != nil {
		t.Fatal(err)
	}
	candidateRoot := prepareCandidateForTest(t, deps, mappings, candidate)
	path := filepath.Join(candidateRoot, "settings", "accounts", mappings[0].NewRef, "cost-pricing-overrides.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var overlay pricingmodel.Overlay
	if err := json.Unmarshal(raw, &overlay); err != nil {
		t.Fatal(err)
	}
	if len(overlay.Overrides) != 1 {
		t.Fatalf("candidate overlay=%#v", overlay)
	}
	overlay.Overrides[0].Patch["/notional_rate"] = "0.0009"
	tampered, err := json.Marshal(overlay)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(tampered, '\n'), 0o640); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyPortfolioKeyRotation(deps.DataRoot, candidateRoot, deps.DataRoot, contractPath, oldKey, newKey, mappings); err == nil {
		t.Fatal("tampered candidate pricing overlay passed verification")
	}
}
