package main

// Offline account-reference key rotation CLI (WTS #71 / N14-G).
//
// It never calls a broker API. Keys and account identities are read only from
// 0600/0640 regular files; every report contains opaque refs and counters, never
// key material or account numbers.

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/fentanest/mytradingdesk/pkg/svckit/atomicfile"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/handlers"
	portfoliomodel "github.com/koreainvestment/open-trading-api/api-gateway-go/portfolio"
	pricingmodel "github.com/koreainvestment/open-trading-api/api-gateway-go/pricing"
)

const (
	maxKeyFileSize     = 4096
	maxAccountMapSize  = 65536
	minKeySize         = 32
	keyRotateSchema    = 1
	keyRotateUsageText = "usage: portfolio-key-rotate <status|plan|apply|verify|resume|abort> [flags]"
)

var keySelectorPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

type options struct {
	dataRoot       string
	oldKeyFile     string
	newKeyFile     string
	accountMapFile string
	credentialsDir string
	keySelector    string
	allowOrphans   bool
	outReport      string
	contractFile   string
	complete       bool
	sourceRoot     string
	candidateRoot  string
}

type accountMapEntry struct {
	Broker      string `json:"broker"`
	Identity    string `json:"identity"`
	OldIdentity string `json:"old_identity"`
	NewIdentity string `json:"new_identity"`
}

type accountMapFile struct {
	Accounts []accountMapEntry `json:"accounts"`
}

type mappingReport struct {
	OldRef string `json:"old_ref"`
	NewRef string `json:"new_ref"`
	Broker string `json:"broker"`
	Orphan bool   `json:"orphan"`
}

type fingerprintFile struct {
	SchemaVersion int    `json:"schema_version"`
	Domain        string `json:"domain"`
	Fingerprint   string `json:"fingerprint"`
	CreatedAt     string `json:"created_at"`
	GenerationID  string `json:"generation_id"`
	KeySelector   string `json:"key_selector"`
}

type statusReport struct {
	SchemaVersion      int                                `json:"schema_version"`
	DataRoot           string                             `json:"data_root"`
	ActiveGeneration   *portfoliomodel.RotationGeneration `json:"active_generation,omitempty"`
	RotationPhase      string                             `json:"rotation_phase,omitempty"`
	RotationCandidate  *portfoliomodel.RotationGeneration `json:"rotation_candidate,omitempty"`
	PricingFingerprint string                             `json:"pricing_fingerprint,omitempty"`
	RuntimeLockHeld    bool                               `json:"runtime_lock_held"`
}

type planReport struct {
	SchemaVersion           int             `json:"schema_version"`
	ActiveGenerationID      string          `json:"active_generation_id,omitempty"`
	ActiveRoot              string          `json:"active_root"`
	SourceManifestHash      string          `json:"source_manifest_hash"`
	SurfaceCounts           map[string]int  `json:"surface_counts"`
	NewKeyFingerprint       string          `json:"new_key_fingerprint"`
	SameKey                 bool            `json:"same_key"`
	RemapCount              int             `json:"remap_count"`
	OrphanCount             int             `json:"orphan_count"`
	OrphanBlocked           bool            `json:"orphan_blocked"`
	PricingFingerprintMatch bool            `json:"pricing_fingerprint_match"`
	Mappings                []mappingReport `json:"mappings"`
}

type applyReport struct {
	SchemaVersion   int    `json:"schema_version"`
	OldGenerationID string `json:"old_generation_id"`
	NewGenerationID string `json:"new_generation_id"`
	Phase           string `json:"phase"`
	VerificationOK  bool   `json:"verification_ok"`
	Mappings        int    `json:"mappings"`
	Orphans         int    `json:"orphans"`
	NextSteps       string `json:"next_steps"`
}

type resumeReport struct {
	SchemaVersion int    `json:"schema_version"`
	Phase         string `json:"phase"`
	GenerationID  string `json:"generation_id,omitempty"`
	Completed     bool   `json:"completed"`
	Message       string `json:"message"`
}

