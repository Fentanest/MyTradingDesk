package portfolio

// N14-G candidate-store adapters. They operate only on caller-selected roots;
// no broker Source or key file is reachable from this package boundary.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/fentanest/mytradingdesk/pkg/svckit/atomicfile"
	"github.com/fentanest/mytradingdesk/pkg/svckit/hashutil"
)

const generationManifestFilename = "account-ref-generation-manifest.json"

// GenerationMutationAdmitter is the minimal admission seam needed by
// AdmitJSONBundleMutation so both portfolio stores and handler-level stores
// can share it without adding extra interface methods.
type GenerationMutationAdmitter interface {
	AdmitGenerationMutation(generationID, surface, oldRef string, payload json.RawMessage, fn func() error) error
}

// AdmitJSONBundleMutation marshals value and routes the write through admission
// when present, preserving direct execution when admission is nil.
func AdmitJSONBundleMutation(admission GenerationMutationAdmitter, generationID, surface, oldRef string, value any, apply func() error) error {
	if admission == nil {
		return apply()
	}
	payload, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return admission.AdmitGenerationMutation(generationID, surface, oldRef, payload, apply)
}

// GenerationAdmission is implemented by the handler-level bundle manager.
// Store code depends only on this narrow interface, keeping packages acyclic.
type GenerationAdmission interface {
	AdmitGeneration(generationID string, fn func() error) error
	AdmitGenerationMutation(generationID, surface, oldRef string, payload json.RawMessage, fn func() error) error
	CheckGeneration(generationID string) error
}

// generationAdmissionBinding is embedded by portfolio stores that hold a
// caller-supplied generation admission. Callers lock their own mutex.
type generationAdmissionBinding struct {
	admission    GenerationAdmission
	generationID string
}

func (b *generationAdmissionBinding) bind(admission GenerationAdmission, generationID string) {
	b.admission, b.generationID = admission, generationID
}

type LegacySnapshotAlias struct {
	Broker      string `json:"broker"`
	LogicalRef  string `json:"logical_ref"`
	PhysicalRef string `json:"physical_ref"`
}

type GenerationCopyManifest struct {
	SchemaVersion  int                   `json:"schema_version"`
	Generation     RotationGeneration    `json:"generation"`
	Mappings       []AccountRefMapping   `json:"account_ref_mappings"`
	LegacyAliases  []LegacySnapshotAlias `json:"legacy_v1_aliases"`
	PreservedFiles map[string]string     `json:"preserved_file_sha256"`
}

