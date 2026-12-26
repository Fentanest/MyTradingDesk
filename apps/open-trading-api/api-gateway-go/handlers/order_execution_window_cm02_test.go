package handlers

import (
	"github.com/fentanest/mytradingdesk/pkg/svckit/testkit"
	"net/http/httptest"
	"testing"

	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/ussession"
)

// D517 P3-SOR-A: KIS·키움 wire SOR 는 krx regular ∩ nxt main 양축 활성일 때만 허용.
func TestCM02WireSORRequiresBothAxes(t *testing.T) {
	for _, provider := range []struct{ name, kind string }{{"kis", "00"}, {"kiwoom", "0"}} {
		t.Run(provider.name+"/allowed", func(t *testing.T) {
			a := &OrderAuthority{Calendar: n6Calendar{}}
			w, err := a.executionWindow(provider.name, "kr", "SOR", provider.kind, orderguard.New, testkit.MustRFC3339(t, "2026-09-14T10:00:00+09:00"))
			if err != nil {
				t.Fatalf("10:00 SOR: %v", err)
			}
			if start, end := testkit.MustRFC3339(t, "2026-09-14T09:00:30+09:00").Unix(), testkit.MustRFC3339(t, "2026-09-14T15:20:00+09:00").Unix(); w.StartUTC != start || w.EndUTC != end {
				t.Fatalf("window=[%d,%d) want [%d,%d)", w.StartUTC, w.EndUTC, start, end)
			}
		})
		for _, at := range []string{
			"2026-09-14T08:35:00+09:00", "2026-09-14T09:00:15+09:00", "2026-09-14T15:25:00+09:00",
			"2026-09-14T15:29:59+09:00", "2026-09-14T17:00:00+09:00",
		} {
			t.Run(provider.name+"/blocked/"+at, func(t *testing.T) {
				a := &OrderAuthority{Calendar: n6Calendar{}}
				if w, err := a.executionWindow(provider.name, "kr", "SOR", provider.kind, orderguard.New, testkit.MustRFC3339(t, at)); err == nil {
					t.Fatalf("SOR admitted at %s window=%+v", at, w)
				}
			})
		}
		for _, closed := range []string{"KnownClosed", "Unknown"} {
			for _, axis := range []string{"krx", "nxt"} {
				t.Run(provider.name+"/"+axis+"_"+closed, func(t *testing.T) {
					state := map[string]string{"krx": "KnownOpen", "nxt": "KnownOpen"}
					state[axis] = closed
					a := &OrderAuthority{Calendar: n6Calendar{state: state}}
					if w, err := a.executionWindow(provider.name, "kr", "SOR", provider.kind, orderguard.New, testkit.MustRFC3339(t, "2026-09-14T10:00:00+09:00")); err == nil {
						t.Fatalf("SOR admitted with %s=%s window=%+v", axis, closed, w)
					}
				})
			}
		}
	}
}

// 토스는 wire SOR 가 아니다: 축별 독립 병합을 유지한다(교차 병합 금지).
func TestCM02TossSORKeepsPerAxisMerge(t *testing.T) {
	a := hotfixATossDeps(t, testkit.MustRFC3339(t, "2026-09-14T15:29:59+09:00"), "http://127.0.0.1:1").OrderAuthority
	w, err := a.executionWindow("toss", "kr", "SOR", "LIMIT", orderguard.New, testkit.MustRFC3339(t, "2026-09-14T15:29:59+09:00"))
	if err != nil {
		t.Fatal(err)
	}
	if want := testkit.MustRFC3339(t, "2026-09-14T15:30:00+09:00").Unix(); w.EndUTC != want {
		t.Fatalf("end=%d want=%d (no cross-axis merge)", w.EndUTC, want)
	}
}

