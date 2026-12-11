package handlers

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestP2BArtifactAndLegacyDecisionParity(t *testing.T) {
	c, err := loadSlotContract()
	if err != nil {
		t.Fatal(err)
	}
	var table wtsOfficialTable
	if err := json.Unmarshal(wtsOfficialJSON, &table); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 10, 4, 0, 0, 0, 0, time.UTC)
	// An exact KIS observation conflicting with the official closure is unknown.
	d, err := buildWTSCalendar(c, table, map[string]string{"20261009": "Y"}, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	var next wtsOfficialTable
	if err := json.Unmarshal(wtsOfficial2027JSON, &next); err != nil {
		t.Fatal(err)
	}
	extra, err := buildWTSCalendar(c, next, nil, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	d.Entries = append(d.Entries, extra.Entries...)
	root := t.TempDir()
	reader := NewWTSCalendar(root)
	if err := writeCalendarAtomic(reader.path(), d); err != nil {
		t.Fatal(err)
	}
	old := &MarketCalendarService{root: filepath.Join(root, "shared/market-calendar")}
	var entries []marketCalendarLedgerEntry
	for _, row := range d.Entries {
		entries = append(entries, row.Entry)
	}
	if err := writeCalendarAtomic(filepath.Join(old.root, "market-ledger.json"), marketCalendarLedger{SchemaVersion: 2, Entries: entries}); err != nil {
		t.Fatal(err)
	}
	vectors := []struct{ name, market, instant, axis, state, phase string }{
		{"holiday", "kr", "2026-10-05T10:00:00+09:00", "krx", "KnownClosed", "closed"},
		{"early_close", "us", "2026-11-27T13:00:00-05:00", "regular", "KnownOpen", "after"},
		{"special_open", "kr", "2026-01-02T10:00:30+09:00", "nxt", "KnownOpen", "main"},
		{"suppressed_pre", "kr", "2026-01-02T08:10:00+09:00", "nxt", "KnownOpen", "closed"},
		{"nxt_axis", "kr", "2026-10-06T08:10:00+09:00", "nxt", "KnownOpen", "pre"},
		{"unsupported_year", "kr", "2027-01-04T10:00:00+09:00", "krx", "Unknown", "unknown"},
		{"source_conflict", "kr", "2026-10-09T10:00:00+09:00", "krx", "Unknown", "unknown"},
		{"unconfirmed_special_windows", "kr", "2026-11-19T09:10:00+09:00", "krx", "Unknown", "unknown"},
	}
	projections := []map[string]any{}
	for _, v := range vectors {
		t.Run(v.name, func(t *testing.T) {
			at, err := time.Parse(time.RFC3339, v.instant)
			if err != nil {
				t.Fatal(err)
			}
			before, after := ProjectMarketSession(old, v.market, at), ProjectMarketSession(reader, v.market, at)
			if !reflect.DeepEqual(before, after) {
				t.Fatalf("projection changed\nbefore=%+v\nafter=%+v", before, after)
			}
			if v.market == "kr" {
				projections = append(projections, map[string]any{"name": v.name, "at": v.instant, "projection": after})
			}
			axis := after.Venues[v.axis]
			if axis.State != v.state || axis.Phase != v.phase {
				t.Fatalf("unexpected axis %+v", axis)
			}
			if v.market == "kr" {
				route := func(p MarketSessionProjection) []DomesticRoutingOutput {
					var out []DomesticRoutingOutput
					for _, broker := range []string{"kis", "kiwoom", "ls"} {
						for _, venue := range []string{"", "KRX", "NXT"} {
							for _, kind := range []string{"limit", "market"} {
								in := domesticRoutingInputFromProjection(broker, p, kind, "", venue)
								out = append(out, evaluateDomesticRouting(in))
							}
						}
					}
					return out
				}
				if !reflect.DeepEqual(route(before), route(after)) {
					t.Fatal("exchange/order type changed")
				}
			}
		})
	}
	// Export the exact gateway output only when explicitly requested by the local
	// fixture-generation command; normal tests write exclusively to TempDir.
	if target := os.Getenv("P2B_FIXTURE_OUTPUT"); target != "" {
		selected := map[string]bool{"20260102": true, "20261005": true, "20261006": true, "20261009": true, "20261119": true, "20261127": true, "20261224": true, "20270101": true, "20270104": true, "20271126": true}
		var rows []wtsDay
		for _, row := range d.Entries {
			if selected[row.Entry.Date] {
				rows = append(rows, row)
			}
		}
		d.Entries = rows
		if err := writeCalendarAtomic(target+".projections.json", projections); err != nil {
			t.Fatal(err)
		}
		if err := writeCalendarAtomic(target, d); err != nil {
			t.Fatal(err)
		}
	}
}

func TestP2BProviderAndMalformedArtifact(t *testing.T) {
	c, err := loadSlotContract()
	if err != nil {
		t.Fatal(err)
	}
	var table wtsOfficialTable
	json.Unmarshal(wtsOfficialJSON, &table)
	// An independently documented NXT closure must not close KRX or conflict
	// with an ordinary KIS/KRX trading-day observation.
	special := table.Special["kr/nxt/20260102"]
	special.Status, special.Windows, special.Suppressed = "closed", nil, nil
	table.Special["kr/nxt/20261007"] = special
	independent, err := buildWTSCalendar(c, table, map[string]string{"20261007": "Y"}, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range independent.Entries {
		if row.Entry.Date == "20261007" && row.Entry.Market == "kr" {
			want := "open"
			if row.Entry.Venue == "nxt" {
				want = "closed"
			}
			if row.Status != want {
				t.Fatal("independent NXT closure", row)
			}
		}
	}
	close := "14:00"
	d, err := buildWTSCalendar(c, table, nil, map[string]holidayObservation{"20261127": {Kind: "early_close", RegularCloseLocal: &close}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	reader := NewWTSCalendar(t.TempDir())
	writeCalendarAtomic(reader.path(), d)
	if _, err := reader.MarketLiveEntry("us", "regular", "20261127"); err == nil {
		t.Fatal("conflicting close admitted")
	}
	for i := range d.Entries {
		if d.Entries[i].Status == "special_open" {
			d.Entries[i].Entry.BoundaryOverrides = nil
			break
		}
	}
	writeCalendarAtomic(reader.path(), d)
	if _, err := reader.sessionSnapshot(); err == nil {
		t.Fatal("special day regained ordinary windows")
	}
}

func TestP2BPublisherUsesOnlyWTSProviderFixtures(t *testing.T) {
	root := t.TempDir()
	collector := &MarketCalendarService{root: filepath.Join(root, "shared/wts-calendar-inputs")}
	now := time.Date(2026, 10, 4, 0, 0, 0, 0, time.UTC)
	raw := []byte(`{"rt_cd":"0","output":[{"bass_dt":"20261009","opnd_yn":"Y"}]}`)
	r := newCalendarProviderRecord("kis", "kr", "krx", "20261009", krCalendarPath, krCalendarTR, map[string]string{"BASS_DT": "20261009", "CTX_AREA_FK": "", "CTX_AREA_NK": ""}, now)
	r.HTTPStatus, r.ProviderCode = 200, "0"
	parseKRCalendarResponse(&r, raw)
	if !r.Completed {
		t.Fatal("KIS fixture failed parse")
	}
	if err := collector.persistRecord("kis-kr", r, raw); err != nil {
		t.Fatal(err)
	}
	raw = []byte(`{"exchange":"US","timezone":"America/New_York","data":[{"eventName":"fixture","atDate":"2026-11-27","tradingHour":"09:30-14:00"}]}`)
	r = newCalendarProviderRecord("finnhub", "us", "regular", "20261004", finnhubHolidayPath, "finnhub-market-holiday", map[string]string{"exchange": "US"}, now)
	r.SchemaOK, r.Completed = true, true
	if err := collector.persistRecord(finnhubHolidayProvider, r, raw); err != nil {
		t.Fatal(err)
	}
	reader := NewWTSCalendar(root)
	if err := reader.legacyPublish(collector, time.Date(2026, 10, 18, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	for _, axis := range [][3]string{{"us", "regular", "20261127"}} {
		if _, err := reader.MarketLiveEntry(axis[0], axis[1], axis[2]); err == nil {
			t.Fatal("provider conflict admitted", axis)
		}
	}
	for _, venue := range []string{"krx", "nxt"} {
		e, err := reader.MarketLiveEntry("kr", venue, "20261009")
		if err != nil || !officialAdmitted(e) || (e.State != calendarConfirmedClosed && e.State != calendarRuleClosed) {
			t.Fatal("KIS must not override official holiday", e, err)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "shared/market-calendar")); !os.IsNotExist(err) {
		t.Fatal("publisher touched candle calendar")
	}
}

func p2bF1Document(t *testing.T, raw []byte, kis map[string]string) wtsCalendarDocument {
	t.Helper()
	c, err := loadSlotContract()
	if err != nil {
		t.Fatal(err)
	}
	var table wtsOfficialTable
	if err := json.Unmarshal(raw, &table); err != nil {
		t.Fatal(err)
	}
	d, err := buildWTSCalendar(c, table, kis, nil, time.Date(2026, 10, 4, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestP2BF1EarlyCloseWindowsAndUnknown(t *testing.T) {
	d := p2bF1Document(t, wtsOfficialJSON, nil)
	reader := NewWTSCalendar(t.TempDir())
	if err := writeCalendarAtomic(reader.path(), d); err != nil {
		t.Fatal(err)
	}
	for _, date := range []string{"2026-11-27", "2026-12-24"} {
		for _, v := range []struct{ clock, state, phase string }{
			{"02:00:00", "Unknown", "unknown"},
			{"08:00:00", "KnownOpen", "premarket"},
			{"12:59:59", "KnownOpen", "regular"},
			{"13:00:00", "KnownOpen", "after"},
			{"17:00:00", "KnownOpen", "closed"},
		} {
			at, err := time.Parse(time.RFC3339, date+"T"+v.clock+"-05:00")
			if err != nil {
				t.Fatal(err)
			}
			p := ProjectMarketSession(reader, "us", at)
			got := p.Venues["regular"]
			if got.State != v.state || got.Phase != v.phase || (v.state == "Unknown" && p.CalendarState != "Unknown") {
				t.Fatalf("%s %s: %+v", date, v.clock, p)
			}
		}
	}
	// 20:00 previous-day daytime belongs to the following special trading date.
	at, _ := time.Parse(time.RFC3339, "2026-11-26T21:00:00-05:00")
	if p := ProjectMarketSession(reader, "us", at); p.Venues["regular"].State != "Unknown" {
		t.Fatal(p)
	}
}

func TestP2BF1CacheReusesAndRefreshes(t *testing.T) {
	d := p2bF1Document(t, wtsOfficialJSON, nil)
	reader := NewWTSCalendar(t.TempDir())
	if err := writeCalendarAtomic(reader.path(), d); err != nil {
		t.Fatal(err)
	}
	first, err := reader.MarketLiveEntry("us", "regular", "20261127")
	if err != nil {
		t.Fatal(err)
	}
	digest := reader.digest
	again, err := reader.MarketLiveEntry("us", "regular", "20261127")
	if err != nil {
		t.Fatal(err)
	}
	if first.BoundaryOverrides != again.BoundaryOverrides {
		t.Fatal("unchanged file reparsed")
	}
	// Atomic republish of identical bytes only changes metadata; reuse parsed rows.
	if err := writeCalendarAtomic(reader.path(), d); err != nil {
		t.Fatal(err)
	}
	again, err = reader.MarketLiveEntry("us", "regular", "20261127")
	if err != nil {
		t.Fatal(err)
	}
	if reader.digest != digest || first.BoundaryOverrides != again.BoundaryOverrides {
		t.Fatal("identical bytes reparsed")
	}
	for i := range d.Entries {
		if d.Entries[i].Entry.Date == "20261127" && d.Entries[i].Entry.Market == "us" {
			d.Entries[i].Entry.BoundaryOverrides.Windows[0].Start = "05:00:00"
			e := &d.Entries[i].Entry
			e.BoundaryOverrides.ProofID = boundaryProofID(e.Market, e.Venue, e.Date, e.BoundaryOverrides, e.Proof.SourceRefs, e.Proof.SourceRowHashes)
		}
	}
	if err := writeCalendarAtomic(reader.path(), d); err != nil {
		t.Fatal(err)
	}
	fresh, err := reader.MarketLiveEntry("us", "regular", "20261127")
	if err != nil {
		t.Fatal(err)
	}
	if fresh.BoundaryOverrides == first.BoundaryOverrides || reader.digest == digest || first.BoundaryOverrides.Windows[0].Start != "04:00:00" {
		t.Fatal("generation not refreshed or old snapshot mutated")
	}
	if err := os.WriteFile(reader.path(), []byte("{invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := reader.sessionSnapshot(); err == nil {
		t.Fatal("bad replacement served stale cache")
	}
}

func TestP2BF1SpecialClosureBeforeConflict(t *testing.T) {
	c, err := loadSlotContract()
	if err != nil {
		t.Fatal(err)
	}
	var table wtsOfficialTable
	if err := json.Unmarshal(wtsOfficialJSON, &table); err != nil {
		t.Fatal(err)
	}
	special := table.Special["kr/krx/20260102"]
	special.Status, special.Windows, special.Suppressed = "closed", nil, nil
	table.Special["kr/krx/20261007"] = special
	for _, op := range []string{"N", "Y"} {
		d, err := buildWTSCalendar(c, table, map[string]string{"20261007": op}, nil, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range d.Entries {
			if row.Entry.Date == "20261007" && row.Entry.Venue == "krx" {
				want := "closed"
				if op == "Y" {
					want = "unknown"
				}
				if row.Status != want {
					t.Fatalf("KIS %s: %+v", op, row)
				}
			}
		}
	}
}

func TestP2BF1FixtureMatchesProducer(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(slotContractDir(), "fixtures/wts-calendar/parity.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fixture wtsCalendarDocument
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	generated := p2bF1Document(t, wtsOfficialJSON, map[string]string{"20261009": "Y"})
	extra := p2bF1Document(t, wtsOfficial2027JSON, nil)
	generated.Entries = append(generated.Entries, extra.Entries...)
	if fixture.ContractSHA256 != generated.ContractSHA256 || len(fixture.Entries) == 0 {
		t.Fatal("fixture contract/empty")
	}
	for _, want := range fixture.Entries {
		found := false
		for _, got := range generated.Entries {
			if got.Entry.Market == want.Entry.Market && got.Entry.Venue == want.Entry.Venue && got.Entry.Date == want.Entry.Date {
				found = true
				// Covers status, state, windows AND table-derived source/boundary hashes.
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("fixture differs from current table: %s/%s/%s", want.Entry.Market, want.Entry.Venue, want.Entry.Date)
				}
				break
			}
		}
		if !found {
			t.Fatal("fixture coordinate absent from producer", want)
		}
	}
}

func TestP2BF1US2027Only(t *testing.T) {
	d := p2bF1Document(t, wtsOfficial2027JSON, nil)
	closed, early := 0, 0
	for _, row := range d.Entries {
		if row.Entry.Market != "us" {
			t.Fatal("manufactured KR 2027", row)
		}
		date, err := time.Parse("20060102", row.Entry.Date)
		if err != nil {
			t.Fatal(err)
		}
		if row.Status == "closed" && date.Weekday() != time.Saturday && date.Weekday() != time.Sunday {
			closed++
		}
		if row.Status == "early_close" {
			early++
			if row.Entry.Date != "20271126" || len(row.Entry.BoundaryOverrides.Windows) != 3 {
				t.Fatal(row)
			}
		}
	}
	if len(d.Entries) != 365 || closed != 10 || early != 1 {
		t.Fatalf("rows=%d weekday closures=%d early=%d", len(d.Entries), closed, early)
	}
	reader := NewWTSCalendar(t.TempDir())
	if err := reader.legacyPublish(&MarketCalendarService{root: t.TempDir()}, time.Date(2026, 10, 18, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	if e, err := reader.MarketLiveEntry("us", "regular", "20270104"); err != nil || e.State != calendarRuleOpen {
		t.Fatal(e, err)
	}
	if e, err := reader.MarketLiveEntry("kr", "krx", "20270104"); err != nil || !officialAdmitted(e) {
		t.Fatal("published KR 2027 missing", err)
	}
}

func TestLive3SharedChartCalendarRetainsInvalidation(t *testing.T) {
	reader := NewWTSCalendar(t.TempDir())
	d := &Deps{DataRoot: reader.root, WTSCalendar: reader}
	if wtsCalendarForDeps(d) != reader {
		t.Fatal("chart bypassed the shared calendar reader")
	}
	document := p2bF1Document(t, wtsOfficialJSON, nil)
	if err := writeCalendarAtomic(reader.path(), document); err != nil {
		t.Fatal(err)
	}
	if _, err := wtsCalendarForDeps(d).sessionSnapshot(); err != nil {
		t.Fatal(err)
	}
	// A warm reader must still reject a damaged replacement, then recover.
	if err := os.WriteFile(reader.path(), []byte("{invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := wtsCalendarForDeps(d).sessionSnapshot(); err == nil {
		t.Fatal("stale calendar admitted")
	}
	if err := writeCalendarAtomic(reader.path(), document); err != nil {
		t.Fatal(err)
	}
	if _, err := wtsCalendarForDeps(d).sessionSnapshot(); err != nil {
		t.Fatal(err)
	}
}

func TestLive3ReadinessReusesReaderAndRejectsReplacement(t *testing.T) {
	root := t.TempDir()
	doc := mcalReaderFixture(t, root, time.Now().UTC())
	reader := NewWTSCalendar(root)
	// The installed reader owns the root, just as it does for chart requests.
	d := &Deps{DataRoot: t.TempDir(), WTSCalendar: reader}
	readiness := func() officialObject {
		return calendarReaderReadiness(d)["official_calendar"].(officialObject)
	}
	if got := readiness(); got["status"] != "ready" || got["import_rows"] != len(doc.Entries) {
		t.Fatalf("import readiness: %v", got)
	}
	reader.mu.Lock()
	info := reader.info
	reader.mu.Unlock()
	if info == nil {
		t.Fatal("readiness bypassed the installed reader")
	}
	if got := readiness(); got["status"] != "ready" {
		t.Fatal(got)
	}
	reader.mu.Lock()
	reused := reader.info == info
	reader.mu.Unlock()
	if !reused {
		t.Fatal("unchanged calendar reloaded")
	}
	if err := os.WriteFile(reader.path(), []byte("{invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := readiness(); got["status"] != "unavailable" {
		t.Fatalf("stale import snapshot admitted: %v", got)
	}
	// Switching to a valid non-import generation must also clear hasImport.
	if err := writeCalendarAtomic(reader.path(), p2bF1Document(t, wtsOfficialJSON, nil)); err != nil {
		t.Fatal(err)
	}
	if got := readiness(); got["status"] != "legacy" || got["import_rows"] != nil {
		t.Fatalf("replacement retained import flag: %v", got)
	}
}
