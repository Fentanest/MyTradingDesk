package handlers

import (
	"context"
	"encoding/json"
	"fmt"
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
)

func sweepResponse(t *testing.T, app *fiber.App, path string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest("GET", path, nil)
	req.Header.Set("X-User-Id", t.Name())
	req.Header.Set("X-Trade-Mode", "prod")
	res, err := app.Test(req, testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var body map[string]any
	if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, body
}

// The fixture returns a pure unfilled order only for the documented 02 filter.
// Page 2 is necessary both for pending orders and for account holdings.
func TestSWP2KISPagesAndPendingFilter(t *testing.T) {
	for _, kind := range []string{"pending", "account"} {
		t.Run(kind, func(t *testing.T) {
			calls := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/oauth2/tokenP" {
					fmt.Fprintf(w, `{"access_token":"fixture","access_token_token_expired":%q}`, time.Now().In(time.FixedZone("KST", 9*3600)).Add(time.Hour).Format("2006-01-02 15:04:05"))
					return
				}
				calls++
				next, code, order := "P1", "005930", "1"
				w.Header().Set("tr_cont", "M")
				if r.URL.Query().Get("CTX_AREA_NK100") == "P1" {
					next, code, order = "", "000660", "2"
					w.Header().Set("tr_cont", "D")
					if r.Header.Get("tr_cont") != "N" {
						t.Error("continuation request header missing")
					}
				}
				if kind == "account" {
					fmt.Fprint(w, kisDomesticPage(next, code))
					return
				}
				rows := `[]`
				if r.URL.Query().Get("CCLD_DVSN") == "02" {
					rows = fmt.Sprintf(`[{"odno":%q,"pdno":%q,"rmn_qty":"3","ord_qty":"3","ord_unpr":"1000","tot_ccld_qty":"0","avg_prvs":"0","tot_ccld_amt":"0"}]`, order, code)
				}
				fmt.Fprintf(w, `{"rt_cd":"0","ctx_area_fk100":"F","ctx_area_nk100":%q,"output1":%s}`, next, rows)
			}))
			defer upstream.Close()
			manager := auth.NewManager(&config.Config{MyApp: "fixture", MySec: "fixture", MyAcctStock: "12345678", MyProd: "01", ProdUrl: upstream.URL})
			d := &Deps{Auth: manager, KIS: kis.NewClient(manager)}
			app := fiber.New()
			app.Get("/", func(c *fiber.Ctx) error {
				if kind == "pending" {
					return (kisBroker{}).Pending(c, d, "prod")
				}
				return (kisBroker{}).OrderAccount(c, d, "prod")
			})
			status, body := sweepResponse(t, app, "/")
			data := asMap(body["data"])
			field := "orders"
			if kind == "account" {
				field = "holdings"
			}
			if status != 200 || len(asArray(data[field])) != 2 || calls != 2 {
				t.Fatalf("status=%d calls=%d data=%v", status, calls, body)
			}
		})
	}
}