type abortReport struct {
	SchemaVersion int    `json:"schema_version"`
	AbortedPhase  string `json:"aborted_phase"`
	CandidateID   string `json:"candidate_id"`
	Removed       bool   `json:"removed"`
	Message       string `json:"message"`
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, keyRotateUsageText)
		os.Exit(2)
	}
	command := os.Args[1]
	run, ok := map[string]func([]string) error{
		"status": runStatus, "plan": runPlan, "apply": runApply,
		"verify": runVerify, "resume": runResume, "abort": runAbort,
	}[command]
	if !ok {
		fmt.Fprintln(os.Stderr, keyRotateUsageText)
		os.Exit(2)
	}
	if err := run(os.Args[2:]); err != nil {
		fmt.Fprintf(os.Stderr, "portfolio-key-rotate %s: %v\n", command, err)
		os.Exit(1)
	}
}

func parseOptions(command string, args []string) (options, error) {
	opts := options{dataRoot: os.Getenv("DATA_ROOT")}
	set := flag.NewFlagSet(command, flag.ContinueOnError)
	set.SetOutput(io.Discard)
	set.StringVar(&opts.dataRoot, "data-root", opts.dataRoot, "gateway data root")
	set.StringVar(&opts.oldKeyFile, "old-key-file", "", "current HMAC key file")
	set.StringVar(&opts.newKeyFile, "new-key-file", "", "new HMAC key file")
	set.StringVar(&opts.accountMapFile, "account-map-file", "", "account identity mapping file")
	set.StringVar(&opts.credentialsDir, "credentials-dir", "", "owner secret directory")
	set.StringVar(&opts.keySelector, "key-selector", "", "opaque key selector")
	set.BoolVar(&opts.allowOrphans, "allow-orphans", false, "allow orphan account refs")
	set.StringVar(&opts.outReport, "out-report", "", "write JSON report to this file")
	set.StringVar(&opts.contractFile, "contract-file", "", "pricing contract file")
	set.BoolVar(&opts.complete, "complete", false, "complete a Ready rotation")
	set.StringVar(&opts.sourceRoot, "source-root", "", "explicit source root for verify")
	set.StringVar(&opts.candidateRoot, "candidate-root", "", "explicit candidate root for verify")
	if err := set.Parse(args); err != nil {
		return options{}, err
	}
	if strings.TrimSpace(opts.dataRoot) == "" {
		return options{}, errors.New("--data-root is required")
	}
	opts.dataRoot = filepath.Clean(opts.dataRoot)
	if strings.TrimSpace(opts.keySelector) != "" && !keySelectorPattern.MatchString(strings.TrimSpace(opts.keySelector)) {
		return options{}, errors.New("--key-selector is invalid")
	}
	return opts, nil
}

func rotationRoot(dataRoot string) string {
	return filepath.Join(dataRoot, "portfolio", "rotation")
}

func generationsRoot(dataRoot string) string {
	return filepath.Join(dataRoot, "portfolio", "generations")
}

func readBoundedFile(path string, maxSize int64, minSize int) ([]byte, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("input file path is required")
	}
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_CLOEXEC|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, errors.New("input file cannot be opened")
	}
	file := os.NewFile(uintptr(fd), path)
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, errors.New("input file cannot be inspected")
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("input file must be a regular file")
	}
	if perm := info.Mode().Perm(); perm != 0o600 && perm != 0o640 {
		return nil, errors.New("input file mode must be 0600 or 0640")
	}
	raw, err := io.ReadAll(io.LimitReader(file, maxSize+1))
	if err != nil {
		return nil, errors.New("input file cannot be read")
	}
	if int64(len(raw)) > maxSize {
		return nil, errors.New("input file is too large")
	}
	value := strings.TrimSpace(string(raw))
	if len(value) < minSize {
		return nil, errors.New("input file is too short")
	}
	return []byte(value), nil
}

func readKeyFile(path string) ([]byte, error) {
	return readBoundedFile(path, maxKeyFileSize, minKeySize)
}

func readAccountMap(path string) ([]accountMapEntry, error) {
	raw, err := readBoundedFile(path, maxAccountMapSize, 2)
	if err != nil {
		return nil, err
	}
	var parsed accountMapFile
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, errors.New("account map file is invalid")
	}
	return parsed.Accounts, nil
}

