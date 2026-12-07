package handlers

import (
	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"testing"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/ussession"
)

type fullDayOrderFixtureCalendar struct{}

func (fullDayOrderFixtureCalendar) MarketLiveEntry(market, venue, date string) (marketCalendarLedgerEntry, error) {
	e, _ := (n6Calendar{}).MarketLiveEntry(market, venue, date)
	phase := "regular"
	if venue == "nxt" {
		phase = "after_execution"
	}
	e.BoundaryOverrides = &boundaryOverrides{Timezone: "Asia/Seoul", Windows: []boundaryWindow{{WindowCode: phase, Start: "00:00:00", End: "24:00:00"}}}
	return e, nil
}
func TestOrderExecutionWindowContractBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name, provider, market, venue, kind, at string
		allowed                                 bool
		end                                     string
	}{
		{"nxt-before", "kiwoom", "kr", "NXT", "0", "2026-09-14T19:59:59+09:00", true, "2026-09-14T20:00:00+09:00"},
		{"krx-regular-auction-continuity", "kiwoom", "kr", "KRX", "0", "2026-09-14T15:19:59+09:00", true, "2026-09-14T15:30:00+09:00"},
		{"nxt-after-order-entry", "ls", "kr", "NXT", "00", "2026-09-14T15:30:01+09:00", true, "2026-09-14T20:00:00+09:00"},
		{"nxt-after", "kiwoom", "kr", "NXT", "0", "2026-09-14T20:00:01+09:00", false, ""},
		{"nxt-gap", "ls", "kr", "NXT", "00", "2026-09-14T08:55:00+09:00", false, ""},
		{"krx-gap", "ls", "kr", "KRX", "00", "2026-09-14T15:35:00+09:00", false, ""},
		{"offhours-close", "kiwoom", "kr", "KRX", "81", "2026-09-14T15:59:59+09:00", true, "2026-09-14T16:00:00+09:00"},
		{"us-before", "toss", "us", "", "LIMIT", "2026-09-14T15:59:59-04:00", true, "2026-09-14T16:00:00-04:00"},
		{"us-daytime", "ls", "us", "", "00", "2026-09-14T02:00:00-04:00", false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now, _ := time.Parse(time.RFC3339, tc.at)
			a := &OrderAuthority{Calendar: n6Calendar{}}
			w, err := a.executionWindow(tc.provider, tc.market, tc.venue, tc.kind, orderguard.New, now)
			if (err == nil) != tc.allowed {
				t.Fatalf("window=%+v err=%v", w, err)
			}
			if tc.allowed {
				end, _ := time.Parse(time.RFC3339, tc.end)
				if w.EndUTC != end.Unix() {
					t.Fatalf("end=%d want=%d", w.EndUTC, end.Unix())
				}
			}
		})
	}
}

type earlyCloseOrderFixtureCalendar struct{}

func (earlyCloseOrderFixtureCalendar) MarketLiveEntry(market, venue, date string) (marketCalendarLedgerEntry, error) {
	e, _ := (n6Calendar{}).MarketLiveEntry(market, venue, date)
	e.BoundaryOverrides = &boundaryOverrides{Timezone: "America/New_York", Windows: []boundaryWindow{{WindowCode: "regular", Start: "09:30:00", End: "13:00:00"}, {WindowCode: "after", Start: "13:00:00", End: "17:00:00"}}}
	return e, nil
}
func TestOrderExecutionWindowEarlyCloseAndUnavailable(t *testing.T) {
	now, _ := time.Parse(time.RFC3339, "2026-11-27T12:59:59-05:00")
	a := &OrderAuthority{Calendar: earlyCloseOrderFixtureCalendar{}}
	w, err := a.executionWindow("toss", "us", "", "LIMIT", orderguard.New, now)
	if err != nil || w.EndUTC != now.Add(time.Second).Unix() {
		t.Fatalf("early close=%+v err=%v", w, err)
	}
	if w.Check(now.Add(2*time.Second)) == nil {
		t.Fatal("early close permit crossed into the next session")
	}
	a.Calendar = n6Calendar{state: map[string]string{"regular": "Unknown"}}
	if _, err := a.executionWindow("toss", "us", "", "LIMIT", orderguard.New, now); err == nil {
		t.Fatal("unknown calendar admitted")
	}
	a.Calendar = n6Calendar{}
	t.Setenv("CANDLE_SLOT_CONTRACT_DIR", t.TempDir())
	if _, err := a.executionWindow("toss", "us", "", "LIMIT", orderguard.New, now); err == nil {
		t.Fatal("missing contract admitted")
	}
}

func TestOrderExecutionWindowDSTNightUsesLocalWallClock(t *testing.T) {
	for _, tc := range []struct{ start, end string }{
		{"2026-03-08T20:00:00-04:00", "2026-03-09T04:00:00-04:00"},
		{"2026-11-01T20:00:00-05:00", "2026-11-02T04:00:00-05:00"},
	} {
		now, _ := time.Parse(time.RFC3339, tc.start)
		end, _ := time.Parse(time.RFC3339, tc.end)
		a := &OrderAuthority{Calendar: n6Calendar{}}
		w, err := a.executionWindow("toss", "us", "", "LIMIT", orderguard.New, now)
		if err != nil || w.StartUTC != now.Unix() || w.EndUTC != end.Unix() {
			t.Fatalf("DST window=%+v err=%v want=%s/%s", w, err, tc.start, tc.end)
		}
	}
}

