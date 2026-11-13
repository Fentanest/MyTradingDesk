package handlers

import (
	"encoding/json"
	"fmt"
	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kiwoom"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/toss"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestOrderReviewUSCancelOutsideSession(t *testing.T) {
	t.Setenv("WTS_LIVE_ORDERS_ENABLED", "true")
	for _, provider := range []string{"kiwoom", "ls", "toss"} {
		for _, instant := range []string{"2026-09-19T12:00:00-04:00", "2026-09-14T20:30:00-04:00"} {
			t.Run(provider+instant, func(t *testing.T) {
				at, _ := time.Parse(time.RFC3339, instant)
				var posts atomic.Int64
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					switch r.URL.Path {
					case "/oauth2/token":
						fmt.Fprint(w, `{"return_code":0,"token":"fixture","access_token":"fixture","expires_in":3600}`)
					case "/api/v1/accounts":
						fmt.Fprint(w, `{"result":[{"accountNo":"fixture","accountSeq":1,"accountType":"BROKERAGE"}]}`)
					default:
						posts.Add(1)
						fmt.Fprint(w, `{"return_code":0,"ord_no":"000000017","result":{"orderId":"fixture"}}`)
					}
				}))
				defer server.Close()
				d := &Deps{OrderAuthority: &OrderAuthority{Calendar: n6Calendar{}, Now: func() time.Time { return at }}}
				count := posts.Load
				switch provider {
				case "kiwoom":
					d.Kiwoom = kiwoom.NewClient(&config.Config{KiwoomProdApp: "fixture", KiwoomProdSec: "fixture", KiwoomProdURL: server.URL})
					d.Kiwoom.OrderGuard.Clock = sweepClock{at}
				case "toss":
					d.Toss = toss.NewClient(&config.Config{TossProdAppKey: "fixture", TossProdSecretKey: "fixture", TossProdURL: server.URL})
					d.Toss.OrderGuard.Clock = sweepClock{at}
				case "ls":
					var transport *n6Transport
					d, _, transport, _ = n6Harness(t)
					d.OrderAuthority.Now = func() time.Time { return at }
					count = transport.calls.Load
				}
				app := fiber.New()
				app.Post("/", func(c *fiber.Ctx) error {
					return handleOverseasBrokerOrder(c, d, brokerFor(provider), "daytime-order-rvsecncl")
				})
				status, body := n6Request(t, app, "/", provider, map[string]any{"PDNO": "AAPL", "OVRS_EXCG_CD": "NASD", "ORGN_ODNO": "123", "RVSE_CNCL_DVSN_CD": "02", "ORD_QTY": "1", "session": "daytime"})
				if status != 200 || count() != 1 {
					t.Fatalf("status=%d physical/fake-coordinator sends=%d want1 body=%s", status, count(), body)
				}

			})
		}
	}
}

func TestOrderReviewKiwoomAllOriginalRevisionKinds(t *testing.T) {
	labels := []string{"보통", "시장가", "조건부지정가", "최유리지정가", "최우선지정가", "보통(IOC)", "시장가(IOC)", "최유리(IOC)", "보통(FOK)", "시장가(FOK)", "최유리(FOK)", "스톱지정가", "중간가", "중간가(IOC)", "중간가(FOK)", "보통(GTP)", "최유리(GTP)", "최우선(GTP)", "장시작전시간외", "장마감후시간외", "unverified"}
	for _, label := range labels {
		t.Run(label, func(t *testing.T) {
			at := time.Date(2026, 9, 14, 10, 0, 0, 0, kstZone)
			venue := "1"
			kind := kiwoomOriginalOrderKind(label)
			if kind == "40" || kind == "46" || kind == "47" {
				at = time.Date(2026, 9, 14, 8, 35, 0, 0, kstZone)
				venue = "2"
			}
			if kind == "61" {
				at = time.Date(2026, 9, 14, 8, 35, 0, 0, kstZone)
			}
			if kind == "81" {
				at = time.Date(2026, 9, 14, 15, 45, 0, 0, kstZone)
			}
			var posts atomic.Int64
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/oauth2/token":
					fmt.Fprint(w, `{"return_code":0,"token":"fixture","expires_in":3600}`)
				case "/api/dostk/acnt":
					fmt.Fprintf(w, `{"return_code":0,"oso":[{"ord_no":"123","stk_cd":"005930","oso_qty":"1","stex_tp":%q,"trde_tp":%q}]}`, venue, label)
				case "/api/dostk/ordr":
					posts.Add(1)
					var body map[string]any
					json.NewDecoder(r.Body).Decode(&body)
					if r.Header.Get("api-id") != "kt10002" || body["orig_ord_no"] != "123" || body["trde_tp"] != nil {
						t.Errorf("revision must inherit original: header=%s body=%v", r.Header.Get("api-id"), body)
					}
					fmt.Fprint(w, `{"return_code":0,"ord_no":"0000124"}`)
				default:
					t.Errorf("unexpected %s", r.URL.Path)
				}
			}))
			defer server.Close()
			client := kiwoom.NewClient(&config.Config{KiwoomProdApp: "fixture", KiwoomProdSec: "fixture", KiwoomProdURL: server.URL})
			client.OrderGuard.Clock = sweepClock{at}
			d := &Deps{Kiwoom: client, OrderAuthority: &OrderAuthority{Calendar: n6Calendar{}, Now: func() time.Time { return at }}}
			app := fiber.New()
			app.Post("/", func(c *fiber.Ctx) error {
				v, err := cancelKiwoomOrder(c, d, "prod", brokerOrderCancelRequest{OrderNo: "123", StockCode: "005930", Qty: 1, Price: 100, IsModify: true})
				if err != nil {
					return errJSON(c, 422, err.Error())
				}
				return c.JSON(v)
			})
			resp, err := app.Test(httptest.NewRequest("POST", "/", nil), -1)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			want := int64(1)
			if label == "unverified" {
				want = 0
			}
			if posts.Load() != want || (want == 1 && resp.StatusCode != 200) {
				data, _ := io.ReadAll(resp.Body)
				t.Fatalf("type=%s kind=%s status=%d sends=%d want%d body=%s", label, kind, resp.StatusCode, posts.Load(), want, data)
			}
		})
	}
}

