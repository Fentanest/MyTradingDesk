package handlers

// N14-G rotation verification. It compares the pre-rotation source root with the
// isolated candidate root across every durable surface. It never calls a broker
// and never emits a key or account identity: only opaque refs, counters, and
// sanitized check names leave this boundary.

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"

	"github.com/fentanest/mytradingdesk/pkg/svckit/sliceutil"
	portfoliomodel "github.com/koreainvestment/open-trading-api/api-gateway-go/portfolio"
	pricingmodel "github.com/koreainvestment/open-trading-api/api-gateway-go/pricing"
)

type RotationVerificationCheck struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail,omitempty"`
}

type RotationVerificationReport struct {
	SchemaVersion int                         `json:"schema_version"`
	OK            bool                        `json:"ok"`
	Checks        []RotationVerificationCheck `json:"checks"`
}

// PrepareAuditGeneration exposes the byte-preserving audit copy to the offline
// CLI, which owns the apply ordering.
func PrepareAuditGeneration(sourceRoot, candidateRoot string) error {
	return prepareAuditGeneration(sourceRoot, candidateRoot)
}

func VerifyPortfolioKeyRotation(sourceRoot, candidateRoot, auditRoot, contractPath string, oldKey, newKey []byte, mappings []portfoliomodel.AccountRefMapping) (RotationVerificationReport, error) {
	report := RotationVerificationReport{SchemaVersion: 1, OK: true, Checks: []RotationVerificationCheck{}}
	add := func(name string, ok bool, detail string) {
		if !ok {
			report.OK = false
		}
		report.Checks = append(report.Checks, RotationVerificationCheck{Name: name, OK: ok, Detail: detail})
	}
	sourceRoot, candidateRoot = filepath.Clean(sourceRoot), filepath.Clean(candidateRoot)
	if sourceRoot == "." || candidateRoot == "." || sourceRoot == candidateRoot || len(oldKey) < 32 || len(newKey) < 32 {
		return report, errors.New("portfolio rotation verification input is invalid")
	}
	source, candidate := portfoliomodel.NewStore(sourceRoot), portfoliomodel.NewStore(candidateRoot)
	newByOld, oldByNew := map[string]string{}, map[string]string{}
	for _, mapping := range mappings {
		if mapping.OldRef == "" || mapping.NewRef == "" {
			return report, errors.New("portfolio rotation verification mapping is invalid")
		}
		newByOld[mapping.OldRef] = mapping.NewRef
		oldByNew[mapping.NewRef] = mapping.OldRef
	}

	// 3-scope v2 snapshot identity and value equality.
	snapshotOK, snapshotDetail := verifyRotationSnapshots(source, candidate, mappings)
	add("snapshots_v2", snapshotOK, snapshotDetail)
	legacyOK, legacyDetail, err := verifyRotationLegacyV1(sourceRoot, candidateRoot, source, candidate, newByOld)
	if err != nil {
		add("snapshots_v1", false, err.Error())
	} else {
		add("snapshots_v1", legacyOK, legacyDetail)
	}

	srcDays, err := source.PerformanceDays()
	if err != nil {
		add("performance_days", false, "source performance days unreadable")
		return report, errors.New("portfolio rotation verification failed")
	}
	candDays, err := candidate.PerformanceDays()
	if err != nil {
		add("performance_days", false, "candidate performance days unreadable")
		return report, errors.New("portfolio rotation verification failed")
	}
	daysOK, daysDetail := verifyRotationPerformanceDays(source, candidate, srcDays, candDays, newByOld)
	add("performance_days", daysOK, daysDetail)

	twrOK, twrDetail := verifyRotationTWR(source, candidate, mappings, srcDays, candDays)
	add("twr", twrOK, twrDetail)

	publicSrc := projectPublicPortfolioPerformance(nil, srcDays)
	publicCand := projectPublicPortfolioPerformance(nil, candDays)
	add("public_performance", reflect.DeepEqual(publicSrc, publicCand), "")

	pricingOK, pricingDetail, err := verifyRotationPricing(sourceRoot, candidateRoot, contractPath, source, candidate, oldKey, newKey, mappings)
	if err != nil {
		add("pricing", false, err.Error())
	} else {
		add("pricing", pricingOK, pricingDetail)
	}

	overviewOK, overviewDetail, err := verifyRotationOverview(sourceRoot, candidateRoot, oldByNew)
	if err != nil {
		add("overview", false, err.Error())
	} else {
		add("overview", overviewOK, overviewDetail)
	}

	automationOK, automationDetail, err := verifyRotationAutomation(sourceRoot, candidateRoot, newByOld)
	if err != nil {
		add("automation", false, err.Error())
	} else {
		add("automation", automationOK, automationDetail)
	}

	auditOK, auditDetail, err := verifyRotationAudit(auditRoot, candidateRoot)
	if err != nil {
		add("audit", false, err.Error())
	} else {
		add("audit", auditOK, auditDetail)
	}

	if !report.OK {
		return report, errors.New("portfolio rotation verification failed")
	}
	return report, nil
}

