package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func mcalTestRow(venue, date, status string, sessions ...mcalSession) mcalRow {
	r := mcalRow{Date: date, Venue: venue, Status: status, Sessions: sessions, file: "calendar-test.json"}
	r.hash = calendarHash([]byte(venue + date + status + fmt.Sprint(sessions)))
	return r
}
func kst(code, start, end string) mcalSession { return mcalSession{code, start, end, "Asia/Seoul"} }
func et(start, end string) mcalSession {
	return mcalSession{"regular", start, end, "America/New_York"}
}

func mcalTestBundle(year int, rows []mcalRow, scopes ...mcalScope) (mcalBundle, mcalFreshness) {
	b := mcalBundle{Pointer: mcalPointer{ManifestSHA256: calendarHash([]byte("m")), GenerationID: "test"}, Years: map[int][]mcalRow{year: rows}}
	b.Manifest.Scopes = scopes
	return b, mcalAdvanceFreshness(mcalFreshness{}, b.Manifest, true, time.Date(year, 12, 31, 0, 0, 0, 0, time.UTC))
}
func validScope(venue string, year int, checked string) mcalScope {
	return mcalScope{Venue: venue, Year: year, Included: true, LastCheckedAt: checked, Validity: "valid"}
}

func TestMcalImportKeepsPreviousBundleOnMismatch(t *testing.T) {
	year := []byte(`[{"date":"20260105","venue":"krx","status":"closed","sessions":[]}]`)
	manifest := func(sha string) []byte {
		return []byte(fmt.Sprintf(`{"schema_version":1,"generation_id":"g","files":[{"path":"calendar-2026.json","year":2026,"sha256":%q}],"scopes":[]}`, sha))
	}
	served := map[string][]byte{"manifest.json": manifest(calendarHash(year)), "calendar-2026.json": year}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(served[r.URL.Path[1:]]) }))
	defer srv.Close()
	m := newMcalImporter(t.TempDir())
	m.base = srv.URL + "/"
	if err := m.run(context.Background(), time.Now()); err != nil {
		t.Fatal(err)
	}
	first, err := loadMcalBundle(m.dir)
	if err != nil {
		t.Fatal(err)
	}
	// 새 manifest 가 가리키는 파일 해시와 실제 바이트가 다르면 묶음 전체를 거부한다.
	served["manifest.json"] = manifest(calendarHash([]byte("other")))
	if err := m.run(context.Background(), time.Now()); err == nil {
		t.Fatal("sha256 mismatch accepted")
	}
	kept, err := loadMcalBundle(m.dir)
	if err != nil || kept.Pointer != first.Pointer || len(kept.Years[2026]) != 1 {
		t.Fatalf("previous bundle not kept: %v %+v", err, kept.Pointer)
	}
	if f := m.readFreshness(); f.LastError == "" || f.LastSuccessDownloadAt == f.LastAttemptAt {
		t.Fatalf("failed attempt extended success clock: %+v", f)
	}
}

func TestMcalFreshnessClockOnlyAdvancesOnValid(t *testing.T) {
	now := time.Date(2026, 10, 19, 0, 0, 0, 0, time.UTC)
	m := mcalManifest{Scopes: []mcalScope{validScope("krx", 2026, "2026-10-18T11:00:00Z")}}
	f := mcalAdvanceFreshness(mcalFreshness{}, m, true, now)
	want := "2026-10-18T11:00:00Z"
	// held/stale 시도는 last_checked_at 이 새로워도 성공 시각을 연장하지 않고 유효성 하향만 반영.
	held := mcalManifest{Scopes: []mcalScope{{Venue: "krx", Year: 2026, Included: true, LastCheckedAt: "2026-10-18T20:00:00Z", Validity: "held"}}}
	f = mcalAdvanceFreshness(f, held, true, now)
	if c := f.Scopes["krx/2026"]; c.LastValidCheckedAt != want || c.Validity != "held" {
		t.Fatalf("held extended clock: %+v", c)
	}
	// 같은 묶음 재수신·검증 실패 묶음의 valid 는 연장하지 않는다.
	f = mcalAdvanceFreshness(f, m, true, now)
	f = mcalAdvanceFreshness(f, mcalManifest{Scopes: []mcalScope{validScope("krx", 2026, "2026-10-18T22:00:00Z")}}, false, now)
	if c := f.Scopes["krx/2026"]; c.LastValidCheckedAt != want {
		t.Fatalf("re-download/unverified extended clock: %+v", c)
	}
	// 7일 넘으면 그 범위는 미확인.
	b, _ := mcalTestBundle(2026, nil, validScope("krx", 2026, want))
	if s := mcalScopeState(b, f, "krx", 2026, now.Add(8*24*time.Hour)); s.usable || s.reason != "scope_expired" {
		t.Fatalf("expired scope usable: %+v", s)
	}
}

