package handlers

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestP8F1HistoricalSnapshot(t *testing.T) {
	c, err := loadSlotContract()
	if err != nil {
		t.Fatal(err)
	}
	var table wtsOfficialTable
	if err := json.Unmarshal(wtsOfficialJSON, &table); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 10, 13, 11, 33, 0, 0, kstZone)
	d, err := buildWTSCalendar(c, table, nil, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	entries := []marketCalendarLedgerEntry{}
	for _, r := range d.Entries {
		e := r.Entry
		if e.Market == "kr" && e.Venue == "krx" && (e.Date == "20260102" || e.Date == "20261012" || e.Date == "20261009" || e.Date == "20261014") {
			e.State, e.Basis = calendarConfirmedOpen, "confirmed"
			entries = append(entries, e)
		}
	}
	root := t.TempDir()
	reader := NewWTSCalendar(root)
	if err := writeCalendarAtomic(filepath.Join(root, "shared", wtsHistoryFile), marketCalendarLedger{SchemaVersion: 2, Entries: entries}); err != nil {
		t.Fatal(err)
	}
	if err := reader.mergeHistorical(c, &d, table, entries, wtsHistorySHA256); err != nil {
		t.Fatal(err)
	}
	found := map[string]wtsDay{}
	for _, r := range d.Entries {
		if r.Entry.Market == "kr" && r.Entry.Venue == "krx" {
			found[r.Entry.Date] = r
		}
	}
	if !wtsHistoricalEntry(found["20260102"].Entry) || found["20260102"].Entry.BoundaryOverrides.Windows[1].Start != "10:00:00" {
		t.Fatal("special window missing")
	}
	if !wtsOrdinaryKR(found["20261012"].Entry) {
		t.Fatal("ordinary import missing")
	}
	if found["20261009"].Status != "unknown" {
		t.Fatal("official conflict admitted")
	}
	if found["20261014"].Entry.State != calendarRuleOpen {
		t.Fatal("post-cutoff import admitted")
	}
	if found["20251225"].Entry.State != calendarConfirmedClosed || found["20251231"].Entry.State != calendarConfirmedClosed {
		t.Fatal("explicit historical holidays missing")
	}
	report, err := os.ReadFile(filepath.Join(root, "shared/wts-calendar-history-report.json"))
	if err != nil {
		t.Fatal(err)
	}
	t.Log(string(report))
	// The input is a copy, never a link back to a candle-owned file.
	target := filepath.Join(root, "ledger-copy.json")
	path := filepath.Join(root, "shared", wtsHistoryFile)
	if err := os.Rename(path, target); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if err := reader.applyHistorical(c, &d, table); err == nil {
		t.Fatal("linked input accepted")
	}
}

// Run only with a disposable copy; never invokes Start, HTTP, or collectors.
func TestP8F1ActualCalendarReplay(t *testing.T) {
	root := os.Getenv("P8_UI_T1_F1_REPLAY_ROOT")
	if root == "" {
		t.Skip("requires actual calendar copy")
	}
	if filepath.Dir(root) != "/tmp" || !strings.HasPrefix(filepath.Base(root), "P8-UI-T1-F1-") {
		t.Fatal("requires /tmp/P8-UI-T1-F1-* copy")
	}
	reader := NewWTSCalendar(root)
	collector := &MarketCalendarService{root: filepath.Join(root, "shared/wts-calendar-inputs")}
	if err := reader.publish(collector, time.Date(2026, 10, 13, 11, 33, 0, 0, kstZone)); err != nil {
		t.Fatal(err)
	}
	snapshot, err := reader.sessionSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, e := range snapshot.(wtsCalendarSnapshot) {
		if wtsHistoricalEntry(e) {
			counts[e.Market+"/"+e.Venue+"/"+e.State]++
		}
	}
	t.Logf("imported counts: %v", counts)
	if counts["kr/krx/confirmed_open"] < 2400 {
		t.Fatal("actual historical records not replayed")
	}
	report, err := os.ReadFile(filepath.Join(root, "shared/wts-calendar-history-report.json"))
	if err != nil {
		t.Fatal(err)
	}
	t.Log(string(report))
}