func verifyRotationSnapshots(source, candidate *portfoliomodel.Store, mappings []portfoliomodel.AccountRefMapping) (bool, string) {
	for _, snapshotScope := range portfoliomodel.SnapshotScopes {
		srcAll, err := source.Histories(snapshotScope)
		if err != nil {
			return false, "source histories unreadable"
		}
		candAll, err := candidate.Histories(snapshotScope)
		if err != nil {
			return false, "candidate histories unreadable"
		}
		if len(srcAll) != len(candAll) {
			return false, fmt.Sprintf("scope %s account count differs (%d/%d)", snapshotScope, len(srcAll), len(candAll))
		}
	}
	for _, mapping := range mappings {
		if mapping.Broker == "" {
			continue
		}
		for _, snapshotScope := range portfoliomodel.SnapshotScopes {
			srcHistory, err := source.History(mapping.Broker, mapping.OldRef, snapshotScope)
			if err != nil {
				return false, "source history unreadable"
			}
			candHistory, err := candidate.History(mapping.Broker, mapping.NewRef, snapshotScope)
			if err != nil {
				return false, "candidate history unreadable"
			}
			if len(srcHistory) != len(candHistory) {
				return false, fmt.Sprintf("scope %s differs (%d/%d)", snapshotScope, len(srcHistory), len(candHistory))
			}
			for index := range srcHistory {
				if !equalPortfolioSnapshot(srcHistory[index], candHistory[index]) {
					return false, fmt.Sprintf("scope %s date %s differs", snapshotScope, srcHistory[index].LogicalDate)
				}
			}
		}
	}
	return true, ""
}

func equalPortfolioSnapshot(left, right portfoliomodel.Snapshot) bool {
	if left.Broker != right.Broker || left.Scope != right.Scope || left.LogicalDate != right.LogicalDate || !left.AsOf.Equal(right.AsOf) || !left.TS.Equal(right.TS) {
		return false
	}
	if left.NAVBasis != right.NAVBasis || left.BreakBefore != right.BreakBefore || left.AdjustmentStatus != right.AdjustmentStatus {
		return false
	}
	if !equalFloatPointer(left.NAVKRW, right.NAVKRW) || !reflect.DeepEqual(left.ExchangeRate, right.ExchangeRate) {
		return false
	}
	if !reflect.DeepEqual(left.CashFlows, right.CashFlows) || !reflect.DeepEqual(left.NativeTotals, right.NativeTotals) || !reflect.DeepEqual(left.Components, right.Components) {
		return false
	}
	return true
}

func equalFloatPointer(left, right *float64) bool {
	return sliceutil.PtrEqual(left, right)
}

