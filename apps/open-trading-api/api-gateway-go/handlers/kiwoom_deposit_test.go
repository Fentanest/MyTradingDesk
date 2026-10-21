package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kiwoom"
)

func TestSWP2F5KiwoomDeposit(t *testing.T) {
	for _, endpoint := range []string{"balance", "account"} {
		t.Run(endpoint, func(t *testing.T) {
			cashBody := `{"return_code":999,"return_msg":"fixture failure"}`
			cashCalls := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/oauth2/token" {
					fmt.Fprint(w, `{"return_code":0,"token":"fixture","expires_in":86400}`)
					return
				}
				if r.URL.Path != "/api/dostk/acnt" {
					t.Errorf("unexpected path %s", r.URL.Path)
					w.WriteHeader(404)
					return
				}
				switch r.Header.Get("api-id") {
				case "kt00018":
					fmt.Fprint(w, `{"return_code":0,"tot_pur_amt":"80","tot_evlt_amt":"100","tot_evlt_pl":"20","prsm_dpst_aset_amt":"9999","acnt_evlt_remn_indv_tot":[{"stk_cd":"005930","rmnd_qty":"1"}]}`)
				case "kt00001":
					cashCalls++
					var body map[string]any
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["qry_tp"] != "3" {
						t.Error("incorrect deposit request")
					}
					fmt.Fprint(w, cashBody)
				default:
					t.Errorf("unexpected TR %s", r.Header.Get("api-id"))
				}
			}))
			defer upstream.Close()
			d := &Deps{Kiwoom: kiwoom.NewClient(&config.Config{KiwoomProdApp: "fixture", KiwoomProdSec: "fixture", KiwoomProdURL: upstream.URL})}
			app := fiber.New()
			app.Get("/", func(c *fiber.Ctx) error {
				if endpoint == "balance" {
					return kiwoomBalance(c, d, "prod")
				}
				return kiwoomOrderAccount(c, d, "prod")
			})
			for i, tc := range []struct {
				body string
				want any
			}{
				{cashBody, nil}, // Counterexample: failed cash must not become zero or a cached success.
				{`{"return_code":0,"entr":"","d2_entra":"77"}`, nil},
				{`{"return_code":0,"entr":"bad"}`, nil},
				{`{"return_code":0,"entr":"000000000000025","d2_entra":"77"}`, float64(25)},
			} {
				cashBody = tc.body
				status, body := sweepResponse(t, app, "/")
				data := asMap(body["data"])
				summary := data
				if endpoint == "account" {
					summary = asMap(data["deposit"])
					if len(asArray(data["holdings"])) != 1 {
						t.Fatal("cash failure discarded holdings")
					}
				}
				if cashCalls != i+1 || summary["eval_amount"] != float64(100) || summary["deposit"] != tc.want {
					t.Fatalf("cash request/summary mismatch: calls=%d summary=%v", cashCalls, summary)
				}
				if tc.want == nil {
					if status != 502 || body["success"] != false || summary["total_eval"] != nil || summary["valuation_status"] != "partial" {
						t.Fatalf("unknown cash became complete: status=%d body=%v", status, body)
					}
				} else if status != 200 || summary["total_eval"] != float64(125) || summary["cash_state"] != "actual" {
					t.Fatalf("normal deposit missing: status=%d body=%v", status, body)
				}
			}
		})
	}
}
