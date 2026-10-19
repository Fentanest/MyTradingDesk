package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func mcalProducerFiles(t *testing.T, now time.Time) map[string][]byte {
	t.Helper()
	root := t.TempDir()
	mcalReaderFixture(t, root, now)
	dir := filepath.Join(root, "shared/market-calendar-import")
	b, err := loadMcalBundle(dir)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	for _, name := range []string{"manifest.json", "calendar-2026.json"} {
		files[name], err = os.ReadFile(filepath.Join(dir, "bundles", b.Pointer.ManifestSHA256, name))
		if err != nil {
			t.Fatal(err)
		}
	}
	return files
}

func TestMcalProducerPublishesEachManifestAndP2Reads(t *testing.T) {
	now := time.Now().UTC().Add(-time.Minute)
	served := mcalProducerFiles(t, now)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(served[r.URL.Path[1:]]) }))
	defer srv.Close()
	root := t.TempDir()
	if export := os.Getenv("CALIMP_P3_EXPORT"); export != "" {
		root = export
	}
	s := NewWTSCalendar(root)
	s.importer = newMcalImporter(filepath.Join(root, "shared/market-calendar-import"))
	s.importer.base = srv.URL + "/"
	previousSHA := ""
	for i := 0; i < 2; i++ {
		var m mcalManifest
		if err := json.Unmarshal(served["manifest.json"], &m); err != nil {
			t.Fatal(err)
		}
		m.GenerationID += "-next"
		for j := range m.Scopes {
			m.Scopes[j].LastCheckedAt = now.Add(time.Duration(i) * time.Second).Format(time.RFC3339Nano)
		}
		served["manifest.json"], _ = json.Marshal(m)
		if ran, err := s.collectOnce(now.Add(time.Duration(i) * time.Second)); !ran || err != nil {
			t.Fatal(ran, err)
		}
		raw, err := os.ReadFile(s.path())
		if err != nil {
			t.Fatal(err)
		}
		var published wtsCalendarDocument
		if err := json.Unmarshal(raw, &published); err != nil {
			t.Fatal(err)
		}
		if i == 1 && (len(published.PreviousImportBundles) != 1 || published.PreviousImportBundles[0] != previousSHA) {
			t.Fatal("previous publication reference lost")
		}
		previousSHA = calendarHash(served["manifest.json"])
		e, err := s.MarketLiveEntry("kr", "krx", "20261005")
		if err != nil || !mcalAdmitted(e) || e.Proof.Import.ManifestSHA256 != calendarHash(served["manifest.json"]) || e.Proof.Import.GenerationID != m.GenerationID {
			t.Fatalf("generation replay: %+v %v", e, err)
		}
		t.Logf("generation=%s manifest=%s", e.Proof.Import.GenerationID, e.Proof.Import.ManifestSHA256)
	}
	// Unknown has no order authority, and expiry uses the archived scope clock.
	at, _ := time.Parse(time.RFC3339, "2027-11-18T10:00:00+09:00")
	if p := ProjectMarketSession(s, "kr", at); p.Venues["krx"].State != "Unknown" {
		t.Fatalf("missing external date: %+v", p)
	}
	raw, _ := os.ReadFile(s.path())
	var doc wtsCalendarDocument
	_ = json.Unmarshal(raw, &doc)
	c, _ := loadSlotContract()
	for _, row := range doc.Entries {
		if row.Entry.Date == "20261005" && row.Entry.Venue == "krx" {
			replay, err := mcalLoadReplay(root, c, row.Entry.Proof.Import, now.Add(time.Second), now.Add(8*24*time.Hour), map[string]os.FileInfo{})
			if err != nil {
				t.Fatal(err)
			}
			expired := mcalReplayRow(row, replay)
			snapshot := wtsCalendarSnapshot{[3]string{"kr", "krx", "20261005"}: expired.Entry}
			checkAt, _ := time.ParseInLocation("20060102 15:04", "20261005 10:00", kstZone)
			if p := ProjectMarketSession(snapshot, "kr", checkAt); p.Venues["krx"].State != "Unknown" {
				t.Fatalf("expired admitted: %+v", p)
			}
		}
	}
	for _, name := range []string{s.path(), filepath.Join(s.importer.dir, "freshness.json")} {
		info, err := os.Stat(name)
		if err != nil || info.Mode().Perm() != 0644 {
			t.Fatalf("public mode: %s %v", name, err)
		}
	}
	if s.collector != nil {
		t.Fatal("legacy collector initialized")
	}
}

