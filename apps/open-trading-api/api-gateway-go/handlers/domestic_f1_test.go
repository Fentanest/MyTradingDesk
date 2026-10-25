package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kis"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kiwoom"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/toss"
)

func TestSWP2F1KISAllVenues(t *testing.T) {
	for _, kind := range []string{"pending", "history"} {
		t.Run(kind, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/oauth2/tokenP" {
					fmt.Fprintf(w, `{"access_token":"fixture","access_token_token_expired":%q}`, time.Now().In(time.FixedZone("KST", 32400)).Add(time.Hour).Format("2006-01-02 15:04:05"))
					return
				}
				if r.Header.Get("tr_id") != "TTTC0081R" {
					t.Error("old TR")
				}
				w.Header().Set("tr_cont", "D")
				rows := `[{"odno":"1","pdno":"005930","rmn_qty":"2","ord_qty":"2","ord_unpr":"1000","tot_ccld_qty":"0","avg_prvs":"0","tot_ccld_amt":"0"}]`
				if r.URL.Query().Get("EXCG_ID_DVSN_CD") == "ALL" {
					rows = `[{"odno":"1","pdno":"005930","rmn_qty":"2","ord_qty":"2","ord_unpr":"1000","tot_ccld_qty":"0","avg_prvs":"0","tot_ccld_amt":"0"},{"odno":"2","pdno":"000660","rmn_qty":"1","ord_qty":"1","ord_unpr":"1000","tot_ccld_qty":"0","avg_prvs":"0","tot_ccld_amt":"0"}]`
				}
				fmt.Fprintf(w, `{"rt_cd":"0","output1":%s}`, rows)
			}))
			defer server.Close()
			manager := auth.NewManager(&config.Config{MyApp: "fixture", MySec: "fixture", MyAcctStock: "12345678", MyProd: "01", ProdUrl: server.URL})
			d := &Deps{Auth: manager, KIS: kis.NewClient(manager)}
			app := fiber.New()
			app.Get("/", func(c *fiber.Ctx) error {
				if kind == "pending" {
					return (kisBroker{}).Pending(c, d, "prod")
				}
				return (kisBroker{}).History(c, d, "prod")
			})
			status, body := sweepResponse(t, app, "/")
			if status != 200 || len(asArray(asMap(body["data"])["orders"])) != 2 {
				t.Fatalf("NXT/SOR order excluded: %d %v", status, body)
			}
		})
	}
	if kisDailyCcldParams("fixture", "01", "20261020", "20261020", "02")["EXCG_ID_DVSN_CD"] != "ALL" {
		t.Fatal("default must query all exchanges")
	}
}