func TestOrderInputCleanupRetainsUnsafeAndFreshEvidence(t *testing.T) {
	root := t.TempDir()
	now := int64(10000)
	for _, tc := range []struct {
		name, phase, body string
		until             int64
		remove            bool
	}{
		{"expired-success", "complete", `{"status":"success"}`, now - 121, true},
		{"expired-no-send", "complete", `{"sent":false}`, now - 121, true},
		{"expired-rejected", "complete", `{"sent":true,"outcome":"rejected","error_code":"upstream_rejected"}`, now - 121, true},
		{"fresh", "complete", `{"status":"success"}`, now + 60, false},
		{"grace-boundary", "complete", `{"status":"success"}`, now - 60, false},
		{"claimed", "claimed", `{"status":"success"}`, now - 121, false},
		{"incomplete", "complete", `{`, now - 121, false},
		{"unknown", "complete", `{"outcome":"outcome_unknown","sent":null}`, now - 121, false},
		{"legacy", "complete", `{"status":"success"}`, 0, false},
	} {
		path := filepath.Join(root, orderguard.Digest([]byte(tc.name))+".json")
		raw, _ := json.Marshal(orderInputRecord{Digest: orderguard.Digest([]byte(tc.name)), Phase: tc.phase, Status: 200, Body: []byte(tc.body), RetainThrough: tc.until})
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
		if err := pruneInputRecords(root, now); err != nil {
			t.Fatal(err)
		}
		_, err := os.Stat(path)
		if os.IsNotExist(err) != tc.remove {
			t.Fatalf("%s removed=%v want%v", tc.name, os.IsNotExist(err), tc.remove)
		}
	}
}

func TestKiwoomConfirmedTokenRejectionIsNotNoSendOrUnknown(t *testing.T) {
	open := time.Date(2026, 9, 14, 19, 59, 59, 0, kstZone)
	clock := &inputClock{now: open}
	var posts, tokens atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/token" {
			tokens.Add(1)
			fmt.Fprint(w, `{"return_code":0,"token":"fixture","expires_in":3600}`)
			return
		}
		posts.Add(1)
		clock.set(open.Add(2 * time.Second))
		fmt.Fprint(w, `{"return_code":8005,"return_msg":"Token이 유효하지 않습니다"}`)
	}))
	defer server.Close()
	client := kiwoom.NewClient(&config.Config{KiwoomProdApp: "fixture", KiwoomProdSec: "fixture", KiwoomProdURL: server.URL})
	client.OrderGuard.Clock = clock
	app := fiber.New()
	app.Post("/", func(c *fiber.Ctx) error {
		ctx := orderguard.WithExecutionWindow(c.UserContext(), orderguard.ExecutionWindow{StartUTC: open.Add(-time.Hour).Unix(), EndUTC: open.Add(time.Second).Unix()})
		_, _, err := client.Call(ctx, "prod", "/api/dostk/ordr", "kt10000", map[string]any{"stk_cd": "005930", "ord_qty": "1", "ord_uv": "100", "trde_tp": "0", "dmst_stex_tp": "NXT"})
		if err == nil {
			return c.SendStatus(500)
		}
		return formatBrokerErr(c, err)
	})
	resp, err := app.Test(httptest.NewRequest("POST", "/", nil), -1)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body map[string]any
	json.NewDecoder(resp.Body).Decode(&body)
	if resp.StatusCode != 422 || body["error_code"] != "upstream_rejected" || body["sent"] != true || body["outcome"] != "rejected" || posts.Load() != 1 || tokens.Load() != 2 {
		t.Fatalf("status%d body=%v posts%d tokens%d", resp.StatusCode, body, posts.Load(), tokens.Load())
	}
}