func TestSWP2KiwoomPagesFailureRetryAndNXT(t *testing.T) {
	for _, kind := range []string{"pending", "account"} {
		t.Run(kind, func(t *testing.T) {
			failSecond := true
			calls := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/oauth2/token" {
					fmt.Fprint(w, `{"return_code":0,"token":"fixture","expires_in":86400}`)
					return
				}
				switch r.Header.Get("api-id") {
				case "kt00001":
					fmt.Fprint(w, `{"return_code":0,"entr":"0","d2_entra":"0"}`)
					return
				case "ust21070":
					fmt.Fprint(w, `{"return_code":0,"result_list":[]}`)
					return
				case "ust21160":
					fmt.Fprint(w, `{"return_code":0,"d0_usd_fx_entr":"0"}`)
					return
				}
				calls++
				var request map[string]any
				json.NewDecoder(r.Body).Decode(&request)
				if kind == "pending" && request["stex_tp"] != "0" {
					t.Error("pending request excludes NXT")
				}
				page := "1"
				if r.Header.Get("next-key") == "" {
					w.Header().Set("cont-yn", "Y")
					w.Header().Set("next-key", "P1")
				} else {
					page = "2"
					if failSecond {
						fmt.Fprint(w, `{"return_code":999,"return_msg":"fixture failure"}`)
						return
					}
				}
				if kind == "pending" {
					fmt.Fprintf(w, `{"return_code":0,"oso":[{"ord_no":%q,"stk_cd":"005930","oso_qty":"2","ord_qty":"2","ord_pric":"1000","cntr_qty":"0","stex_tp":"2","stex_tp_txt":"NXT"}]}`, page)
				} else {
					fmt.Fprintf(w, `{"return_code":0,"tot_evlt_amt":"0","acnt_evlt_remn_indv_tot":[{"stk_cd":%q,"rmnd_qty":"2","evlt_amt":"2000","cur_prc":"1000","pur_pric":"1000"}]}`, "00000"+page)
				}
			}))
			defer upstream.Close()
			cfg := &config.Config{KiwoomProdApp: "fixture", KiwoomProdSec: "fixture", KiwoomProdURL: upstream.URL, KiwoomProdAccount: "fixture"}
			client := kiwoom.NewClient(cfg)
			client.SetAccountInterval(10 * time.Millisecond) // same calls; only notice-68 spacing is shortened
			d := &Deps{Auth: auth.NewManager(cfg), Kiwoom: client, DataRoot: t.TempDir()}
			app := fiber.New()
			app.Get("/", func(c *fiber.Ctx) error {
				if kind == "pending" {
					return kiwoomPending(c, d, "prod")
				}
				return kiwoomOrderAccount(c, d, "prod")
			})
			status, _ := sweepResponse(t, app, "/")
			if status != 502 {
				t.Fatalf("partial page cached as complete: status=%d calls=%d", status, calls)
			}
			failSecond = false
			status, body := sweepResponse(t, app, "/")
			field := "orders"
			if kind == "account" {
				field = "holdings"
			}
			rows := asArray(asMap(body["data"])[field])
			if status != 200 || len(rows) != 2 || calls != 4 {
				t.Fatalf("retry status=%d rows=%v calls=%d", status, rows, calls)
			}
			if kind == "pending" && asMap(rows[1])["venue"] != "NXT" {
				t.Fatalf("NXT provenance lost: %v", rows)
			}
			if kind == "account" {
				for _, fail := range []bool{false, true} {
					failSecond = fail
					got, err := (gatewayPortfolioSource{deps: d, provider: "kiwoom"}).fetchKiwoom(context.Background(), "", "", false)
					wantRows, wantStatus := 2, "complete"
					if fail {
						// A failed multi-page read keeps no pages: nothing partial is shown.
						wantRows, wantStatus = 0, "unavailable"
					}
					if err != nil || len(got.Account.Holdings) != wantRows || got.Account.NativeCoverage[0].HoldingsStatus != wantStatus {
						t.Fatalf("portfolio page coverage: err=%v rows=%d coverage=%+v", err, len(got.Account.Holdings), got.Account.NativeCoverage)
					}
				}
			}
		})
	}
}

func TestSWP2TossUnknownCashIsNotTotal(t *testing.T) {
	raw := map[string]any{"result": map[string]any{"items": []any{}, "marketValue": map[string]any{"amount": "240"}}}
	_, partial, _ := tossNormalizeHoldings(raw, nil, fmt.Errorf("private upstream detail"))
	if partial["eval_amount"] != 240 || partial["total_eval"] != nil || partial["valuation_status"] != "partial" || strings.Contains(asString(partial["cash_reason"]), "private") {
		t.Fatalf("unknown cash promoted to total or leaked: %v", partial)
	}
	zero := 0
	_, complete, _ := tossNormalizeHoldings(raw, &zero, nil)
	if complete["total_eval"] != 240 || complete["valuation_status"] != "complete" {
		t.Fatalf("confirmed zero cash rejected: %v", complete)
	}
}