// PreparePortfolioGeneration copies portfolio-owned surfaces into an isolated
// candidate root. v1 snapshots retain both physical paths and exact bytes;
// v2 snapshots and overview identities move to their canonical aliases.
func PreparePortfolioGeneration(sourceRoot, candidateRoot string, mappings []AccountRefMapping, generation RotationGeneration) (GenerationCopyManifest, error) {
	sourceRoot, candidateRoot = filepath.Clean(sourceRoot), filepath.Clean(candidateRoot)
	if sourceRoot == "." || candidateRoot == "." || sourceRoot == candidateRoot || !validRotationGeneration(generation) {
		return GenerationCopyManifest{}, errors.New("invalid portfolio generation roots")
	}
	byOld, seenNew := map[string]AccountRefMapping{}, map[string]bool{}
	for _, mapping := range mappings {
		if strings.TrimSpace(mapping.OldRef) == "" || strings.TrimSpace(mapping.NewRef) == "" || byOld[mapping.OldRef].OldRef != "" || seenNew[mapping.NewRef] {
			return GenerationCopyManifest{}, errors.New("invalid account-ref generation mapping")
		}
		byOld[mapping.OldRef] = mapping
		seenNew[mapping.NewRef] = true
	}
	manifest := GenerationCopyManifest{SchemaVersion: 1, Generation: generation, Mappings: append([]AccountRefMapping(nil), mappings...), LegacyAliases: []LegacySnapshotAlias{}, PreservedFiles: map[string]string{}}
	sort.Slice(manifest.Mappings, func(i, j int) bool { return manifest.Mappings[i].OldRef < manifest.Mappings[j].OldRef })
	if err := copySnapshotGeneration(sourceRoot, candidateRoot, byOld, &manifest); err != nil {
		return GenerationCopyManifest{}, err
	}
	if err := copyOverviewGeneration(sourceRoot, candidateRoot, byOld); err != nil {
		return GenerationCopyManifest{}, err
	}
	if err := copyCaptureIntentsGeneration(sourceRoot, candidateRoot, byOld); err != nil {
		return GenerationCopyManifest{}, err
	}
	if err := copyCaptureDaysGeneration(sourceRoot, candidateRoot, byOld); err != nil {
		return GenerationCopyManifest{}, err
	}
	if err := copyAutomationStateGeneration(sourceRoot, candidateRoot, byOld); err != nil {
		return GenerationCopyManifest{}, err
	}
	if err := copyPreservedFile(sourceRoot, candidateRoot, "portfolio/automation/ledger.jsonl", &manifest); err != nil {
		return GenerationCopyManifest{}, err
	}
	aliases := make(map[string]LegacySnapshotAlias, len(manifest.LegacyAliases))
	for _, alias := range manifest.LegacyAliases {
		key := alias.Broker + "\x00" + alias.LogicalRef
		if existing, ok := aliases[key]; ok && existing.PhysicalRef != alias.PhysicalRef {
			return GenerationCopyManifest{}, errors.New("ambiguous legacy snapshot alias")
		}
		aliases[key] = alias
	}
	manifest.LegacyAliases = manifest.LegacyAliases[:0]
	for _, alias := range aliases {
		manifest.LegacyAliases = append(manifest.LegacyAliases, alias)
	}
	sort.Slice(manifest.LegacyAliases, func(i, j int) bool {
		if manifest.LegacyAliases[i].Broker != manifest.LegacyAliases[j].Broker {
			return manifest.LegacyAliases[i].Broker < manifest.LegacyAliases[j].Broker
		}
		return manifest.LegacyAliases[i].LogicalRef < manifest.LegacyAliases[j].LogicalRef
	})
	path := filepath.Join(candidateRoot, "portfolio", generationManifestFilename)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return GenerationCopyManifest{}, err
	}
	if err := durableJSON(path, manifest); err != nil {
		return GenerationCopyManifest{}, err
	}
	return manifest, nil
}

func copyCaptureIntentsGeneration(sourceRoot, candidateRoot string, byOld map[string]AccountRefMapping) error {
	root := filepath.Join(sourceRoot, "portfolio", "capture-intents")
	return walkRegularFiles(root, func(_ string, relative string, raw []byte) error {
		if relative == ".writer.lock" {
			return nil
		}
		parts := strings.Split(filepath.ToSlash(relative), "/")
		if len(parts) != 3 || !brokerPattern.MatchString(parts[0]) || !refPattern.MatchString(parts[1]) || filepath.Ext(parts[2]) != ".json" {
			return fmt.Errorf("invalid capture-intent path %s", relative)
		}
		date := strings.TrimSuffix(parts[2], ".json")
		if !datePattern.MatchString(date) {
			return fmt.Errorf("invalid capture-intent date %s", relative)
		}
		mapping, ok := byOld[parts[1]]
		if !ok {
			return fmt.Errorf("capture-intent ref missing from source manifest: %s", parts[1])
		}
		var intent CaptureIntent
		if err := json.Unmarshal(raw, &intent); err != nil || intent.SchemaVersion != 1 {
			return fmt.Errorf("invalid capture intent %s", relative)
		}
		rows, err := validTriplet(intent.Snapshots)
		if err != nil || rows[0].Broker != parts[0] || rows[0].AccountRef != parts[1] || rows[0].LogicalDate != date {
			return fmt.Errorf("capture-intent identity mismatch: %s", relative)
		}
		for i := range rows {
			rows[i].AccountRef = mapping.NewRef
		}
		intent.Snapshots = rows
		intent.InputGeneration, err = captureGeneration(rows)
		if err != nil {
			return err
		}
		destination := filepath.Join(candidateRoot, "portfolio", "capture-intents", parts[0], mapping.NewRef, parts[2])
		return writeIndentedJSON(destination, intent, 0o640)
	})
}