func TestMcalProducerFailureKeepsPublicationAndRevokesHeld(t *testing.T) {
	now := time.Now().UTC().Add(-time.Minute)
	served := mcalProducerFiles(t, now)
	fail := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail {
			w.WriteHeader(503)
			return
		}
		_, _ = w.Write(served[r.URL.Path[1:]])
	}))
	defer srv.Close()
	s := NewWTSCalendar(t.TempDir())
	s.importer = newMcalImporter(filepath.Join(s.root, "shared/market-calendar-import"))
	s.importer.base = srv.URL + "/"
	if _, err := s.collectOnce(now); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(s.path())
	pointer, _ := mcalReadPointer(s.importer.dir)
	// Populate the cache before the failed receive.
	if _, err := s.MarketLiveEntry("kr", "krx", "20261005"); err != nil {
		t.Fatal(err)
	}
	fail = true
	if _, err := s.collectOnce(now.Add(time.Second)); err == nil {
		t.Fatal("fetch failure accepted")
	}
	after, _ := os.ReadFile(s.path())
	kept, _ := mcalReadPointer(s.importer.dir)
	if !bytes.Equal(before, after) || kept != pointer {
		t.Fatal("failed receive replaced publication/bundle")
	}
	fail = false
	var m mcalManifest
	_ = json.Unmarshal(served["manifest.json"], &m)
	m.Scopes[0].Validity = "held"
	m.Files[0].SHA256 = calendarHash([]byte("mismatch"))
	served["manifest.json"], _ = json.Marshal(m)
	if _, err := s.collectOnce(now.Add(2 * time.Second)); err == nil {
		t.Fatal("mismatch accepted")
	}
	after, _ = os.ReadFile(s.path())
	if !bytes.Equal(before, after) {
		t.Fatal("mismatch replaced projection")
	}
	at, _ := time.ParseInLocation("20060102 15:04", "20261005 10:00", kstZone)
	if p := ProjectMarketSession(s, "kr", at); p.Venues["krx"].State != "Unknown" {
		t.Fatalf("held retained order authority: %+v", p)
	}
	if _, err := s.MarketLiveEntry("kr", "nxt", "20261005"); err != nil {
		t.Fatal("held contaminated sibling", err)
	}
}

func TestMcalProducerHistoryBoundary(t *testing.T) {
	c, err := loadSlotContract()
	if err != nil {
		t.Fatal(err)
	}
	s := NewWTSCalendar(t.TempDir())
	d := wtsCalendarDocument{SchemaVersion: 1, ContractSHA256: c.hash}
	entries := []marketCalendarLedgerEntry{}
	for _, date := range []string{"20251231", "20260101"} {
		entries = append(entries, marketCalendarLedgerEntry{Market: "kr", Venue: "krx", Date: date, State: calendarConfirmedClosed, Basis: "confirmed"})
	}
	if err := s.mergeHistorical(c, &d, wtsOfficialTable{}, entries, wtsHistorySHA256); err != nil {
		t.Fatal(err)
	}
	if len(d.Entries) != 1 || d.Entries[0].Entry.Date != "20251231" || !wtsHistoricalEntry(d.Entries[0].Entry) {
		t.Fatalf("history cutoff: %+v", d.Entries)
	}
	forged := d.Entries[0]
	forged.Entry.Date = "20260101"
	if err := validateWTSDay(c, forged); err == nil {
		t.Fatal("2026 historical proof accepted")
	}
}

func TestMcalProducerReceiveSchedule(t *testing.T) {
	for _, tc := range [][2]string{{"2026-10-19T06:29:59+09:00", "2026-10-19T06:30:00+09:00"}, {"2026-10-19T06:30:00+09:00", "2026-10-19T07:30:00+09:00"}, {"2026-10-19T07:30:00+09:00", "2026-10-19T12:00:00+09:00"}, {"2026-10-19T12:00:00+09:00", "2026-10-19T18:00:00+09:00"}, {"2026-10-19T18:00:00+09:00", "2026-10-20T06:30:00+09:00"}} {
		now, _ := time.Parse(time.RFC3339, tc[0])
		if got := nextMcalReceive(now.UTC()).Format(time.RFC3339); got != tc[1] {
			t.Fatalf("got %s want %s", got, tc[1])
		}
	}
}
