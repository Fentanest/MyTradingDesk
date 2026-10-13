package handlers

// P8-UI-T1-F1: an operator-installed, WTS-owned snapshot. No path back to the
// candle deployment, provider replay, symlink, or post-cutoff date admission.
import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"syscall"
)

const wtsHistoryCutoff = "20261013"
const wtsHistorySHA256 = "84cb06c81b492f4afbcfa1c3943fe6e31627451e4026d17e8cee832e792f43b6"
const wtsHistoryFile = "wts-calendar-history-20261013.json"
const wtsHistoryProof = "wts-historical-snapshot-v1"
const wtsHistorySource = "wts:historical-calendar"

func wtsHistoricalEntry(e marketCalendarLedgerEntry) bool {
	return e.Proof.Kind == wtsHistoryProof && e.Date <= wtsHistoryCutoff &&
		(e.State == calendarConfirmedOpen || e.State == calendarConfirmedClosed) && e.Basis == "confirmed" &&
		(e.Source == wtsHistorySource || e.Source == wtsHistorySource+"+official-schedule") &&
		len(e.Proof.SourceRefs) == 2 && e.Proof.SourceRefs[0] == "wts:"+wtsHistoryFile &&
		e.Proof.SourceRefs[1] == "wts:historical-row" && len(e.Proof.SourceRowHashes) == 2 &&
		validCalendarHash(e.Proof.SourceRowHashes[0]) && validCalendarHash(e.Proof.SourceRowHashes[1])
}

func (s *WTSCalendar) applyHistorical(c slotContract, d *wtsCalendarDocument, official wtsOfficialTable) error {
	path := filepath.Join(s.root, "shared", wtsHistoryFile)
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	} // Optional one-time migration input.
	if err != nil {
		return err
	}
	resolved, err := filepath.EvalSymlinks(path)
	abs, absErr := filepath.Abs(path)
	stat, ok := info.Sys().(*syscall.Stat_t)
	if err != nil || absErr != nil || resolved != abs || !info.Mode().IsRegular() || !ok || stat.Nlink != 1 || info.Size() > maxMarketLedgerBytes {
		return fmt.Errorf("wts_history_requires_independent_regular_file")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	after, err := os.Lstat(path)
	if err != nil || !sameWTSFile(info, after) || int64(len(raw)) != info.Size() {
		return fmt.Errorf("wts_history_changed")
	}
	digest := calendarHash(raw)
	if digest != wtsHistorySHA256 {
		return fmt.Errorf("wts_history_sha256_mismatch: got %s, want %s", digest, wtsHistorySHA256)
	}
	var input struct {
		SchemaVersion int                         `json:"schema_version"`
		Entries       []marketCalendarLedgerEntry `json:"entries"`
	}
	if err := json.Unmarshal(raw, &input); err != nil {
		return err
	}
	if !calendarVersion(MARKET_LEDGER_READ_VERSIONS, input.SchemaVersion) || len(input.Entries) > maxMarketLedgerEntries {
		return fmt.Errorf("wts_history_schema")
	}
	return s.mergeHistorical(c, d, official, input.Entries, digest)
}