// §36: 토스 정정은 종목의 실제 허용 거래소로 축을 좁힌다(SOR 하드코딩 금지).
func TestCM02TossModifyNarrowsVenue(t *testing.T) {
	t.Setenv("WTS_LIVE_ORDERS_ENABLED", "true")
	for _, tc := range []struct {
		name, code string
		allowed    bool
	}{
		{"nxt_listed_open", "005930", true},
		{"nxt_unlisted_blocked", "123456", false},
		{"empty_code_blocked", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			at := testkit.MustRFC3339(t, "2026-09-14T15:35:00+09:00")
			server, orders := hotfixAOrderServer(t, `{"result":{"orderId":"mock"}}`)
			defer server.Close()
			d := hotfixATossDeps(t, at, server.URL)
			d.Toss.OrderGuard.Clock = n18OrderTestClock{now: at}
			app := fiber.New()
			app.Get("/modify", func(c *fiber.Ctx) error {
				_, err := cancelTossOrder(c, d, "prod", brokerOrderCancelRequest{OrderNo: "ord-1", StockCode: tc.code, Qty: 1, Price: 100, IsModify: true})
				if err != nil {
					return c.Status(409).SendString(err.Error())
				}
				return c.SendStatus(200)
			})
			resp, err := app.Test(httptest.NewRequest("GET", "/modify", nil), 5000)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			sent := orders.Load()
			if tc.allowed && (sent != 1 || resp.StatusCode != 200) || !tc.allowed && (sent != 0 || resp.StatusCode == 200) {
				t.Fatalf("status=%d sends=%d", resp.StatusCode, sent)
			}
		})
	}
}

// D9: overseasPolicy 의 Enabled 는 브로커 주문창 계약에서만 나온다.
func TestCM02OverseasPolicyMatchesContract(t *testing.T) {
	for _, provider := range []string{"kis", "kiwoom", "ls", "toss"} {
		p, ok := ussession.BrokerOrderPolicyFor(provider)
		if !ok {
			t.Fatalf("contract missing %s", provider)
		}
		for session, want := range map[string]bool{"daytime": p.DaytimeEnabled, "pre": p.PremarketEnabled, "regular": p.RegularEnabled, "after": p.AfterEnabled} {
			got := overseasPolicy(provider, session)
			if got.Enabled != want || (!want && got.Verification != "blocked") || (want && got.Verification == "blocked") {
				t.Fatalf("%s/%s got=%+v want enabled=%v", provider, session, got, want)
			}
		}
	}
	for _, session := range []string{"daytime", "pre", "regular", "after"} {
		if got := overseasPolicy("bogus", session); got.Enabled || got.Verification != "blocked" {
			t.Fatalf("bogus/%s got=%+v", session, got)
		}
	}
}

type cm02SingleWindowCalendar struct{}

func (cm02SingleWindowCalendar) MarketLiveEntry(market, venue, date string) (marketCalendarLedgerEntry, error) {
	e, _ := (n6Calendar{}).MarketLiveEntry(market, venue, date)
	if venue == "krx" {
		e.BoundaryOverrides = &boundaryOverrides{Timezone: "Asia/Seoul", Windows: []boundaryWindow{
			{WindowCode: "post_offhours_single", Start: "16:00:00", End: "18:00:00"},
			{WindowCode: "krx_aftermarket", Start: "16:00:00", End: "20:00:00"},
		}}
	}
	return e, nil
}

// D518 P4: LS "82" 는 시행일 전 post_offhours_single 에서만 허용된다.
func TestCM02LSPostOffhoursSingleOnlyBeforeEffective(t *testing.T) {
	a := &OrderAuthority{Calendar: cm02SingleWindowCalendar{}}
	if _, err := a.executionWindow("ls", "kr", "KRX", "82", orderguard.New, testkit.MustRFC3339(t, "2026-09-11T16:30:00+09:00")); err != nil {
		t.Fatalf("pre-effective 82: %v", err)
	}
	if w, err := a.executionWindow("ls", "kr", "KRX", "82", orderguard.New, testkit.MustRFC3339(t, "2026-09-14T16:30:00+09:00")); err == nil {
		t.Fatalf("post-effective 82 admitted window=%+v", w)
	}
	if _, err := a.executionWindow("kis", "kr", "KRX", "41", orderguard.New, testkit.MustRFC3339(t, "2026-09-14T16:30:00+09:00")); err != nil {
		t.Fatalf("post-effective krx_aftermarket: %v", err)
	}
}

// KIS "22" 스톱지정가는 계약 require_venue=KRX 이므로 KRX 정규장 창에서만 허용한다.
func TestCM02KisStopLimitRequiresKRXVenue(t *testing.T) {
	at := testkit.MustRFC3339(t, "2026-09-14T10:00:00+09:00")
	a := &OrderAuthority{Calendar: n6Calendar{}}
	if _, err := a.executionWindow("kis", "kr", "KRX", "22", orderguard.New, at); err != nil {
		t.Fatalf("KRX 22: %v", err)
	}
	for _, venue := range []string{"NXT", "SOR"} {
		if w, err := a.executionWindow("kis", "kr", venue, "22", orderguard.New, at); err == nil {
			t.Fatalf("%s 22 admitted window=%+v", venue, w)
		}
	}
}