func verifyRotationLegacyV1(sourceRoot, candidateRoot string, source, candidate *portfoliomodel.Store, newByOld map[string]string) (bool, string, error) {
	base := filepath.Join(sourceRoot, "portfolio", "snapshots")
	if _, err := os.Stat(base); errors.Is(err, os.ErrNotExist) {
		return true, "", nil
	} else if err != nil {
		return false, "", err
	}
	logicalByPhysical := map[string]string{}
	if raw, err := os.ReadFile(filepath.Join(sourceRoot, "portfolio", "account-ref-generation-manifest.json")); err == nil {
		var manifest portfoliomodel.GenerationCopyManifest
		if json.Unmarshal(raw, &manifest) != nil || manifest.SchemaVersion != 1 {
			return false, "", errors.New("source generation manifest is invalid")
		}
		for _, alias := range manifest.LegacyAliases {
			key := alias.Broker + "\x00" + alias.PhysicalRef
			if existing, ok := logicalByPhysical[key]; ok && existing != alias.LogicalRef {
				return false, "", errors.New("source legacy alias is ambiguous")
			}
			logicalByPhysical[key] = alias.LogicalRef
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, "", err
	}
	checked := 0
	if err := filepath.WalkDir(base, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		relative, err := filepath.Rel(base, path)
		if err != nil {
			return err
		}
		parts := strings.Split(filepath.ToSlash(relative), "/")
		if len(parts) != 4 {
			return fmt.Errorf("invalid legacy snapshot path")
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var identity struct {
			SchemaVersion int    `json:"schema_version"`
			Broker        string `json:"broker"`
			AccountRef    string `json:"account_ref"`
			Scope         string `json:"scope"`
			LogicalDate   string `json:"logical_date"`
		}
		if json.Unmarshal(raw, &identity) != nil || identity.SchemaVersion != 1 {
			return nil
		}
		if identity.Broker != parts[0] || identity.AccountRef != parts[1] || identity.Scope != parts[2] {
			return errors.New("legacy snapshot identity mismatch")
		}
		logical := parts[1]
		if mapped := logicalByPhysical[parts[0]+"\x00"+parts[1]]; mapped != "" {
			logical = mapped
		}
		newRef, ok := newByOld[logical]
		if !ok {
			return errors.New("source legacy alias is unmapped")
		}
		srcRaw, _, err := source.ReadLegacyV1(parts[0], logical, parts[2], identity.LogicalDate)
		if err != nil {
			return errors.New("source legacy snapshot is unreadable")
		}
		candRaw, _, err := candidate.ReadLegacyV1(parts[0], newRef, parts[2], identity.LogicalDate)
		if err != nil || !bytes.Equal(srcRaw, candRaw) {
			return fmt.Errorf("legacy %s %s differs", parts[2], identity.LogicalDate)
		}
		checked++
		return nil
	}); err != nil {
		return false, "", err
	}
	candidateCount, err := countLegacyV1(candidateRoot)
	if err != nil {
		return false, "", err
	}
	if candidateCount != checked {
		return false, fmt.Sprintf("legacy v1 file count differs (%d/%d)", checked, candidateCount), nil
	}
	return true, "", nil
}

func countLegacyV1(root string) (int, error) {
	base := filepath.Join(root, "portfolio", "snapshots")
	if _, err := os.Stat(base); errors.Is(err, os.ErrNotExist) {
		return 0, nil
	} else if err != nil {
		return 0, err
	}
	count := 0
	err := filepath.WalkDir(base, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var identity struct {
			SchemaVersion int `json:"schema_version"`
		}
		if json.Unmarshal(raw, &identity) == nil && identity.SchemaVersion == 1 {
			count++
		}
		return nil
	})
	return count, err
}

func verifyRotationPerformanceDays(source, candidate *portfoliomodel.Store, srcDays, candDays []portfoliomodel.CaptureDayState, newByOld map[string]string) (bool, string) {
	if len(srcDays) != len(candDays) {
		return false, fmt.Sprintf("day count differs (%d/%d)", len(srcDays), len(candDays))
	}
	candByDate := map[string]portfoliomodel.CaptureDayState{}
	for _, day := range candDays {
		candByDate[day.LogicalDate] = day
	}
	for _, srcDay := range srcDays {
		candDay, ok := candByDate[srcDay.LogicalDate]
		if !ok {
			return false, "candidate day is missing"
		}
		if srcDay.Status != candDay.Status {
			return false, fmt.Sprintf("status differs on %s", srcDay.LogicalDate)
		}
		if candidate.VerifyDay(candDay) != source.VerifyDay(srcDay) {
			return false, fmt.Sprintf("verify differs on %s", srcDay.LogicalDate)
		}
		if len(srcDay.Expected) != len(candDay.Expected) || len(srcDay.Accounts) != len(candDay.Accounts) {
			return false, fmt.Sprintf("account count differs on %s", srcDay.LogicalDate)
		}
		candAccounts := map[string]portfoliomodel.CaptureAccountState{}
		for _, account := range candDay.Accounts {
			candAccounts[account.Broker+"\x00"+account.AccountRef] = account
		}
		for _, srcAccount := range srcDay.Accounts {
			wantRef := srcAccount.AccountRef
			if wantRef != "" {
				mapped := newByOld[wantRef]
				if mapped == "" {
					mapped = wantRef
				}
				wantRef = mapped
			}
			candAccount, ok := candAccounts[srcAccount.Broker+"\x00"+wantRef]
			if !ok {
				return false, fmt.Sprintf("account missing on %s", srcDay.LogicalDate)
			}
			if srcAccount.State != candAccount.State || srcAccount.Reason != candAccount.Reason {
				return false, fmt.Sprintf("account state differs on %s", srcDay.LogicalDate)
			}
			if (srcAccount.PerformanceSnapshot == nil) != (candAccount.PerformanceSnapshot == nil) {
				return false, fmt.Sprintf("performance snapshot presence differs on %s", srcDay.LogicalDate)
			}
			if srcAccount.PerformanceSnapshot != nil && !equalPerformanceSnapshot(*srcAccount.PerformanceSnapshot, *candAccount.PerformanceSnapshot) {
				return false, fmt.Sprintf("performance snapshot differs on %s", srcDay.LogicalDate)
			}
		}
	}
	return true, ""
}

