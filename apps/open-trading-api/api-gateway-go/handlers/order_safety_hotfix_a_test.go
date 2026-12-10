package handlers

// L7 선행 주문 안전 핫픽스 A(A1~A4) 반례 회귀 시험. 각 시험은 수리를 빼면
// 실제로 실패하도록 그 시각·브로커 반례를 그대로 쓴다. 브로커 mock은 어떤
// 실주문도 보내지 않고 송신 0건을 단언한다.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kiwoom"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/toss"
)

func hotfixAAt(t *testing.T, instant string) time.Time {
	t.Helper()
	at, err := time.Parse(time.RFC3339, instant)
	if err != nil {
		t.Fatal(err)
	}
	return at
}

func hotfixAOrderServer(t *testing.T, orderReply string) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	var orders atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth2/token":
			fmt.Fprint(w, `{"return_code":0,"token":"fixture","access_token":"fixture","expires_in":3600}`)
			return
		case "/api/v1/accounts":
			fmt.Fprint(w, `{"result":[{"accountNo":"fixture","accountSeq":1,"accountType":"BROKERAGE"}]}`)
			return
		}
		orders.Add(1)
		fmt.Fprint(w, orderReply)
	}))
	t.Cleanup(server.Close)
	return server, &orders
}

func hotfixATossDeps(t *testing.T, at time.Time, url string) *Deps {
	t.Helper()
	client := toss.NewClient(&config.Config{
		TossProdAppKey: "fixture", TossProdSecretKey: "fixture", TossProdURL: url,
	})
	return &Deps{
		Toss: client,
		OrderAuthority: &OrderAuthority{
			Calendar: n6Calendar{},
			Now:      func() time.Time { return at },
			Membership: &NxtOrderMembership{snapshot: NxtMembershipSnapshot{
				MembershipAsOfTradingDate: "20260914",
				KSPComplete:               true,
				KSDComplete:               true,
				SnapshotRevision:          "hotfix-a",
				Codes:                     map[string]bool{"005930": true, "123456": false},
			}},
		},
	}
}

// A1: 알 수 없는 주문유형은 시장가로 조립하지 않는다. 키움·토스 모두 HTTP 400,
// mock 브로커 송신 0건이어야 한다.
func TestOrderSafetyHotfixARejectsUnknownOrderTypes(t *testing.T) {
	t.Setenv("WTS_LIVE_ORDERS_ENABLED", "true")
	at := hotfixAAt(t, "2026-09-14T10:00:00+09:00")
	server, orders := hotfixAOrderServer(t, `{"return_code":0,"ord_no":"1","result":{"orderId":"1"}}`)
	kiwoomDeps := &Deps{
		Kiwoom:         kiwoom.NewClient(&config.Config{KiwoomProdApp: "fixture", KiwoomProdSec: "fixture", KiwoomProdURL: server.URL}),
		OrderAuthority: &OrderAuthority{Calendar: n6Calendar{}, Now: func() time.Time { return at }},
	}
	tossDeps := hotfixATossDeps(t, at, server.URL)

	for _, provider := range []string{"kiwoom", "toss"} {
		for _, orderType := range []string{"", "lmit", "bogus"} {
			t.Run(provider+"/"+orderType, func(t *testing.T) {
				app := fiber.New()
				app.Post("/", func(c *fiber.Ctx) error {
					req := brokerOrderExecuteRequest{StockCode: "005930", Action: "BUY", OrderType: orderType, Price: 70000, Quantity: 1}
					var result fiber.Map
					var err error
					if provider == "kiwoom" {
						result, err = executeKiwoomOrder(c, kiwoomDeps, "prod", req)
					} else {
						result, err = executeTossOrder(c, tossDeps, "prod", req)
					}
					if err != nil {
						return formatBrokerErr(c, err)
					}
					return c.JSON(result)
				})
				before := orders.Load()
				resp, err := app.Test(httptest.NewRequest(http.MethodPost, "/", nil), testWaitLimitMS(t))
				if err != nil {
					t.Fatal(err)
				}
				defer resp.Body.Close()
				body := mustReadBody(t, resp.Body)
				if resp.StatusCode != fiber.StatusBadRequest || !strings.Contains(body, "invalid_order_type") {
					t.Fatalf("%s order_type=%q: HTTP %d body=%s", provider, orderType, resp.StatusCode, body)
				}
				if orders.Load() != before {
					t.Fatalf("%s order_type=%q sent to broker", provider, orderType)
				}
			})
		}
	}
}