func copyCaptureDaysGeneration(sourceRoot, candidateRoot string, byOld map[string]AccountRefMapping) error {
	root := filepath.Join(sourceRoot, "portfolio", "automation", "days")
	return walkRegularFiles(root, func(_ string, relative string, raw []byte) error {
		if relative == ".writer.lock" {
			return nil
		}
		if strings.Contains(filepath.ToSlash(relative), "/") || filepath.Ext(relative) != ".json" {
			return fmt.Errorf("invalid capture-day path %s", relative)
		}
		date := strings.TrimSuffix(relative, ".json")
		if !datePattern.MatchString(date) {
			return fmt.Errorf("invalid capture-day date %s", relative)
		}
		var day CaptureDayState
		if err := json.Unmarshal(raw, &day); err != nil || day.SchemaVersion != 2 || day.LogicalDate != date || day.Plan.LogicalDate != date || len(day.Expected) != len(day.Accounts) {
			return fmt.Errorf("invalid capture day %s", relative)
		}
		for i := range day.Expected {
			if day.Expected[i].AccountRef == "" {
				continue
			}
			mapping, ok := byOld[day.Expected[i].AccountRef]
			if !ok {
				return fmt.Errorf("capture-day ref missing from source manifest: %s", day.Expected[i].AccountRef)
			}
			day.Expected[i].AccountRef = mapping.NewRef
			day.Accounts[i].AccountRef = mapping.NewRef
			if day.Accounts[i].State == "complete" {
				intent, err := readCapture(filepath.Join(candidateRoot, "portfolio", "capture-intents", day.Accounts[i].Broker, mapping.NewRef, date+".json"))
				if err != nil {
					return fmt.Errorf("capture-day intent unavailable: %w", err)
				}
				day.Accounts[i].InputGeneration = intent.InputGeneration
			}
		}
		if err := sortCaptureDayRegistrations(&day); err != nil {
			return err
		}
		destination := filepath.Join(candidateRoot, "portfolio", "automation", "days", relative)
		return writeIndentedJSON(destination, day, 0o640)
	})
}

// sortCaptureDayRegistrations keeps Expected and Accounts paired while ordering
// both by (Broker, AccountRef) and recomputing the configuration generation.
func sortCaptureDayRegistrations(day *CaptureDayState) error {
	if len(day.Expected) != len(day.Accounts) {
		return fmt.Errorf("capture_day_invalid")
	}
	type pair struct {
		expected Registration
		account  CaptureAccountState
	}
	pairs := make([]pair, len(day.Expected))
	for index := range day.Expected {
		pairs[index] = pair{expected: day.Expected[index], account: day.Accounts[index]}
	}
	sort.SliceStable(pairs, func(i, j int) bool {
		if pairs[i].expected.Broker != pairs[j].expected.Broker {
			return pairs[i].expected.Broker < pairs[j].expected.Broker
		}
		return pairs[i].expected.AccountRef < pairs[j].expected.AccountRef
	})
	for index := range pairs {
		day.Expected[index] = pairs[index].expected
		day.Accounts[index] = pairs[index].account
	}
	_, generation, err := bindRegistration(nil, day.Expected)
	if err != nil {
		return err
	}
	day.ConfigurationGeneration = generation
	return nil
}

