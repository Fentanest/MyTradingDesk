package handlers

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

// 생산자는 1985~2000 KRX 점심 휴장일을 같은 regular 코드의 창 2개로 낸다.
// L7-D 의 「정규장 외곽 + 장중 휴장 구간」과 같은 의미로 접히는지 실제 원문 행으로 본다.
func TestMcalConvertKRXSplitRegularSessions(t *testing.T) {
	checked := "1986-12-30T00:00:00Z"
	b, f := mcalTestBundle(1986, []mcalRow{
		mcalTestRow("krx", "19860106", "open", kst("regular", "10:00:00", "12:00:00"), kst("regular", "13:30:00", "15:30:00")),
	}, validScope("krx", 1986, checked), validScope("nxt", 1986, checked))
	out := mcalTestConvert(t, b, f)
	o := out[[3]string{"kr", "krx", "19860106"}]
	if o.Row.Status != "special_open" || o.Row.Entry.State != calendarConfirmedOpen {
		t.Fatalf("19860106 not confirmed open: %s %s %+v", o.Row.Status, o.Row.Entry.State, o.Reason)
	}
	want := []boundaryWindow{{WindowCode: "regular", Start: "10:00:00", End: "15:30:00"}}
	if o.Row.Entry.BoundaryOverrides == nil || !sameWindows(o.Row.Entry.BoundaryOverrides.Windows, want) {
		t.Fatalf("19860106 envelope: %+v", o.Row.Entry.BoundaryOverrides)
	}
	if o.Row.Entry.Proof.Import == nil || o.Row.Entry.Proof.Import.RegularBreak != "12:00:00/13:30:00" {
		t.Fatalf("19860106 break: %+v", o.Row.Entry.Proof.Import)
	}

	b, f = mcalTestBundle(1989, []mcalRow{
		mcalTestRow("krx", "19890104", "open", kst("regular", "11:00:00", "13:00:00"), kst("regular", "13:20:00", "15:20:00")),
	}, validScope("krx", 1989, "1989-12-30T00:00:00Z"), validScope("nxt", 1989, "1989-12-30T00:00:00Z"))
	o = mcalTestConvert(t, b, f)[[3]string{"kr", "krx", "19890104"}]
	if o.Row.Status != "special_open" || o.Row.Entry.State != calendarConfirmedOpen || o.Row.Entry.Proof.Import == nil ||
		o.Row.Entry.Proof.Import.RegularBreak != "13:00:00/13:20:00" ||
		!sameWindows(o.Row.Entry.BoundaryOverrides.Windows, []boundaryWindow{{WindowCode: "regular", Start: "11:00:00", End: "15:20:00"}}) {
		t.Fatalf("19890104: %+v %+v", o.Row, o.Reason)
	}
}

// 옛 세대 번들의 regular_break 메모(단일 정규장 창)는 그대로 유지한다.
func TestMcalConvertKRXLegacyRegularBreakUnchanged(t *testing.T) {
	checked := "1985-12-30T00:00:00Z"
	row := mcalTestRow("krx", "19851226", "open", kst("regular", "10:00:00", "15:30:00"))
	row.Notes = []string{"historical_library_seed", "regular_break=12:00:00/13:30:00"}
	b, f := mcalTestBundle(1985, []mcalRow{row}, validScope("krx", 1985, checked), validScope("nxt", 1985, checked))
	o := mcalTestConvert(t, b, f)[[3]string{"kr", "krx", "19851226"}]
	if o.Row.Status != "special_open" || o.Row.Entry.Proof.Import == nil ||
		o.Row.Entry.Proof.Import.RegularBreak != "12:00:00/13:30:00" ||
		!sameWindows(o.Row.Entry.BoundaryOverrides.Windows, []boundaryWindow{{WindowCode: "regular", Start: "10:00:00", End: "15:30:00"}}) {
		t.Fatalf("legacy note row: %+v %+v", o.Row, o.Reason)
	}
}

