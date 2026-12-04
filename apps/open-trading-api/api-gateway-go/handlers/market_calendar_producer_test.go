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
	mcalReaderFixtureWithExpiryRow(t, root, now, mcalExpiryFixtureDay(now))
	dir := filepath.Join(root, "shared/market-calendar-import")
	b, err := loadMcalBundle(dir)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	names := []string{"manifest.json"}
	for _, file := range b.Manifest.Files {
		names = append(names, file.Path)
	}
	for _, name := range names {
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
	raw, err := os.ReadFile(s.path())
	if err != nil {
		t.Fatal(err)
	}
	var doc wtsCalendarDocument
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	c, _ := loadSlotContract()
	expiryDate := mcalExpiryFixtureDay(now).Format("20060102")
	found := false
	for _, row := range doc.Entries {
		if row.Entry.Date == expiryDate && row.Entry.Market == "us" {
			found = true
			if row.Entry.State != calendarConfirmedOpen {
				t.Fatalf("future row was not published open: %+v", row)
			}
			replay, err := mcalLoadReplay(root, c, row.Entry.Proof.Import, now.Add(time.Second), now.Add(8*24*time.Hour), map[string]os.FileInfo{})
			if err != nil {
				t.Fatal(err)
			}
			expired := mcalReplayRow(row, replay)
			if expired.Entry.State != calendarUnverified {
				t.Fatal("expired future admitted")
			}
		}
	}
	if !found {
		t.Fatalf("missing future row for %s", expiryDate)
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

func TestMcalHistoricalProjection(t *testing.T) {
	t.Run("normal", func(t *testing.T) {
		testMcalHistoricalProjection(t, false)
	})
	t.Run("notes_null", func(t *testing.T) {
		testMcalHistoricalProjection(t, true)
	})
}

func testMcalHistoricalProjection(t *testing.T, notesNull bool) {
	t.Helper()
	contractDir, err := filepath.Abs(slotContractDir())
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(contractDir, "fixtures/market-calendar/projection-history-test.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Now   time.Time
		Files map[string]string
		Cases []struct {
			Market, Venue, Date, State string
			Windows                    []boundaryWindow
			SourceGrades               map[string]string `json:"source_grades"`
			RegularBreak               string            `json:"regular_break"`
		}
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if path := os.Getenv("L7_D_WTS_EXPORT"); path != "" {
		root = path
		if notesNull {
			root = filepath.Join(path, "notes-null")
		}
	}
	contracts := t.TempDir()
	for _, name := range []string{"candle-slot-contract.json", "domestic-session-contract.json", "us-session-contract.json", "calendar-projection-contract.json"} {
		if err := os.Symlink(filepath.Join(contractDir, name), filepath.Join(contracts, name)); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("CANDLE_SLOT_CONTRACT_DIR", contracts)
	s := NewWTSCalendar(root)
	if _, err := s.MarketLiveEntry("kr", "krx", "19851226"); err == nil {
		t.Fatal("missing calendar acquired authority")
	}
	var manifest mcalManifest
	if err := json.Unmarshal([]byte(fixture.Files["manifest.json"]), &manifest); err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	for name, file := range fixture.Files {
		files[name] = []byte(file)
	}
	if notesNull {
		const name = "calendar-1985.json"
		original := []byte(`"date":"19851226","notes":["historical_library_seed","regular_break=12:00:00/13:30:00"]`)
		if bytes.Count(files[name], original) != 1 {
			t.Fatal("expected one 19851226 notes field")
		}
		oldHash := calendarHash(files[name])
		files[name] = bytes.Replace(files[name], original, []byte(`"date":"19851226","notes":null`), 1)
		files["manifest.json"] = bytes.Replace(files["manifest.json"], []byte(oldHash), []byte(calendarHash(files[name])), 1)
	}
	pointer := mcalPointer{ManifestSHA256: calendarHash(files["manifest.json"]), GenerationID: manifest.GenerationID, ReceivedAt: fixture.Now.Format(time.RFC3339)}
	importDir := filepath.Join(root, "shared/market-calendar-import")
	if err := newMcalImporter(importDir).storeBundle(pointer, files); err != nil {
		t.Fatal(err)
	}
	if err := writeCalendarAtomic(filepath.Join(importDir, "freshness.json"), mcalAdvanceFreshness(mcalFreshness{}, manifest, true, fixture.Now)); err != nil {
		t.Fatal(err)
	}
	if err := s.publish(fixture.Now); err != nil {
		t.Fatal(err)
	}
	for _, tc := range fixture.Cases {
		e, err := s.MarketLiveEntry(tc.Market, tc.Venue, tc.Date)
		if notesNull && tc.Date == "19851226" {
			reader, snapshotErr := s.sessionSnapshot()
			if snapshotErr != nil {
				t.Fatal(snapshotErr)
			}
			got, exists := reader.(wtsCalendarSnapshot)[[3]string{"kr", "krx", tc.Date}]
			if !exists || got.State != calendarUnverified || mcalAdmitted(got) || err == nil {
				t.Fatalf("%s: expected quarantined row, got state %s, admitted %t (%v)", tc.Date, got.State, mcalAdmitted(got), err)
			}
			continue
		}
		if tc.State == calendarUnverified {
			if err == nil && e.State != calendarUnverified {
				t.Fatalf("%s: unverified row acquired authority: %+v", tc.Date, e)
			}
			continue
		}
		if err != nil || e.State != tc.State || !mcalAdmitted(e) {
			t.Fatalf("%s: %+v %v", tc.Date, e, err)
		}
		var ws []boundaryWindow
		if e.BoundaryOverrides != nil {
			ws = e.BoundaryOverrides.Windows
		}
		if !sameWindows(ws, tc.Windows) || !oe(e.Proof.Import.SourceGrades, tc.SourceGrades) || e.Proof.Import.RegularBreak != tc.RegularBreak {
			t.Fatalf("%s: windows=%+v proof=%+v", tc.Date, ws, e.Proof.Import)
		}
	}
	t.Logf("%d historical projection cases passed", len(fixture.Cases))
	if notesNull {
		return
	}
	t.Run("US_session_phases", func(t *testing.T) {
		if dir := os.Getenv("L7_D_WTS_FEED_CONTRACT_DIR"); dir != "" {
			t.Setenv("CANDLE_SLOT_CONTRACT_DIR", dir)
		}
		reader := NewWTSCalendar(root)
		raw, err := os.ReadFile(filepath.Join(contractDir, "fixtures/market-calendar/session-gap-test.json"))
		if err != nil {
			t.Fatal(err)
		}
		var cases []struct{ Instant, State, Phase string }
		if err := json.Unmarshal(raw, &cases); err != nil {
			t.Fatal(err)
		}
		for _, tc := range cases {
			instant, err := time.Parse(time.RFC3339, tc.Instant)
			if err != nil {
				t.Fatal(err)
			}
			if tc.State == "KnownOpen" {
				e, err := reader.MarketLiveEntry("us", "regular", instant.Format("20060102"))
				if err != nil || e.State != calendarConfirmedOpen {
					t.Fatalf("%s: %s %v", tc.Instant, e.State, err)
				}
			}
			venue := ProjectMarketSession(reader, "us", instant).Venues["regular"]
			if venue.State != tc.State || venue.Phase != tc.Phase {
				t.Fatalf("%s: %+v", tc.Instant, venue)
			}
		}
		t.Logf("%d US phase checks passed with contracts from %s", len(cases), slotContractDir())
	})

	// Publish the same source with an installed archive. Frozen coordinates keep
	// their original proofs, while out-of-archive historical coordinates replay.
	path := filepath.Join(contracts, wtsFrozenFile)
	if err := os.Symlink(filepath.Join(contractDir, wtsFrozenFile), path); err != nil {
		t.Fatal(err)
	}
	installed := NewWTSCalendar(t.TempDir())
	if err := os.MkdirAll(filepath.Join(installed.root, "shared"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(importDir, filepath.Join(installed.root, "shared/market-calendar-import")); err != nil {
		t.Fatal(err)
	}
	if err := installed.publish(fixture.Now); err != nil {
		t.Fatal(err)
	}
	historical, err := installed.MarketLiveEntry("kr", "krx", "19851226")
	if err != nil || !mcalAdmitted(historical) {
		t.Fatalf("historical replay with archive: %v", err)
	}
	c, err := loadSlotContract()
	if err != nil {
		t.Fatal(err)
	}
	archive, _, err := loadWTSFrozen(c)
	if err != nil {
		t.Fatal(err)
	}
	key := [3]string{"kr", "krx", "20251224"}
	want, ok := wtsFrozenRows(archive)[key]
	frozen, err := installed.MarketLiveEntry(key[0], key[1], key[2])
	if err != nil || !ok || !oe(frozen, want.Entry) {
		t.Fatalf("frozen coordinate overwritten: %+v %v", frozen, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := installed.publish(fixture.Now); err == nil {
		t.Fatal("missing previously pinned archive permitted publication")
	}
}