// copyAutomationStateGeneration rewrites a persisted current_day when present
// and otherwise preserves the automation state bytes exactly.
func copyAutomationStateGeneration(sourceRoot, candidateRoot string, byOld map[string]AccountRefMapping) error {
	const relative = "portfolio/automation/state.json"
	source := filepath.Join(sourceRoot, filepath.FromSlash(relative))
	info, err := os.Lstat(source)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("preserved generation surface must be a regular file: %s", relative)
	}
	raw, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	fields := map[string]json.RawMessage{}
	if err := json.Unmarshal(raw, &fields); err != nil {
		return fmt.Errorf("invalid portfolio automation state: %w", err)
	}
	currentDay, ok := fields["current_day"]
	destination := filepath.Join(candidateRoot, filepath.FromSlash(relative))
	if !ok || string(bytes.TrimSpace(currentDay)) == "null" {
		return writeExactFile(destination, raw, info.Mode().Perm())
	}
	var day CaptureDayState
	if err := json.Unmarshal(currentDay, &day); err != nil || day.SchemaVersion != 2 || day.LogicalDate == "" || len(day.Expected) != len(day.Accounts) {
		return fmt.Errorf("invalid portfolio automation current_day")
	}
	for index := range day.Expected {
		if day.Expected[index].AccountRef == "" {
			continue
		}
		mapping, ok := byOld[day.Expected[index].AccountRef]
		if !ok {
			return fmt.Errorf("automation current_day ref missing from source manifest")
		}
		day.Expected[index].AccountRef = mapping.NewRef
		day.Accounts[index].AccountRef = mapping.NewRef
		if day.Accounts[index].State == "complete" {
			intent, err := readCapture(filepath.Join(candidateRoot, "portfolio", "capture-intents", day.Accounts[index].Broker, mapping.NewRef, day.LogicalDate+".json"))
			if err != nil {
				return fmt.Errorf("automation current_day intent unavailable: %w", err)
			}
			day.Accounts[index].InputGeneration = intent.InputGeneration
		}
	}
	if err := sortCaptureDayRegistrations(&day); err != nil {
		return err
	}
	rewritten, err := json.Marshal(day)
	if err != nil {
		return err
	}
	fields["current_day"] = rewritten
	return writeIndentedJSON(destination, fields, info.Mode().Perm())
}

