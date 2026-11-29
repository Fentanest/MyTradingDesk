package handlers

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func mcalReaderFixture(t *testing.T, root string, now time.Time) wtsCalendarDocument {
	t.Helper()
	return mcalReaderFixtureWithExpiryRow(t, root, now, time.Time{})
}

func mcalExpiryFixtureDay(now time.Time) time.Time {
	// Keep the row future in New York even at the eight-day expiry check.
	day := now.In(mcalMarketZone("us")).AddDate(0, 0, 10)
	switch day.Format("20060102") {
	case "20261005", "20261127":
		// The shared fixture already has rows for these dates.
		day = day.AddDate(0, 0, 1)
	}
	return day
}

// One synthetic bundle shared by the three readers; never fetched from production.
func mcalReaderFixtureWithExpiryRow(t *testing.T, root string, now, expiryDay time.Time) wtsCalendarDocument {
	t.Helper()
	rows := []mcalRow{
		mcalTestRow("krx", "20261005", "open", kst("closing_auction", "15:20:00", "15:30:00"), kst("opening_auction", "08:30:00", "09:00:00"), kst("regular", "09:00:00", "15:30:00")),
		mcalTestRow("nxt", "20261005", "open", kst("after", "15:40:00", "20:00:00"), kst("main", "09:00:30", "15:20:00"), kst("pre", "08:00:00", "08:50:00")),
		mcalTestRow("krx", "20260102", "open", kst("closing_auction", "15:20:00", "15:30:00"), kst("opening_auction", "09:30:00", "10:00:00"), kst("regular", "10:00:00", "15:30:00")),
		mcalTestRow("nxt", "20260102", "open", kst("main", "10:00:30", "15:20:00"), kst("after", "15:40:00", "20:00:00")),
	}
	for _, venue := range []string{"nyse", "nasdaq"} {
		rows = append(rows, mcalTestRow(venue, "20261005", "open", et("09:30:00", "16:00:00")), mcalTestRow(venue, "20261127", "open", et("09:30:00", "13:00:00")))
	}
	rowsByYear := map[int][]mcalRow{2026: rows}
	years := []int{2026}
	keys := [][3]string{{"kr", "krx", "20261005"}, {"kr", "nxt", "20261005"}, {"kr", "krx", "20260102"}, {"kr", "nxt", "20260102"}, {"us", "regular", "20261005"}, {"us", "regular", "20261127"}}
	if !expiryDay.IsZero() {
		year, date := expiryDay.Year(), expiryDay.Format("20060102")
		if year != 2026 {
			years = append(years, year)
		}
		for _, venue := range []string{"nyse", "nasdaq"} {
			rowsByYear[year] = append(rowsByYear[year], mcalTestRow(venue, date, "open", et("09:30:00", "13:00:00")))
		}
		keys = append(keys, [3]string{"us", "regular", date})
	}
	files := map[string][]byte{}
	descriptors := []map[string]any{}
	for _, year := range years {
		name := fmt.Sprintf("calendar-%d.json", year)
		raw, _ := json.Marshal(rowsByYear[year])
		files[name] = raw
		descriptors = append(descriptors, map[string]any{"path": name, "year": year, "sha256": calendarHash(raw)})
	}
	// Decode the actual file descriptor to keep this fixture in the public wire format.
	descriptor, _ := json.Marshal(map[string]any{"schema_version": 1, "generation_id": "synthetic-p2", "files": descriptors})
	var manifest mcalManifest
	if err := json.Unmarshal(descriptor, &manifest); err != nil {
		t.Fatal(err)
	}
	for _, venue := range []string{"krx", "nxt", "nyse", "nasdaq"} {
		manifest.Scopes = append(manifest.Scopes, validScope(venue, 2026, now.Add(-time.Hour).UTC().Format(time.RFC3339Nano)))
	}
	if !expiryDay.IsZero() && expiryDay.Year() != 2026 {
		for _, venue := range []string{"nyse", "nasdaq"} {
			manifest.Scopes = append(manifest.Scopes, validScope(venue, expiryDay.Year(), now.Add(-time.Hour).UTC().Format(time.RFC3339Nano)))
		}
	}
	rawManifest, _ := json.Marshal(manifest)
	files["manifest.json"] = rawManifest
	pointer := mcalPointer{ManifestSHA256: calendarHash(rawManifest), GenerationID: manifest.GenerationID, ReceivedAt: now.Add(-time.Minute).UTC().Format(time.RFC3339Nano)}
	dir := filepath.Join(root, "shared/market-calendar-import")
	importer := newMcalImporter(dir)
	if err := importer.storeBundle(pointer, files); err != nil {
		t.Fatal(err)
	}
	fresh := mcalAdvanceFreshness(mcalFreshness{}, manifest, true, now)
	if err := writeCalendarAtomic(filepath.Join(dir, "freshness.json"), fresh); err != nil {
		t.Fatal(err)
	}
	bundle, err := loadMcalBundle(dir)
	if err != nil {
		t.Fatal(err)
	}
	c, err := loadSlotContract()
	if err != nil {
		t.Fatal(err)
	}
	d, err := loadMcalDeclaration(c)
	if err != nil {
		t.Fatal(err)
	}
	out, err := mcalConvert(c, d, bundle, fresh, now)
	if err != nil {
		t.Fatal(err)
	}
	doc := wtsCalendarDocument{SchemaVersion: 2, ContractSHA256: c.hash, GeneratedAt: now.UTC().Format(time.RFC3339Nano)}
	for _, key := range keys {
		doc.Entries = append(doc.Entries, out[key].Row)
	}
	if err := writeCalendarAtomic(filepath.Join(root, "shared/wts-calendar.json"), doc); err != nil {
		t.Fatal(err)
	}
	return doc
}
func TestMcalReaderAcceptanceAndIsolation(t *testing.T) {
	now := time.Now().UTC()
	root := t.TempDir()
	expiryDay := mcalExpiryFixtureDay(now)
	doc := mcalReaderFixtureWithExpiryRow(t, root, now, expiryDay)
	reader := NewWTSCalendar(root)
	for _, tc := range []struct{ market, date, clock, venue, phase string }{
		{"kr", "20261005", "10:00:00", "krx", "regular"},
		{"kr", "20260102", "09:45:00", "krx", "opening_auction"},
		{"us", "20261005", "10:00:00", "regular", "regular"},
		{"us", "20261127", "14:00:00", "regular", "after"},
		{"us", "20261127", "01:00:00", "regular", "unknown"},
	} {
		zone := kstZone
		if tc.market == "us" {
			zone, _ = time.LoadLocation("America/New_York")
		}
		at, _ := time.ParseInLocation("20060102 15:04:05", tc.date+" "+tc.clock, zone)
		p := ProjectMarketSession(reader, tc.market, at)
		if p.Venues[tc.venue].Phase != tc.phase {
			t.Fatalf("%+v: %+v", tc, p)
		}
	}
	// Diagnostic age must not change order/session revision inside the same phase.
	at, _ := time.ParseInLocation("20060102 15:04:05", "20261005 10:00:00", kstZone)
	before := ProjectMarketSession(reader, "kr", at)
	after := ProjectMarketSession(reader, "kr", at.Add(time.Second))
	if before.Revision != after.Revision {
		t.Fatal("diagnostic clock changed order confirmation revision")
	}
	// One converted row forged: adjacent valid rows survive.
	doc.Entries[0].Status = "closed"
	doc.Entries[0].Entry.State = calendarConfirmedClosed
	if err := writeCalendarAtomic(reader.path(), doc); err != nil {
		t.Fatal(err)
	}
	if _, err := reader.MarketLiveEntry("kr", "krx", "20261005"); err == nil {
		t.Fatal("forged conversion admitted")
	}
	if _, err := reader.MarketLiveEntry("kr", "nxt", "20261005"); err != nil {
		t.Fatal("sibling quarantined", err)
	}
	// Clock-only expiration and warning; no file changes are required.
	c, _ := loadSlotContract()
	var expiryRow wtsDay
	for _, row := range doc.Entries {
		if row.Entry.Market == "us" && row.Entry.Date == expiryDay.Format("20060102") {
			expiryRow = row
			break
		}
	}
	p := expiryRow.Entry.Proof.Import
	replay, err := mcalLoadReplay(root, c, p, now, now.Add(49*time.Hour), map[string]os.FileInfo{})
	if err != nil {
		t.Fatal(err)
	}
	stale := mcalReplayRow(expiryRow, replay).Entry
	if !mcalAdmitted(stale) || mcalHealth(stale, now.Add(49*time.Hour))["stale"] != true {
		t.Fatal("48h warning", stale)
	}
	replay, err = mcalLoadReplay(root, c, p, now, now.Add(8*24*time.Hour), map[string]os.FileInfo{})
	if err != nil {
		t.Fatal(err)
	}
	if mcalReplayRow(expiryRow, replay).Entry.State != calendarUnverified {
		t.Fatal("expired scope admitted")
	}
	// Latest held downgrade invalidates an already cached normal row.
	f := newMcalImporter(filepath.Join(root, "shared/market-calendar-import")).readFreshness()
	clock := f.Scopes["nxt/2026"]
	clock.Validity = "held"
	f.Scopes["nxt/2026"] = clock
	if err := writeCalendarAtomic(filepath.Join(root, "shared/market-calendar-import/freshness.json"), f); err != nil {
		t.Fatal(err)
	}
	if _, err := reader.MarketLiveEntry("kr", "nxt", "20261005"); err == nil {
		t.Fatal("held cached row admitted")
	}
	doc.Entries[0].Status = "malformed"
	if err := writeCalendarAtomic(reader.path(), doc); err != nil {
		t.Fatal(err)
	}
	if _, err := reader.sessionSnapshot(); err == nil {
		t.Fatal("malformed status accepted")
	}
	doc.Entries = nil
	if err := writeCalendarAtomic(reader.path(), doc); err != nil {
		t.Fatal(err)
	}
	if _, err := reader.sessionSnapshot(); err == nil {
		t.Fatal("legacy schema 2 without generation accepted")
	}
}
func TestMcalReaderLegacyUnchanged(t *testing.T) {
	root := t.TempDir()
	raw, err := os.ReadFile(filepath.Join(slotContractDir(), "fixtures/wts-calendar/parity.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc wtsCalendarDocument
	if err = json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if err = writeCalendarAtomic(filepath.Join(root, "shared/wts-calendar.json"), doc); err != nil {
		t.Fatal(err)
	}
	snapshot, err := NewWTSCalendar(root).sessionSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range doc.Entries {
		e := snapshot.(wtsCalendarSnapshot)[[3]string{row.Entry.Market, row.Entry.Venue, row.Entry.Date}]
		if !oe(e, row.Entry) {
			t.Fatalf("legacy changed: %+v", row)
		}
	}
	t.Logf("legacy rows compared=%d", len(doc.Entries))
}
func TestMcalReaderSharedFixture(t *testing.T) {
	// Explicit regeneration only; normal tests always use private temporary files.
	root := t.TempDir()
	if output := os.Getenv("CALIMP_FIXTURE_OUTPUT"); output != "" {
		root = output
	}
	mcalReaderFixture(t, root, time.Date(2026, 10, 19, 0, 0, 0, 0, time.UTC))
}