func equalPerformanceSnapshot(left, right portfoliomodel.Snapshot) bool {
	if left.LogicalDate != right.LogicalDate || !left.AsOf.Equal(right.AsOf) || left.BreakBefore != right.BreakBefore {
		return false
	}
	return equalFloatPointer(left.NAVKRW, right.NAVKRW)
}

func verifyRotationTWR(source, candidate *portfoliomodel.Store, mappings []portfoliomodel.AccountRefMapping, srcDays, candDays []portfoliomodel.CaptureDayState) (bool, string) {
	for _, mapping := range mappings {
		if mapping.Broker == "" {
			continue
		}
		srcHistory, err := source.History(mapping.Broker, mapping.OldRef, "global")
		if err != nil {
			return false, "source global history unreadable"
		}
		candHistory, err := candidate.History(mapping.Broker, mapping.NewRef, "global")
		if err != nil {
			return false, "candidate global history unreadable"
		}
		srcPoints := portfoliomodel.CalculateTWR(portfoliomodel.CalendarBoundSnapshots(srcHistory, srcDays))
		candPoints := portfoliomodel.CalculateTWR(portfoliomodel.CalendarBoundSnapshots(candHistory, candDays))
		if len(srcPoints) != len(candPoints) {
			return false, "twr point count differs"
		}
		for index := range srcPoints {
			if !equalPerformancePoint(srcPoints[index], candPoints[index]) {
				return false, fmt.Sprintf("twr point %s differs", srcPoints[index].LogicalDate)
			}
		}
	}
	return true, ""
}

func equalPerformancePoint(left, right portfoliomodel.PerformancePoint) bool {
	if left.LogicalDate != right.LogicalDate || left.Status != right.Status || left.Reason != right.Reason || left.Adjusted != right.Adjusted {
		return false
	}
	if !equalFloatPointer(left.DailyReturn, right.DailyReturn) || !equalFloatPointer(left.CumulativeLogReturn, right.CumulativeLogReturn) || !equalFloatPointer(left.DailyLogReturn, right.DailyLogReturn) {
		return false
	}
	return true
}

