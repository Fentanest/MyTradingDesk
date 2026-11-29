package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kis"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kiwoom"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/toss"
)

// All external services are loopback mocks; the HTTP handlers, calendar
// projection and concrete broker request builders are the production functions.
func TestDegateBrokerHTTPAdmissionAndPhysicalSends(t *testing.T) {
	t.Setenv("WTS_LIVE_ORDERS_ENABLED", "true")
	for _, provider := range []string{"ls", "kiwoom", "toss"} {
		cases := []string{"open", "closed", "holiday", "unknown"}
		if provider != "toss" {
			cases = append(cases, "unsupported")
		}
		for _, scenario := range cases {
			t.Run(provider+"/"+scenario, func(t *testing.T) {
				var d *Deps
				var app *fiber.App
				var lsSend *n6Transport
				now := new(time.Time)
				if provider == "ls" {
					d, app, lsSend, now = n6Harness(t)
				} else {
					d = &Deps{DataRoot: t.TempDir(), Auth: auth.NewManager(&config.Config{})}
					d.OrderAuthority = &OrderAuthority{Now: func() time.Time { return *now }, Membership: &NxtOrderMembership{snapshot: NxtMembershipSnapshot{MembershipAsOfTradingDate: "20260914", KSPComplete: true, KSDComplete: true, SnapshotRevision: "fixture", Codes: map[string]bool{"005930": true}}}}
					app = fiber.New()
					attachTrustedInputFixture(app, d)
					RegisterOrders(app.Group("/api/domestic-stock/order"), d)
				}
				*now = time.Date(2026, 9, 14, 17, 0, 0, 0, kstZone)
				if scenario == "closed" {
					*now = now.Add(4 * time.Hour)
				}
				if scenario == "holiday" {
					*now = time.Date(2026, 9, 14, 10, 0, 0, 0, kstZone)
				}
				d.OrderAuthority.Membership.snapshot.MembershipAsOfTradingDate = "20260914"
				states := map[string]string{"krx": "KnownClosed", "nxt": "KnownOpen"}
				if scenario == "unsupported" {
					states["krx"] = "KnownOpen"
				}
				if scenario == "holiday" {
					states["nxt"] = "KnownClosed"
				}
				if scenario == "unknown" {
					states["krx"], states["nxt"] = "Unknown", "Unknown"
				}
				d.OrderAuthority.Calendar = n6Calendar{state: states}
				catalog := filepath.Join(d.DataRoot, "shared/catalog/kr/symbols.json")
				if err := os.MkdirAll(filepath.Dir(catalog), 0755); err != nil {
					t.Fatal(err)
				}
				catalogRaw, _ := json.Marshal([]Symbol{{Code: "005930", Market: "KOSPI", ETFGubun: "0", SecurityGroup: "01"}})
				if err := os.WriteFile(catalog, catalogRaw, 0600); err != nil {
					t.Fatal(err)
				}
				var sends atomic.Int64
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					switch r.URL.Path {
					case "/oauth2/token":
						w.Write([]byte(`{"return_code":0,"token":"fixture","access_token":"fixture","expires_in":3600}`))
					case "/api/v1/accounts":
						w.Write([]byte(`{"result":[{"accountNo":"fixture","accountSeq":1,"accountType":"BROKERAGE"}]}`))
					case "/api/dostk/ordr", "/api/v1/orders":
						sends.Add(1)
						var body map[string]any
						if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
							t.Error(err)
						}
						if provider == "toss" && (body["orderType"] != "MARKET" || body["quantity"] != "1") {
							t.Errorf("toss wire=%v", body)
						}
						if provider == "kiwoom" && (body["dmst_stex_tp"] != "NXT" || body["ord_qty"] != "1" || body["trde_tp"] != "0") {
							t.Errorf("kiwoom wire=%v", body)
						}
						w.Write([]byte(`{"return_code":0,"ord_no":"0000017","result":{"orderId":"mock"}}`))
					default:
						t.Errorf("unexpected upstream path %s", r.URL.Path)
						w.WriteHeader(500)
					}
				}))
				defer upstream.Close()
				if provider == "kiwoom" {
					d.Kiwoom = kiwoom.NewClient(&config.Config{KiwoomProdApp: "fixture", KiwoomProdSec: "fixture", KiwoomProdURL: upstream.URL})
					d.Kiwoom.OrderGuard.Clock = n18OrderTestClock{now: d.OrderAuthority.now()}
				}
				if provider == "toss" {
					d.Toss = toss.NewClient(&config.Config{TossProdAppKey: "fixture", TossProdSecretKey: "fixture", TossProdURL: upstream.URL})
					d.Toss.OrderGuard.Clock = n18OrderTestClock{now: d.OrderAuthority.now()}
				}
				if scenario != "unknown" {
					krx, nxt := "closed", "after"
					if scenario == "closed" || scenario == "holiday" {
						nxt = "closed"
					}
					if scenario == "unsupported" {
						krx = "krx_aftermarket"
					}
					raw, _ := json.Marshal(map[string]any{"krx_phase": krx, "nxt_phase": nxt, "is_trading_day": scenario != "holiday", "tradeable": scenario != "closed" && scenario != "holiday"})
					d.MarketData = f2Bus(t, map[string][]string{"md:session": {string(raw)}})
				}
				venue, kind := "NXT", "limit"
				if scenario == "unsupported" {
					venue = "KRX"
				}
				if provider == "toss" {
					kind = "market"
				}
				payload := map[string]any{"stock_code": "005930", "action": "BUY", "order_type": kind, "quantity": 1, "price": 70000, "venue": venue}
				count := func() int64 {
					if provider == "ls" {
						return lsSend.calls.Load()
					}
					return sends.Load()
				}
				if scenario == "open" {
					raw, _ := json.Marshal(payload)
					req := httptest.NewRequest("POST", "/api/domestic-stock/order/execute-prepared", bytes.NewReader(raw))
					req.Header.Set("Content-Type", "application/json")
					req.Header.Set("X-Execution-Broker", provider)
					// Reach consent validation through the trusted fixture boundary.
					// Consent assertions also remain in n18_a1f_compat_test.go and orders_test.go.
					req.Header.Set("X-Unit-Trusted-Input", "yes")
					resp, err := app.Test(req, testWaitLimitMS(t))
					if err != nil {
						t.Fatal(err)
					}
					resp.Body.Close()
					if resp.StatusCode != 403 || count() != 0 {
						t.Fatalf("consent status=%d sends=%d", resp.StatusCode, count())
					}
				}
				status, body := n6Request(t, app, "/api/domestic-stock/order/execute-prepared", provider, payload)
				want := int64(0)
				if scenario == "open" {
					want = 1
				}
				if count() != want || (want == 1 && status != 200) || (want == 0 && status == 200) {
					t.Fatalf("status=%d sends=%d want=%d body=%s", status, count(), want, body)
				}
				if want == 0 {
					reason := "venue_unavailable_for_symbol"
					if provider == "kiwoom" {
						switch scenario {
						case "closed":
							reason = "장 마감 — 키움 주문 불가"
						case "holiday":
							reason = "휴장일 — 키움 주문 불가"
						case "unknown":
							reason = "실시간 세션 상태를 확인할 수 없어 키움 주문을 차단했습니다"
						case "unsupported":
							reason = "kiwoom_aftermarket_order_code_unconfirmed"
						}
					}
					if provider == "ls" && scenario == "unsupported" {
						reason = "ls_aftermarket_ordptncode_unconfirmed"
					}
					if !strings.Contains(string(body), reason) {
						t.Fatalf("lost reason %q: %s", reason, body)
					}
				}
				t.Logf("%s/%s mock_sends=%d status=%d", provider, scenario, count(), status)
			})
		}
	}
}

