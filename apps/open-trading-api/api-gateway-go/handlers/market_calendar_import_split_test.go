package handlers

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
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
	want := []boundaryWindow{{"regular", "10:00:00", "15:30:00"}}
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
		!sameWindows(o.Row.Entry.BoundaryOverrides.Windows, []boundaryWindow{{"regular", "11:00:00", "15:20:00"}}) {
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
		!sameWindows(o.Row.Entry.BoundaryOverrides.Windows, []boundaryWindow{{"regular", "10:00:00", "15:30:00"}}) {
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