// 키움 주간거래는 ET 20:30 에 시작한다(공지 seqid=70). 앞 30분은 정산 공백으로
// 후보 창이 비어 SessionUnavailable 이어야 한다. KIS 는 EDT 에서 KST 10:00
// (=ET 21:00) 전까지 열리지 않는다.
func TestOrderExecutionWindowKiwoomDaytimeGap(t *testing.T) {
	for _, tc := range []struct {
		name, provider, at string
		allowed            bool
		start, end         string
	}{
		{"est-after-last", "kiwoom", "2026-12-07T19:59:59-05:00", true, "", "2026-12-07T20:00:00-05:00"},
		{"est-gap-open", "kiwoom", "2026-12-07T20:00:00-05:00", false, "", ""},
		{"est-gap-mid", "kiwoom", "2026-12-07T20:15:00-05:00", false, "", ""},
		{"est-gap-last", "kiwoom", "2026-12-07T20:29:59-05:00", false, "", ""},
		{"est-daytime-open", "kiwoom", "2026-12-07T20:30:00-05:00", true, "2026-12-07T20:30:00-05:00", "2026-12-08T04:00:00-05:00"},
		{"edt-after-last", "kiwoom", "2026-08-06T19:59:59-04:00", true, "", "2026-08-06T20:00:00-04:00"},
		{"edt-gap-open", "kiwoom", "2026-08-06T20:00:00-04:00", false, "", ""},
		{"edt-gap-mid", "kiwoom", "2026-08-06T20:15:00-04:00", false, "", ""},
		{"edt-gap-last", "kiwoom", "2026-08-06T20:29:59-04:00", false, "", ""},
		{"edt-daytime-open", "kiwoom", "2026-08-06T20:30:00-04:00", true, "2026-08-06T20:30:00-04:00", "2026-08-07T04:00:00-04:00"},
		{"kis-edt-not-yet", "kis", "2026-08-06T20:30:00-04:00", false, "", ""},
		{"kis-edt-open", "kis", "2026-08-06T21:00:00-04:00", true, "2026-08-06T21:00:00-04:00", "2026-08-07T04:00:00-04:00"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now, _ := time.Parse(time.RFC3339, tc.at)
			a := &OrderAuthority{Calendar: n6Calendar{}}
			w, err := a.executionWindow(tc.provider, "us", "", "00", orderguard.New, now)
			if (err == nil) != tc.allowed {
				t.Fatalf("window=%+v err=%v allowed=%v", w, err, tc.allowed)
			}
			if !tc.allowed {
				return
			}
			if tc.start != "" {
				start, _ := time.Parse(time.RFC3339, tc.start)
				if w.StartUTC != start.Unix() {
					t.Fatalf("start=%s want=%s", time.Unix(w.StartUTC, 0).In(ussession.Location()), tc.start)
				}
			}
			if tc.end != "" {
				end, _ := time.Parse(time.RFC3339, tc.end)
				if w.EndUTC != end.Unix() {
					t.Fatalf("end=%s want=%s", time.Unix(w.EndUTC, 0).In(ussession.Location()), tc.end)
				}
			}
		})
	}
}

// 특별일(BoundaryOverrides)에서도 같은 클리핑이 적용되는가. 키움은
// daytime_previous [20:00,24:00) 을 20:30 으로 잘라야 하고, 20:15 는 비어야 한다.
type usOvernightOverrideCalendar struct{}

func (usOvernightOverrideCalendar) MarketLiveEntry(market, venue, date string) (marketCalendarLedgerEntry, error) {
	e, _ := (n6Calendar{}).MarketLiveEntry(market, venue, date)
	e.State = calendarConfirmedOpen
	e.Basis = "confirmed"
	e.Source = "mcal:test"
	e.Proof.Import = &mcalEvidence{admitted: true}
	e.BoundaryOverrides = &boundaryOverrides{Timezone: "America/New_York", Windows: []boundaryWindow{
		{WindowCode: "daytime_previous", Start: "20:00:00", End: "24:00:00"},
		{WindowCode: "daytime_current", Start: "00:00:00", End: "04:00:00"},
		{WindowCode: "premarket", Start: "04:00:00", End: "09:30:00"},
		{WindowCode: "regular", Start: "09:30:00", End: "16:00:00"},
		{WindowCode: "after", Start: "16:00:00", End: "20:00:00"},
	}}
	return e, nil
}

func TestOrderExecutionWindowKiwoomGapWithBoundaryOverrides(t *testing.T) {
	a := &OrderAuthority{Calendar: usOvernightOverrideCalendar{}}
	gap, _ := time.Parse(time.RFC3339, "2026-12-07T20:15:00-05:00")
	if w, err := a.executionWindow("kiwoom", "us", "", "00", orderguard.New, gap); err == nil {
		t.Fatalf("override gap admitted: %+v", w)
	}
	open, _ := time.Parse(time.RFC3339, "2026-12-07T20:30:00-05:00")
	start, _ := time.Parse(time.RFC3339, "2026-12-07T20:30:00-05:00")
	end, _ := time.Parse(time.RFC3339, "2026-12-08T04:00:00-05:00")
	w, err := a.executionWindow("kiwoom", "us", "", "00", orderguard.New, open)
	if err != nil || w.StartUTC != start.Unix() || w.EndUTC != end.Unix() {
		t.Fatalf("override open=%+v err=%v want [%s,%s)", w, err, start, end)
	}
}
