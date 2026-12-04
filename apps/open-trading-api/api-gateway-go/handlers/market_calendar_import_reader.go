package handlers

// CALIMP-P2: local, read-only replay. The importer/publisher is not started here.
import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

type mcalEvidence struct {
	GenerationID     string            `json:"generation_id"`
	ManifestSHA256   string            `json:"manifest_sha256"`
	FileSHA256       string            `json:"file_sha256"`
	ConverterVersion string            `json:"converter_version"`
	ReceivedAt       string            `json:"received_at"`
	SourceGrades     map[string]string `json:"source_grades,omitempty"`
	RegularBreak     string            `json:"regular_break,omitempty"`
	admitted         bool
	checkedAt        string
}

func mcalTagged(e marketCalendarLedgerEntry) bool {
	return e.Proof.Kind == mcalProofKind || e.Source == mcalSource || e.Proof.Import != nil
}
func mcalAdmitted(e marketCalendarLedgerEntry) bool {
	return e.Proof.Import != nil && e.Proof.Import.admitted
}
func mcalOrdinary(e marketCalendarLedgerEntry) bool {
	return mcalAdmitted(e) && e.State == calendarConfirmedOpen && e.BoundaryOverrides == nil
}
func mcalHealth(e marketCalendarLedgerEntry, now time.Time) officialObject {
	out := officialObject{"evidence_scope": "market-calendar-import-v1", "stale": false, "degraded": !mcalAdmitted(e), "schedule_admissible": mcalAdmitted(e)}
	if p := e.Proof.Import; p != nil {
		out["generation_sha256"] = p.ManifestSHA256
		out["generation_id"] = p.GenerationID
		if at, err := time.Parse(time.RFC3339Nano, p.checkedAt); err == nil {
			age := now.Sub(at).Seconds()
			stale := !mcalPastVerified(e.Market, e.Date, at, now) && age > 48*3600
			out["as_of"], out["age_seconds"], out["stale"] = p.checkedAt, age, stale
			out["degraded"] = !mcalAdmitted(e) || stale
		}
	}
	return out
}

type mcalReplay struct {
	published, current map[[3]string]mcalOut
	clocks             mcalFreshness
}