func copySnapshotGeneration(sourceRoot, candidateRoot string, byOld map[string]AccountRefMapping, manifest *GenerationCopyManifest) error {
	root := filepath.Join(sourceRoot, "portfolio", "snapshots")
	return walkRegularFiles(root, func(path, relative string, raw []byte) error {
		parts := strings.Split(filepath.ToSlash(relative), "/")
		if len(parts) != 4 || !brokerPattern.MatchString(parts[0]) || !refPattern.MatchString(parts[1]) || !validSnapshotScope(parts[2]) {
			return fmt.Errorf("invalid snapshot path %s", relative)
		}
		var identity struct {
			SchemaVersion int    `json:"schema_version"`
			Broker        string `json:"broker"`
			AccountRef    string `json:"account_ref"`
			Scope         string `json:"scope"`
			LogicalDate   string `json:"logical_date"`
		}
		if err := json.Unmarshal(raw, &identity); err != nil || identity.Broker != parts[0] || identity.AccountRef != parts[1] || identity.Scope != parts[2] {
			return fmt.Errorf("snapshot identity mismatch: %s", relative)
		}
		filename := parts[3]
		if identity.SchemaVersion == 1 {
			logicalRef, err := sourceLegacyLogicalRef(sourceRoot, parts[0], parts[1])
			if err != nil {
				return err
			}
			mapping, ok := byOld[logicalRef]
			if !ok {
				return fmt.Errorf("snapshot ref missing from source manifest: %s", logicalRef)
			}
			if strings.HasSuffix(filename, ".v2.json") {
				return fmt.Errorf("legacy snapshot has v2 filename: %s", relative)
			}
			destination := filepath.Join(candidateRoot, "portfolio", "snapshots", filepath.FromSlash(relative))
			if err := writeExactFile(destination, raw, 0o640); err != nil {
				return err
			}
			manifest.LegacyAliases = append(manifest.LegacyAliases, LegacySnapshotAlias{Broker: parts[0], LogicalRef: mapping.NewRef, PhysicalRef: parts[1]})
			manifest.PreservedFiles[filepath.ToSlash(filepath.Join("portfolio", "snapshots", relative))] = digestBytes(raw)
			return nil
		}
		if identity.SchemaVersion != SchemaVersion || !strings.HasSuffix(filename, ".v2.json") {
			return fmt.Errorf("unsupported snapshot generation file: %s", relative)
		}
		mapping, ok := byOld[parts[1]]
		if !ok {
			return fmt.Errorf("snapshot ref missing from source manifest: %s", parts[1])
		}
		var snapshot Snapshot
		if err := json.Unmarshal(raw, &snapshot); err != nil {
			return err
		}
		snapshot.AccountRef = mapping.NewRef
		destination := filepath.Join(candidateRoot, "portfolio", "snapshots", snapshot.Broker, snapshot.AccountRef, snapshot.Scope, snapshot.LogicalDate+".v2.json")
		if existingRaw, err := os.ReadFile(destination); err == nil {
			var existing Snapshot
			candidateCanonical, _ := json.Marshal(snapshot)
			if json.Unmarshal(existingRaw, &existing) != nil {
				return fmt.Errorf("invalid candidate same-day v2 snapshot")
			}
			existingCanonical, _ := json.Marshal(existing)
			if !bytes.Equal(existingCanonical, candidateCanonical) {
				return fmt.Errorf("conflicting same-day v2 snapshot: %s/%s", snapshot.AccountRef, snapshot.LogicalDate)
			}
			return nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return writeIndentedJSON(destination, snapshot, 0o640)
	})
}

func sourceLegacyLogicalRef(sourceRoot, broker, physicalRef string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(sourceRoot, "portfolio", generationManifestFilename))
	if errors.Is(err, os.ErrNotExist) {
		return physicalRef, nil
	}
	if err != nil {
		return "", err
	}
	var manifest GenerationCopyManifest
	if json.Unmarshal(raw, &manifest) != nil || manifest.SchemaVersion != 1 {
		return "", errors.New("invalid source account-ref generation manifest")
	}
	logical := ""
	for _, alias := range manifest.LegacyAliases {
		if alias.Broker == broker && alias.PhysicalRef == physicalRef {
			if logical != "" && logical != alias.LogicalRef {
				return "", errors.New("ambiguous source legacy snapshot alias")
			}
			logical = alias.LogicalRef
		}
	}
	if logical == "" {
		return physicalRef, nil
	}
	return logical, nil
}

func copyOverviewGeneration(sourceRoot, candidateRoot string, byOld map[string]AccountRefMapping) error {
	for _, mode := range []RefreshMode{RefreshFastBalance, RefreshDailyFull} {
		source := filepath.Join(sourceRoot, "portfolio", "overview", string(mode)+".json")
		raw, err := os.ReadFile(source)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		var cache OverviewCache
		if err := json.Unmarshal(raw, &cache); err != nil || validateOverviewCache(cache) != nil || cache.Mode != mode {
			return fmt.Errorf("invalid %s overview generation", mode)
		}
		seen := map[string]bool{}
		for i := range cache.Overview.Accounts {
			mapping, ok := byOld[cache.Overview.Accounts[i].AccountRef]
			if !ok {
				return fmt.Errorf("overview ref missing from source manifest")
			}
			cache.Overview.Accounts[i].AccountRef = mapping.NewRef
			key := cache.Overview.Accounts[i].Broker + "\x00" + mapping.NewRef
			if seen[key] {
				return fmt.Errorf("overview account alias collision")
			}
			seen[key] = true
		}
		destination := filepath.Join(candidateRoot, "portfolio", "overview", string(mode)+".json")
		if err := writeIndentedJSON(destination, cache, 0o640); err != nil {
			return err
		}
	}
	return nil
}