func evalPath(path string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(absolute); err == nil {
		return resolved, nil
	}
	if resolved, err := filepath.EvalSymlinks(filepath.Dir(absolute)); err == nil {
		return filepath.Join(resolved, filepath.Base(absolute)), nil
	}
	return absolute, nil
}

func assertOutside(path, base, label string) error {
	if strings.TrimSpace(path) == "" || strings.TrimSpace(base) == "" {
		return nil
	}
	resolvedPath, err := evalPath(path)
	if err != nil {
		return fmt.Errorf("%s path is invalid", label)
	}
	resolvedBase, err := evalPath(base)
	if err != nil {
		return fmt.Errorf("%s base path is invalid", label)
	}
	relative, err := filepath.Rel(resolvedBase, resolvedPath)
	if err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(os.PathSeparator)) {
		return fmt.Errorf("%s must be outside the credential and portfolio directories", label)
	}
	return nil
}

func validatePaths(opts options) error {
	portfolio := filepath.Join(opts.dataRoot, "portfolio")
	for _, item := range []struct {
		path  string
		label string
	}{
		{opts.newKeyFile, "--new-key-file"},
		{opts.accountMapFile, "--account-map-file"},
		{opts.outReport, "--out-report"},
	} {
		if strings.TrimSpace(item.path) == "" {
			continue
		}
		if err := assertOutside(item.path, portfolio, item.label); err != nil {
			return err
		}
		if opts.credentialsDir != "" {
			if err := assertOutside(item.path, opts.credentialsDir, item.label); err != nil {
				return err
			}
		}
	}
	return nil
}