// 겹침·역순·3창·메모 동시는 그 날만 미확인이고 같은 해 다른 날짜는 정상 발행한다.
func TestMcalConvertKRXSplitIsolatesOnlyBadDay(t *testing.T) {
	checked := "1986-12-30T00:00:00Z"
	memo := mcalTestRow("krx", "19860109", "open", kst("regular", "10:00:00", "12:00:00"), kst("regular", "13:30:00", "15:30:00"))
	memo.Notes = []string{"regular_break=12:00:00/13:30:00"}
	rows := []mcalRow{
		mcalTestRow("krx", "19860106", "open", kst("regular", "10:00:00", "12:00:00"), kst("regular", "13:30:00", "15:30:00")),
		mcalTestRow("krx", "19860107", "open", kst("regular", "10:00:00", "13:30:00"), kst("regular", "13:30:00", "15:30:00")),
		mcalTestRow("krx", "19860108", "open", kst("regular", "10:00:00", "12:00:00"), kst("regular", "11:30:00", "15:30:00")),
		memo,
		mcalTestRow("krx", "19860110", "open", kst("regular", "10:00:00", "11:00:00"), kst("regular", "12:00:00", "13:00:00"), kst("regular", "14:00:00", "15:30:00")),
	}
	b, f := mcalTestBundle(1986, rows, validScope("krx", 1986, checked), validScope("nxt", 1986, checked))
	out := mcalTestConvert(t, b, f)
	for _, date := range []string{"19860107", "19860108", "19860109", "19860110"} {
		if o := out[[3]string{"kr", "krx", date}]; o.Row.Entry.State != calendarUnverified || o.Row.Status != "unknown" {
			t.Fatalf("%s not isolated: %+v %s", date, o.Row, o.Reason)
		}
	}
	if o := out[[3]string{"kr", "krx", "19860106"}]; o.Row.Entry.State != calendarConfirmedOpen {
		t.Fatalf("same-file good day not published: %+v %s", o.Row, o.Reason)
	}
}

// 재생·그림자 호출은 같은 격리 경고를 반복하지 않고 발행 경로만 남긴다.
func TestMcalIsolationWarningOnlyOnPublish(t *testing.T) {
	c, err := loadSlotContract()
	if err != nil {
		t.Fatal(err)
	}
	d, err := loadMcalDeclaration(c)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	rows := []mcalRow{
		mcalTestRow("nxt", "20261102", "open", kst("main", "09:00:00", "12:00:00"), kst("main", "13:00:00", "15:20:00")),
	}
	b, f := mcalTestBundle(2026, rows, validScope("krx", 2026, "2026-12-30T00:00:00Z"), validScope("nxt", 2026, "2026-12-30T00:00:00Z"))
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	if _, err := mcalConvert(c, d, b, f, now); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), "isolated") {
		t.Fatalf("replay emitted isolation warning: %q", buf.String())
	}
	buf.Reset()
	if _, err := mcalConvertPublish(c, d, b, f, now); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "isolated 1 row(s) for nxt/2026") {
		t.Fatalf("publish did not warn: %q", buf.String())
	}
}

