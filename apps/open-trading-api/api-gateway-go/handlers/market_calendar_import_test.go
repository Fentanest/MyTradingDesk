package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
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
	manifest := func(sha, validity string) []byte {
		return []byte(fmt.Sprintf(`{"schema_version":1,"generation_id":"g","files":[{"path":"calendar-2026.json","year":2026,"sha256":%q}],"scopes":[{"venue":"krx","year":2026,"included":true,"evidence_generation":"e","last_checked_at":%q,"validity":%q}]}`, sha, time.Now().Add(-time.Hour).UTC().Format(time.RFC3339), validity))
	}
	served := map[string][]byte{"manifest.json": manifest(calendarHash(year), "valid"), "calendar-2026.json": year}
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
	if s := mcalScopeState(first, m.readFreshness(), "krx", 2026, "20261231", time.Now()); !s.usable {
		t.Fatalf("valid scope unusable: %+v", s)
	}
	// 새 manifest 가 held 로 하향 + 파일 해시 불일치: 묶음은 이전 것을 유지하되 사용은 불허.
	served["manifest.json"] = manifest(calendarHash([]byte("other")), "held")
	if err := m.run(context.Background(), time.Now()); err == nil {
		t.Fatal("sha256 mismatch accepted")
	}
	kept, err := loadMcalBundle(m.dir)
	if err != nil || kept.Pointer != first.Pointer || len(kept.Years[2026]) != 1 {
		t.Fatalf("previous bundle not kept: %v %+v", err, kept.Pointer)
	}
	f := m.readFreshness()
	if f.LastError == "" || f.LastSuccessDownloadAt == f.LastAttemptAt {
		t.Fatalf("failed attempt extended success clock: %+v", f)
	}
	if s := mcalScopeState(kept, f, "krx", 2026, "20261231", time.Now()); s.usable || s.reason != "scope_held" {
		t.Fatalf("held downgrade not applied: %+v", s)
	}
	if o := mcalTestConvert(t, kept, f)[[3]string{"kr", "krx", "20260105"}]; o.Row.Entry.State != calendarUnverified {
		t.Fatalf("downgraded scope converted: %+v", o)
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
	// 미공표는 명시 필드(unpublished=true + 근거)일 때만. 검증 실패 manifest 는 이전
	// 미공표 표시도 해제한다.
	yes := true
	unpub := mcalManifest{Scopes: []mcalScope{{Venue: "nasdaq", Year: 2027, Validity: "held", Unpublished: &yes, UnpublishedEvidence: []json.RawMessage{json.RawMessage(`{}`)}}}}
	if f = mcalAdvanceFreshness(f, unpub, true, now); !f.Scopes["nasdaq/2027"].Unpublished {
		t.Fatal("annual-only held not unpublished")
	}
	if f = mcalAdvanceFreshness(f, unpub, false, now); f.Scopes["nasdaq/2027"].Unpublished {
		t.Fatal("unverified manifest kept unpublished")
	}
	// 7일 넘으면 그 범위는 미확인.
	b, _ := mcalTestBundle(2026, nil, validScope("krx", 2026, want))
	if s := mcalScopeState(b, f, "krx", 2026, "20261231", now.Add(8*24*time.Hour)); s.usable || s.reason != "scope_expired" {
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
	want := []boundaryWindow{{WindowCode: "opening_auction", Start: "09:30:00", End: "10:00:00"}, {WindowCode: "regular", Start: "10:00:00", End: "15:20:00"}, {WindowCode: "closing_auction", Start: "15:20:00", End: "15:30:00"}}
	if krx.Status != "special_open" || krx.Entry.BoundaryOverrides == nil || !sameWindows(krx.Entry.BoundaryOverrides.Windows, want) {
		t.Fatalf("krx special: %+v", krx)
	}
	nxt := out[[3]string{"kr", "nxt", "20260102"}].Row
	if nxt.Entry.BoundaryOverrides == nil || !sameWindows(nxt.Entry.BoundaryOverrides.Windows, []boundaryWindow{{WindowCode: "main", Start: "10:00:30", End: "15:20:00"}, {WindowCode: "after_execution", Start: "15:40:00", End: "20:00:00"}}) {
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
	want := []boundaryWindow{{WindowCode: "premarket", Start: "04:00:00", End: "09:30:00"}, {WindowCode: "regular", Start: "09:30:00", End: "13:00:00"}, {WindowCode: "after", Start: "13:00:00", End: "17:00:00"}}
	if early.Row.Status != "early_close" || !sameWindows(early.Row.Entry.BoundaryOverrides.Windows, want) {
		t.Fatalf("early close: %+v", early.Row)
	}
	if o := out[[3]string{"us", "regular", "20261201"}]; o.Row.Entry.State != calendarUnverified || o.Reason != "us_venue_mismatch" {
		t.Fatalf("mismatch not unverified: %+v", o)
	}
	// Nasdaq 명시 미공표(unpublished=true + 근거) → 발행된 NYSE 사용, 사용 거래소 기록.
	annual, yes := "nasdaq-2026-annual", true
	evidence := []json.RawMessage{json.RawMessage(`{"source_id":"s","fetched_at":"t","raw_sha256":"h","rule":"r"}`)}
	b, f = mcalTestBundle(2026, rows[2:3], validScope("nyse", 2026, checked), mcalScope{Venue: "nasdaq", Year: 2026, Validity: "held", LastCheckedAt: checked, Reason: &annual, Unpublished: &yes, UnpublishedEvidence: evidence})
	if o := mcalTestConvert(t, b, f)[[3]string{"us", "regular", "20261201"}]; o.Row.Status != "open" || len(o.USVenues) != 1 || o.USVenues[0] != "nyse" {
		t.Fatalf("unpublished nasdaq: %+v", o)
	}
	// 필드 없음(현행 발행본)이면 사유가 연간 항목 단독이어도 일반 held → 미확인.
	b, f = mcalTestBundle(2026, rows[2:3], validScope("nyse", 2026, checked), mcalScope{Venue: "nasdaq", Year: 2026, Validity: "held", LastCheckedAt: checked, Reason: &annual})
	if o := mcalTestConvert(t, b, f)[[3]string{"us", "regular", "20261201"}]; o.Row.Entry.State != calendarUnverified {
		t.Fatalf("other held used: %+v", o)
	}
}

func TestMcalSupplementalDomesticSessions(t *testing.T) {
	c, err := loadSlotContract()
	if err != nil {
		t.Fatal(err)
	}
	d, err := loadMcalDeclaration(c)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ venue, code string }{
		{"krx", "after_continuous"},
		{"nxt", "after_auction"},
	} {
		session := mcalSession{Code: tc.code, Start: "18:00:00", End: "20:00:00", TZ: "Asia/Seoul"}
		if windows, err := mcalNormalizeKR(d.Projection, tc.venue, []mcalSession{session}); err != nil || len(windows) != 0 {
			t.Fatalf("%s: supplemental window must be excluded: %+v, %v", tc.venue, windows, err)
		}
		session.End = session.Start
		if _, err := mcalNormalizeKR(d.Projection, tc.venue, []mcalSession{session}); err == nil {
			t.Fatalf("%s: empty supplemental window accepted", tc.venue)
		}
	}
}

func TestMcalConvertUSOvernight(t *testing.T) {
	// Exact NYSE and Nasdaq rows archived from the 2026-12-04 public bundle.
	raw, err := os.ReadFile(filepath.Join(slotContractDir(), "fixtures/market-calendar-import/us-overnight-2026.json"))
	if err != nil {
		t.Fatal(err)
	}
	rows, err := mcalParseRows(raw, "calendar-2026.json", calendarHash(raw))
	if err != nil {
		t.Fatal(err)
	}
	checked := "2026-12-30T00:00:00Z"
	convert := func() mcalReplay {
		b, f := mcalTestBundle(2026, rows, validScope("nyse", 2026, checked), validScope("nasdaq", 2026, checked))
		out := mcalTestConvert(t, b, f)
		return mcalReplay{published: out, current: out, clocks: f}
	}
	replay := convert()
	out := replay.published
	for _, date := range []string{"20261204", "20261207"} {
		key := [3]string{"us", "regular", date}
		row := out[key].Row
		if row.Status != "open" || row.Entry.State != calendarConfirmedOpen || row.Entry.BoundaryOverrides != nil {
			t.Fatalf("%s did not use the ordinary windows: %+v", date, out[key])
		}
	}
	key := [3]string{"us", "regular", "20261207"}
	testMcalUSOrdinaryOrderWindows(t, replay)
	for _, r := range rows {
		if r.Date != key[2] || r.Venue != "nasdaq" {
			continue
		}
		proof := out[key].Row.Entry.Proof
		if len(proof.SourceRefs) != 2 || len(proof.SourceRowHashes) != 2 ||
			proof.SourceRefs[1] != "mcal:calendar-2026.json#nasdaq/20261207" || proof.SourceRowHashes[1] != r.hash {
			t.Fatalf("raw Nasdaq row missing from proof: %+v", proof)
		}
		r.Sessions[0].End = "13:00:00"
		if mismatch := convert().published[key]; mismatch.Row.Entry.State != calendarUnverified || mismatch.Reason != "us_venue_mismatch" {
			t.Fatalf("regular close mismatch admitted: %+v", mismatch)
		}
		return
	}
	t.Fatal("missing Nasdaq overnight fixture row")
}

func testMcalUSOrdinaryOrderWindows(t *testing.T, replay mcalReplay) {
	t.Helper()
	// The gateway's US admission is broker-based. Rust also tests the separate KIS wire routes.
	et := mcalMarketZone("us")
	for _, day := range []int{4, 7} {
		date := time.Date(2026, 12, day, 0, 0, 0, 0, et)
		key := [3]string{"us", "regular", date.Format("20060102")}
		entry := mcalReplayRow(replay.published[key].Row, replay).Entry
		authority := &OrderAuthority{Calendar: wtsCalendarSnapshot{key: entry}}
		for _, provider := range []string{"kis", "kiwoom", "toss", "ls"} {
			// 키움 주간거래는 ET 20:30 부터다(seqid=70). 다른 브로커는 20:00.
			daytimeStart := -240
			if provider == "kiwoom" {
				daytimeStart = -210
			}
			for _, tc := range []struct{ minute, start, end int }{
				{-210, daytimeStart, 240}, // 20:30 ET, before Nasdaq overnight starts
				{120, daytimeStart, 240},
				{237, daytimeStart, 240}, // 03:57 ET, after Nasdaq overnight ends
				{240, 240, 570},
				{570, 570, 960},
				{960, 960, 1200},
			} {
				at := func(min int) time.Time { return date.Add(time.Duration(min) * time.Minute) }
				window, err := authority.executionWindow(provider, "us", "", "00", orderguard.New, at(tc.minute))
				if provider == "ls" && tc.start < 0 {
					if err == nil {
						t.Fatalf("%s %s: LS daytime window admitted", key[2], at(tc.minute))
					}
					continue
				}
				if err != nil || window.StartUTC != at(tc.start).Unix() || window.EndUTC != at(tc.end).Unix() {
					t.Fatalf("%s %s: got %+v, %v; want [%s,%s)", provider, at(tc.minute), window, err, at(tc.start), at(tc.end))
				}
			}
		}
		// 키움은 ET 20:15(정산 공백)에 어떤 후보 창도 선택되지 않아야 한다.
		at := date.Add(-225 * time.Minute) // 20:15 ET
		if window, err := authority.executionWindow("kiwoom", "us", "", "00", orderguard.New, at); err == nil {
			t.Fatalf("%s %s: kiwoom gap admitted: %+v", key[2], at, window)
		}
	}
}

func TestMcalUSMalformedOvernightQuarantinesOneDate(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(slotContractDir(), "fixtures/market-calendar-import/us-overnight-2026.json"))
	if err != nil {
		t.Fatal(err)
	}
	fixture, err := os.ReadFile(filepath.Join(slotContractDir(), "fixtures/market-calendar-import/us-overnight-mutations.json"))
	if err != nil {
		t.Fatal(err)
	}
	type mutation struct {
		Name, Original, Replacement, Field, Value string
		Confirmed                                 bool
	}
	mutations := []mutation{{Name: "normal", Confirmed: true}}
	var damagedCases []mutation
	if err := json.Unmarshal(fixture, &damagedCases); err != nil {
		t.Fatal(err)
	}
	mutations = append(mutations, damagedCases...)
	for _, tc := range mutations {
		t.Run(tc.Name, func(t *testing.T) {
			damaged := raw
			if tc.Field != "" {
				damaged = mutateMcalUSField(t, raw, tc.Field, tc.Value)
			} else if tc.Original != "" {
				damaged = bytes.Replace(raw, []byte(tc.Original), []byte(tc.Replacement), 1)
			} else if path := os.Getenv("CALIMP_R3_YEAR_FILE"); path != "" {
				fullYear, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				damaged = fullYear
			}
			if (tc.Field != "" || tc.Original != "") && bytes.Equal(raw, damaged) {
				t.Fatal("fixture mutation did not apply")
			}
			now := mcalPastAt("2026-12-04T09:01:00Z")
			root := t.TempDir()
			mcalF3BundleRaw(t, root, damaged, now, now)
			b, err := loadMcalBundle(filepath.Join(root, "shared/market-calendar-import"))
			if err != nil {
				t.Fatal(err)
			}
			c, err := loadSlotContract()
			if err != nil {
				t.Fatal(err)
			}
			p := &mcalEvidence{
				ManifestSHA256: b.Pointer.ManifestSHA256, ConverterVersion: mcalConverterVersion,
				GenerationID: b.Pointer.GenerationID, ReceivedAt: b.Pointer.ReceivedAt,
			}
			replay, err := mcalLoadReplay(root, c, p, now, now, map[string]os.FileInfo{})
			if err != nil {
				t.Fatal(err)
			}
			target := calendarConfirmedOpen
			if !tc.Confirmed {
				target = calendarUnverified
			}
			wantStates := map[string]string{
				"20261204": calendarConfirmedOpen, "20261207": target,
				"20261224": calendarConfirmedOpen, "20261225": calendarConfirmedClosed,
			}
			for date, want := range wantStates {
				out := replay.published[[3]string{"us", "regular", date}]
				entry := mcalReplayRow(out.Row, replay).Entry
				if entry.State != want || mcalAdmitted(entry) != (want != calendarUnverified) {
					t.Fatalf("%s got %+v (%s), want %s", date, entry, out.Reason, want)
				}
				if date == "20261224" {
					windows := []boundaryWindow{
						{WindowCode: "premarket", Start: "04:00:00", End: "09:30:00"}, {WindowCode: "regular", Start: "09:30:00", End: "13:00:00"}, {WindowCode: "after", Start: "13:00:00", End: "17:00:00"},
					}
					if out.Row.Status != "early_close" || entry.BoundaryOverrides == nil || !sameWindows(entry.BoundaryOverrides.Windows, windows) {
						t.Fatalf("%s did not retain the early-close windows: %+v", date, out)
					}
				}
			}
		})
	}
}

