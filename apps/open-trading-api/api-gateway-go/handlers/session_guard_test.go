package handlers

import (
	"testing"
	"time"
)

func TestSessionRoutingFailsClosedWithoutOrderAuthority(t *testing.T) {
	kiwoom := resolveKiwoomRouting(nil, "limit", "", "")
	if !kiwoom.Block || kiwoom.Label != "세션 확인 불가" || kiwoom.DmstStex != "" {
		t.Fatalf("kiwoom missing-authority route=%+v; want blocked without guessed venue", kiwoom)
	}
	missingCal := resolveKiwoomRouting(&Deps{OrderAuthority: &OrderAuthority{}}, "limit", "", "")
	if !missingCal.Block || missingCal.Label != "세션 확인 불가" || missingCal.DmstStex != "" {
		t.Fatalf("kiwoom missing-calendar route=%+v; want blocked without guessed venue", missingCal)
	}
}

func TestKiwoomRoutingConsumesOrderAuthorityWithoutMarketData(t *testing.T) {
	mustTime := func(instant string) time.Time {
		t.Helper()
		at, err := time.Parse(time.RFC3339, instant)
		if err != nil {
			t.Fatal(err)
		}
		return at
	}

	cases := []struct {
		name           string
		instant        string
		cal            LiveCalendarReader
		orderType      string
		intent         string
		requestedVenue string
		wantBlock      bool
		wantReason     string
		wantStex       string
		wantTrde       string
		wantZero       bool
		wantGTP        bool
	}{
		{
			name: "정규 지정가 (md:session 부재 허용)", instant: "2026-10-06T10:00:00+09:00", cal: n6Calendar{},
			orderType: "limit", wantStex: "KRX", wantTrde: "0",
		},
		{
			name: "정규 시장가", instant: "2026-10-06T10:00:00+09:00", cal: n6Calendar{},
			orderType: "market", wantStex: "KRX", wantTrde: "3",
		},
		{
			name: "D515 08:35 미지정 limit → KRX 동시호가(0)", instant: "2026-10-06T08:35:00+09:00", cal: n6Calendar{},
			orderType: "limit", wantStex: "KRX", wantTrde: "0",
		},
		{
			name: "D515 08:35 명시 pre_offhours_close → KRX 61(0원)", instant: "2026-10-06T08:35:00+09:00", cal: n6Calendar{},
			orderType: "limit", intent: "pre_offhours_close", requestedVenue: "KRX",
			wantStex: "KRX", wantTrde: "61", wantZero: true,
		},
		{
			name: "D515 08:35 명시 NXT limit_gtp → 40", instant: "2026-10-06T08:35:00+09:00", cal: n6Calendar{},
			orderType: "limit", intent: "limit_gtp", requestedVenue: "NXT",
			wantStex: "NXT", wantTrde: "40", wantGTP: true,
		},
		{
			name: "D517 09:00:15 명시 NXT 차단", instant: "2026-10-06T09:00:15+09:00", cal: n6Calendar{},
			orderType: "limit", requestedVenue: "NXT", wantBlock: true,
		},
		{
			name: "D517 10:00 명시 SOR 허용", instant: "2026-10-06T10:00:00+09:00", cal: n6Calendar{},
			orderType: "limit", requestedVenue: "SOR", wantStex: "SOR", wantTrde: "0",
		},
		{
			name: "D517 15:25 명시 SOR 차단", instant: "2026-10-06T15:25:00+09:00", cal: n6Calendar{},
			orderType: "limit", requestedVenue: "SOR", wantBlock: true,
		},
		{
			name: "D517 15:45 명시 KRX limit → 81(0원)", instant: "2026-10-06T15:45:00+09:00", cal: n6Calendar{},
			orderType: "limit", requestedVenue: "KRX", wantStex: "KRX", wantTrde: "81", wantZero: true,
		},
		{
			name: "D517 15:45 명시 KRX market 차단", instant: "2026-10-06T15:45:00+09:00", cal: n6Calendar{},
			orderType: "market", requestedVenue: "KRX", wantBlock: true,
		},
		{
			name: "D516 17:00 미지정 차단 (unconfirmed)", instant: "2026-10-06T17:00:00+09:00", cal: n6Calendar{},
			orderType: "limit", wantBlock: true, wantReason: "kiwoom_aftermarket_order_code_unconfirmed",
		},
		{
			name: "D516/N3 17:00 명시 NXT market 허용", instant: "2026-10-06T17:00:00+09:00", cal: n6Calendar{},
			orderType: "market", requestedVenue: "NXT", wantStex: "NXT", wantTrde: "3",
		},
		{
			name: "D518 시행 전 post_offhours_single 명시 KRX 폐지 차단", instant: "2026-09-04T17:00:00+09:00", cal: n6Calendar{},
			orderType: "limit", requestedVenue: "KRX", wantBlock: true, wantReason: "abolished_kiwoom_trde_tp_62",
		},
		{
			name: "휴장일 차단", instant: "2026-10-06T10:00:00+09:00",
			cal:       n6Calendar{state: map[string]string{"krx": "KnownClosed", "nxt": "KnownClosed"}},
			orderType: "limit", wantBlock: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			at := mustTime(tc.instant)
			// D1: MarketData is intentionally nil — routing must use OrderAuthority only.
			d := &Deps{OrderAuthority: &OrderAuthority{Calendar: tc.cal, Now: func() time.Time { return at }}}
			got := resolveKiwoomRouting(d, tc.orderType, tc.intent, tc.requestedVenue)
			if got.Block != tc.wantBlock {
				t.Fatalf("Block=%v want %v (got=%+v)", got.Block, tc.wantBlock, got)
			}
			if tc.wantBlock {
				if tc.wantReason != "" && got.Reason != tc.wantReason {
					t.Fatalf("Reason=%q want %q", got.Reason, tc.wantReason)
				}
				return
			}
			if got.DmstStex != tc.wantStex || got.TrdeTp != tc.wantTrde || got.ZeroPrice != tc.wantZero || got.GTPAllowed != tc.wantGTP {
				t.Fatalf("got=%+v want stex=%s trde=%s zero=%v gtp=%v", got, tc.wantStex, tc.wantTrde, tc.wantZero, tc.wantGTP)
			}
		})
	}
}