func TestSWP2F1FailedReadPreservesStaleAsError(t *testing.T) {
	for _, kind := range []string{"toss-buyable", "toss-pending", "toss-history-open", "toss-history-closed", "toss-account", "kis-buyable"} {
		t.Run(kind, func(t *testing.T) {
			failed := false
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/oauth2/token":
					fmt.Fprint(w, `{"access_token":"fixture","expires_in":3600}`)
					return
				case "/oauth2/tokenP":
					fmt.Fprintf(w, `{"access_token":"fixture","access_token_token_expired":%q}`, time.Now().In(time.FixedZone("KST", 32400)).Add(time.Hour).Format("2006-01-02 15:04:05"))
					return
				case "/api/v1/accounts":
					fmt.Fprint(w, `{"result":[{"accountNo":"fixture","accountSeq":1}]}`)
					return
				}
				failThis := failed
				if kind == "toss-history-closed" && r.URL.Query().Get("status") == "OPEN" {
					failThis = false
				}
				if failThis {
					if strings.HasPrefix(kind, "kis") {
						fmt.Fprint(w, `{"rt_cd":"1","msg_cd":"APBK0952","msg1":"private upstream detail"}`)
					} else {
						fmt.Fprint(w, `{"error":{"code":"LOOKUP_FAILED","message":"private upstream detail"}}`)
					}
					return
				}
				switch r.URL.Path {
				case "/api/v1/orders":
					fmt.Fprint(w, `{"result":{"orders":[],"hasNext":false}}`)
				case "/api/v1/holdings":
					fmt.Fprint(w, `{"result":{"items":[],"marketValue":{"amount":"240"}}}`)
				case "/api/v1/buying-power":
					fmt.Fprint(w, `{"result":{"currency":"KRW","cashBuyingPower":"1000"}}`)
				default:
					fmt.Fprint(w, `{"rt_cd":"0","output":{"ord_psbl_cash":"1000","max_buy_qty":"2"}}`)
				}
			}))
			defer server.Close()
			cfg := &config.Config{MyApp: "fixture", MySec: "fixture", MyAcctStock: "12345678", MyProd: "01", ProdUrl: server.URL, TossProdAppKey: "fixture", TossProdSecretKey: "fixture", TossProdURL: server.URL}
			manager := auth.NewManager(cfg)
			d := &Deps{Auth: manager, KIS: kis.NewClient(manager), Toss: toss.NewClient(cfg)}
			app := fiber.New()
			app.Get("/", func(c *fiber.Ctx) error {
				switch kind {
				case "toss-buyable":
					return tossBuyable(c, d, "prod", "005930", 100)
				case "toss-pending":
					return tossPending(c, d, "prod")
				case "toss-history-open", "toss-history-closed":
					return tossOrderHistory(c, d, "prod")
				case "toss-account":
					return tossOrderAccount(c, d, "prod")
				default:
					return (kisBroker{}).Buyable(c, d, "prod", "005930", 100)
				}
			})
			status, _ := sweepResponse(t, app, "/")
			if status != 200 {
				t.Fatalf("normal read %d", status)
			}
			marketDataCache.mu.Lock()
			for key, e := range marketDataCache.items {
				if strings.Contains(key, t.Name()) {
					e.expiresAt = time.Now().Add(-time.Second)
					marketDataCache.items[key] = e
				}
			}
			marketDataCache.mu.Unlock()
			failed = true
			status, body := sweepResponse(t, app, "/")
			encoded, _ := json.Marshal(body)
			if status != 502 || body["status"] != "error" || body["stale"] != true || body["stale_reason"] != "증권사 정보를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요." || body["data"] == nil || strings.Contains(string(encoded), "private") {
				t.Fatalf("failed read presented as current: %d %s", status, encoded)
			}
		})
	}
}

func TestSWP2F1SafeDiagnostic(t *testing.T) {
	var output bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&output)
	defer log.SetOutput(previous)
	for _, tc := range []struct{ broker, tr, cause, code string }{
		{"kis", "TTTC0081R", "kis api error: 1 APBK0952 private-account secret-token\nraw-response", "APBK0952"},
		{"kiwoom", "ka10075", "kiwoom api error: return_code=20 private-account secret-token", "20"},
		{"ls", "COSOQ00201", "ls api error: 99999 private-account secret-token", "99999"},
		{"toss", "TOSS-BUYING-POWER", "toss api error: LOOKUP_FAILED private-account secret-token", "LOOKUP_FAILED"},
	} {
		output.Reset()
		logBrokerReadFailure(tc.broker, tc.tr, fmt.Errorf("%s", tc.cause))
		s := output.String()
		if strings.Count(s, "\n") != 1 || strings.Contains(s, "private-account") || strings.Contains(s, "secret-token") || !strings.Contains(s, "code="+tc.code) || !strings.Contains(s, "broker="+tc.broker) {
			t.Fatalf("unsafe/incomplete log %q", s)
		}
	}
	output.Reset()
	logBrokerReadFailure("kis", "TTTC0081R", context.DeadlineExceeded)
	if !strings.Contains(output.String(), "reason=timeout") {
		t.Fatal("timeout lost")
	}
}

