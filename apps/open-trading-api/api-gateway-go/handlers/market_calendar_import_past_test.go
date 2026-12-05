package handlers

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func mcalPastAt(s string) time.Time {
	at, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return at
}

func TestMcalPastAge(t *testing.T) {
	now := mcalPastAt("2027-01-08T12:00:00Z")
	c, _ := loadSlotContract()
	d, _ := loadMcalDeclaration(c)
	for _, tc := range []struct {
		date  string
		year  int
		known bool
	}{{"20261230", 2026, true}, {"20270110", 2027, false}, {"20270108", 2027, false}} {
		b, f := mcalTestBundle(tc.year, []mcalRow{mcalTestRow("krx", tc.date, "closed")}, validScope("krx", tc.year, "2026-12-30T00:00:00Z"))
		out, err := mcalConvert(c, d, b, f, now)
		if err != nil {
			t.Fatal(err)
		}
		e := out[[3]string{"kr", "krx", tc.date}].Row.Entry
		if (e.State == calendarConfirmedClosed) != tc.known {
			t.Fatalf("%s state=%s", tc.date, e.State)
		}
		e.Proof.Import.admitted = tc.known
		e.Proof.Import.checkedAt = "2026-12-30T00:00:00Z"
		if mcalHealth(e, now)["stale"] != !tc.known {
			t.Fatalf("%s warning: %+v", tc.date, mcalHealth(e, now))
		}
	}
}

func TestMcalPastHeld(t *testing.T) {
	now := mcalPastAt("2027-01-08T12:00:00Z")
	for _, validity := range []string{"held", "stale"} {
		b, f := mcalTestBundle(2026, nil, validScope("krx", 2026, "2026-12-30T00:00:00Z"))
		clock := f.Scopes["krx/2026"]
		clock.Validity = validity
		f.Scopes["krx/2026"] = clock
		if got := mcalScopeState(b, f, "krx", 2026, "20261230", now); got.usable || got.reason != "scope_"+validity {
			t.Fatal(got)
		}
	}
}

func TestMcalPastMarketBoundary(t *testing.T) {
	b, f := mcalTestBundle(2026, nil, validScope("nyse", 2026, "2026-10-12T04:00:00Z"), validScope("krx", 2026, "2026-10-12T04:00:00Z"))
	before := mcalPastAt("2026-10-20T03:59:59Z")
	after := before.Add(time.Second)
	if mcalScopeState(b, f, "nyse", 2026, "20261019", before).usable {
		t.Fatal("US today expired but admitted before midnight")
	}
	if !mcalScopeState(b, f, "nyse", 2026, "20261019", after).usable {
		t.Fatal("US past expired after midnight")
	}
	if !mcalScopeState(b, f, "krx", 2026, "20261019", before).usable {
		t.Fatal("KST past follows US date")
	}
}

func TestMcalPastProducerMissingAndRetention(t *testing.T) {
	for _, omission := range []string{"file", "row"} {
		t.Run(omission, func(t *testing.T) {
			// The two omissions write only their own temporary roots.
			t.Parallel()
			now := mcalPastAt("2026-10-19T00:00:00Z")
			root := t.TempDir()
			if omission == "file" && os.Getenv("CALIMP_F2_EXPORT") != "" {
				root = os.Getenv("CALIMP_F2_EXPORT")
			}
			original := mcalReaderFixture(t, root, now)
			s := NewWTSCalendar(root)
			m := newMcalImporter(filepath.Join(root, "shared/market-calendar-import"))
			oldSHA := original.Entries[0].Entry.Proof.Import.ManifestSHA256
			// Five publications make the carried archive older than the retention window
			// and no longer protected just by the immediately previous receive pointer.
			for i := 0; i < 5; i++ {
				year := 2027
				if omission == "row" {
					year = 2026
				}
				raw := []byte(`[]`)
				name := fmt.Sprintf("calendar-%d.json", year)
				manifestRaw, _ := json.Marshal(map[string]any{"schema_version": 1, "generation_id": fmt.Sprintf("missing-%s-%d", omission, i), "files": []any{map[string]any{"path": name, "year": year, "sha256": calendarHash(raw)}}, "scopes": []mcalScope{validScope("krx", year, now.Format(time.RFC3339))}})
				var manifest mcalManifest
				_ = json.Unmarshal(manifestRaw, &manifest)
				at := now.Add(time.Duration(i+1) * time.Second)
				p := mcalPointer{ManifestSHA256: calendarHash(manifestRaw), GenerationID: manifest.GenerationID, ReceivedAt: at.Format(time.RFC3339Nano)}
				if err := m.storeBundle(p, map[string][]byte{"manifest.json": manifestRaw, name: raw}); err != nil {
					t.Fatal(err)
				}
				// A latest file can omit old scopes entirely. Archived valid proof suffices
				// for past dates; explicit held signals are tested below.
				if err := writeMcalPublicJSON(filepath.Join(m.dir, "freshness.json"), mcalAdvanceFreshness(mcalFreshness{}, manifest, true, at)); err != nil {
					t.Fatal(err)
				}
				if err := s.publish(at); err != nil {
					t.Fatal(err)
				}
				if err := m.pruneBundles(); err != nil {
					t.Fatal(err)
				}
			}
			raw, err := os.ReadFile(s.path())
			if err != nil {
				t.Fatal(err)
			}
			var doc wtsCalendarDocument
			_ = json.Unmarshal(raw, &doc)
			c, _ := loadSlotContract()
			found := false
			for _, row := range doc.Entries {
				if row.Entry.Date == "20261127" && row.Entry.Market == "us" && row.Status != "unknown" {
					t.Fatal("missing future carried")
				}
				if row.Entry.Date != "20261005" || row.Entry.Venue != "krx" {
					continue
				}
				found = true
				if !oe(row, original.Entries[0]) {
					t.Fatal("original proof changed")
				}
				replay, err := mcalLoadReplay(root, c, row.Entry.Proof.Import, mcalPastAt(doc.GeneratedAt), mcalPastAt("2027-01-08T12:00:00Z"), map[string]os.FileInfo{})
				if err != nil {
					t.Fatal(err)
				}
				if !mcalAdmitted(mcalReplayRow(row, replay).Entry) {
					t.Fatal("carried row replay rejected")
				}
				// Revocation after omission still wins over archived permission.
				f := m.readFreshness()
				f.Scopes["krx/2026"] = mcalScopeClock{Validity: "held"}
				if err := writeMcalPublicJSON(filepath.Join(m.dir, "freshness.json"), f); err != nil {
					t.Fatal(err)
				}
				replay, err = mcalLoadReplay(root, c, row.Entry.Proof.Import, mcalPastAt(doc.GeneratedAt), mcalPastAt("2027-01-08T12:00:00Z"), map[string]os.FileInfo{})
				if err != nil {
					t.Fatal(err)
				}
				if mcalAdmitted(mcalReplayRow(row, replay).Entry) {
					t.Fatal("carried held row admitted")
				}
				delete(f.Scopes, "krx/2026")
				if err := writeMcalPublicJSON(filepath.Join(m.dir, "freshness.json"), f); err != nil {
					t.Fatal(err)
				}
			}
			if !found {
				t.Fatal("missing past dropped")
			}
			if _, err := os.Stat(filepath.Join(m.dir, "bundles", oldSHA, "manifest.json")); err != nil {
				t.Fatal("referenced old bundle pruned", err)
			}
		})
	}
}