func mutateMcalUSField(t *testing.T, raw []byte, field, value string) []byte {
	t.Helper()
	var rows []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &rows); err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if string(row["venue"]) != `"nasdaq"` || string(row["date"]) != `"20261207"` {
			continue
		}
		if _, ok := row[field]; !ok {
			t.Fatalf("missing Nasdaq 20261207 field %s", field)
		}
		if value == "" {
			delete(row, field)
		} else {
			row[field] = json.RawMessage(value)
		}
		updated, err := json.Marshal(rows)
		if err != nil {
			t.Fatal(err)
		}
		return updated
	}
	t.Fatal("missing Nasdaq 20261207 in fixture")
	return nil
}

func mcalV2Manifest(yearRaw []byte, checked string) []byte {
	return []byte(fmt.Sprintf(`{"schema_version":2,"generation_id":"v2-gen","library_versions":{"krx":"2026.12"},"cross_check":{"status":"agree"},"files":[{"path":"calendar-2026.json","year":2026,"sha256":%q}],"scopes":[{"venue":"krx","year":2026,"included":true,"basis":"library_rules","last_checked_at":%q,"validity":"valid"}]}`, calendarHash(yearRaw), checked))
}

// v2 manifest(library_versions/cross_check/basis, no evidence_generation or
// unpublished fields) and a v2 row without `sources` must receive, convert and
// replay. The reader's independent replay re-parses the archived bytes.
func TestMcalV2ManifestAndSourcelessRowsReplay(t *testing.T) {
	now := time.Date(2026, 12, 4, 9, 1, 0, 0, time.UTC)
	checked := now.Add(-time.Hour).UTC().Format(time.RFC3339)
	year := []byte(`[{"date":"20261005","venue":"krx","status":"closed","sessions":[]}]`)
	served := map[string][]byte{"manifest.json": mcalV2Manifest(year, checked), "calendar-2026.json": year}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(served[r.URL.Path[1:]]) }))
	defer srv.Close()
	root := t.TempDir()
	m := newMcalImporter(filepath.Join(root, "shared/market-calendar-import"))
	m.base = srv.URL + "/"
	if err := m.run(context.Background(), now); err != nil {
		t.Fatalf("v2 receive: %v", err)
	}
	b, err := loadMcalBundle(m.dir)
	if err != nil {
		t.Fatal(err)
	}
	if b.Manifest.SchemaVersion != 2 || len(b.Years[2026]) != 1 {
		t.Fatalf("v2 bundle not stored: %+v %+v", b.Manifest, b.Years)
	}
	c, err := loadSlotContract()
	if err != nil {
		t.Fatal(err)
	}
	p := &mcalEvidence{ManifestSHA256: b.Pointer.ManifestSHA256, ConverterVersion: mcalConverterVersion, GenerationID: b.Pointer.GenerationID, ReceivedAt: b.Pointer.ReceivedAt}
	replay, err := mcalLoadReplay(root, c, p, now, now, map[string]os.FileInfo{})
	if err != nil {
		t.Fatalf("v2 replay: %v", err)
	}
	got := replay.published[[3]string{"kr", "krx", "20261005"}]
	if got.Row.Status != "closed" || got.Row.Entry.State != calendarConfirmedClosed || got.Row.Entry.Proof.Import.SourceGrades["krx"] != "library_rules" {
		t.Fatalf("v2 replay result: %+v (%s)", got.Row.Entry, got.Reason)
	}
	if got := mcalReplayRow(got.Row, replay); !mcalAdmitted(got.Entry) {
		t.Fatalf("v2 row not admitted on replay: %+v", got)
	}
}