func readFingerprint(root string) (*fingerprintFile, error) {
	raw, err := os.ReadFile(filepath.Join(root, "settings", "pricing-key-fingerprint.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var metadata fingerprintFile
	if err := json.Unmarshal(raw, &metadata); err != nil {
		return nil, errors.New("pricing key fingerprint is invalid")
	}
	// Older stores wrote the bare 64-character hex digest. Normalize it the
	// same way the pricing store does so a legacy generation is not refused.
	if !strings.HasPrefix(metadata.Fingerprint, "sha256:") && len(metadata.Fingerprint) == 64 {
		if _, err := hex.DecodeString(metadata.Fingerprint); err == nil {
			metadata.Fingerprint = "sha256:" + strings.ToLower(metadata.Fingerprint)
		}
	}
	return &metadata, nil
}

func resolveActiveRoot(dataRoot string) (string, *portfoliomodel.ActiveGenerationPointer, error) {
	pointer, err := portfoliomodel.ReadActiveGenerationPointer(rotationRoot(dataRoot))
	if errors.Is(err, os.ErrNotExist) {
		return dataRoot, nil, nil
	}
	if err != nil {
		return "", nil, errors.New("active generation pointer is unreadable")
	}
	return filepath.Join(generationsRoot(dataRoot), pointer.ID), &pointer, nil
}

func readRotationState(dataRoot string) (*portfoliomodel.RotationState, error) {
	raw, err := os.ReadFile(filepath.Join(rotationRoot(dataRoot), "rotation-state.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var state portfoliomodel.RotationState
	if err := json.Unmarshal(raw, &state); err != nil {
		return nil, errors.New("rotation state is invalid")
	}
	return &state, nil
}

func collectIdentities(opts options) ([]portfoliomodel.AccountIdentityMapping, error) {
	fromFile := map[string]bool{}
	entries := []accountMapEntry{}
	if strings.TrimSpace(opts.accountMapFile) != "" {
		parsed, err := readAccountMap(opts.accountMapFile)
		if err != nil {
			return nil, err
		}
		for _, entry := range parsed {
			broker := strings.ToLower(strings.TrimSpace(entry.Broker))
			if broker == "" {
				return nil, errors.New("account map broker is required")
			}
			fromFile[broker] = true
		}
		entries = parsed
	}
	out := []portfoliomodel.AccountIdentityMapping{}
	if strings.TrimSpace(opts.credentialsDir) != "" {
		cfg, err := config.LoadCredentialDirOnly(opts.credentialsDir)
		if err != nil {
			return nil, errors.New("credential directory is unreadable")
		}
		kisProduct := strings.TrimSpace(cfg.MyProd)
		if kisProduct == "" {
			kisProduct = "01"
		}
		kiwoomProduct := strings.TrimSpace(cfg.KiwoomProductCode)
		if kiwoomProduct == "" {
			kiwoomProduct = "01"
		}
		if account := strings.TrimSpace(cfg.MyAcctStock); account != "" && !fromFile["kis"] {
			out = append(out, portfoliomodel.AccountIdentityMapping{Broker: "kis", OldIdentity: account + "-" + kisProduct, NewIdentity: account + "-" + kisProduct})
		}
		if account := strings.TrimSpace(cfg.KiwoomProdAccount); account != "" && !fromFile["kiwoom"] {
			out = append(out, portfoliomodel.AccountIdentityMapping{Broker: "kiwoom", OldIdentity: account + "-" + kiwoomProduct, NewIdentity: account + "-" + kiwoomProduct})
		}
		if account := strings.TrimSpace(cfg.LSProdAccount); account != "" && !fromFile["ls"] {
			out = append(out, portfoliomodel.AccountIdentityMapping{Broker: "ls", OldIdentity: account, NewIdentity: account})
		}
	}
	for _, entry := range entries {
		broker := strings.ToLower(strings.TrimSpace(entry.Broker))
		oldIdentity := strings.TrimSpace(entry.OldIdentity)
		if oldIdentity == "" {
			oldIdentity = strings.TrimSpace(entry.Identity)
		}
		newIdentity := strings.TrimSpace(entry.NewIdentity)
		if newIdentity == "" {
			newIdentity = strings.TrimSpace(entry.Identity)
		}
		if newIdentity == "" {
			newIdentity = oldIdentity
		}
		if oldIdentity == "" {
			return nil, errors.New("account map identity is required")
		}
		out = append(out, portfoliomodel.AccountIdentityMapping{Broker: broker, OldIdentity: oldIdentity, NewIdentity: newIdentity})
	}
	if len(out) == 0 {
		return nil, errors.New("no account identities were provided")
	}
	return out, nil
}

func defaultKeySelector() string {
	return "rot-" + time.Now().UTC().Format("20060102T150405Z")
}

func resolveKeySelector(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		value = defaultKeySelector()
	}
	if !keySelectorPattern.MatchString(value) {
		return "", errors.New("--key-selector is invalid")
	}
	return value, nil
}

func contractPath(value string) string {
	if configured := strings.TrimSpace(value); configured != "" {
		return configured
	}
	if configured := strings.TrimSpace(os.Getenv("PRICING_CONTRACT_FILE")); configured != "" {
		return configured
	}
	for _, candidate := range []string{
		"/app/contracts/cost-pricing-defaults.json",
		"contracts/cost-pricing-defaults.json",
		"../contracts/cost-pricing-defaults.json",
		"../../contracts/cost-pricing-defaults.json",
	} {
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	return "/app/contracts/cost-pricing-defaults.json"
}

func emitReport(opts options, value any) error {
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	if strings.TrimSpace(opts.outReport) != "" {
		return atomicfile.WriteFile(opts.outReport, raw, atomicfile.Options{Mode: 0o600})
	}
	_, err = os.Stdout.Write(raw)
	return err
}

func resolveRotationInputs(opts options) (activeRoot string, pointer *portfoliomodel.ActiveGenerationPointer, manifest portfoliomodel.SourceManifest, oldKey, newKey []byte, mappings []portfoliomodel.AccountRefMapping, err error) {
	activeRoot, pointer, err = resolveActiveRoot(opts.dataRoot)
	if err != nil {
		return "", nil, portfoliomodel.SourceManifest{}, nil, nil, nil, err
	}
	manifest, err = portfoliomodel.ScanSourceManifest(activeRoot)
	if err != nil {
		return "", nil, portfoliomodel.SourceManifest{}, nil, nil, nil, errors.New("source manifest scan failed")
	}
	oldKey, err = readKeyFile(opts.oldKeyFile)
	if err != nil {
		return "", nil, portfoliomodel.SourceManifest{}, nil, nil, nil, err
	}
	newKey, err = readKeyFile(opts.newKeyFile)
	if err != nil {
		return "", nil, portfoliomodel.SourceManifest{}, nil, nil, nil, err
	}
	identities, err := collectIdentities(opts)
	if err != nil {
		return "", nil, portfoliomodel.SourceManifest{}, nil, nil, nil, err
	}
	mappings, err = portfoliomodel.BuildRotationMappings(oldKey, newKey, identities, manifest)
	if err != nil {
		return "", nil, portfoliomodel.SourceManifest{}, nil, nil, nil, err
	}
	return activeRoot, pointer, manifest, oldKey, newKey, mappings, nil
}

func runStatus(args []string) error {
	opts, err := parseOptions("status", args)
	if err != nil {
		return err
	}
	report := statusReport{SchemaVersion: keyRotateSchema, DataRoot: opts.dataRoot}
	pointer, pointerErr := portfoliomodel.ReadActiveGenerationPointer(rotationRoot(opts.dataRoot))
	if pointerErr == nil {
		generation := pointer.RotationGeneration
		report.ActiveGeneration = &generation
	} else if !errors.Is(pointerErr, os.ErrNotExist) {
		return errors.New("active generation pointer is unreadable")
	}
	state, err := readRotationState(opts.dataRoot)
	if err != nil {
		return err
	}
	if state != nil {
		report.RotationPhase = string(state.Phase)
		candidate := state.Candidate
		report.RotationCandidate = &candidate
	}
	activeRoot := opts.dataRoot
	if report.ActiveGeneration != nil {
		activeRoot = filepath.Join(generationsRoot(opts.dataRoot), report.ActiveGeneration.ID)
	}
	if fingerprint, err := readFingerprint(activeRoot); err == nil && fingerprint != nil {
		report.PricingFingerprint = fingerprint.Fingerprint
	}
	held, err := portfoliomodel.ProbeRuntimeLockHeld(rotationRoot(opts.dataRoot))
	if err != nil {
		return errors.New("runtime lock could not be probed")
	}
	report.RuntimeLockHeld = held
	return emitReport(opts, report)
}

func runPlan(args []string) error {
	opts, err := parseOptions("plan", args)
	if err != nil {
		return err
	}
	if err := validatePaths(opts); err != nil {
		return err
	}
	activeRoot, pointer, manifest, oldKey, newKey, mappings, err := resolveRotationInputs(opts)
	if err != nil {
		return err
	}
	report := planReport{
		SchemaVersion:      keyRotateSchema,
		ActiveRoot:         activeRoot,
		SourceManifestHash: manifest.SourceManifestHash,
		SurfaceCounts:      manifest.SurfaceCounts,
		NewKeyFingerprint:  pricingmodel.KeyFingerprint(newKey),
		SameKey:            pricingmodel.KeyFingerprint(oldKey) == pricingmodel.KeyFingerprint(newKey),
		Mappings:           []mappingReport{},
	}
	if pointer != nil {
		report.ActiveGenerationID = pointer.ID
	}
	fingerprint, err := readFingerprint(activeRoot)
	if err != nil {
		return errors.New("pricing key fingerprint is unreadable")
	}
	if fingerprint != nil {
		report.PricingFingerprintMatch = fingerprint.Fingerprint == pricingmodel.KeyFingerprint(oldKey)
	} else {
		report.PricingFingerprintMatch = true
	}
	for _, mapping := range mappings {
		report.Mappings = append(report.Mappings, mappingReport{OldRef: mapping.OldRef, NewRef: mapping.NewRef, Broker: mapping.Broker, Orphan: mapping.Orphan})
		if mapping.Orphan {
			report.OrphanCount++
		}
		if mapping.OldRef != mapping.NewRef {
			report.RemapCount++
		}
	}
	report.OrphanBlocked = report.OrphanCount > 0 && !opts.allowOrphans
	return emitReport(opts, report)
}

func runApply(args []string) error {
	opts, err := parseOptions("apply", args)
	if err != nil {
		return err
	}
	if err := validatePaths(opts); err != nil {
		return err
	}
	if strings.TrimSpace(opts.oldKeyFile) == "" || strings.TrimSpace(opts.newKeyFile) == "" {
		return errors.New("--old-key-file and --new-key-file are required")
	}
	keySelector, err := resolveKeySelector(opts.keySelector)
	if err != nil {
		return err
	}
	activeRoot, pointer, manifest, oldKey, newKey, mappings, err := resolveRotationInputs(opts)
	if err != nil {
		return err
	}
	oldFingerprint := pricingmodel.KeyFingerprint(oldKey)
	newFingerprint := pricingmodel.KeyFingerprint(newKey)
	fingerprint, err := readFingerprint(activeRoot)
	if err != nil {
		return errors.New("pricing key fingerprint is unreadable")
	}
	if fingerprint != nil && fingerprint.Fingerprint != oldFingerprint {
		return errors.New("old key does not match the active pricing fingerprint")
	}
	orphans := 0
	remaps := 0
	for _, mapping := range mappings {
		if mapping.Orphan {
			orphans++
		}
		if mapping.OldRef != mapping.NewRef {
			remaps++
		}
	}
	if orphans > 0 && !opts.allowOrphans {
		return errors.New("orphan account refs exist; pass --allow-orphans to continue")
	}
	sameKey := oldFingerprint == newFingerprint
	if sameKey && remaps == 0 {
		return errors.New("same-key rotation requires at least one changed account ref")
	}

	runtimeLock, err := portfoliomodel.AcquireRuntimeLockExclusive(rotationRoot(opts.dataRoot))
	if err != nil {
		return errors.New("api-gateway is running or the runtime lock is unavailable")
	}
	defer portfoliomodel.ReleaseFileLock(runtimeLock)

	rotationState, err := readRotationState(opts.dataRoot)
	if err != nil {
		return err
	}
	var old portfoliomodel.RotationGeneration
	if pointer != nil {
		if rotationState != nil && rotationState.Candidate != pointer.RotationGeneration {
			return errors.New("rotation state and active generation pointer disagree")
		}
		old = pointer.RotationGeneration
		// This round's scan is the authority for old and candidate identity.
		old.SourceManifestHash = manifest.SourceManifestHash
	} else {
		old = portfoliomodel.RotationGeneration{
			ID:                 "gen-startup-" + strings.TrimPrefix(oldFingerprint, "sha256:")[:8],
			KeySelector:        "startup",
			KeyFingerprint:     oldFingerprint,
			SourceManifestHash: manifest.SourceManifestHash,
		}
	}
	generationID, err := portfoliomodel.NewGenerationID(time.Now().UTC(), newFingerprint)
	if err != nil {
		return err
	}
	candidate := portfoliomodel.RotationGeneration{
		ID:                 generationID,
		KeySelector:        keySelector,
		KeyFingerprint:     newFingerprint,
		SourceManifestHash: manifest.SourceManifestHash,
		AppliedLSN:         old.AppliedLSN,
	}
	candidateRoot := filepath.Join(generationsRoot(opts.dataRoot), candidate.ID)
	if _, err := os.Lstat(candidateRoot); err == nil {
		return errors.New("candidate generation root already exists")
	} else if !errors.Is(err, os.ErrNotExist) {
		return errors.New("candidate generation root cannot be inspected")
	}
	rotation, err := portfoliomodel.OpenAccountRefRotationWithOptions(rotationRoot(opts.dataRoot), old, candidate, portfoliomodel.RotationOpenOptions{AllowSameKeyForRemap: sameKey, ArchiveCompleted: true})
	if err != nil {
		return err
	}
	defer rotation.Close()
	if err := rotation.Advance(); err != nil {
		return err
	}
	if _, err := portfoliomodel.PreparePortfolioGeneration(activeRoot, candidateRoot, mappings, candidate); err != nil {
		return fmt.Errorf("candidate portfolio copy failed: %w", err)
	}
	pricingMappings := make(map[string]string, len(mappings))
	for _, mapping := range mappings {
		pricingMappings[mapping.OldRef] = mapping.NewRef
	}
	if err := pricingmodel.PrepareGeneration(activeRoot, candidateRoot, pricingMappings, candidate.ID, candidate.KeySelector, newFingerprint, time.Now().UTC()); err != nil {
		return fmt.Errorf("candidate pricing preparation failed: %w", err)
	}
	if err := handlers.PrepareAuditGeneration(opts.dataRoot, candidateRoot); err != nil {
		return fmt.Errorf("candidate audit copy failed: %w", err)
	}
	if err := rotation.Advance(); err != nil {
		return err
	}
	report, err := handlers.VerifyPortfolioKeyRotation(activeRoot, candidateRoot, opts.dataRoot, contractPath(opts.contractFile), oldKey, newKey, mappings)
	if err != nil {
		return fmt.Errorf("rotation verification failed; run abort to discard the candidate: %w", err)
	}
	if err := rotation.Advance(); err != nil {
		return err
	}
	if err := rotation.Advance(); err != nil {
		return err
	}
	return emitReport(opts, applyReport{
		SchemaVersion:   keyRotateSchema,
		OldGenerationID: old.ID,
		NewGenerationID: candidate.ID,
		Phase:           string(rotation.State().Phase),
		VerificationOK:  report.OK,
		Mappings:        len(mappings) - orphans,
		Orphans:         orphans,
		NextSteps:       "replace the portfolio-account-hmac-key file, then restart api-gateway",
	})
}

func runVerify(args []string) error {
	opts, err := parseOptions("verify", args)
	if err != nil {
		return err
	}
	if err := validatePaths(opts); err != nil {
		return err
	}
	sourceRoot := strings.TrimSpace(opts.sourceRoot)
	candidateRoot := strings.TrimSpace(opts.candidateRoot)
	if sourceRoot == "" || candidateRoot == "" {
		state, err := readRotationState(opts.dataRoot)
		if err != nil {
			return err
		}
		if state == nil {
			if candidateRoot == "" {
				return errors.New("--candidate-root is required when no rotation state exists")
			}
			if sourceRoot == "" {
				activeRoot, _, err := resolveActiveRoot(opts.dataRoot)
				if err != nil {
					return err
				}
				sourceRoot = activeRoot
			}
		} else {
			if !portfoliomodel.ValidGenerationID(state.Candidate.ID) || !portfoliomodel.ValidGenerationID(state.Old.ID) {
				return errors.New("rotation state generation id is invalid")
			}
			if candidateRoot == "" {
				candidateRoot = filepath.Join(generationsRoot(opts.dataRoot), state.Candidate.ID)
			}
			if sourceRoot == "" {
				oldRoot := filepath.Join(generationsRoot(opts.dataRoot), state.Old.ID)
				if info, err := os.Lstat(oldRoot); err == nil && info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
					sourceRoot = oldRoot
				} else {
					sourceRoot = opts.dataRoot
				}
			}
		}
	}
	manifest, err := portfoliomodel.ScanSourceManifest(sourceRoot)
	if err != nil {
		return errors.New("source manifest scan failed")
	}
	oldKey, err := readKeyFile(opts.oldKeyFile)
	if err != nil {
		return err
	}
	newKey, err := readKeyFile(opts.newKeyFile)
	if err != nil {
		return err
	}
	identities, err := collectIdentities(opts)
	if err != nil {
		return err
	}
	mappings, err := portfoliomodel.BuildRotationMappings(oldKey, newKey, identities, manifest)
	if err != nil {
		return err
	}
	report, err := handlers.VerifyPortfolioKeyRotation(sourceRoot, candidateRoot, opts.dataRoot, contractPath(opts.contractFile), oldKey, newKey, mappings)
	if err != nil {
		if emitErr := emitReport(opts, report); emitErr != nil {
			return emitErr
		}
		return err
	}
	return emitReport(opts, report)
}

func runResume(args []string) error {
	opts, err := parseOptions("resume", args)
	if err != nil {
		return err
	}
	if err := validatePaths(opts); err != nil {
		return err
	}
	runtimeLock, err := portfoliomodel.AcquireRuntimeLockExclusive(rotationRoot(opts.dataRoot))
	if err != nil {
		return errors.New("api-gateway is running or the runtime lock is unavailable")
	}
	defer portfoliomodel.ReleaseFileLock(runtimeLock)
	rotation, err := portfoliomodel.ResumeAccountRefRotation(rotationRoot(opts.dataRoot))
	if err != nil {
		return err
	}
	defer rotation.Close()
	state := rotation.State()
	report := resumeReport{SchemaVersion: keyRotateSchema, Phase: string(state.Phase), GenerationID: state.Candidate.ID, Message: "rotation resumes at the reported phase"}
	if state.Phase == portfoliomodel.RotationPublished || state.Phase == portfoliomodel.RotationRetiring {
		report.Completed = true
		report.Message = "rotation is already published"
		return emitReport(opts, report)
	}
	if state.Phase == portfoliomodel.RotationReady && !opts.complete {
		report.Message = "rotation is Ready; run resume --complete after verification"
	}
	if opts.complete {
		if state.Phase != portfoliomodel.RotationReady {
			report.Message = "only a Ready rotation can be completed"
			if err := emitReport(opts, report); err != nil {
				return err
			}
			return errors.New("only a Ready rotation can be completed")
		}
		activeRoot, _, err := resolveActiveRoot(opts.dataRoot)
		if err != nil {
			return err
		}
		candidateRoot := filepath.Join(generationsRoot(opts.dataRoot), state.Candidate.ID)
		manifest, err := portfoliomodel.ScanSourceManifest(activeRoot)
		if err != nil {
			return errors.New("source manifest scan failed")
		}
		oldKey, err := readKeyFile(opts.oldKeyFile)
		if err != nil {
			return err
		}
		newKey, err := readKeyFile(opts.newKeyFile)
		if err != nil {
			return err
		}
		if pricingmodel.KeyFingerprint(oldKey) != state.Old.KeyFingerprint {
			return errors.New("old key does not match the durable rotation state")
		}
		if pricingmodel.KeyFingerprint(newKey) != state.Candidate.KeyFingerprint {
			return errors.New("new key does not match the durable rotation state")
		}
		if manifest.SourceManifestHash != state.Old.SourceManifestHash {
			return errors.New("source manifest hash does not match the durable rotation state")
		}
		identities, err := collectIdentities(opts)
		if err != nil {
			return err
		}
		mappings, err := portfoliomodel.BuildRotationMappings(oldKey, newKey, identities, manifest)
		if err != nil {
			return err
		}
		verification, err := handlers.VerifyPortfolioKeyRotation(activeRoot, candidateRoot, opts.dataRoot, contractPath(opts.contractFile), oldKey, newKey, mappings)
		if err != nil {
			return fmt.Errorf("rotation verification failed: %w", err)
		}
		if !verification.OK {
			return errors.New("rotation verification failed")
		}
		if err := rotation.Advance(); err != nil {
			return err
		}
		report.Phase = string(rotation.State().Phase)
		report.Completed = true
		report.Message = "rotation published; replace the key file and restart api-gateway"
	}
	return emitReport(opts, report)
}

func runAbort(args []string) error {
	opts, err := parseOptions("abort", args)
	if err != nil {
		return err
	}
	if err := validatePaths(opts); err != nil {
		return err
	}
	runtimeLock, err := portfoliomodel.AcquireRuntimeLockExclusive(rotationRoot(opts.dataRoot))
	if err != nil {
		return errors.New("api-gateway is running or the runtime lock is unavailable")
	}
	defer portfoliomodel.ReleaseFileLock(runtimeLock)
	state, err := portfoliomodel.AbortAccountRefRotation(rotationRoot(opts.dataRoot))
	if err != nil {
		return err
	}
	if !portfoliomodel.ValidGenerationID(state.Candidate.ID) {
		return errors.New("aborted candidate generation id is invalid")
	}
	removed := false
	candidateRoot := filepath.Join(generationsRoot(opts.dataRoot), state.Candidate.ID)
	if err := os.RemoveAll(candidateRoot); err != nil {
		return errors.New("candidate generation directory could not be removed")
	}
	if _, err := os.Lstat(candidateRoot); errors.Is(err, os.ErrNotExist) {
		removed = true
	}
	return emitReport(opts, abortReport{
		SchemaVersion: keyRotateSchema,
		AbortedPhase:  string(state.Phase),
		CandidateID:   state.Candidate.ID,
		Removed:       removed,
		Message:       "aborted rotation discarded; active-generation.json was not modified",
	})
}