// A1 정규화: 앞뒤 공백이 있는 알려진 유형(" MARKET ")은 거부하지 않는다.
// (키움은 MarketData가 없어 라우팅에서 막히지만 invalid_order_type은 아니다.)
func TestOrderSafetyHotfixANormalizesKnownOrderType(t *testing.T) {
	at := hotfixAAt(t, "2026-09-14T10:00:00+09:00")
	server, orders := hotfixAOrderServer(t, `{"return_code":0,"ord_no":"1"}`)
	d := &Deps{
		Kiwoom:         kiwoom.NewClient(&config.Config{KiwoomProdApp: "fixture", KiwoomProdSec: "fixture", KiwoomProdURL: server.URL}),
		OrderAuthority: &OrderAuthority{Calendar: n6Calendar{}, Now: func() time.Time { return at }},
	}
	app := fiber.New()
	app.Post("/", func(c *fiber.Ctx) error {
		req := brokerOrderExecuteRequest{StockCode: "005930", Action: "BUY", OrderType: c.Query("type"), Price: 70000, Quantity: 1}
		_, err := executeKiwoomOrder(c, d, "prod", req)
		if err == nil {
			return c.SendStatus(fiber.StatusOK)
		}
		return c.Status(fiber.StatusBadRequest).SendString(err.Error())
	})
	for _, orderType := range []string{"market", " MARKET "} {
		resp, err := app.Test(httptest.NewRequest(http.MethodPost, "/?type="+url.QueryEscape(orderType), nil), testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		body := mustReadBody(t, resp.Body)
		resp.Body.Close()
		if strings.Contains(body, "invalid_order_type") {
			t.Fatalf("known order type %q rejected as invalid: %s", orderType, body)
		}
	}
	if orders.Load() != 0 {
		t.Fatalf("routing-unavailable kiwoom sent %d orders", orders.Load())
	}
}

// A2: 서로 다른 축(KRX·NXT)의 창을 교차 병합하지 않는다. 15:29:59 SOR 주문은
// 15:30:00에 끝나야 하며 15:30:01에는 같은 창이 통과하면 안 된다.
func TestOrderSafetyHotfixASORWindowsDoNotCrossMerge(t *testing.T) {
	authority := &OrderAuthority{Calendar: n6Calendar{}}
	last := hotfixAAt(t, "2026-09-14T15:29:59+09:00")
	window, err := authority.executionWindow("toss", "kr", "SOR", "LIMIT", orderguard.New, last)
	if err != nil {
		t.Fatalf("15:29:59 SOR: %v", err)
	}
	want := hotfixAAt(t, "2026-09-14T15:30:00+09:00")
	if window.EndUTC != want.Unix() {
		t.Fatalf("SOR merged across axes: end=%s want=%s",
			time.Unix(window.EndUTC, 0).In(kstZone), want)
	}
	if window.Check(want.Add(time.Second)) == nil {
		t.Fatal("15:30:01 admitted by the 15:29:59 window")
	}
	// 동시 개장 구간은 보수적 교집합으로 좁힌다(기존 허용을 넓히지 않음).
	open := hotfixAAt(t, "2026-09-14T10:00:00+09:00")
	window, err = authority.executionWindow("toss", "kr", "SOR", "LIMIT", orderguard.New, open)
	if err != nil {
		t.Fatalf("10:00 SOR: %v", err)
	}
	if end := hotfixAAt(t, "2026-09-14T15:20:00+09:00"); window.EndUTC != end.Unix() {
		t.Fatalf("10:00 intersection end=%s want=%s",
			time.Unix(window.EndUTC, 0).In(kstZone), end)
	}
	if start := hotfixAAt(t, "2026-09-14T09:00:30+09:00"); window.StartUTC != start.Unix() {
		t.Fatalf("10:00 intersection start=%s want=%s",
			time.Unix(window.StartUTC, 0).In(kstZone), start)
	}
}

// A2: 토스 실행 창 축은 capability.AllowedVenues로 좁힌다. 15:29:59에는 KRX
// 단일 축으로 15:30:00에 끝나고, 15:35에는 허용 거래소가 없어 송신하지 않는다.
func TestOrderSafetyHotfixATossVenueAndWindow(t *testing.T) {
	at := hotfixAAt(t, "2026-09-14T15:29:59+09:00")
	d := hotfixATossDeps(t, at, "http://127.0.0.1:1")
	capability := d.OrderAuthority.Capability("toss", "prod", "kr", "005930", "BUY", "")
	venue := tossDomesticVenue(capability.AllowedVenues)
	if venue != "KRX" {
		t.Fatalf("15:29:59 allowed=%v venue=%s want KRX", capability.AllowedVenues, venue)
	}
	window, err := d.OrderAuthority.executionWindow("toss", "kr", venue, "LIMIT", orderguard.New, at)
	if err != nil {
		t.Fatalf("15:29:59 toss window: %v", err)
	}
	if end := hotfixAAt(t, "2026-09-14T15:30:00+09:00"); window.EndUTC != end.Unix() {
		t.Fatalf("toss 15:29:59 end=%s want=%s", time.Unix(window.EndUTC, 0).In(kstZone), end)
	}
	late := hotfixAAt(t, "2026-09-14T15:35:00+09:00")
	lateDeps := hotfixATossDeps(t, late, "http://127.0.0.1:1")
	if got := lateDeps.OrderAuthority.Capability("toss", "prod", "kr", "123456", "BUY", ""); len(got.AllowedVenues) != 0 {
		t.Fatalf("15:35 non-NXT symbol allowed=%v", got.AllowedVenues)
	}
}

func TestOrderSafetyHotfixATossUnitCases(t *testing.T) {
	for _, tc := range []struct {
		allowed []string
		want    string
	}{
		{[]string{"KRX"}, "KRX"},
		{[]string{"NXT"}, "NXT"},
		{[]string{"KRX", "NXT"}, "SOR"},
	} {
		if got := tossDomesticVenue(tc.allowed); got != tc.want {
			t.Fatalf("allowed=%v venue=%s want %s", tc.allowed, got, tc.want)
		}
	}
}

// A3: 미등록 브로커는 세션 정책을 검증할 수 없으므로 fail-closed, KIS는 유지.
func TestOrderSafetyHotfixAOverseasPolicyFailClosed(t *testing.T) {
	if policy := overseasPolicy("unknown", "regular"); policy.Enabled || policy.Verification != "blocked" {
		t.Fatalf("unknown broker must be blocked: %+v", policy)
	}
	if policy := overseasPolicy("kis", "regular"); !policy.Enabled || policy.Verification != "verified" {
		t.Fatalf("kis policy regressed: %+v", policy)
	}
}

// A3: 세션 종류와 실제 활성 창이 다르면 브로커 송신 0건으로 막는다.
//   - 키움 daytime-order @ 2026-09-14T04:00:01-04:00 (premarket)
//   - 토스 order(regular)   @ 2026-12-07T20:35:00-05:00 (daytime)
func TestOrderSafetyHotfixAOverseasSessionKindGate(t *testing.T) {
	t.Setenv("WTS_LIVE_ORDERS_ENABLED", "true")
	for _, tc := range []struct {
		name     string
		provider string
		route    string
		at       string
		body     map[string]any
	}{
		{
			name: "kiwoom-daytime-in-premarket", provider: "kiwoom", route: "daytime-order",
			at:   "2026-09-14T04:00:01-04:00",
			body: map[string]any{"PDNO": "AAPL", "OVRS_EXCG_CD": "NASD", "ORD_QTY": "1", "OVRS_ORD_UNPR": "200", "ord_dv": "buy", "session": "daytime"},
		},
		{
			name: "toss-regular-in-daytime", provider: "toss", route: "order",
			at:   "2026-12-07T20:35:00-05:00",
			body: map[string]any{"PDNO": "AAPL", "OVRS_EXCG_CD": "NASD", "ORD_QTY": "1", "OVRS_ORD_UNPR": "200", "ord_dv": "buy", "session": "regular"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, orders := hotfixAOrderServer(t, `{"return_code":0,"orderId":"1","result":{"orderId":"1"}}`)
			at := hotfixAAt(t, tc.at)
			d := &Deps{
				Kiwoom:         kiwoom.NewClient(&config.Config{KiwoomProdApp: "fixture", KiwoomProdSec: "fixture", KiwoomProdURL: server.URL}),
				Toss:           toss.NewClient(&config.Config{TossProdAppKey: "fixture", TossProdSecretKey: "fixture", TossProdURL: server.URL}),
				OrderAuthority: &OrderAuthority{Calendar: n6Calendar{}, Now: func() time.Time { return at }},
			}
			app := fiber.New()
			app.Post("/", func(c *fiber.Ctx) error {
				return handleOverseasBrokerOrder(c, d, brokerFor(tc.provider), tc.route)
			})
			raw, _ := json.Marshal(tc.body)
			req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(string(raw)))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Execution-Broker", tc.provider)
			req.Header.Set("X-Execution-Profile", "prod")
			req.Header.Set("X-Confirm-Live", "yes")
			resp, err := app.Test(req, testWaitLimitMS(t))
			if err != nil {
				t.Fatal(err)
			}
			body := mustReadBody(t, resp.Body)
			resp.Body.Close()
			if resp.StatusCode == fiber.StatusOK {
				t.Fatalf("%s admitted: HTTP %d body=%s", tc.name, resp.StatusCode, body)
			}
			if orders.Load() != 0 {
				t.Fatalf("%s sent to broker", tc.name)
			}
		})
	}
}