// Record missing files too: repaired evidence must invalidate an unverified cache.
func mcalTrack(files map[string]os.FileInfo, path string) { files[path], _ = os.Stat(path) }
func mcalFilesCurrent(files map[string]os.FileInfo) bool {
	for p, old := range files {
		now, _ := os.Stat(p)
		if old == nil && now == nil {
			continue
		}
		if !sameWTSFile(old, now) {
			return false
		}
	}
	return true
}
func mcalLoadReplay(root string, c slotContract, p *mcalEvidence, published, now time.Time, files map[string]os.FileInfo) (mcalReplay, error) {
	result := mcalReplay{}
	if p == nil || !validCalendarHash(p.ManifestSHA256) || p.ConverterVersion != mcalConverterVersion {
		return result, fmt.Errorf("mcal_proof")
	}
	dir := filepath.Join(root, "shared/market-calendar-import")
	bundleDir := filepath.Join(dir, "bundles", p.ManifestSHA256)
	read := func(name string) ([]byte, error) {
		path := filepath.Join(bundleDir, name)
		mcalTrack(files, path)
		return os.ReadFile(path)
	}
	raw, err := read("manifest.json")
	if err != nil {
		return result, err
	}
	if calendarHash(raw) != p.ManifestSHA256 {
		return result, fmt.Errorf("mcal_manifest_hash")
	}
	manifest, err := mcalParseManifest(raw)
	if err != nil {
		return result, err
	}
	raw, err = read("received.json")
	if err != nil {
		return result, err
	}
	var pointer mcalPointer
	if json.Unmarshal(raw, &pointer) != nil || pointer.ManifestSHA256 != p.ManifestSHA256 || pointer.GenerationID != manifest.GenerationID || pointer.GenerationID != p.GenerationID || pointer.ReceivedAt != p.ReceivedAt {
		return result, fmt.Errorf("mcal_received")
	}
	received, err := time.Parse(time.RFC3339Nano, p.ReceivedAt)
	if err != nil || received.After(published) || published.After(now) {
		return result, fmt.Errorf("mcal_received_clock")
	}
	b := mcalBundle{Pointer: pointer, Manifest: manifest, Years: map[int][]mcalRow{}}
	for _, f := range manifest.Files {
		raw, err = read(f.Path)
		if err != nil {
			return result, err
		}
		if calendarHash(raw) != f.SHA256 {
			return result, fmt.Errorf("mcal_file_hash")
		}
		rows, err := mcalParseRows(raw, f.Path, f.SHA256)
		if err != nil {
			return result, err
		}
		b.Years[f.Year] = rows
	}
	mcalTrack(files, filepath.Join(slotContractDir(), "calendar-projection-contract.json"))
	declaration, err := loadMcalDeclaration(c)
	if err != nil {
		return result, err
	}
	initial := mcalAdvanceFreshness(mcalFreshness{}, manifest, true, published)
	result.published, err = mcalConvert(c, declaration, b, initial, published)
	if err != nil {
		return result, err
	}
	// Latest scope state can revoke, never extend the archived manifest's clock.
	freshnessPath := filepath.Join(dir, "freshness.json")
	mcalTrack(files, freshnessPath)
	raw, err = os.ReadFile(freshnessPath)
	if err != nil {
		return result, err
	}
	var latest mcalFreshness
	if err = json.Unmarshal(raw, &latest); err != nil {
		return result, err
	}
	for key, old := range initial.Scopes {
		fresh, ok := latest.Scopes[key]
		if !ok {
			old.Validity = "missing"
		} else {
			if fresh.Validity != "valid" {
				old.Validity = fresh.Validity
			}
			old.Unpublished = old.Unpublished && fresh.Unpublished
			a, e1 := time.Parse(time.RFC3339Nano, old.LastValidCheckedAt)
			z, e2 := time.Parse(time.RFC3339Nano, fresh.LastValidCheckedAt)
			if e2 != nil || (e1 == nil && z.Before(a)) {
				old.LastValidCheckedAt = fresh.LastValidCheckedAt
			}
		}
		initial.Scopes[key] = old
	}
	result.clocks = initial
	result.current, err = mcalConvert(c, declaration, b, initial, now)
	if !mcalFilesCurrent(files) {
		return mcalReplay{}, fmt.Errorf("mcal_changed_during_read")
	}
	return result, err
}
func mcalReplayRow(row wtsDay, replay mcalReplay) wtsDay {
	key := [3]string{row.Entry.Market, row.Entry.Venue, row.Entry.Date}
	expected, ok := replay.published[key]
	if !ok || !oe(row, expected.Row) || expected.Row.Entry.State == calendarUnverified {
		return mcalUnverified(row)
	}
	current, ok := replay.current[key]
	if !ok || current.Row.Entry.State == calendarUnverified {
		return mcalUnverified(row)
	}
	e := current.Row.Entry
	e.Proof.Import.admitted = true
	// Oldest actually used venue establishes the scope warning clock.
	venues := []string{e.Venue}
	if e.Market == "us" {
		venues = current.USVenues
	}
	for _, venue := range venues {
		at := replay.clocks.Scopes[venue+"/"+e.Date[:4]].LastValidCheckedAt
		if e.Proof.Import.checkedAt == "" || at < e.Proof.Import.checkedAt {
			e.Proof.Import.checkedAt = at
		}
	}
	current.Row.Entry = e
	return current.Row
}
func mcalUnverified(row wtsDay) wtsDay {
	row.Status = "unknown"
	row.Entry.State, row.Entry.Basis, row.Entry.BoundaryOverrides = calendarUnverified, "unverified", nil
	if row.Entry.Proof.Import != nil {
		p := *row.Entry.Proof.Import
		p.admitted = false
		row.Entry.Proof.Import = &p
	}
	return row
}

// Carry only verified, missing past rows, with their original proof and bundle.
// A present unknown/changed row is authoritative and must never be overwritten.
func mcalRetainPast(root string, c slotContract, b mcalBundle, old wtsCalendarDocument, out map[[3]string]mcalOut, now time.Time) error {
	published, err := time.Parse(time.RFC3339Nano, old.GeneratedAt)
	if err != nil {
		return err
	}
	present := map[[2]string]bool{}
	for _, rows := range b.Years {
		for _, r := range rows {
			present[[2]string{r.Venue, r.Date}] = true
		}
	}
	replays := map[string]mcalReplay{}
	for _, row := range old.Entries {
		e := row.Entry
		if !mcalTagged(e) || e.Proof.Import == nil || row.Status == "unknown" || !mcalPast(e.Market, e.Date, now) {
			continue
		}
		venues := []string{e.Venue}
		if e.Market == "us" {
			venues = []string{"nyse", "nasdaq"}
		}
		missing := true
		for _, venue := range venues {
			missing = missing && !present[[2]string{venue, e.Date}]
		}
		if !missing {
			continue
		}
		p := e.Proof.Import
		coordinate := [3]string{e.Market, e.Venue, e.Date}
		key := p.ManifestSHA256 + ":" + p.GenerationID + ":" + p.ReceivedAt + ":" + p.ConverterVersion
		replay, ok := replays[key]
		if !ok {
			replay, err = mcalLoadReplay(root, c, p, published, now, map[string]os.FileInfo{})
			if err != nil {
				// A damaged retained proof cannot stop unrelated fresh publication.
				out[coordinate] = mcalOut{Row: mcalUnverified(row)}
				continue
			}
			replays[key] = replay
		}
		if expected, ok := replay.published[coordinate]; ok && oe(row, expected.Row) {
			// Retain the proof even when currently held; readers apply revocation.
			out[coordinate] = mcalOut{Row: row}
		}
	}
	return nil
}
