package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kiwoom"
)

type sweepClock struct{ at time.Time }

func (c sweepClock) Wall() time.Time     { return c.at }
func (c sweepClock) Mono() time.Duration { return 0 }

// The original NXT order survives both the closed market and midnight. Only
// local synthetic transports receive cancellation/amendment bodies.
func TestSWP2KiwoomOriginalExchangeCancelModify(t *testing.T) {
	for _, modify := range []bool{false, true} {
		t.Run(fmt.Sprint(modify), func(t *testing.T) {
			venue := "2"
			sent := []map[string]any{}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/oauth2/token":
					fmt.Fprint(w, `{"return_code":0,"token":"fixture","expires_in":86400}`)
				case "/api/dostk/acnt":
					fmt.Fprintf(w, `{"return_code":0,"oso":[{"ord_no":"123","stk_cd":"005930","oso_qty":"2","ord_qty":"2","ord_pric":"1000","cntr_qty":"0","stex_tp":%q,"trde_tp":"지정가"}]}`, venue)
				case "/api/dostk/ordr":
					var body map[string]any
					json.NewDecoder(r.Body).Decode(&body)
					sent = append(sent, body)
					fmt.Fprint(w, `{"return_code":0,"ord_no":"0000124"}`)
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
				}
			}))
			defer server.Close()
			client := kiwoom.NewClient(&config.Config{KiwoomProdApp: "fixture", KiwoomProdSec: "fixture", KiwoomProdURL: server.URL})
			at := time.Date(2026, 10, 20, 23, 59, 0, 0, time.FixedZone("KST", 9*3600))
			// Venue inheritance remains required for amendments inside an open session;
			// cancellations independently retain the original midnight control.
			if modify {
				at = time.Date(2026, 10, 20, 10, 0, 0, 0, time.FixedZone("KST", 9*3600))
			}
			client.OrderGuard = &orderguard.Gate{Policy: orderguard.DefaultPolicy(), Clock: sweepClock{at}}
			d := &Deps{Kiwoom: client, OrderAuthority: &OrderAuthority{Calendar: n6Calendar{}, Now: func() time.Time { return at }}}
			app := fiber.New()
			app.Get("/", func(c *fiber.Ctx) error {
				out, err := cancelKiwoomOrder(c, d, "prod", brokerOrderCancelRequest{OrderNo: "123", StockCode: "005930", Qty: 1, Price: 100, IsModify: modify})
				if err != nil {
					return errJSON(c, 502, err.Error())
				}
				return c.JSON(out)
			})
			for _, v := range []string{"2", "1"} {
				venue = v
				status, body := sweepResponse(t, app, "/")
				want := "NXT"
				if v == "1" {
					want = "KRX"
				}
				if status != 200 || len(sent) == 0 || sent[len(sent)-1]["dmst_stex_tp"] != want {
					t.Fatalf("original venue=%s status=%d body=%v sent=%v", want, status, body, sent)
				}
				at = at.Add(2 * time.Minute)
				client.OrderGuard.Clock = sweepClock{at}
			}
			venue = ""
			status, _ := sweepResponse(t, app, "/")
			if status != 502 || len(sent) != 2 {
				t.Fatalf("unknown original venue was sent: status=%d sent=%v", status, sent)
			}
		})
	}
}

