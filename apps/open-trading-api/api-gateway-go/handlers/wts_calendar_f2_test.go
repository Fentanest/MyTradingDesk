package handlers

import (
	"bytes"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestP8F2RejectDifferentHistoryBytes(t *testing.T) {
	c, err := loadSlotContract()
	if err != nil {
		t.Fatal(err)
	}
	reader := NewWTSCalendar(t.TempDir())
	path := filepath.Join(reader.root, "shared", wtsHistoryFile)
	// Valid schema and harmless whitespace still cannot replace the one copy.
	if err := writeCalendarAtomic(path, marketCalendarLedger{SchemaVersion: 2, Entries: []marketCalendarLedgerEntry{}}); err != nil {
		t.Fatal(err)
	}
	var d wtsCalendarDocument
	if err := reader.applyHistorical(c, &d, wtsOfficialTable{}); err == nil || !strings.Contains(err.Error(), "wts_history_sha256_mismatch") {
		t.Fatalf("different bytes accepted: %v", err)
	}
	if len(d.Entries) != 0 {
		t.Fatal("rejected history mutated calendar")
	}
}

func TestP8F2HistoryFailureKeepsOfficialScheduleAndReports(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DATA_ROOT", root)
	reader := NewWTSCalendar(root)
	collector := &MarketCalendarService{root: filepath.Join(root, "shared/wts-calendar-inputs")}
	now := time.Date(2026, 10, 18, 11, 33, 0, 0, kstZone)
	raw := []byte(`{"rt_cd":"0","output":[{"bass_dt":"20261014","opnd_yn":"Y"}]}`)
	r := newCalendarProviderRecord("kis", "kr", "krx", "20261014", krCalendarPath, krCalendarTR,
		map[string]string{"BASS_DT": "20261014", "CTX_AREA_FK": "", "CTX_AREA_NK": ""}, now)
	r.HTTPStatus, r.ProviderCode = 200, "0"
	parseKRCalendarResponse(&r, raw)
	if err := collector.persistRecord("kis-kr", r, raw); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "shared", wtsHistoryFile), []byte(`{"schema_version":2,"entries":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(previous)
	if err := reader.legacyPublish(collector, now); err != nil {
		t.Fatal(err)
	}
	for _, venue := range []string{"krx", "nxt"} {
		e, err := reader.MarketLiveEntry("kr", venue, "20261014")
		if err != nil || !wtsOrdinaryKR(e) || !officialAdmitted(e) {
			t.Fatalf("daily confirmation blocked: %+v %v", e, err)
		}
	}
	if e, err := reader.MarketLiveEntry("kr", "krx", "20251224"); err != nil || !officialAdmitted(e) {
		t.Fatal("official historical evidence missing", err)
	}
	if !strings.Contains(logs.String(), "historical input rejected") || !strings.Contains(logs.String(), "wts_history_sha256_mismatch") {
		t.Fatal("history failure missing from gateway log", logs.String())
	}
	health := calendarReaderReadiness(&Deps{DataRoot: root, WTSCalendar: reader})["wts_history"].(map[string]any)
	if health["status"] != "unavailable" || !strings.Contains(health["reason"].(string), "wts_history_sha256_mismatch") || health["observed_at"] != now.UTC().Format(time.RFC3339) {
		t.Fatalf("history failure missing from health: %v", health)
	}
	t.Logf("official KRX/NXT schedule admitted; health=%v; log=%s", health, logs.String())
}

func TestP8F2OrdinaryOfficialConflictsWithHistoricalSpecial(t *testing.T) {
	c, err := loadSlotContract()
	if err != nil {
		t.Fatal(err)
	}
	var table wtsOfficialTable
	if err := json.Unmarshal(wtsOfficialJSON, &table); err != nil {
		t.Fatal(err)
	}
	d, err := buildWTSCalendar(c, table, nil, nil, time.Date(2026, 10, 13, 0, 0, 0, 0, kstZone))
	if err != nil {
		t.Fatal(err)
	}
	var special marketCalendarLedgerEntry
	for _, row := range d.Entries {
		if row.Entry.Market == "kr" && row.Entry.Venue == "krx" && row.Entry.Date == "20260102" {
			special = row.Entry
		}
	}
	// Keep the conflict regression inside the frozen-history admission range.
	for _, row := range d.Entries {
		if row.Entry.Market == "kr" && row.Entry.Venue == "krx" && row.Entry.Date == "20261012" {
			row.Entry.Date = "20251230"
			d.Entries = append(d.Entries, row)
			break
		}
	}
	special.Date = "20251230"
	boundary := *special.BoundaryOverrides
	special.BoundaryOverrides = &boundary
	special.BoundaryOverrides.ProofID = boundaryProofID(special.Market, special.Venue, special.Date, special.BoundaryOverrides, special.Proof.SourceRefs, special.Proof.SourceRowHashes)
	reader := NewWTSCalendar(t.TempDir())
	if err := reader.mergeHistorical(c, &d, table, []marketCalendarLedgerEntry{special}, wtsHistorySHA256); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, row := range d.Entries {
		if row.Entry.Market == "kr" && row.Entry.Venue == "krx" && row.Entry.Date == special.Date {
			found = true
			if row.Status != "unknown" || row.Entry.State != calendarUnverified || row.Entry.BoundaryOverrides != nil || row.Entry.Proof.Kind != "wts-historical-conflict-v1" {
				t.Fatalf("special override admitted on ordinary day: %+v", row)
			}
		}
	}
	if !found {
		t.Fatal("conflict row missing")
	}
	raw, err := os.ReadFile(filepath.Join(reader.root, "shared/wts-calendar-history-report.json"))
	if err != nil {
		t.Fatal(err)
	}
	var report struct {
		Conflicts []string `json:"conflicts"`
	}
	if err := json.Unmarshal(raw, &report); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(report.Conflicts, []string{"kr/krx/20251230"}) {
		t.Fatalf("conflict report=%s", raw)
	}
}