func TestDegateTossCancelAndOverseasCalendar(t *testing.T) {
	t.Setenv("WTS_LIVE_ORDERS_ENABLED", "true")
	for _, tc := range []struct {
		name, at, session string
		want              int64
	}{
		{"open", "2026-09-14T14:00:00Z", "regular", 1},
		{"premarket", "2026-09-14T12:00:00Z", "premarket", 1},
		{"daytime", "2026-09-14T02:00:00Z", "daytime", 1},
		{"after", "2026-09-14T22:00:00Z", "after", 1},
		// R57-22: the physical send changes at both 20:00 ET weekend edges.
		{"friday_1959_ET_open", "2026-09-18T23:59:00Z", "after", 1},
		{"friday_2000_ET_closed", "2026-09-19T00:00:00Z", "regular", 0},
		{"sunday_1959_ET_closed", "2026-09-20T23:59:00Z", "regular", 0},
		{"sunday_2000_ET_open", "2026-09-21T00:00:00Z", "daytime", 1},
		{"closed", "2026-09-19T14:00:00Z", "regular", 0},
		{"holiday", "2026-09-14T14:00:00Z", "regular", 0},
		{"unknown", "2026-09-14T14:00:00Z", "regular", 0},
		{"cancel", "2026-09-14T14:00:00Z", "regular", 1},
	} {
		scenario := tc.name
		t.Run(scenario, func(t *testing.T) {
			var sends atomic.Int64
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/oauth2/token":
					w.Write([]byte(`{"access_token":"fixture","expires_in":3600}`))
				case "/api/v1/accounts":
					w.Write([]byte(`{"result":[{"accountNo":"fixture","accountSeq":1,"accountType":"BROKERAGE"}]}`))
				default:
					sends.Add(1)
					w.Write([]byte(`{"result":{"orderId":"mock"}}`))
				}
			}))
			defer upstream.Close()
			now, _ := time.Parse(time.RFC3339, tc.at)
			state := "KnownOpen"
			if scenario == "holiday" || scenario == "cancel" {
				state = "KnownClosed"
			}
			if scenario == "unknown" {
				state = "Unknown"
			}
			d := &Deps{DataRoot: t.TempDir(), Toss: toss.NewClient(&config.Config{TossProdAppKey: "fixture", TossProdSecretKey: "fixture", TossProdURL: upstream.URL}), OrderAuthority: &OrderAuthority{Calendar: n6Calendar{state: map[string]string{"krx": state, "nxt": state, "regular": state}}, Now: func() time.Time { return now }}}
			d.Toss.OrderGuard.Clock = n18OrderTestClock{now: now}
			app := fiber.New()
			RegisterOrders(app.Group("/domestic"), d)
			RegisterOverseasStockOrderGenerated(app.Group("/us"), d)
			path := "/us/order"
			body := map[string]any{"PDNO": "AAPL", "OVRS_EXCG_CD": "NAS", "ORD_QTY": "1", "OVRS_ORD_UNPR": "100", "ord_dv": "buy", "session": tc.session}
			if scenario == "cancel" {
				path = "/domestic/cancel"
				body = map[string]any{"order_no": "mock"}
			}
			status, raw := n6Request(t, app, path, "toss", body)
			want := tc.want
			if sends.Load() != want || (want == 1 && status != 200) || (want == 0 && !bytes.Contains(raw, []byte("session_unavailable"))) {
				t.Fatalf("status=%d sends=%d body=%s", status, sends.Load(), raw)
			}
			t.Logf("toss/%s mock_sends=%d", scenario, sends.Load())
		})
	}
}

