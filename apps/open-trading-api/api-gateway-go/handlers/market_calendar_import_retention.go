package handlers

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// Called after a verified receive/publication attempt, under the single-flight.
// Retain every reference in current/previous publications, the receive pointer,
// and the three newest bundles. Unreadable references abort cleanup entirely.
func (m *mcalImporter) pruneBundles() error {
	keep := map[string]bool{}
	pointer, err := mcalReadPointer(m.dir)
	if err != nil {
		return err
	}
	keep[pointer.ManifestSHA256] = true
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(m.dir), "wts-calendar.json"))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if err == nil {
		var doc wtsCalendarDocument
		if err := json.Unmarshal(raw, &doc); err != nil {
			return err
		}
		refs, err := mcalPublicationBundles(doc)
		if err != nil {
			return err
		}
		for hash := range refs {
			keep[hash] = true
		}
		for _, hash := range doc.PreviousImportBundles {
			if !validCalendarHash(hash) {
				return fmt.Errorf("mcal_retention_previous_reference")
			}
			keep[hash] = true
		}
	}
	type bundle struct {
		hash     string
		received time.Time
	}
	var bundles []bundle
	root := filepath.Join(m.dir, "bundles")
	dirs, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, dir := range dirs {
		if !dir.IsDir() || !validCalendarHash(dir.Name()) {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(root, dir.Name(), "received.json"))
		if err != nil {
			return err
		}
		var p mcalPointer
		if err := json.Unmarshal(raw, &p); err != nil {
			return err
		}
		at, err := time.Parse(time.RFC3339Nano, p.ReceivedAt)
		if err != nil || p.ManifestSHA256 != dir.Name() {
			return fmt.Errorf("mcal_retention_received")
		}
		bundles = append(bundles, bundle{dir.Name(), at})
	}
	sort.Slice(bundles, func(i, j int) bool {
		if bundles[i].received.Equal(bundles[j].received) {
			return bundles[i].hash < bundles[j].hash
		}
		return bundles[i].received.After(bundles[j].received)
	})
	for i, b := range bundles {
		if i < 3 || keep[b.hash] {
			continue
		}
		if err := os.RemoveAll(filepath.Join(root, b.hash)); err != nil {
			return err
		}
	}
	return nil
}

// Only this publication's rows, not its predecessor list, become the next
// document's previous_import_bundles. Thus retention does not grow recursively.
func mcalPublicationBundles(doc wtsCalendarDocument) (map[string]bool, error) {
	refs := map[string]bool{}
	if doc.SchemaVersion != 1 && doc.SchemaVersion != 2 {
		return nil, fmt.Errorf("mcal_retention_publication_schema")
	}
	for _, row := range doc.Entries {
		if !mcalTagged(row.Entry) {
			continue
		}
		p := row.Entry.Proof.Import
		if p == nil || !validCalendarHash(p.ManifestSHA256) {
			return nil, fmt.Errorf("mcal_retention_reference")
		}
		refs[p.ManifestSHA256] = true
	}
	return refs, nil
}