// 행 단위 격리는 변환 단계가 아니라 내부 계약 검증(`validateWTSDay`)에서만 걸리는
// 행에서도 발행 전체를 멈추지 않아야 한다. NXT 같은 code 2창은 정규화는 통과하고
// 계약의 중복 code 거절에서만 실패한다. 같은 날 KRX 와 다른 날짜는 정상 발행되고,
// 원천 행이 있으므로 이전 확정으로 되살아나지 않아야 한다.
func TestMcalPublishIsolatesValidationOnlyRow(t *testing.T) {
	contractDir, err := filepath.Abs(slotContractDir())
	if err != nil {
		t.Fatal(err)
	}
	contracts := t.TempDir()
	for _, name := range []string{"candle-slot-contract.json", "domestic-session-contract.json", "us-session-contract.json", "calendar-projection-contract.json"} {
		if err := os.Symlink(filepath.Join(contractDir, name), filepath.Join(contracts, name)); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("CANDLE_SLOT_CONTRACT_DIR", contracts)

	root := t.TempDir()
	s := NewWTSCalendar(root)
	imp := newMcalImporter(filepath.Join(root, "shared/market-calendar-import"))
	now := time.Date(2026, 12, 5, 6, 0, 0, 0, time.UTC)
	checked := now.Add(-time.Hour)
	publishBundle := func(gen string, rows map[int][]mcalRow, at time.Time) {
		t.Helper()
		files := map[string][]byte{}
		manifest := map[string]any{"schema_version": 1, "generation_id": gen, "files": []any{}, "scopes": []any{}}
		var filesMeta, scopes []any
		for year, yearRows := range rows {
			raw, err := json.Marshal(yearRows)
			if err != nil {
				t.Fatal(err)
			}
			name := fmt.Sprintf("calendar-%d.json", year)
			files[name] = raw
			filesMeta = append(filesMeta, map[string]any{"path": name, "year": year, "sha256": calendarHash(raw)})
			for _, venue := range []string{"krx", "nxt"} {
				scopes = append(scopes, validScope(venue, year, checked.UTC().Format(time.RFC3339Nano)))
			}
		}
		manifest["files"], manifest["scopes"] = filesMeta, scopes
		raw, err := json.Marshal(manifest)
		if err != nil {
			t.Fatal(err)
		}
		files["manifest.json"] = raw
		var parsed mcalManifest
		if err := json.Unmarshal(raw, &parsed); err != nil {
			t.Fatal(err)
		}
		pointer := mcalPointer{ManifestSHA256: calendarHash(raw), GenerationID: gen, ReceivedAt: at.UTC().Format(time.RFC3339Nano)}
		if err := imp.storeBundle(pointer, files); err != nil {
			t.Fatal(err)
		}
		if err := writeCalendarAtomic(filepath.Join(imp.dir, "freshness.json"), mcalAdvanceFreshness(mcalFreshness{}, parsed, true, at)); err != nil {
			t.Fatal(err)
		}
	}
	// 이전 세대: NXT 단일 main 정상 확정.
	publishBundle("mcal-isolation-old", map[int][]mcalRow{
		2026: {
			mcalTestRow("krx", "20261102", "open", kst("regular", "09:00:00", "15:30:00")),
			mcalTestRow("nxt", "20261102", "open", kst("main", "09:00:30", "15:20:00")),
		},
	}, now)
	if err := s.publish(now); err != nil {
		t.Fatalf("old generation publish: %v", err)
	}
	if e, err := s.MarketLiveEntry("kr", "nxt", "20261102"); err != nil || e.State != calendarConfirmedOpen {
		t.Fatalf("old confirmed row not published: %+v %v", e, err)
	}

	// 새 세대: 같은 날 NXT main 2창(정규화 통과·계약 검증 실패) + 같은 날 KRX +
	// 다음 날 KRX 정상. 격리되지 않으면 publish 전체가 실패한다.
	publishBundle("mcal-isolation-new", map[int][]mcalRow{
		2026: {
			mcalTestRow("nxt", "20261102", "open", kst("main", "09:00:00", "12:00:00"), kst("main", "13:00:00", "15:20:00")),
			mcalTestRow("krx", "20261102", "open", kst("regular", "09:00:00", "15:30:00")),
			mcalTestRow("krx", "20261103", "open", kst("regular", "09:00:00", "15:30:00")),
		},
	}, now.Add(time.Hour))
	if err := s.publish(now.Add(time.Hour)); err != nil {
		t.Fatalf("validation-only row stopped publication: %v", err)
	}
	reader, err := s.sessionSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	isolated, ok := reader.(wtsCalendarSnapshot)[[3]string{"kr", "nxt", "20261102"}]
	if !ok || isolated.State != calendarUnverified || mcalAdmitted(isolated) || isolated.BoundaryOverrides != nil {
		t.Fatalf("bad row not isolated: %+v", isolated)
	}
	for _, date := range []string{"20261102", "20261103"} {
		if e, err := s.MarketLiveEntry("kr", "krx", date); err != nil || e.State != calendarConfirmedOpen || !mcalAdmitted(e) {
			t.Fatalf("same bundle good day %s not published: %+v %v", date, e, err)
		}
	}
	// 원천 행이 있으므로 이전 세대 확정이 되살아나면 안 된다.
	if e, err := s.MarketLiveEntry("kr", "nxt", "20261102"); err == nil && e.State == calendarConfirmedOpen {
		t.Fatalf("isolated row resurrected as confirmed: %+v", e)
	}
}

// 변환·검증 실패가 발행 전체를 멈추지 않는지: 잘못된 세션 행은 그 날만 미확인.
func TestMcalConvertIsolatesRowFailure(t *testing.T) {
	checked := "2026-11-04T02:07:33Z"
	rows := []mcalRow{
		mcalTestRow("krx", "20261005", "open", kst("regular", "09:00:00", "15:30:00")),
		// 알 수 없는 코드: 이 행만 실패해야 한다.
		mcalTestRow("krx", "20261006", "open", kst("lunch", "12:00:00", "13:00:00")),
	}
	b, f := mcalTestBundle(2026, rows, validScope("krx", 2026, checked), validScope("nxt", 2026, checked))
	out := mcalTestConvert(t, b, f)
	if o := out[[3]string{"kr", "krx", "20261005"}]; o.Row.Entry.State != calendarConfirmedOpen {
		t.Fatalf("good row not published: %+v", o)
	}
	if o := out[[3]string{"kr", "krx", "20261006"}]; o.Row.Entry.State != calendarUnverified || o.Row.Status != "unknown" {
		t.Fatalf("bad row not isolated: %+v %s", o.Row, o.Reason)
	}
}

// 운영 번들 복사본 전체 변환. MCAL_FULL_BUNDLE=<bundle dir> 일 때만 실행한다.
func TestMcalConvertFullBundle(t *testing.T) {
	dir := os.Getenv("MCAL_FULL_BUNDLE")
	if dir == "" {
		t.Skip("MCAL_FULL_BUNDLE not set")
	}
	b, err := loadMcalBundle(dir)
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
	now := time.Date(2026, 12, 5, 6, 0, 0, 0, time.UTC)
	out, err := mcalConvert(c, d, b, mcalAdvanceFreshness(mcalFreshness{}, b.Manifest, true, now), now)
	if err != nil {
		t.Fatalf("full bundle conversion aborted: %v", err)
	}
	type stat struct{ total, open, closed, unknown int }
	stats := map[string]*stat{}
	key := func(k [3]string) string { return fmt.Sprintf("%s/%s/%s", k[0], k[1], k[2][:4]) }
	for year, rows := range b.Years {
		seenUS := map[string]bool{}
		for _, r := range rows {
			market, venue := "kr", r.Venue
			if r.Venue == "nyse" || r.Venue == "nasdaq" {
				market, venue = "us", "regular"
				if seenUS[r.Date] {
					continue
				}
				seenUS[r.Date] = true
			} else if r.Venue != "krx" && r.Venue != "nxt" {
				continue
			}
			k := key([3]string{market, venue, fmt.Sprintf("%d", year)})
			if stats[k] == nil {
				stats[k] = &stat{}
			}
			stats[k].total++
		}
	}
	for k, o := range out {
		s := stats[key(k)]
		if s == nil {
			s = &stat{}
			stats[key(k)] = s
		}
		if o.Row.Entry.State == calendarConfirmedOpen {
			s.open++
		}
		if o.Row.Entry.State == calendarConfirmedClosed {
			s.closed++
		}
		if o.Row.Entry.State == calendarUnverified {
			s.unknown++
		}
	}
	keys := make([]string, 0, len(stats))
	for k := range stats {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		s := stats[k]
		t.Logf("RESULT %s input=%d confirmed_open=%d confirmed_closed=%d unverified=%d", k, s.total, s.open, s.closed, s.unknown)
	}
	// 원천의 점심 휴장일(정규장 2창)은 모두 확정 개장 + 외곽/휴장 구간이어야 한다.
	split := 0
	for _, rows := range b.Years {
		for _, r := range rows {
			regular := 0
			for _, s := range r.Sessions {
				if s.Code == "regular" {
					regular++
				}
			}
			if r.Venue != "krx" || r.Status != "open" || regular < 2 {
				continue
			}
			split++
			o := out[[3]string{"kr", "krx", r.Date}]
			if o.Row.Entry.State != calendarConfirmedOpen || o.Row.Entry.Proof.Import == nil || o.Row.Entry.Proof.Import.RegularBreak == "" {
				t.Fatalf("%s split row not confirmed with break: %s", r.Date, o.Reason)
			}
		}
	}
	t.Logf("RESULT split_regular_rows=%d", split)

	// 원천 open 행은 모두 확정 개장이어야 한다. 미확인은 행이 없는 날짜뿐이다.
	for _, year := range []string{"1985", "1986", "1989", "2000", "2026", "2027"} {
		for _, venue := range []string{"krx", "nxt"} {
			rows := b.Years[int(mustAtoi(t, year))]
			for _, r := range rows {
				if r.Venue != venue || r.Status != "open" {
					continue
				}
				o := out[[3]string{"kr", venue, r.Date}]
				if o.Row.Entry.State != calendarConfirmedOpen {
					t.Fatalf("%s/%s open row not confirmed: %s", venue, r.Date, o.Reason)
				}
			}
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "current.json")); err != nil {
		t.Fatal(err)
	}
}

func mustAtoi(t *testing.T, s string) int {
	t.Helper()
	var n int
	if _, err := fmt.Sscanf(s, "%d", &n); err != nil {
		t.Fatal(err)
	}
	return n
}