// The file admission above is fixed; this merge also accepts synthetic rows in
// unit tests. Do not mutate the document until every row and report succeeds.
func (s *WTSCalendar) mergeHistorical(c slotContract, d *wtsCalendarDocument, official wtsOfficialTable, entries []marketCalendarLedgerEntry, digest string) error {
	rows := map[[3]string]wtsDay{}
	for _, row := range d.Entries {
		e := row.Entry
		rows[[3]string{e.Market, e.Venue, e.Date}] = row
	}
	// Explicit official closures outside the annual table fill known holes in
	// the copied ledger. Absence from that ledger never proves a closed day.
	for _, date := range official.KRClosed {
		if date >= fmt.Sprintf("%04d0101", official.Year) {
			continue
		}
		for _, venue := range []string{"krx", "nxt"} {
			material, _ := json.Marshal([]any{official, venue, date})
			h := calendarHash(material)
			e := marketCalendarLedgerEntry{Market: "kr", Venue: venue, Date: date, State: calendarConfirmedClosed, Basis: "confirmed", Source: "wts:official-calendar",
				Proof: marketCalendarProof{ProofID: h, Kind: "wts-calendar-v1", ProviderRecordRefs: []string{}, RawResponseRefs: []string{}, RequestHashes: []string{}, ResponseHashes: []string{}, EndProofs: []string{}, SourceRefs: []string{"wts:official-and-provider-inputs"}, SourceRowHashes: []string{h}}}
			rows[[3]string{"kr", venue, date}] = wtsDay{"closed", e}
		}
	}
	seen := map[[3]string]bool{}
	conflicts := []string{}
	imported := 0
	for _, original := range entries {
		if original.Date > wtsHistoryCutoff || (original.State != calendarConfirmedOpen && original.State != calendarConfirmedClosed) {
			continue
		}
		e := original
		key := [3]string{e.Market, e.Venue, e.Date}
		if seen[key] {
			return fmt.Errorf("wts_history_duplicate: %v", key)
		}
		seen[key] = true
		if err := c.validate(original); err != nil {
			return fmt.Errorf("wts_history_boundary %v: %w", key, err)
		}
		status := "closed"
		if e.State == calendarConfirmedOpen {
			status = "open"
			if e.BoundaryOverrides != nil {
				status = "special_open"
			}
		}
		base, exists := rows[key]
		conflict := exists && (base.Status == "unknown" || (base.Status == "closed") != (status == "closed") ||
			base.Status == "open" && e.BoundaryOverrides != nil)
		if exists && base.Entry.BoundaryOverrides != nil && e.BoundaryOverrides != nil {
			a, b := base.Entry.BoundaryOverrides, e.BoundaryOverrides
			conflict = conflict || a.Timezone != b.Timezone || !reflect.DeepEqual(a.Windows, b.Windows) || !reflect.DeepEqual(a.SuppressedWindows, b.SuppressedWindows)
		}
		e.Source = wtsHistorySource
		if exists && base.Status == "open" && e.BoundaryOverrides == nil {
			e.Source += "+official-schedule"
		}
		if exists && base.Entry.BoundaryOverrides != nil && e.BoundaryOverrides == nil {
			e.BoundaryOverrides = base.Entry.BoundaryOverrides
			status = base.Status
		}
		rowRaw, _ := json.Marshal(original)
		material, _ := json.Marshal([]any{digest, original, base, c.hash})
		e.Basis = "confirmed"
		e.HolidayObservation = nil
		e.Proof = marketCalendarProof{ProofID: calendarHash(material), Kind: wtsHistoryProof, ProviderRecordRefs: []string{}, RawResponseRefs: []string{}, RequestHashes: []string{}, ResponseHashes: []string{}, EndProofs: []string{}, SourceRefs: []string{"wts:" + wtsHistoryFile, "wts:historical-row"}, SourceRowHashes: []string{digest, calendarHash(rowRaw)}}
		if conflict {
			conflicts = append(conflicts, fmt.Sprintf("%s/%s/%s", e.Market, e.Venue, e.Date))
			e.State, e.Basis, e.Source, status = calendarUnverified, "unverified", "wts:historical-calendar-conflict", "unknown"
			e.Proof.Kind = "wts-historical-conflict-v1"
			e.BoundaryOverrides = nil
		} else {
			if e.BoundaryOverrides != nil {
				copy := *e.BoundaryOverrides
				e.BoundaryOverrides = &copy
				copy.ContractSHA256 = c.hash
				copy.ProofID = boundaryProofID(e.Market, e.Venue, e.Date, &copy, e.Proof.SourceRefs, e.Proof.SourceRowHashes)
			}
			imported++
		}
		row := wtsDay{status, e}
		if err := validateWTSDay(c, row); err != nil {
			return fmt.Errorf("wts_history %v: %w", key, err)
		}
		rows[key] = row
	}
	merged := make([]wtsDay, 0, len(rows))
	for _, row := range rows {
		merged = append(merged, row)
	}
	if len(merged) > maxMarketLedgerEntries {
		return fmt.Errorf("wts_history_entry_cap")
	}
	sort.Slice(merged, func(i, j int) bool {
		a, b := merged[i].Entry, merged[j].Entry
		return a.Market+"/"+a.Venue+"/"+a.Date < b.Market+"/"+b.Venue+"/"+b.Date
	})
	sort.Strings(conflicts)
	if err := writeCalendarAtomic(filepath.Join(s.root, "shared/wts-calendar-history-report.json"), map[string]any{"status": "ready", "observed_at": d.GeneratedAt, "input_sha256": digest, "cutoff": wtsHistoryCutoff, "imported": imported, "conflicts": conflicts}); err != nil {
		return err
	}
	d.Entries = merged
	return nil
}

// Reuse the historical import report in the existing calendar_reader health.
func wtsHistoryReadiness(root string) map[string]any {
	raw, err := os.ReadFile(filepath.Join(root, "shared/wts-calendar-history-report.json"))
	if os.IsNotExist(err) {
		return map[string]any{"status": "unavailable", "reason": "wts_history_report_absent"}
	}
	var report struct {
		Status     string `json:"status"`
		Reason     string `json:"reason"`
		ObservedAt string `json:"observed_at"`
	}
	if err != nil || json.Unmarshal(raw, &report) != nil || report.Status == "" {
		return map[string]any{"status": "unavailable", "reason": "wts_history_report_unreadable"}
	}
	return map[string]any{"status": report.Status, "reason": report.Reason, "observed_at": report.ObservedAt}
}