func TestSWP2LatePartialFailureKeepsNewCompleteCache(t *testing.T) {
	var reads atomic.Int32
	entered, release := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/token" {
			fmt.Fprint(w, `{"return_code":0,"token":"fixture","expires_in":86400}`)
			return
		}
		switch reads.Add(1) {
		case 1:
			w.Header().Set("cont-yn", "Y")
			w.Header().Set("next-key", "P1")
			fmt.Fprint(w, `{"return_code":0,"oso":[{"ord_no":"old","oso_qty":"1","ord_qty":"1","ord_pric":"1000","cntr_qty":"0"}]}`)
		case 2:
			close(entered)
			<-release
			fmt.Fprint(w, `{"return_code":999,"return_msg":"fixture failure"}`)
		default:
			fmt.Fprint(w, `{"return_code":0,"oso":[{"ord_no":"new","oso_qty":"2","ord_qty":"2","ord_pric":"1000","cntr_qty":"0"}]}`)
		}
	}))
	defer server.Close()
	d := &Deps{Kiwoom: kiwoom.NewClient(&config.Config{KiwoomProdApp: "fixture", KiwoomProdSec: "fixture", KiwoomProdURL: server.URL})}
	app := fiber.New()
	app.Get("/", func(c *fiber.Ctx) error { return kiwoomPending(c, d, "prod") })
	type result struct {
		status int
		body   map[string]any
	}
	done := make(chan result, 1)
	go func() {
		status, body := sweepResponse(t, app, "/")
		done <- result{status, body}
	}()
	select {
	case <-entered:
	case <-time.After(testWaitLimit(t)):
		close(release)
		t.Fatal("second page was not requested")
	}
	status, body := sweepResponse(t, app, "/")
	close(release)
	if status != 200 {
		t.Fatalf("new request failed: %v", body)
	}
	old := <-done
	if old.status != 502 || old.body["stale"] != true || old.body["status"] != "error" {
		t.Fatalf("late failure became success: %+v", old)
	}
	status, body = sweepResponse(t, app, "/")
	rows := asArray(asMap(body["data"])["orders"])
	if status != 200 || len(rows) != 1 || asMap(rows[0])["order_no"] != "new" || reads.Load() != 3 {
		t.Fatalf("late partial overwrote complete cache: %v", body)
	}
}

// SW-INT1-F2 B2: a missing/blank original order is a pre-send failure; the common
// error envelope must classify it as a 400 invalid_request, not result_indeterminate.
func TestSWINT1KiwoomOriginalOrderMissingIsPreflight400(t *testing.T) {
	for _, oso := range []string{`[]`, `[{"ord_no":"123","stk_cd":"005930","oso_qty":"2","ord_qty":"2","ord_pric":"1000","cntr_qty":"0","stex_tp":""}]`} {
		var ordr atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/oauth2/token":
				fmt.Fprint(w, `{"return_code":0,"token":"fixture","expires_in":86400}`)
			case "/api/dostk/acnt":
				fmt.Fprintf(w, `{"return_code":0,"oso":%s}`, oso)
			default:
				ordr.Add(1)
			}
		}))
		client := kiwoom.NewClient(&config.Config{KiwoomProdApp: "fixture", KiwoomProdSec: "fixture", KiwoomProdURL: server.URL})
		at := time.Date(2026, 10, 20, 11, 0, 0, 0, time.FixedZone("KST", 9*3600))
		client.OrderGuard = &orderguard.Gate{Policy: orderguard.DefaultPolicy(), Clock: sweepClock{at}}
		d := &Deps{Kiwoom: client, OrderAuthority: &OrderAuthority{Calendar: n6Calendar{}, Now: func() time.Time { return at }}}
		app := fiber.New()
		app.Get("/", func(c *fiber.Ctx) error {
			_, err := cancelKiwoomOrder(c, d, "prod", brokerOrderCancelRequest{OrderNo: "123", StockCode: "005930", Qty: 1})
			return formatBrokerErr(c, err)
		})
		status, body := sweepResponse(t, app, "/")
		server.Close()
		if status != 400 || body["error_code"] != "invalid_request" || ordr.Load() != 0 {
			t.Fatalf("oso=%s status=%d body=%v order calls=%d", oso, status, body, ordr.Load())
		}
	}
}

func TestKiwoomCancelModifyQtyZeroAllowedNegativeRejected(t *testing.T) {
	for _, modify := range []bool{false, true} {
		_, err := cancelKiwoomOrder(nil, &Deps{}, "prod", brokerOrderCancelRequest{OrderNo: "1", StockCode: "005930", Qty: -1, IsModify: modify})
		var fe *fiber.Error
		if !errors.As(err, &fe) || fe.Code != 400 || !strings.Contains(fe.Message, "qty must be 0 or a positive integer") {
			t.Fatalf("modify=%v negative qty must be rejected, got %v", modify, err)
		}
	}
	// qty 0 (= whole remainder per kt10002/kt10003) must pass the quantity guard.
	_, err := cancelKiwoomOrder(nil, &Deps{}, "prod", brokerOrderCancelRequest{OrderNo: "1", StockCode: "005930", Qty: 0})
	var fe *fiber.Error
	if errors.As(err, &fe) && strings.Contains(fe.Message, "qty must be") {
		t.Fatalf("qty 0 must not be rejected by the quantity guard: %v", err)
	}
}