func verifyRotationPricing(sourceRoot, candidateRoot, contractPath string, source, candidate *portfoliomodel.Store, oldKey, newKey []byte, mappings []portfoliomodel.AccountRefMapping) (bool, string, error) {
	raw, err := os.ReadFile(filepath.Join(candidateRoot, "portfolio", "account-ref-generation-manifest.json"))
	if err != nil {
		return false, "", errors.New("candidate generation manifest is unreadable")
	}
	var copyManifest portfoliomodel.GenerationCopyManifest
	if err := json.Unmarshal(raw, &copyManifest); err != nil || copyManifest.SchemaVersion != 1 {
		return false, "", errors.New("candidate generation manifest is invalid")
	}
	contract, err := pricingmodel.LoadFile(contractPath)
	if err != nil {
		return false, "", errors.New("pricing contract is unavailable")
	}
	if _, err := os.Stat(filepath.Join(candidateRoot, "settings", "pricing-key-fingerprint.json")); err != nil {
		return false, "", errors.New("candidate pricing fingerprint is unavailable")
	}
	candSettings, err := pricingmodel.NewStoreForGeneration(candidateRoot, contract, newKey, copyManifest.Generation.ID, copyManifest.Generation.KeySelector, nil)
	if err != nil {
		return false, "", errors.New("candidate pricing settings are unreadable")
	}
	if candSettings.WritesLocked() {
		return false, "candidate pricing writes are locked", nil
	}
	var srcSettings *pricingmodel.Store
	if _, statErr := os.Stat(filepath.Join(sourceRoot, "settings", "pricing-key-fingerprint.json")); statErr == nil {
		srcSettings, err = pricingmodel.NewStore(sourceRoot, contract, oldKey, nil)
		if err != nil {
			return false, "", errors.New("source pricing settings are unreadable")
		}
	}
	accountCount := func(root string) (int, error) {
		accountsRoot := filepath.Join(root, "settings", "accounts")
		entries, err := os.ReadDir(accountsRoot)
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		if err != nil {
			return 0, err
		}
		count := 0
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			info, err := os.Lstat(filepath.Join(accountsRoot, entry.Name(), "cost-pricing-overrides.json"))
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return 0, err
			}
			if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
				return 0, fmt.Errorf("pricing override must be a regular file")
			}
			count++
		}
		return count, nil
	}
	sourceAccounts, err := accountCount(sourceRoot)
	if err != nil {
		return false, "", errors.New("source pricing account directory is unreadable")
	}
	candidateAccounts, err := accountCount(candidateRoot)
	if err != nil {
		return false, "", errors.New("candidate pricing account directory is unreadable")
	}
	if sourceAccounts != candidateAccounts {
		return false, fmt.Sprintf("pricing account count differs (%d/%d)", sourceAccounts, candidateAccounts), nil
	}
	for _, mapping := range mappings {
		rawOverlay, srcErr := readPricingOverlay(sourceRoot, mapping.OldRef)
		if srcErr != nil {
			return false, "", srcErr
		}
		candidateRaw, err := readPricingOverlay(candidateRoot, mapping.NewRef)
		if err != nil {
			return false, "", err
		}
		// The disk store must be byte-semantically identical apart from AccountRef.
		if !equalRawPricingOverlay(rawOverlay, candidateRaw) {
			return false, fmt.Sprintf("pricing overlay file differs for %s", mapping.NewRef), nil
		}
		if srcSettings == nil {
			// No source fingerprint: the source cannot be normalized by a Store,
			// but the candidate must still read and compute a revision.
			candOverlay, _, err := candSettings.Read(mapping.NewRef)
			if err != nil {
				return false, "", errors.New("candidate pricing overlay is unreadable")
			}
			if !reflect.DeepEqual(candOverlay.PricingProfile, rawOverlay.PricingProfile) || !overridesSubset(candOverlay.Overrides, rawOverlay.Overrides) {
				return false, fmt.Sprintf("candidate pricing normalization differs for %s", mapping.NewRef), nil
			}
			if _, err := candSettings.Revision(mapping.NewRef); err != nil {
				return false, "", errors.New("candidate pricing revision is unavailable")
			}
			continue
		}
		srcOverlay, srcWarnings, err := srcSettings.Read(mapping.OldRef)
		if err != nil {
			return false, "", errors.New("source pricing overlay is unreadable")
		}
		candOverlay, candWarnings, err := candSettings.Read(mapping.NewRef)
		if err != nil {
			return false, "", errors.New("candidate pricing overlay is unreadable")
		}
		if !reflect.DeepEqual(srcOverlay.PricingProfile, candOverlay.PricingProfile) || !reflect.DeepEqual(srcOverlay.Overrides, candOverlay.Overrides) || !reflect.DeepEqual(srcWarnings, candWarnings) {
			return false, fmt.Sprintf("pricing overlay differs for %s", mapping.NewRef), nil
		}
		srcRevision, err := srcSettings.Revision(mapping.OldRef)
		if err != nil {
			return false, "", errors.New("source pricing revision is unavailable")
		}
		candRevision, err := candSettings.Revision(mapping.NewRef)
		if err != nil || srcRevision != candRevision {
			return false, fmt.Sprintf("pricing revision differs for %s", mapping.NewRef), nil
		}
	}
	return true, "", nil
}

func equalRawPricingOverlay(left, right pricingmodel.Overlay) bool {
	if left.SchemaVersion != right.SchemaVersion || left.Broker != right.Broker || !reflect.DeepEqual(left.PricingProfile, right.PricingProfile) {
		return false
	}
	return reflect.DeepEqual(normalizeOverrides(left.Overrides), normalizeOverrides(right.Overrides))
}