func TestMcalV1ArchivedBundleStillReplays(t *testing.T) {
	root := t.TempDir()
	now := mcalPastAt("2026-10-19T00:00:00Z")
	mcalF3Bundle(t, root, []mcalRow{mcalTestRow("krx", "20261005", "closed")}, now.Add(-time.Hour), now)
	b, err := loadMcalBundle(filepath.Join(root, "shared/market-calendar-import"))
	if err != nil {
		t.Fatal(err)
	}
	if b.Manifest.SchemaVersion != 1 {
		t.Fatalf("v1 manifest lost: %+v", b.Manifest)
	}
	c, err := loadSlotContract()
	if err != nil {
		t.Fatal(err)
	}
	p := &mcalEvidence{ManifestSHA256: b.Pointer.ManifestSHA256, ConverterVersion: mcalConverterVersion, GenerationID: b.Pointer.GenerationID, ReceivedAt: b.Pointer.ReceivedAt}
	replay, err := mcalLoadReplay(root, c, p, now, now, map[string]os.FileInfo{})
	if err != nil {
		t.Fatalf("v1 replay: %v", err)
	}
	got := replay.published[[3]string{"kr", "krx", "20261005"}]
	if got.Row.Entry.State != calendarConfirmedClosed || !mcalAdmitted(mcalReplayRow(got.Row, replay).Entry) {
		t.Fatalf("v1 archived bundle rejected: %+v", got)
	}
}

