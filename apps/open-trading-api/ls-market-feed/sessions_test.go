package main

import (
	"testing"
	"time"
)

func kstLoc(t *testing.T) *time.Location {
	loc, err := time.LoadLocation("Asia/Seoul")
	if err != nil {
		t.Fatalf("KST load: %v", err)
	}
	return loc
}

func at(t *testing.T, loc *time.Location, y, m, d, hh, mm int) time.Time {
	return time.Date(y, time.Month(m), d, hh, mm, 0, 0, loc)
}

func TestDetectSessionPhases(t *testing.T) {
	loc := kstLoc(t)
	// 2026-06-11 is a Thursday (trading day).
	cases := []struct {
		hh, mm                int
		wantKrx, wantNxt      string
		wantRegular, tradeabl bool
	}{
		{10, 0, KrxRegular, NxtMain, true, true},                          // 정규장 (본장)
		{8, 35, KrxOpeningAuction, NxtPre, false, true},                   // KRX 동시호가 + NXT 프리
		{8, 10, KrxClosed, NxtPre, false, true},                           // NXT 프리마켓만
		{15, 25, KrxClosingAuction, NxtRestrictedOrderEntry, false, true}, // KRX 종가동시호가 + NXT 접수 제한
		{17, 0, KrxPostOffhoursSingle, NxtAfter, false, true},             // 시행 전 시간외단일가 + NXT 애프터
		{21, 0, KrxClosed, NxtClosed, false, false},                       // 장마감
	}
	for _, c := range cases {
		s := DetectSession(at(t, loc, 2026, 6, 11, c.hh, c.mm), loc, nil)
		if s.KrxPhase != c.wantKrx || s.NxtPhase != c.wantNxt {
			t.Errorf("%02d:%02d phases krx=%s nxt=%s want %s/%s", c.hh, c.mm, s.KrxPhase, s.NxtPhase, c.wantKrx, c.wantNxt)
		}
		if s.RegularOpen != c.wantRegular || s.Tradeable != c.tradeabl {
			t.Errorf("%02d:%02d regular=%v tradeable=%v want %v/%v", c.hh, c.mm, s.RegularOpen, s.Tradeable, c.wantRegular, c.tradeabl)
		}
	}
}

func TestN18EffectiveDateKrxAftermarketBoundaries(t *testing.T) {
	loc := kstLoc(t)
	for _, tc := range []struct {
		date       string
		hh, mm, ss int
		want       string
	}{
		{"2026-09-11", 17, 59, 59, KrxPostOffhoursSingle},
		{"2026-09-11", 18, 0, 0, KrxClosed},
		{"2026-09-14", 16, 0, 0, KrxAftermarket},
		{"2026-09-14", 19, 59, 59, KrxAftermarket},
		{"2026-09-14", 20, 0, 0, KrxClosed},
	} {
		d, err := time.ParseInLocation("2006-01-02", tc.date, loc)
		if err != nil {
			t.Fatal(err)
		}
		got := DetectSession(time.Date(d.Year(), d.Month(), d.Day(), tc.hh, tc.mm, tc.ss, 0, loc), loc, nil)
		if got.KrxPhase != tc.want {
			t.Fatalf("%s %02d:%02d:%02d got=%s want=%s", tc.date, tc.hh, tc.mm, tc.ss, got.KrxPhase, tc.want)
		}
	}
}

func TestDetectSessionWeekendClosed(t *testing.T) {
	loc := kstLoc(t)
	// 2026-06-13 is a Saturday.
	s := DetectSession(at(t, loc, 2026, 6, 13, 10, 0), loc, nil)
	if s.IsTradingDay || s.Label != "휴장" || s.Tradeable {
		t.Fatalf("weekend should be closed: %+v", s)
	}
}

func TestDetectSessionHoliday(t *testing.T) {
	loc := kstLoc(t)
	hol := map[string]bool{"2026-06-11": true}
	s := DetectSession(at(t, loc, 2026, 6, 11, 10, 0), loc, hol)
	if s.IsTradingDay || s.Label != "휴장" {
		t.Fatalf("holiday should be closed: %+v", s)
	}
}
