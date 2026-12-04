package handlers

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestMcalF3PastCheckHorizon(t *testing.T) {
	now := mcalPastAt("2027-01-19T12:00:00Z")
	checked := mcalPastAt("2026-10-18T12:00:00Z")
	for _, venue := range []string{"krx", "nyse"} {
		market := "kr"
		if venue == "nyse" {
			market = "us"
		}
		b, f := mcalTestBundle(2026, nil, validScope(venue, 2026, checked.Format(time.RFC3339)))
		for _, date := range []string{"20261025", "20261026"} {
			want := date == "20261025"
			if got := mcalScopeState(b, f, venue, 2026, date, now); got.usable != want {
				t.Fatalf("%s/%s horizon: %+v", venue, date, got)
			}
			e := marketCalendarLedgerEntry{Market: market, Date: date}
			e.Proof.Import = &mcalEvidence{checkedAt: checked.Format(time.RFC3339), admitted: want}
			if mcalHealth(e, now)["stale"] != !want {
				t.Fatalf("%s/%s warning horizon", venue, date)
			}
		}
	}
	// One UTC check falls on different local dates: KST 10/19, ET 10/18.
	checked = mcalPastAt("2026-10-18T23:30:00Z")
	if !mcalPastVerified("kr", "20261026", checked, now) || mcalPastVerified("us", "20261026", checked, now) {
		t.Fatal("check date must use market zone")
	}
}

// Install only synthetic public inputs, then exercise the actual producer.
func mcalF3Bundle(t *testing.T, root string, rows []mcalRow, checked, received time.Time) {
	t.Helper()
	// The public wire format uses an empty session array for a closed day.
	for i := range rows {
		if rows[i].Sessions == nil {
			rows[i].Sessions = []mcalSession{}
		}
	}
	raw, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	mcalF3BundleRaw(t, root, raw, checked, received)
}

func mcalF3BundleRaw(t *testing.T, root string, raw []byte, checked, received time.Time) {
	t.Helper()
	scopes := []mcalScope{}
	for _, venue := range []string{"krx", "nxt", "nyse", "nasdaq"} {
		scopes = append(scopes, validScope(venue, 2026, checked.Format(time.RFC3339)))
	}
	manifestRaw, err := json.Marshal(map[string]any{"schema_version": 1, "generation_id": "synthetic-f3-" + received.Format(time.RFC3339), "files": []any{map[string]any{"path": "calendar-2026.json", "year": 2026, "sha256": calendarHash(raw)}}, "scopes": scopes})
	if err != nil {
		t.Fatal(err)
	}
	var manifest mcalManifest
	if err := json.Unmarshal(manifestRaw, &manifest); err != nil {
		t.Fatal(err)
	}
	m := newMcalImporter(filepath.Join(root, "shared/market-calendar-import"))
	p := mcalPointer{ManifestSHA256: calendarHash(manifestRaw), GenerationID: manifest.GenerationID, ReceivedAt: received.Format(time.RFC3339)}
	if err := m.storeBundle(p, map[string][]byte{"manifest.json": manifestRaw, "calendar-2026.json": raw}); err != nil {
		t.Fatal(err)
	}
	if err := writeMcalPublicJSON(filepath.Join(m.dir, "freshness.json"), mcalAdvanceFreshness(mcalFreshness{}, manifest, true, received)); err != nil {
		t.Fatal(err)
	}
}

func mcalF3Document(t *testing.T, s *WTSCalendar) wtsCalendarDocument {
	t.Helper()
	raw, err := os.ReadFile(s.path())
	if err != nil {
		t.Fatal(err)
	}
	var doc wtsCalendarDocument
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

func TestMcalF3PublishedUnknownStaysUnknown(t *testing.T) {
	root := t.TempDir()
	if export := os.Getenv("CALIMP_F3_EXPORT"); export != "" {
		root = filepath.Join(export, "unknown")
	}
	published := mcalPastAt("2026-10-18T13:00:00Z")
	mcalF3Bundle(t, root, []mcalRow{mcalTestRow("krx", "20261018", "closed"), mcalTestRow("krx", "20261017", "closed")}, mcalPastAt("2026-10-11T12:00:00Z"), published)
	s := NewWTSCalendar(root)
	if err := s.publish(published); err != nil {
		t.Fatal(err)
	}
	doc := mcalF3Document(t, s)
	c, _ := loadSlotContract()
	found := 0
	for _, row := range doc.Entries {
		if row.Entry.Market != "kr" || row.Entry.Venue != "krx" || (row.Entry.Date != "20261018" && row.Entry.Date != "20261017") {
			continue
		}
		found++
		wantUnknown := row.Entry.Date == "20261018"
		if (row.Status == "unknown") != wantUnknown {
			t.Fatalf("publication: %+v", row)
		}
		replay, err := mcalLoadReplay(root, c, row.Entry.Proof.Import, published, mcalPastAt("2027-01-19T12:00:00Z"), map[string]os.FileInfo{})
		if err != nil {
			t.Fatal(err)
		}
		// Both dates are now inside the settled horizon, but publication still binds.
		if replay.current[[3]string{"kr", "krx", row.Entry.Date}].Row.Status != "closed" {
			t.Fatal("counterexample did not reach a now-known row")
		}
		got := mcalReplayRow(row, replay)
		if (got.Status == "unknown") != wantUnknown || mcalAdmitted(got.Entry) == wantUnknown {
			t.Fatalf("published unknown promoted: %+v", got)
		}
	}
	if found != 2 {
		t.Fatalf("selected rows=%d", found)
	}
}

func TestMcalF3RetainedReplayFailureIsolated(t *testing.T) {
	root := t.TempDir()
	if export := os.Getenv("CALIMP_F3_EXPORT"); export != "" {
		root = filepath.Join(export, "isolated")
	}
	now := mcalPastAt("2026-10-19T00:00:00Z")
	old := mcalReaderFixture(t, root, now)
	old.Entries[0].Entry.Proof.Import.ReceivedAt = "damaged-row-clock"
	s := NewWTSCalendar(root)
	if err := writeCalendarAtomic(s.path(), old); err != nil {
		t.Fatal(err)
	}
	next := now.Add(time.Second)
	mcalF3Bundle(t, root, []mcalRow{mcalTestRow("krx", "20261019", "closed")}, now, next)
	if err := s.publish(next); err != nil {
		t.Fatalf("one retained replay blocked publication: %v", err)
	}
	doc := mcalF3Document(t, s)
	if doc.GeneratedAt != next.Format(time.RFC3339) {
		t.Fatal("publication did not advance")
	}
	c, _ := loadSlotContract()
	found := 0
	for _, row := range doc.Entries {
		key := row.Entry.Venue + "/" + row.Entry.Date
		if key != "krx/20261005" && key != "nxt/20261005" && key != "krx/20261019" {
			continue
		}
		found++
		if key == "krx/20261005" {
			if row.Status != "unknown" || row.Entry.State != calendarUnverified {
				t.Fatalf("damaged retained row admitted: %+v", row)
			}
			continue
		}
		replay, err := mcalLoadReplay(root, c, row.Entry.Proof.Import, next, next, map[string]os.FileInfo{})
		if err != nil || !mcalAdmitted(mcalReplayRow(row, replay).Entry) {
			t.Fatalf("healthy row lost %s: %v", key, err)
		}
	}
	if found != 3 {
		t.Fatalf("selected rows=%d", found)
	}
}