func TestMcalManifestSchemaVersions(t *testing.T) {
	year := []byte(`[{"date":"20261005","venue":"krx","status":"closed","sessions":[]}]`)
	checked := "2026-12-04T08:00:00Z"
	if _, err := mcalParseManifest(mcalV2Manifest(year, checked)); err != nil {
		t.Fatalf("schema 2 rejected: %v", err)
	}
	manifest := func(version int) []byte {
		return []byte(fmt.Sprintf(`{"schema_version":%d,"generation_id":"g","files":[{"path":"calendar-2026.json","year":2026,"sha256":%q}],"scopes":[]}`, version, calendarHash(year)))
	}
	if _, err := mcalParseManifest(manifest(1)); err != nil {
		t.Fatalf("schema 1 rejected: %v", err)
	}
	for _, version := range []int{0, 3} {
		if _, err := mcalParseManifest(manifest(version)); err == nil {
			t.Fatalf("schema %d accepted", version)
		}
	}
}

// v2 US held without `unpublished`/`unpublished_evidence` must not promote the
// published NYSE row for Nasdaq; the day stays unverified (fail-closed).
func TestMcalV2USHeldWithoutUnpublishedFailsClosed(t *testing.T) {
	checked := "2026-12-30T00:00:00Z"
	rows := []mcalRow{
		mcalTestRow("nyse", "20261201", "open", et("09:30:00", "16:00:00")),
		mcalTestRow("nasdaq", "20261201", "open", et("09:30:00", "16:00:00")),
	}
	b, f := mcalTestBundle(2026, rows,
		validScope("nyse", 2026, checked),
		mcalScope{Venue: "nasdaq", Year: 2026, Included: true, Validity: "held", LastCheckedAt: checked, Basis: "library_rules"})
	b.Manifest.SchemaVersion = 2
	out := mcalTestConvert(t, b, f)[[3]string{"us", "regular", "20261201"}]
	if out.Row.Entry.State != calendarUnverified || !strings.Contains(out.Reason, "nasdaq") {
		t.Fatalf("v2 held nasdaq promoted: %+v (%s)", out.Row.Entry, out.Reason)
	}
}

