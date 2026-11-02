package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestW1PublisherConsumers(t *testing.T) {
	t.Setenv("IMAGE_REVISION", "b7-producer-a")
	root := t.TempDir()
	now := time.Date(2026, 10, 18, 0, 0, 0, 0, time.UTC)
	reader := NewWTSCalendar(root)
	if e := reader.legacyPublish(&MarketCalendarService{root: t.TempDir()}, now); e != nil {
		t.Fatal(e)
	}
	raw, _ := os.ReadFile(reader.path())
	var doc wtsCalendarDocument
	_ = json.Unmarshal(raw, &doc)
	if doc.SchemaVersion != 2 || doc.OfficialGeneration == "" {
		t.Fatal("schema/generation")
	}
	// B7: one valid producer A / reader B artifact exercises all consumers below.
	// Revision is provenance; native contract/replay checks still decide admission.
	t.Setenv("IMAGE_REVISION", "b7-reader-b")
	for _, keys := range [][2]string{{"", ""}, {"fixture-ls", ""}, {"", "fixture-kis"}, {"fixture-ls", "fixture-kis"}} {
		t.Setenv("LS_APP_KEY", keys[0])
		t.Setenv("KIS_APP_KEY", keys[1])
		e, err := reader.MarketLiveEntry("kr", "krx", "20261015")
		if err != nil || !officialAdmitted(e) || !wtsOrdinaryKR(e) || e.State != calendarRuleOpen {
			t.Fatalf("key independence: %v %s", err, oj(e))
		}
	}
	for _, venue := range []string{"krx", "nxt"} {
		e, err := reader.MarketLiveEntry("kr", venue, "20261017")
		if err != nil || e.State != calendarRuleClosed {
			t.Fatal("weekend", err, e)
		}
		e, err = reader.MarketLiveEntry("kr", venue, "20261009")
		if err != nil || !strings.HasSuffix(e.State, "closed") {
			t.Fatal("holiday", err, e)
		}
	}
	for _, day := range []string{"20261119", "20260102"} {
		e, err := reader.MarketLiveEntry("kr", "krx", day)
		if err != nil || len(oa(e.Proof.Official.Entry["windows"])) != 0 {
			t.Fatal("special date-only", day, err)
		}
	}
	for _, day := range []string{"20280104"} {
		if _, e := reader.MarketLiveEntry("kr", "krx", day); e == nil {
			t.Fatal("unpublished year", day)
		}
	}
	at := time.Date(2026, 10, 15, 15, 31, 0, 0, kstZone)
	p := ProjectMarketSession(reader, "kr", at)
	if p.Venues["krx"].State != "KnownOpen" || p.Venues["nxt"].Phase != "after" {
		t.Fatalf("order phases: %+v", p)
	}
	special := ProjectMarketSession(reader, "kr", time.Date(2026, 1, 2, 10, 1, 0, 0, kstZone))
	if special.Venues["nxt"].Phase != "main" || special.Venues["krx"].State != "Unknown" {
		t.Fatalf("special projection: %+v", special)
	}
	boundary, e := latestConfirmedKRXTradingDay(context.Background(), &Deps{DataRoot: root}, time.Date(2026, 10, 15, 16, 11, 0, 0, kstZone))
	if e != nil || boundary.Date != "20261015" {
		t.Fatal("index", boundary, e)
	}
	if _, e := latestConfirmedKRXTradingDay(context.Background(), &Deps{DataRoot: root}, time.Date(2028, 1, 4, 16, 11, 0, 0, kstZone)); e == nil {
		t.Fatal("index freshness crossed official coverage")
	}
	// US remains byte-equivalent to the original builder.
	slot, _ := loadSlotContract()
	var table wtsOfficialTable
	_ = json.Unmarshal(wtsOfficialJSON, &table)
	us, _ := buildWTSCalendar(slot, table, nil, nil, now)
	got := map[string]wtsDay{}
	for _, r := range doc.Entries {
		if r.Entry.Market == "us" {
			got[r.Entry.Date] = r
		}
	}
	for _, r := range us.Entries {
		if r.Entry.Market == "us" && !oe(r, got[r.Entry.Date]) {
			t.Fatal("US changed", r.Entry.Date)
		}
	}
	for _, v := range []struct{ at, date, phase string }{
		{"2026-10-15T10:00:00-04:00", "20261015", "regular"},
		{"2026-11-27T14:00:00-05:00", "20261127", "after"},
	} {
		at, _ := time.Parse(time.RFC3339, v.at)
		p := ProjectMarketSession(reader, "us", at)
		if p.MarketTradingDate != v.date || p.Venues["regular"].Phase != v.phase {
			t.Fatalf("US session: %+v", p)
		}
	}
	var decoded marketCalendarLedgerEntry
	evidence, _ := reader.MarketLiveEntry("kr", "krx", "20261015")
	_ = json.Unmarshal(oj(evidence), &decoded)
	if officialAdmitted(decoded) {
		t.Fatal("wire self declaration admitted")
	}
	// Export the exact gateway artifact for the Rust direct-consumer test.
	if target := os.Getenv("W1_EXPORT_ROOT"); target != "" {
		vectors := []map[string]any{}
		for _, instant := range []string{"2026-10-15T08:10:00+09:00", "2026-10-15T09:01:00+09:00", "2026-10-15T15:31:00+09:00", "2026-10-15T16:01:00+09:00", "2026-10-09T10:00:00+09:00", "2026-01-02T10:01:00+09:00", "2028-01-04T10:00:00+09:00"} {
			at, _ := time.Parse(time.RFC3339, instant)
			vectors = append(vectors, map[string]any{"name": instant, "at": instant, "projection": ProjectMarketSession(reader, "kr", at)})
		}
		if e := writeCalendarAtomic(filepath.Join(root, "feed-projections.json"), vectors); e != nil {
			t.Fatal(e)
		}
		if e := filepath.Walk(root, func(p string, info os.FileInfo, e error) error {
			if e != nil {
				return e
			}
			rel, _ := filepath.Rel(root, p)
			dest := filepath.Join(target, rel)
			if info.IsDir() {
				return os.MkdirAll(dest, 0755)
			}
			b, e := os.ReadFile(p)
			if e != nil {
				return e
			}
			return os.WriteFile(dest, b, 0644)
		}); e != nil {
			t.Fatal(e)
		}
	}
	// Cached readers recheck independent raw bytes, then recover after restoration.
	c, e := wtsReadOfficialGeneration(root, doc.OfficialGeneration)
	if e != nil {
		t.Fatal(e)
	}
	source := oo(oo(c.doc["sources"])["krx-annual-2026"])
	path := filepath.Join(root, "shared/wts-official/calendar-raw", osText(source["raw_sha256"])+".json")
	original, _ := os.ReadFile(path)
	_ = os.WriteFile(path, []byte("damaged"), 0644)
	if _, e := reader.MarketLiveEntry("kr", "krx", "20261015"); e == nil {
		t.Fatal("damaged raw admitted")
	}
	_ = os.WriteFile(path, original, 0644)
	if _, e := reader.MarketLiveEntry("kr", "krx", "20261015"); e != nil {
		t.Fatal("raw recovery", e)
	}
	if _, e := NewWTSCalendar(root).sessionSnapshot(); e != nil {
		t.Fatal("compatible different revision rejected", e)
	}
	if c.doc["producer_revision"] != "b7-producer-a" || os.Getenv("IMAGE_REVISION") != "b7-reader-b" {
		t.Fatal("producer/reader provenance changed")
	}
	if current, e := os.ReadFile(reader.path()); e != nil || !bytes.Equal(raw, current) {
		t.Fatal("reader rewrote projection", e)
	}
	reissued, e := wtsOfficialBootstrap(root)
	if e != nil || reissued["producer_revision"] != "b7-reader-b" || !oe(reissued["sources"], c.doc["sources"]) {
		t.Fatal("new producer must replay preserved inputs", e)
	}
	// Both generations are valid individually; a projection cannot mix them.
	for i := range doc.Entries {
		if officialTagged(doc.Entries[i].Entry) {
			doc.Entries[i].Entry.Proof.Official.Generation = osText(reissued["generation_sha256"])
			break
		}
	}
	if e := writeCalendarAtomic(reader.path(), doc); e != nil {
		t.Fatal(e)
	}
	if _, e := NewWTSCalendar(root).sessionSnapshot(); e == nil || e.Error() != "mixed official generation" {
		t.Fatal("mixed generation must be rejected", e)
	}
	_ = json.Unmarshal(raw, &doc)
	doc.ContractSHA256 = strings.Repeat("0", 64)
	if e := writeCalendarAtomic(reader.path(), doc); e != nil {
		t.Fatal(e)
	}
	if _, e := NewWTSCalendar(root).sessionSnapshot(); e == nil || e.Error() != "wts_calendar_schema_contract" {
		t.Fatal("incompatible contract must be rejected", e)
	}
}
func w1FixtureFetch(t *testing.T) (wtsOfficialFetch, officialObject) {
	t.Helper()
	dir := filepath.Join(slotContractDir(), "fixtures/official-calendar")
	b, e := os.ReadFile(filepath.Join(dir, "source-manifest.json"))
	if e != nil {
		t.Fatal(e)
	}
	var m officialObject
	_ = json.Unmarshal(b, &m)
	specs := officialObject{}
	responses := map[string][]byte{}
	for _, v := range oa(m["assets"]) {
		s := oo(v)
		specs[osText(s["id"])] = s
		b, e := os.ReadFile(filepath.Join(dir, osText(s["path"])))
		if e != nil {
			t.Fatal(e)
		}
		responses[oh(s["request"])] = b
	}
	return func(ctx context.Context, url string, form map[string]string) ([]byte, error) {
		if strings.HasSuffix(url, "GenerateOTP.jspx") {
			return []byte(strings.Repeat("x", 128)), nil
		}
		body := map[string]string{}
		for k, v := range form {
			if k != "code" {
				body[k] = v
			}
		}
		method := "GET"
		if form != nil {
			method = "POST"
		}
		if b, ok := responses[oh(officialObject{"method": method, "url": url, "body": body})]; ok {
			return b, nil
		}
		return nil, &wtsOfficialTransportError{Kind: "timeout"}
	}, specs
}
func TestW1C1CollectorCounterexamples(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 10, 18, 0, 0, 0, 0, time.UTC)
	fetch, specs := w1FixtureFetch(t)
	prior, e := wtsOfficialBootstrap(root)
	if e != nil {
		t.Fatal(e)
	}
	transient := func(context.Context, string, map[string]string) ([]byte, error) {
		return nil, &wtsOfficialTransportError{Kind: "timeout"}
	}
	last, e := wtsOfficialRefresh(context.Background(), root, transient, now)
	if e != nil || last["generation_sha256"] != prior["generation_sha256"] {
		t.Fatal("lastgood changed", e)
	}
	changedURL := osText(oo(specs["nxt-notice-31"])["url"])
	laterURL := osText(oo(specs["nxt-notice-2"])["url"])
	seen := []string{}
	changed := func(ctx context.Context, url string, form map[string]string) ([]byte, error) {
		if url == laterURL {
			seen = append(seen, "timeout")
			return nil, &wtsOfficialTransportError{Kind: "timeout"}
		}
		b, e := fetch(ctx, url, form)
		if url == changedURL {
			if !bytes.Contains(b, []byte("10:00:30")) {
				t.Fatal("counterexample missing")
			}
			b = bytes.ReplaceAll(b, []byte("10:00:30"), []byte("11:00:30"))
			seen = append(seen, "changed")
		}
		return b, e
	}
	result, e := wtsOfficialRefresh(context.Background(), root, changed, now)
	if e != nil {
		t.Fatal(e)
	}
	if strings.Join(seen, ",") != "changed,timeout" {
		t.Fatal("partial order", seen)
	}
	c, e := readOfficialCalendar(root, slotContractDir(), os.ReadFile)
	if e != nil {
		t.Fatal(e)
	}
	if c.entries[[2]string{"nxt", "20260102"}]["state"] != "unverified" || c.decision("nxt", "20261015", now)["schedule_admissible"] != true {
		t.Fatal("partial scope", result["failures"])
	}
	// C1's same rehashed KASI date-change counterexample must be reparsed.
	src := oo(specs["kasi-annual-2025"])
	raw, _ := os.ReadFile(filepath.Join(slotContractDir(), "fixtures/official-calendar", osText(src["path"])))
	raw = bytes.ReplaceAll(raw, []byte("5월 6일"), []byte("5월 7일"))
	sources := oc(prior["sources"])
	old := oo(sources["kasi-annual-2025"])
	rec, e := wtsSourceRecord(root, src, raw, osText(old["collected_at"]))
	if e != nil {
		t.Fatal(e)
	}
	rec["verified_at"] = old["verified_at"]
	sources["kasi-annual-2025"] = rec
	candidate, e := wtsOfficialAssemble(root, oc(prior["catalog"]), sources, officialObject{}, osText(prior["generated_at"]))
	if e != nil {
		t.Fatal(e)
	}
	if e = wtsOfficialWrite(root, candidate); e == nil {
		t.Fatal("rehashed annual accepted without reparse")
	}
	clean, e := wtsPublicBytes([]byte(`<html><script>token='secret'</script><meta name="_csrf" content="secret"><input name="token" value="secret"><a href="x;jsessionid=abc">public</a></html>`))
	if e != nil || bytes.Contains(clean, []byte("secret")) || bytes.Contains(clean, []byte("jsessionid")) {
		t.Fatal("public representation", e)
	}
}