func mcalTestConvert(t *testing.T, b mcalBundle, f mcalFreshness) map[[3]string]mcalOut {
	t.Helper()
	c, err := loadSlotContract()
	if err != nil {
		t.Fatal(err)
	}
	d, err := loadMcalDeclaration(c)
	if err != nil {
		t.Fatal(err)
	}
	out, err := mcalConvert(c, d, b, f, time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestMcalConvertKRNormalizesOrdinaryAndSpecial(t *testing.T) {
	checked := "2026-12-30T00:00:00Z"
	rows := []mcalRow{
		// 일반일: 외부 코드순·regular 15:30 → 정규화 후 계약 필수 세션과 같아 nil.
		mcalTestRow("krx", "20261005", "open", kst("closing_auction", "15:20:00", "15:30:00"), kst("opening_auction", "08:30:00", "09:00:00"), kst("regular", "09:00:00", "15:30:00")),
		mcalTestRow("nxt", "20261005", "open", kst("after", "15:40:00", "20:00:00"), kst("main", "09:00:30", "15:20:00"), kst("pre", "08:00:00", "08:50:00")),
		// 9/14 이전 날짜도 그날 유효한 계약과 비교(필수 세션은 동일).
		mcalTestRow("krx", "20260911", "open", kst("opening_auction", "08:30:00", "09:00:00"), kst("regular", "09:00:00", "15:30:00"), kst("closing_auction", "15:20:00", "15:30:00")),
		// 특수일(연초 10시 개장, NXT 프리 미운영).
		mcalTestRow("krx", "20260102", "open", kst("closing_auction", "15:20:00", "15:30:00"), kst("opening_auction", "09:30:00", "10:00:00"), kst("regular", "10:00:00", "15:30:00")),
		mcalTestRow("nxt", "20260102", "open", kst("after", "15:40:00", "20:00:00"), kst("main", "10:00:30", "15:20:00")),
		mcalTestRow("krx", "20261119", "unknown"),
	}
	b, f := mcalTestBundle(2026, rows, validScope("krx", 2026, checked), validScope("nxt", 2026, checked))
	out := mcalTestConvert(t, b, f)
	for _, k := range [][3]string{{"kr", "krx", "20261005"}, {"kr", "nxt", "20261005"}, {"kr", "krx", "20260911"}} {
		if o := out[k]; o.Row.Status != "open" || o.Row.Entry.BoundaryOverrides != nil || o.Row.Entry.State != calendarConfirmedOpen {
			t.Fatalf("%v ordinary not nil: %+v %s", k, o.Row.Entry.BoundaryOverrides, o.Reason)
		}
	}
	krx := out[[3]string{"kr", "krx", "20260102"}].Row
	want := []boundaryWindow{{"opening_auction", "09:30:00", "10:00:00"}, {"regular", "10:00:00", "15:20:00"}, {"closing_auction", "15:20:00", "15:30:00"}}
	if krx.Status != "special_open" || krx.Entry.BoundaryOverrides == nil || !sameWindows(krx.Entry.BoundaryOverrides.Windows, want) {
		t.Fatalf("krx special: %+v", krx)
	}
	nxt := out[[3]string{"kr", "nxt", "20260102"}].Row
	if nxt.Entry.BoundaryOverrides == nil || !sameWindows(nxt.Entry.BoundaryOverrides.Windows, []boundaryWindow{{"main", "10:00:30", "15:20:00"}, {"after_execution", "15:40:00", "20:00:00"}}) {
		t.Fatalf("nxt special: %+v", nxt)
	}
	for _, k := range [][3]string{{"kr", "krx", "20261119"}, {"kr", "nxt", "20261119"}} {
		if out[k].Row.Entry.State != calendarUnverified {
			t.Fatalf("%v unknown/absent not unverified", k)
		}
	}
}

func TestMcalConvertUSMergeRules(t *testing.T) {
	checked := "2026-12-30T00:00:00Z"
	rows := []mcalRow{
		mcalTestRow("nyse", "20261127", "open", et("09:30:00", "13:00:00")),
		mcalTestRow("nasdaq", "20261127", "open", et("09:30:00", "13:00:00")),
		mcalTestRow("nyse", "20261201", "open", et("09:30:00", "16:00:00")),
		mcalTestRow("nasdaq", "20261201", "closed"),
	}
	b, f := mcalTestBundle(2026, rows, validScope("nyse", 2026, checked), validScope("nasdaq", 2026, checked))
	out := mcalTestConvert(t, b, f)
	early := out[[3]string{"us", "regular", "20261127"}]
	want := []boundaryWindow{{"premarket", "04:00:00", "09:30:00"}, {"regular", "09:30:00", "13:00:00"}, {"after", "13:00:00", "17:00:00"}}
	if early.Row.Status != "early_close" || !sameWindows(early.Row.Entry.BoundaryOverrides.Windows, want) {
		t.Fatalf("early close: %+v", early.Row)
	}
	if o := out[[3]string{"us", "regular", "20261201"}]; o.Row.Entry.State != calendarUnverified || o.Reason != "us_venue_mismatch" {
		t.Fatalf("mismatch not unverified: %+v", o)
	}
	// Nasdaq 미공표 held(포함 안 됨·근거 세대 없음) → 발행된 NYSE 사용, 사용 거래소 기록.
	b, f = mcalTestBundle(2026, rows[2:3], validScope("nyse", 2026, checked), mcalScope{Venue: "nasdaq", Year: 2026, Validity: "held", LastCheckedAt: checked})
	if o := mcalTestConvert(t, b, f)[[3]string{"us", "regular", "20261201"}]; o.Row.Status != "open" || len(o.USVenues) != 1 || o.USVenues[0] != "nyse" {
		t.Fatalf("unpublished nasdaq: %+v", o)
	}
	// 미공표가 아닌 held(이전 근거 있음)는 예외에 들지 않는다.
	gen := "x"
	b, f = mcalTestBundle(2026, rows[2:3], validScope("nyse", 2026, checked), mcalScope{Venue: "nasdaq", Year: 2026, Validity: "held", LastCheckedAt: checked, EvidenceGeneration: &gen})
	if o := mcalTestConvert(t, b, f)[[3]string{"us", "regular", "20261201"}]; o.Row.Entry.State != calendarUnverified {
		t.Fatalf("other held used: %+v", o)
	}
}

func TestMcalShadowCompareKinds(t *testing.T) {
	special := &boundaryOverrides{Windows: []boundaryWindow{{"regular", "10:00:00", "15:20:00"}}}
	op := wtsCalendarSnapshot{
		{"us", "regular", "20261201"}: {Market: "us", Venue: "regular", Date: "20261201", State: calendarRuleOpen, Basis: "rule_projected", Proof: marketCalendarProof{ProofID: "p"}},
		{"us", "regular", "20261202"}: {Market: "us", Venue: "regular", Date: "20261202", State: calendarRuleOpen, Basis: "rule_projected", Proof: marketCalendarProof{ProofID: "p"}},
	}
	conv := map[[3]string]mcalOut{
		{"us", "regular", "20261201"}: {Row: wtsDay{Status: "open", Entry: marketCalendarLedgerEntry{State: calendarConfirmedOpen}}},
		{"us", "regular", "20261202"}: {Row: wtsDay{Status: "early_close", Entry: marketCalendarLedgerEntry{State: calendarConfirmedOpen, BoundaryOverrides: special}}},
		{"us", "regular", "20261203"}: {Row: wtsDay{Status: "closed", Entry: marketCalendarLedgerEntry{State: calendarConfirmedClosed}}},
	}
	diffs, counts := mcalShadowCompare(op, conv, time.Date(2026, 12, 2, 20, 0, 0, 0, time.UTC))
	if counts["2026"]["equal"] != 1 || counts["2026"]["state_label_only"] != 1 || len(diffs) != 2 {
		t.Fatalf("counts %v diffs %d", counts, len(diffs))
	}
	got, _ := json.Marshal([]any{diffs[0].Kinds, diffs[0].Past, diffs[1].Kinds, diffs[1].Operational.Reason})
	if string(got) != `[["boundary","special"],false,["status"],"absent"]` {
		t.Fatalf("diffs %s", got)
	}
}