func TestMcalShadowCompareKinds(t *testing.T) {
	special := &boundaryOverrides{Windows: []boundaryWindow{{WindowCode: "regular", Start: "10:00:00", End: "15:20:00"}}}
	op := wtsCalendarSnapshot{
		{"us", "regular", "20261201"}: {Market: "us", Venue: "regular", Date: "20261201", State: calendarRuleOpen, Basis: "rule_projected", Proof: marketCalendarProof{ProofID: "p"}},
		{"us", "regular", "20261202"}: {Market: "us", Venue: "regular", Date: "20261202", State: calendarRuleOpen, Basis: "rule_projected", Proof: marketCalendarProof{ProofID: "p"}},
	}
	conv := map[[3]string]mcalOut{
		{"us", "regular", "20261201"}: {Row: wtsDay{Status: "open", Entry: marketCalendarLedgerEntry{State: calendarConfirmedOpen}}},
		{"us", "regular", "20261202"}: {Row: wtsDay{Status: "early_close", Entry: marketCalendarLedgerEntry{State: calendarConfirmedOpen, BoundaryOverrides: special}}},
		{"us", "regular", "20261203"}: {Row: wtsDay{Status: "closed", Entry: marketCalendarLedgerEntry{State: calendarConfirmedClosed}}},
	}
	diffs, counts, _ := mcalShadowCompare(op, conv, time.Date(2026, 12, 2, 20, 0, 0, 0, time.UTC))
	if counts["2026"]["equal"] != 1 || counts["2026"]["state_label_only"] != 1 || len(diffs) != 2 {
		t.Fatalf("counts %v diffs %d", counts, len(diffs))
	}
	got, _ := json.Marshal([]any{diffs[0].Kinds, diffs[0].Past, diffs[1].Kinds, diffs[1].Operational.Reason})
	if string(got) != `[["boundary","special"],false,["status"],"absent"]` {
		t.Fatalf("diffs %s", got)
	}
}