func copyPreservedFile(sourceRoot, candidateRoot, relative string, manifest *GenerationCopyManifest) error {
	source := filepath.Join(sourceRoot, filepath.FromSlash(relative))
	info, err := os.Lstat(source)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("preserved generation surface must be a regular file: %s", relative)
	}
	raw, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	if err := writeExactFile(filepath.Join(candidateRoot, filepath.FromSlash(relative)), raw, info.Mode().Perm()); err != nil {
		return err
	}
	manifest.PreservedFiles[relative] = digestBytes(raw)
	return nil
}

func walkRegularFiles(root string, visit func(path, relative string, raw []byte) error) error {
	if _, err := os.Stat(root); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	return filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == root || entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("generation source contains non-regular file: %s", path)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		return visit(path, relative, raw)
	})
}

func writeExactFile(path string, raw []byte, mode os.FileMode) error {
	return atomicfile.WriteFile(path, raw, atomicfile.ExactFileOptions(mode, ".generation-*.tmp"))
}

func writeIndentedJSON(path string, value any, mode os.FileMode) error {
	return atomicfile.WriteJSONIndent(path, value, true, atomicfile.ExactFileOptions(mode, ".generation-*.tmp"))
}

func digestBytes(raw []byte) string {
	return "sha256:" + hashutil.SHA256Hex(raw)
}

// ReadLegacyV1 resolves a logical alias through the generation manifest, then
// validates the original physical identity before returning exact source bytes.
func (s *Store) ReadLegacyV1(broker, logicalRef, scope, date string) ([]byte, string, error) {
	if !brokerPattern.MatchString(broker) || !refPattern.MatchString(logicalRef) || !validSnapshotScope(scope) || !datePattern.MatchString(date) {
		return nil, "", fmt.Errorf("invalid legacy snapshot key")
	}
	physical, err := s.legacyPhysicalRef(broker, logicalRef)
	if err != nil {
		return nil, "", err
	}
	if !refPattern.MatchString(physical) {
		return nil, "", os.ErrNotExist
	}
	path := filepath.Join(s.root, broker, physical, scope, date+".json")
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, "", err
	}
	var identity struct {
		SchemaVersion int    `json:"schema_version"`
		Broker        string `json:"broker"`
		AccountRef    string `json:"account_ref"`
		Scope         string `json:"scope"`
		LogicalDate   string `json:"logical_date"`
	}
	if json.Unmarshal(raw, &identity) != nil || identity.SchemaVersion != 1 || identity.Broker != broker || identity.AccountRef != physical || identity.Scope != scope || identity.LogicalDate != date {
		return nil, "", errors.New("legacy snapshot identity mismatch")
	}
	return raw, logicalRef, nil
}

func (s *Store) legacyPhysicalRef(broker, logicalRef string) (string, error) {
	manifestPath := filepath.Join(filepath.Dir(s.root), generationManifestFilename)
	rawManifest, err := os.ReadFile(manifestPath)
	if errors.Is(err, os.ErrNotExist) {
		return logicalRef, nil
	}
	if err != nil {
		return "", err
	}
	var manifest GenerationCopyManifest
	if json.Unmarshal(rawManifest, &manifest) != nil || manifest.SchemaVersion != 1 {
		return "", errors.New("invalid account-ref generation manifest")
	}
	physical := ""
	for _, alias := range manifest.LegacyAliases {
		if alias.Broker == broker && alias.LogicalRef == logicalRef {
			if physical != "" && physical != alias.PhysicalRef {
				return "", errors.New("ambiguous legacy snapshot alias")
			}
			physical = alias.PhysicalRef
		}
	}
	if physical == "" {
		return logicalRef, nil
	}
	return physical, nil
}