func TestSWP2F1KiwoomOptionalListAndOrderNumber(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		wantErr    bool
	}{
		{"omitted", `{"return_code":0}`, false},
		{"empty", `{"return_code":0,"oso":[]}`, false},
		{"malformed", `{"return_code":0,"oso":{}}`, true},
		{"failed", `{"return_code":20}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/oauth2/token" {
					fmt.Fprint(w, `{"return_code":0,"token":"fixture","expires_in":3600}`)
					return
				}
				fmt.Fprint(w, tc.body)
			}))
			defer server.Close()
			client := kiwoom.NewClient(&config.Config{KiwoomProdApp: "fixture", KiwoomProdSec: "fixture", KiwoomProdURL: server.URL})
			raw, err := kiwoomPendingPages(context.Background(), client, "prod")
			if (err != nil) != tc.wantErr {
				t.Fatalf("err=%v", err)
			}
			if orders, normalizeErr := kiwoomNormalizePendingOrders(raw); err == nil && (normalizeErr != nil || len(orders) != 0) {
				t.Fatal("expected empty list")
			}
		})
	}
	raw := map[string]any{"oso": []any{map[string]any{"ord_no": "000123", "stk_cd": "005930", "stex_tp": "2", "oso_qty": "1", "ord_qty": "1", "ord_pric": "1000", "cntr_qty": "0"}}}
	for _, order := range []string{"123", "000123"} {
		v, err := kiwoomOriginalVenue(raw, order, "005930")
		if err != nil || v != "NXT" {
			t.Fatalf("zero padded identity: %s %v", v, err)
		}
	}
	if _, err := kiwoomOriginalVenue(raw, "124", "005930"); err == nil {
		t.Fatal("different order accepted")
	}
}

func TestSWP2F1LSNoDataCoverage(t *testing.T) {
	for _, tc := range []struct {
		name, code string
		rows       []any
		cash       bool
		want       string
	}{
		{"no-data", "02679", []any{}, true, "complete"},
		{"normal-empty", "00000", []any{}, true, "complete"},
		{"no-data-with-rows", "02679", []any{map[string]any{"AstkBalQty": "1"}}, true, "partial"},
		{"different-code", "99999", []any{}, true, "partial"},
		{"unknown-cash", "02679", []any{}, false, "partial"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := sweepLSDeps(t, func(req map[string]any) (map[string]any, string, string) {
				if req["tr"] == "t0424" {
					return map[string]any{"rsp_cd": "00000", "t0424OutBlock": map[string]any{"sunamt1": "0"}, "t0424OutBlock1": []any{}}, "N", ""
				}
				cash := []any{}
				if tc.cash {
					cash = append(cash, map[string]any{"CrcyCode": "USD", "FcurrDps": "0"})
				}
				return map[string]any{"rsp_cd": tc.code, "rsp_msg": "조회내역이 없습니다.", "COSOQ00201OutBlock3": cash, "COSOQ00201OutBlock4": tc.rows}, "N", ""
			})
			got, err := (gatewayPortfolioSource{deps: d}).fetchLS(context.Background())
			if err != nil || got.Account.ValuationStatus != tc.want {
				t.Fatalf("status=%s err=%v", got.Account.ValuationStatus, err)
			}
			if tc.want == "complete" {
				for _, c := range got.Account.NativeCoverage {
					if c.Currency == "USD" && c.HoldingsStatus != "complete" {
						t.Fatal("known empty holdings lost")
					}
				}
			}
		})
	}
}

func TestSWP2F1LSDomesticNoData(t *testing.T) {
	for _, tr := range []string{"t0424", "t0425"} {
		t.Run(tr, func(t *testing.T) {
			for _, code := range []string{"02679", "00000", "99999"} {
				d := sweepLSDeps(t, func(req map[string]any) (map[string]any, string, string) {
					return map[string]any{"rsp_cd": code, "rsp_msg": "조회내역이 없습니다.", tr + "OutBlock": map[string]any{"sunamt1": "0"}, tr + "OutBlock1": []any{}}, "N", ""
				})
				raw, err := lsDomesticPages(context.Background(), d.LS, "prod", tr, map[string]any{tr + "InBlock": map[string]any{}})
				if (err != nil) != (code == "99999") {
					t.Fatalf("code=%s err=%v", code, err)
				}
				if err == nil && len(asArray(raw[tr+"OutBlock1"])) != 0 {
					t.Fatal("not empty")
				}
			}
		})
	}
}