// 기존 미장 조기폐장 행은 daytime 근거가 없어 실제 투영이 Unknown 이다. 비교 view 가
// 이를 세션 미확인으로 담는지, 같은 창의 변환 행은 현재 reader 에서 그 분기가 안 걸리는지 대조.
func TestMcalShadowUSEarlyCloseMatchesProjector(t *testing.T) {
	c, err := loadSlotContract()
	if err != nil {
		t.Fatal(err)
	}
	windows := []boundaryWindow{{WindowCode: "premarket", Start: "04:00:00", End: "09:30:00"}, {WindowCode: "regular", Start: "09:30:00", End: "13:00:00"}, {WindowCode: "after", Start: "13:00:00", End: "17:00:00"}}
	entry := func(source string) marketCalendarLedgerEntry {
		return marketCalendarLedgerEntry{Market: "us", Venue: "regular", Date: "20261127", State: calendarConfirmedOpen, Basis: "confirmed", Source: source,
			Proof:             marketCalendarProof{ProofID: "p"},
			BoundaryOverrides: &boundaryOverrides{Timezone: "America/New_York", Windows: windows, ContractSHA256: c.hash}}
	}
	at := time.Date(2026, 11, 27, 6, 0, 0, 0, time.UTC) // 01:00 ET
	for _, tc := range []struct {
		source, state string
		unknown       bool
	}{{"wts:official-calendar", "Unknown", true}, {mcalSource, "KnownOpen", false}} {
		e := entry(tc.source)
		p := ProjectMarketSession(wtsCalendarSnapshot{{"us", "regular", "20261127"}: e}, "us", at)
		v := mcalOperationalView(e, true)
		if p.Venues["regular"].State != tc.state || (len(v.UnknownSessions) > 0) != tc.unknown || tc.unknown && v.UnknownSessions[0] != "daytime_current" {
			t.Fatalf("%s projector %+v view %+v", tc.source, p.Venues["regular"], v.UnknownSessions)
		}
	}
	// P2 의미(외부 변환 행)는 daytime 을 미확인으로 둔다 → 기존 행과 일치.
	im := mcalImportedView(mcalOut{Row: wtsDay{Status: "early_close", Entry: entry(mcalSource)}})
	if kinds := mcalCompare(mcalOperationalView(entry("wts:official-calendar"), true), im); len(kinds) != 0 {
		t.Fatalf("intended semantics differ: %v", kinds)
	}
}