func TestDegateKISReservationAndVPSBoundary(t *testing.T) {
	t.Setenv("WTS_LIVE_ORDERS_ENABLED", "true")
	var reserve atomic.Int64
	var physical atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		physical.Add(1)
		if r.URL.Path == "/oauth2/tokenP" {
			json.NewEncoder(w).Encode(map[string]any{"access_token": "fixture", "access_token_token_expired": time.Now().In(kstZone).Add(time.Hour).Format("2006-01-02 15:04:05")})
			return
		}
		if r.URL.Path != "/api/orders/proxy" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		var v map[string]any
		json.NewDecoder(r.Body).Decode(&v)
		if v["api_url"] != "/uapi/domestic-stock/v1/trading/order-resv" {
			t.Errorf("reservation wire=%v", v)
		}
		reserve.Add(1)
		w.Write([]byte(`{"status":"success","data":{"order_id":"mock-reservation"}}`))
	}))
	defer server.Close()
	cfg := &config.Config{MyApp: "fixture", MySec: "fixture", ProdUrl: server.URL}
	d := &Deps{DataRoot: t.TempDir(), RustEngine: server.URL, Auth: auth.NewManager(cfg), OrderAuthority: &OrderAuthority{Now: func() time.Time { return time.Date(2026, 9, 14, 17, 0, 0, 0, kstZone) }}}
	app := fiber.New()
	RegisterOrders(app.Group("/orders"), d)
	status, body := n6Request(t, app, "/orders/order-resv", "kis", map[string]any{"PDNO": "005930", "ORD_QTY": "1", "ORD_UNPR": "70000", "ORD_DVSN": "00"})
	if status != 200 || reserve.Load() != 1 || !bytes.Contains(body, []byte("mock-reservation")) {
		t.Fatalf("reservation status=%d sends=%d body=%s", status, reserve.Load(), body)
	}
	t.Logf("kis evening reservation forwarding=%d (existing acceptance, no current-session requirement)", reserve.Load())
	// N1 facts only: collection admission no longer checks mode, but credential
	// selection still rejects vps before tokenP or any broker transport.
	client := kis.NewClient(auth.NewManager(cfg))
	before := physical.Load()
	_, err := client.Call(auth.WithKISOrigin(context.Background(), "history_cache"), "", "vps", "GET", "/uapi/domestic-stock/v1/quotations/inquire-daily-itemchartprice", "FHKST03010100", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "only prod") || physical.Load() != before {
		t.Fatalf("vps err=%v physical requests=%d", err, physical.Load())
	}
}
