package portfolio

// N14-G key rotation manifest. Scans every portfolio surface that can carry an
// account_ref, and builds old->new mappings from in-memory identities. It never
// reads a key file, account number, or broker API and emits only opaque refs.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type SourceManifest struct {
	Refs               map[string]string `json:"refs"`
	SourceManifestHash string            `json:"source_manifest_hash"`
	SurfaceCounts      map[string]int    `json:"surface_counts"`
}

type AccountIdentityMapping struct {
	Broker      string `json:"broker"`
	OldIdentity string `json:"old_identity"`
	NewIdentity string `json:"new_identity"`
}

// ScanSourceManifest reads the six account-ref surfaces under sourceRoot. A
// known broker never silently replaces another known broker for the same ref.
func ScanSourceManifest(sourceRoot string) (SourceManifest, error) {
	sourceRoot = filepath.Clean(strings.TrimSpace(sourceRoot))
	if sourceRoot == "." {
		return SourceManifest{}, errors.New("invalid source root")
	}
	manifest := SourceManifest{Refs: map[string]string{}, SurfaceCounts: map[string]int{}}
	observe := func(ref, broker string) error {
		if !refPattern.MatchString(ref) {
			return fmt.Errorf("source manifest ref is invalid")
		}
		broker = strings.ToLower(strings.TrimSpace(broker))
		existing, ok := manifest.Refs[ref]
		if !ok {
			manifest.Refs[ref] = broker
			return nil
		}
		if existing != "" && broker != "" && existing != broker {
			return fmt.Errorf("source manifest broker conflict for %s", ref)
		}
		if existing == "" {
			manifest.Refs[ref] = broker
		}
		return nil
	}

	snapshotRoot := filepath.Join(sourceRoot, "portfolio", "snapshots")
	if err := walkRegularFiles(snapshotRoot, func(_ string, relative string, raw []byte) error {
		parts := strings.Split(filepath.ToSlash(relative), "/")
		if len(parts) != 4 || !brokerPattern.MatchString(parts[0]) || !refPattern.MatchString(parts[1]) || !validSnapshotScope(parts[2]) {
			return fmt.Errorf("invalid snapshot path %s", relative)
		}
		var identity struct {
			SchemaVersion int    `json:"schema_version"`
			Broker        string `json:"broker"`
			AccountRef    string `json:"account_ref"`
			Scope         string `json:"scope"`
		}
		if err := json.Unmarshal(raw, &identity); err != nil || identity.Broker != parts[0] || identity.AccountRef != parts[1] || identity.Scope != parts[2] {
			return fmt.Errorf("snapshot identity mismatch: %s", relative)
		}
		logical := parts[1]
		if identity.SchemaVersion == 1 {
			resolved, err := sourceLegacyLogicalRef(sourceRoot, parts[0], parts[1])
			if err != nil {
				return err
			}
			logical = resolved
		}
		manifest.SurfaceCounts["snapshots"]++
		return observe(logical, parts[0])
	}); err != nil {
		return SourceManifest{}, err
	}

	for _, mode := range []RefreshMode{RefreshFastBalance, RefreshDailyFull} {
		raw, err := os.ReadFile(filepath.Join(sourceRoot, "portfolio", "overview", string(mode)+".json"))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return SourceManifest{}, err
		}
		var cache OverviewCache
		if err := json.Unmarshal(raw, &cache); err != nil || validateOverviewCache(cache) != nil {
			return SourceManifest{}, fmt.Errorf("invalid overview manifest surface")
		}
		manifest.SurfaceCounts["overview"]++
		for _, account := range cache.Overview.Accounts {
			if err := observe(account.AccountRef, account.Broker); err != nil {
				return SourceManifest{}, err
			}
		}
	}

	captureRoot := filepath.Join(sourceRoot, "portfolio", "capture-intents")
	if err := walkRegularFiles(captureRoot, func(_ string, relative string, _ []byte) error {
		if relative == ".writer.lock" {
			return nil
		}
		parts := strings.Split(filepath.ToSlash(relative), "/")
		if len(parts) != 3 || !brokerPattern.MatchString(parts[0]) || !refPattern.MatchString(parts[1]) || filepath.Ext(parts[2]) != ".json" {
			return fmt.Errorf("invalid capture-intent path %s", relative)
		}
		manifest.SurfaceCounts["capture-intents"]++
		return observe(parts[1], parts[0])
	}); err != nil {
		return SourceManifest{}, err
	}

	daysRoot := filepath.Join(sourceRoot, "portfolio", "automation", "days")
	if err := walkRegularFiles(daysRoot, func(_ string, relative string, raw []byte) error {
		if relative == ".writer.lock" {
			return nil
		}
		if strings.Contains(filepath.ToSlash(relative), "/") || filepath.Ext(relative) != ".json" {
			return fmt.Errorf("invalid capture-day path %s", relative)
		}
		var day CaptureDayState
		if err := json.Unmarshal(raw, &day); err != nil || day.SchemaVersion != 2 || len(day.Expected) != len(day.Accounts) {
			return fmt.Errorf("invalid capture day %s", relative)
		}
		manifest.SurfaceCounts["automation-days"]++
		for _, registration := range day.Expected {
			if registration.AccountRef == "" {
				continue
			}
			if err := observe(registration.AccountRef, registration.Broker); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return SourceManifest{}, err
	}

	stateRaw, err := os.ReadFile(filepath.Join(sourceRoot, "portfolio", "automation", "state.json"))
	if err == nil {
		manifest.SurfaceCounts["automation-state"]++
		fields := map[string]json.RawMessage{}
		if err := json.Unmarshal(stateRaw, &fields); err != nil {
			return SourceManifest{}, fmt.Errorf("invalid portfolio automation state")
		}
		if currentDay, ok := fields["current_day"]; ok && string(currentDay) != "null" {
			var day CaptureDayState
			if err := json.Unmarshal(currentDay, &day); err != nil || day.SchemaVersion != 2 || len(day.Expected) != len(day.Accounts) {
				return SourceManifest{}, fmt.Errorf("invalid portfolio automation current_day")
			}
			for _, registration := range day.Expected {
				if registration.AccountRef == "" {
					continue
				}
				if err := observe(registration.AccountRef, registration.Broker); err != nil {
					return SourceManifest{}, err
				}
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return SourceManifest{}, err
	}

	accountsRoot := filepath.Join(sourceRoot, "settings", "accounts")
	entries, err := os.ReadDir(accountsRoot)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return SourceManifest{}, err
	}
	for _, entry := range entries {
		if !entry.IsDir() || !refPattern.MatchString(entry.Name()) {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(accountsRoot, entry.Name(), "cost-pricing-overrides.json"))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return SourceManifest{}, err
		}
		var overlay struct {
			Broker string `json:"broker"`
		}
		if err := json.Unmarshal(raw, &overlay); err != nil {
			return SourceManifest{}, fmt.Errorf("invalid pricing overlay manifest surface")
		}
		manifest.SurfaceCounts["pricing-overrides"]++
		if err := observe(entry.Name(), overlay.Broker); err != nil {
			return SourceManifest{}, err
		}
	}

	hash, err := sourceManifestHash(manifest.Refs)
	if err != nil {
		return SourceManifest{}, err
	}
	manifest.SourceManifestHash = hash
	return manifest, nil
}

func sourceManifestHash(refs map[string]string) (string, error) {
	canonical := make([]string, 0, len(refs))
	for ref := range refs {
		canonical = append(canonical, ref)
	}
	sort.Strings(canonical)
	raw, err := json.Marshal(canonical)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(digest[:]), nil
}

// BuildRotationMappings derives old/new opaque refs from in-memory identities.
// Configured identities absent from the source surface are skipped only when no
// same-broker or unknown-broker remainder exists; otherwise it fails closed.
func BuildRotationMappings(oldKey, newKey []byte, entries []AccountIdentityMapping, manifest SourceManifest) ([]AccountRefMapping, error) {
	if len(oldKey) < 32 || len(newKey) < 32 {
		return nil, errors.New("account rotation key is unavailable")
	}
	matched := map[string]bool{}
	seenNew := map[string]bool{}
	out := []AccountRefMapping{}
	type pending struct {
		broker string
	}
	skipped := []pending{}
	for _, entry := range entries {
		broker := strings.ToLower(strings.TrimSpace(entry.Broker))
		oldIdentity := strings.TrimSpace(entry.OldIdentity)
		newIdentity := strings.TrimSpace(entry.NewIdentity)
		if newIdentity == "" {
			newIdentity = oldIdentity
		}
		if !brokerPattern.MatchString(broker) || oldIdentity == "" {
			return nil, errors.New("account identity mapping is invalid")
		}
		oldRef := OpaqueAccountRef(oldKey, broker, oldIdentity)
		newRef := OpaqueAccountRef(newKey, broker, newIdentity)
		manifestBroker, present := manifest.Refs[oldRef]
		if !present {
			skipped = append(skipped, pending{broker: broker})
			continue
		}
		if manifestBroker != "" && manifestBroker != broker {
			return nil, errors.New("account rotation mapping broker mismatch")
		}
		if matched[oldRef] {
			return nil, errors.New("account rotation mapping duplicates an old ref")
		}
		if seenNew[newRef] {
			return nil, errors.New("account rotation mapping duplicates a new ref")
		}
		matched[oldRef] = true
		seenNew[newRef] = true
		out = append(out, AccountRefMapping{OldRef: oldRef, NewRef: newRef, Broker: broker})
	}
	if len(skipped) > 0 {
		remainderByBroker := map[string]int{}
		unknownRemainder := 0
		for ref, broker := range manifest.Refs {
			if matched[ref] {
				continue
			}
			if broker == "" {
				unknownRemainder++
				continue
			}
			remainderByBroker[broker]++
		}
		for _, item := range skipped {
			if remainderByBroker[item.broker] > 0 || unknownRemainder > 0 {
				return nil, errors.New("configured account identity is absent from the source surface")
			}
		}
	}
	for ref, broker := range manifest.Refs {
		if matched[ref] {
			continue
		}
		if seenNew[ref] {
			return nil, errors.New("account rotation orphan alias collision")
		}
		seenNew[ref] = true
		out = append(out, AccountRefMapping{OldRef: ref, NewRef: ref, Broker: broker, Orphan: true})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].OldRef < out[j].OldRef })
	return out, nil
}
