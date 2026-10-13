package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestP8KISConfirmedDatesReachWTSConsumers(t *testing.T) {
	root := t.TempDir()
	collector := &MarketCalendarService{root: filepath.Join(root, "shared/wts-calendar-inputs")}
	now := time.Date(2026, 10, 13, 11, 33, 0, 0, kstZone)
	for _, date := range []string{"20260930", "20261012", "20261013", "20261009", "20261119", "20261008"} {
		raw := []byte(fmt.Sprintf(`{"rt_cd":"0","output":[{"bass_dt":%q,"opnd_yn":"Y"},{"bass_dt":"20261014","opnd_yn":"Y"}]}`, date))
		r := newCalendarProviderRecord("kis", "kr", "krx", date, krCalendarPath, krCalendarTR,
			map[string]string{"BASS_DT": date, "CTX_AREA_FK": "", "CTX_AREA_NK": ""}, now)
		r.HTTPStatus, r.ProviderCode = 200, "0"
		parseKRCalendarResponse(&r, raw)
		if date == "20260930" {
			// Original pre-CAL-0f metadata: replay the preserved requested-date
			// row, without fetching next pages or confirming their other dates.
			r.SchemaOK, r.Completed = false, false
			r.ErrorClass, r.TRCont = "incomplete_continuation", "F"
		}
		// Even cached success flags must not admit a failed transport.
		if date == "20261008" {
			r.HTTPStatus = 500
		}
		if r.ExactPositiveRows != 0 {
			t.Fatal("KR date proof must not depend on the US price-row counter")
		}
		if err := collector.persistRecord("kis-kr", r, raw); err != nil {
			t.Fatal(err)
		}
	}
	reader := NewWTSCalendar(root)
	if err := reader.publish(collector, now); err != nil {
		t.Fatal(err)
	}
	for _, date := range []string{"20260930", "20261012", "20261013"} {
		for _, venue := range []string{"krx", "nxt"} {
			e, err := reader.MarketLiveEntry("kr", venue, date)
			if err != nil || !wtsOrdinaryKR(e) {
				t.Fatalf("%s/%s did not confirm: %+v %v", venue, date, e, err)
			}
		}
	}
	for _, date := range []string{"20261008", "20261014"} {
		e, err := reader.MarketLiveEntry("kr", "krx", date)
		if err != nil || e.State != calendarRuleOpen {
			t.Fatalf("unproved date promoted: %+v %v", e, err)
		}
	}
	for _, date := range []string{"20261009", "20261119"} {
		if _, err := reader.MarketLiveEntry("kr", "krx", date); err == nil {
			t.Fatal("conflicting/unknown special date admitted", date)
		}
	}
	boundary, err := latestConfirmedKRXTradingDay(context.Background(), &Deps{DataRoot: root}, now)
	if err != nil || boundary.Date != "20261012" {
		t.Fatalf("finalized index day: %+v %v", boundary, err)
	}
	// Grade changes, ordinary session/auction windows do not. No order is sent.
	snapshot, _ := reader.sessionSnapshot()
	projected := wtsCalendarSnapshot{}
	for k, e := range snapshot.(wtsCalendarSnapshot) {
		if wtsOrdinaryKR(e) {
			e.State, e.Basis = calendarRuleOpen, "rule_projected"
		}
		projected[k] = e
	}
	for _, hour := range []int{8, 11} {
		at := time.Date(2026, 10, 13, hour, 40, 0, 0, kstZone)
		before, after := ProjectMarketSession(projected, "kr", at), ProjectMarketSession(reader, "kr", at)
		for _, venue := range []string{"krx", "nxt"} {
			if before.Venues[venue].Phase != after.Venues[venue].Phase || after.Venues[venue].State != "KnownOpen" || !reflect.DeepEqual(before.AuctionWindows[venue], after.AuctionWindows[venue]) {
				t.Fatalf("ordinary session changed: before=%+v after=%+v", before, after)
			}
		}
	}
	// Exact producer bytes feed the Rust history-cache regression, without a
	// second implementation of confirmation in a handwritten Rust fixture.
	raw, err := os.ReadFile(reader.path())
	if err != nil {
		t.Fatal(err)
	}
	var doc wtsCalendarDocument
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	rows := []wtsDay{}
	for _, row := range doc.Entries {
		if row.Entry.Market == "kr" && (row.Entry.Date == "20261012" || row.Entry.Date == "20261013") {
			rows = append(rows, row)
		}
	}
	doc.Entries = rows
	fixture := filepath.Join("../../core-engine-rust/src/history_cache/tests/fixtures/p8-wts-calendar.json")
	if output := os.Getenv("P8_UI_T1_FIXTURE_OUTPUT"); output != "" {
		if err := writeCalendarAtomic(output, doc); err != nil {
			t.Fatal(err)
		}
	} else {
		stored, err := os.ReadFile(fixture)
		if err != nil {
			t.Fatal(err)
		}
		var want wtsCalendarDocument
		if err := json.Unmarshal(stored, &want); err != nil || !reflect.DeepEqual(doc, want) {
			t.Fatal("Rust fixture differs from WTS producer", err)
		}
	}
}