func normalizeOverrides(overrides []pricingmodel.Override) []pricingmodel.Override {
	if len(overrides) == 0 {
		return []pricingmodel.Override{}
	}
	return overrides
}

func overridesSubset(normalized, raw []pricingmodel.Override) bool {
	for _, candidate := range normalized {
		found := false
		for _, original := range raw {
			if reflect.DeepEqual(candidate, original) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func readPricingOverlay(dataRoot, ref string) (pricingmodel.Overlay, error) {
	raw, err := os.ReadFile(filepath.Join(dataRoot, "settings", "accounts", ref, "cost-pricing-overrides.json"))
	if errors.Is(err, os.ErrNotExist) {
		return pricingmodel.Overlay{SchemaVersion: 1, AccountRef: ref, Overrides: []pricingmodel.Override{}}, nil
	}
	if err != nil {
		return pricingmodel.Overlay{}, errors.New("source pricing overlay is unreadable")
	}
	var overlay pricingmodel.Overlay
	if err := json.Unmarshal(raw, &overlay); err != nil {
		return pricingmodel.Overlay{}, errors.New("source pricing overlay is invalid")
	}
	return overlay, nil
}

func verifyRotationOverview(sourceRoot, candidateRoot string, oldByNew map[string]string) (bool, string, error) {
	srcStore, candStore := portfoliomodel.NewOverviewStore(sourceRoot), portfoliomodel.NewOverviewStore(candidateRoot)
	for _, mode := range []portfoliomodel.RefreshMode{portfoliomodel.RefreshFastBalance, portfoliomodel.RefreshDailyFull} {
		srcCache, srcErr := srcStore.Read(mode)
		candCache, candErr := candStore.Read(mode)
		if errors.Is(srcErr, os.ErrNotExist) || errors.Is(candErr, os.ErrNotExist) {
			if !(errors.Is(srcErr, os.ErrNotExist) && errors.Is(candErr, os.ErrNotExist)) {
				return false, fmt.Sprintf("%s presence differs", mode), nil
			}
			continue
		}
		if srcErr != nil || candErr != nil {
			return false, "", errors.New("overview surface is unreadable")
		}
		normalized, err := normalizeOverviewCache(candCache, oldByNew)
		if err != nil {
			return false, "", err
		}
		if !reflect.DeepEqual(srcCache, normalized) {
			return false, fmt.Sprintf("%s overview differs", mode), nil
		}
	}
	return true, "", nil
}

func normalizeOverviewCache(cache portfoliomodel.OverviewCache, oldByNew map[string]string) (portfoliomodel.OverviewCache, error) {
	out := cache
	out.Overview.Accounts = append([]portfoliomodel.Account(nil), cache.Overview.Accounts...)
	for index := range out.Overview.Accounts {
		oldRef := oldByNew[out.Overview.Accounts[index].AccountRef]
		if oldRef == "" {
			return portfoliomodel.OverviewCache{}, errors.New("candidate overview account is unmapped")
		}
		out.Overview.Accounts[index].AccountRef = oldRef
	}
	return out, nil
}

func verifyRotationAutomation(sourceRoot, candidateRoot string, newByOld map[string]string) (bool, string, error) {
	srcLedger, srcErr := os.ReadFile(filepath.Join(sourceRoot, "portfolio", "automation", "ledger.jsonl"))
	candLedger, candErr := os.ReadFile(filepath.Join(candidateRoot, "portfolio", "automation", "ledger.jsonl"))
	if errors.Is(srcErr, os.ErrNotExist) || errors.Is(candErr, os.ErrNotExist) {
		if !(errors.Is(srcErr, os.ErrNotExist) && errors.Is(candErr, os.ErrNotExist)) {
			return false, "automation ledger presence differs", nil
		}
	} else if srcErr != nil || candErr != nil {
		return false, "", errors.New("automation ledger is unreadable")
	} else if !bytes.Equal(srcLedger, candLedger) {
		return false, "automation ledger bytes differ", nil
	}

	srcRaw, srcErr := os.ReadFile(filepath.Join(sourceRoot, "portfolio", "automation", "state.json"))
	candRaw, candErr := os.ReadFile(filepath.Join(candidateRoot, "portfolio", "automation", "state.json"))
	if errors.Is(srcErr, os.ErrNotExist) || errors.Is(candErr, os.ErrNotExist) {
		if !(errors.Is(srcErr, os.ErrNotExist) && errors.Is(candErr, os.ErrNotExist)) {
			return false, "automation state presence differs", nil
		}
		return true, "", nil
	}
	if srcErr != nil || candErr != nil {
		return false, "", errors.New("automation state is unreadable")
	}
	var srcState, candState portfolioAutomationState
	if err := json.Unmarshal(srcRaw, &srcState); err != nil || json.Unmarshal(candRaw, &candState) != nil {
		return false, "", errors.New("automation state is invalid")
	}
	if srcState.SchemaVersion != candState.SchemaVersion || srcState.LastSuccessDate != candState.LastSuccessDate || srcState.ResultClass != candState.ResultClass || !srcState.UpdatedAt.Equal(candState.UpdatedAt) {
		return false, "automation state fields differ", nil
	}
	if (srcState.CurrentDay == nil) != (candState.CurrentDay == nil) {
		return false, "automation current_day presence differs", nil
	}
	if srcState.CurrentDay != nil {
		srcDay, candDay := srcState.CurrentDay, candState.CurrentDay
		if srcDay.LogicalDate != candDay.LogicalDate || len(srcDay.Expected) != len(candDay.Expected) || len(srcDay.Accounts) != len(candDay.Accounts) {
			return false, "automation current_day shape differs", nil
		}
		candAccounts := map[string]portfoliomodel.CaptureAccountState{}
		for _, account := range candDay.Accounts {
			key := account.Broker + "\x00" + account.AccountRef
			if _, ok := candAccounts[key]; ok {
				return false, "automation current_day duplicate account", nil
			}
			candAccounts[key] = account
		}
		matched := 0
		for _, srcAccount := range srcDay.Accounts {
			wantRef := srcAccount.AccountRef
			if wantRef != "" {
				mapped, ok := newByOld[wantRef]
				if !ok {
					return false, "automation current_day account is unmapped", nil
				}
				wantRef = mapped
			}
			candAccount, ok := candAccounts[srcAccount.Broker+"\x00"+wantRef]
			if !ok {
				return false, "automation current_day account is missing", nil
			}
			if candAccount.Broker != srcAccount.Broker || candAccount.AccountRef != wantRef || candAccount.State != srcAccount.State || candAccount.Reason != srcAccount.Reason {
				return false, "automation current_day account differs", nil
			}
			matched++
		}
		if matched != len(candDay.Accounts) {
			return false, "automation current_day has extra accounts", nil
		}
		unknownRef := false
		for index := range candDay.Expected {
			if candDay.Expected[index] != candDay.Accounts[index].Registration {
				return false, "automation current_day account pair differs", nil
			}
			if candDay.Expected[index].AccountRef == "" {
				unknownRef = true
			}
		}
		if unknownRef {
			if candDay.ConfigurationGeneration != "" {
				return false, "automation current_day generation is unexpected", nil
			}
		} else if len(candDay.ConfigurationGeneration) != 64 {
			return false, "automation current_day generation is invalid", nil
		} else if _, err := hex.DecodeString(candDay.ConfigurationGeneration); err != nil {
			return false, "automation current_day generation is invalid", nil
		}
	}
	return true, "", nil
}

func verifyRotationAudit(auditRoot, candidateRoot string) (bool, string, error) {
	src, err := auditDigests(auditRoot)
	if err != nil {
		return false, "", err
	}
	cand, err := auditDigests(candidateRoot)
	if err != nil {
		return false, "", err
	}
	if len(src) != len(cand) {
		return false, fmt.Sprintf("audit file count differs (%d/%d)", len(src), len(cand)), nil
	}
	for path, digest := range src {
		if cand[path] != digest {
			return false, fmt.Sprintf("audit file differs: %s", path), nil
		}
	}
	return true, "", nil
}

func auditDigests(root string) (map[string]string, error) {
	out := map[string]string{}
	for _, relativeRoot := range []string{"audit", "diagnostics/api-gateway/write-audit"} {
		base := filepath.Join(root, filepath.FromSlash(relativeRoot))
		if _, err := os.Stat(base); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return nil, err
		}
		err := filepath.WalkDir(base, func(path string, entry os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() {
				return nil
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			relative, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			digest := sha256.Sum256(raw)
			out[filepath.ToSlash(relative)] = hex.EncodeToString(digest[:])
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	keys := make([]string, 0, len(out))
	for key := range out {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return out, nil
}
