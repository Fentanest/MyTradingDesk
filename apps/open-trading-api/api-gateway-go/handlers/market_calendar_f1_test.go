package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestMcalFrozenPublication(t *testing.T) {
	now := time.Now().UTC()
	root := os.Getenv("CALIMP_F1_REPLAY")
	if root == "" {
		root = t.TempDir()
		mcalReaderFixture(t, root, now)
	}
	s := NewWTSCalendar(root)
	if err := s.publish(now); err != nil {
		t.Fatal(err)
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
	frozen, _, err := loadWTSFrozen(c)
	if err != nil {
		t.Fatal(err)
	}
	want := wtsFrozenRows(frozen)
	count := 0
	for _, row := range doc.Entries {
		e := row.Entry
		if e.Date <= wtsHistoryCutoff {
			count++
			if !oe(row, want[[3]string{e.Market, e.Venue, e.Date}]) {
				t.Fatalf("changed historical row: %s/%s/%s", e.Market, e.Venue, e.Date)
			}
		}
	}
	if count != 9029 || count != len(want) {
		t.Fatalf("historical count %d/%d", count, len(want))
	}
	for _, date := range []string{"20251003", "20251225", "20251231"} {
		e, err := s.MarketLiveEntry("kr", "krx", date)
		if err != nil || e.State != calendarConfirmedClosed || !officialAdmitted(e) {
			t.Fatalf("%s: %+v %v", date, e, err)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "shared/wts-official")); !os.IsNotExist(err) {
		t.Fatal("test requires no official generation")
	}
	t.Logf("frozen sha=%s rows=%d exact differences=0; three KRX holidays confirmed closed", wtsFrozenSHA256, count)
	// A fixed hash in the envelope cannot bless a modified historical row.
	for i := range doc.Entries {
		if doc.Entries[i].Entry.Date == "20251225" && doc.Entries[i].Entry.Venue == "krx" {
			doc.Entries[i].Entry.Proof.ProofID = "tampered"
			break
		}
	}
	if err := writeCalendarAtomic(s.path(), doc); err != nil {
		t.Fatal(err)
	}
	if _, err := s.sessionSnapshot(); err == nil {
		t.Fatal("tampered frozen row accepted")
	}
	if err := os.WriteFile(s.path(), raw, 0644); err != nil {
		t.Fatal(err)
	}
}

func TestMcalStartupRetryAfterFailure(t *testing.T) {
	now := time.Date(2026, 10, 19, 18, 1, 0, 0, kstZone)
	files := mcalProducerFiles(t, now)
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.WriteHeader(503)
			return
		}
		_, _ = w.Write(files[r.URL.Path[1:]])
	}))
	defer srv.Close()
	s := NewWTSCalendar(t.TempDir())
	s.importer = newMcalImporter(filepath.Join(s.root, "shared/market-calendar-import"))
	s.importer.base = srv.URL + "/"
	retries := 0
	next := s.scheduledReceive(now, &retries)
	if next != now.Add(5*time.Minute) || s.publishedImport.Load() {
		t.Fatal("first failure did not retry in 5m", next)
	}
	next = s.scheduledReceive(next, &retries)
	if !s.publishedImport.Load() || next != nextMcalReceive(now.Add(5*time.Minute)) || retries != 1 {
		t.Fatal("successful retry did not resume schedule", next, retries)
	}
	// Exhausted startup attempts stop at the existing schedule.
	s.publishedImport.Store(false)
	retries = 12
	s.importer.base = srv.URL + "/missing/"
	if next := s.scheduledReceive(now, &retries); next != nextMcalReceive(now) || retries != 12 {
		t.Fatal("retry cap", next, retries)
	}
}

func TestMcalRetentionPreservesReferences(t *testing.T) {
	root := t.TempDir()
	m := newMcalImporter(filepath.Join(root, "shared/market-calendar-import"))
	now := time.Now().UTC()
	hashes := []string{}
	for i := 0; i < 7; i++ {
		hash := calendarHash([]byte{byte(i)})
		hashes = append(hashes, hash)
		p := mcalPointer{ManifestSHA256: hash, GenerationID: hash, ReceivedAt: now.Add(time.Duration(i) * time.Minute).Format(time.RFC3339Nano)}
		if err := m.storeBundle(p, map[string][]byte{"manifest.json": []byte(hash)}); err != nil {
			t.Fatal(err)
		}
	}
	publication := func(indices ...int) wtsCalendarDocument {
		d := wtsCalendarDocument{SchemaVersion: 2}
		for _, i := range indices {
			d.Entries = append(d.Entries, wtsDay{Entry: marketCalendarLedgerEntry{Proof: marketCalendarProof{Kind: mcalProofKind, Import: &mcalEvidence{ManifestSHA256: hashes[i]}}}})
		}
		return d
	}
	doc := publication(0, 1)
	doc.PreviousImportBundles = []string{hashes[2]}
	if err := writeCalendarAtomic(filepath.Join(root, "shared/wts-calendar.json"), doc); err != nil {
		t.Fatal(err)
	}
	if err := m.pruneBundles(); err != nil {
		t.Fatal(err)
	}
	for i, h := range hashes {
		_, err := os.Stat(filepath.Join(m.dir, "bundles", h))
		if (err == nil) != (i != 3) {
			t.Fatalf("retention %d: %v", i, err)
		}
	}
	// Reusing an old hash keeps received.json and thus old publication proofs.
	receivedPath := filepath.Join(m.dir, "bundles", hashes[0], "received.json")
	before, _ := os.ReadFile(receivedPath)
	if err := m.storeBundle(mcalPointer{ManifestSHA256: hashes[0], GenerationID: hashes[0], ReceivedAt: now.Add(time.Hour).Format(time.RFC3339Nano)}, map[string][]byte{"manifest.json": []byte(hashes[0])}); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(receivedPath)
	if !reflect.DeepEqual(before, after) {
		t.Fatal("referenced receipt replaced")
	}
}
