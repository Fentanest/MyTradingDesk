package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kiwoom"
)

type kiwoomDepositCase struct {
	name           string
	body           string
	wantDeposit    any
	wantTotal      any
	wantSettlement any
}

var kiwoomDepositCases = []kiwoomDepositCase{
	{"cash_failure", `{"return_code":999,"return_msg":"fixture failure"}`, nil, nil, nil},
	{"empty_deposit", `{"return_code":0,"entr":"","d2_entra":"77"}`, nil, nil, float64(77)},
	{"invalid_deposit", `{"return_code":0,"entr":"bad"}`, nil, nil, nil},
	{"missing_d2", `{"return_code":0,"entr":"25"}`, float64(25), nil, nil},
	{"zero_d2", `{"return_code":0,"entr":"25","d2_entra":"0"}`, float64(25), float64(100), float64(0)},
	{"invalid_d2", `{"return_code":0,"entr":"25","d2_entra":"bad"}`, float64(25), nil, nil},
	{"negative_d2", `{"return_code":0,"entr":"25","d2_entra":"-1"}`, float64(25), float64(99), nil},
	// Today's 100 purchase is already held, but not deducted from D+0 cash.
	{"unsettled_buy", `{"return_code":0,"entr":"000000000000125","d2_entra":"25"}`, float64(125), float64(125), float64(25)},
	{"settled_control", `{"return_code":0,"entr":"25","d2_entra":"25"}`, float64(25), float64(125), float64(25)},
}

func TestSWP2F6KiwoomDeposit(t *testing.T) {
	for _, endpoint := range []string{"balance", "account"} {
		t.Run(endpoint, func(t *testing.T) {
			for _, tc := range kiwoomDepositCases {
				t.Run(tc.name, func(t *testing.T) {
					// Cases share the upstream contract but no state: each gets its
					// own server, client, and cache key, so the notice-68 account
					// cooldown (1 call/s per client) overlaps instead of serializing
					// the whole table.
					t.Parallel()
					runKiwoomDepositCase(t, endpoint, tc)
				})
			}
			// A failed primary resource must still fail, without requesting cash.
			t.Run("holdings_failure", func(t *testing.T) {
				t.Parallel()
				runKiwoomHoldingsFailureCase(t, endpoint)
			})
		})
	}
}

func runKiwoomDepositCase(t *testing.T, endpoint string, tc kiwoomDepositCase) {
	t.Helper()
	cashBody := tc.body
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
	client := kiwoom.NewClient(&config.Config{KiwoomProdApp: "fixture", KiwoomProdSec: "fixture", KiwoomProdURL: upstream.URL})
	client.SetAccountInterval(10 * time.Millisecond) // same requests; only notice-68 spacing is shortened
	d := &Deps{Kiwoom: client}
	app := fiber.New()
	app.Get("/", func(c *fiber.Ctx) error {
		if endpoint == "balance" {
			return kiwoomBalance(c, d, "prod")
		}
		return kiwoomOrderAccount(c, d, "prod")
	})
	before := cashCalls
	status, body := sweepResponse(t, app, "/")
	data := asMap(body["data"])
	summary := data
	key := marketCacheKey("order-account", t.Name(), "prod", "kiwoom", "prod", "balance")
	if endpoint == "account" {
		key = marketCacheKey("order-account", t.Name(), "prod", "kiwoom", "prod")
		summary = asMap(data["deposit"])
		if len(asArray(data["holdings"])) != 1 {
			t.Fatal("cash failure discarded holdings")
		}
	}
	defer func() {
		marketDataCache.mu.Lock()
		delete(marketDataCache.items, key)
		marketDataCache.mu.Unlock()
	}()
	if cashCalls != before+1 || status != 200 || body["status"] != "success" || summary["eval_amount"] != float64(100) || summary["deposit"] != tc.wantDeposit || summary["total_eval"] != tc.wantTotal {
		t.Fatalf("cash request/summary mismatch: calls=%d status=%d body=%v", cashCalls, status, body)
	}
	if value, exists := summary["settlement_deposit"]; !exists || value != tc.wantSettlement {
		t.Fatalf("settlement=%v exists=%v, want %v", value, exists, tc.wantSettlement)
	}
	if tc.name == "negative_d2" && summary["settlement_deposit_state"] != "negative" {
		t.Fatal("negative settlement must carry a state")
	}
	wantState := "actual"
	if tc.wantDeposit == nil {
		wantState = "unavailable"
	}
	if summary["cash_state"] != wantState {
		t.Fatalf("cash state=%v, want %s", summary["cash_state"], wantState)
	}
	_, cached := loadStaleMarketCache(key)
	if tc.wantTotal == nil {
		if summary["valuation_status"] != "partial" || cached {
			t.Fatal("partial cash became complete or entered the complete cache")
		}
	} else if summary["valuation_status"] != "complete" || !cached {
		t.Fatal("complete valuation not cached")
	}
}

func runKiwoomHoldingsFailureCase(t *testing.T, endpoint string) {
	t.Helper()
	cashCalls := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/oauth2/token":
			fmt.Fprint(w, `{"return_code":0,"token":"fixture","expires_in":86400}`)
		case r.Header.Get("api-id") == "kt00018":
			w.WriteHeader(http.StatusBadGateway)
		case r.Header.Get("api-id") == "kt00001":
			cashCalls++
			fmt.Fprint(w, `{"return_code":0,"entr":"25","d2_entra":"25"}`)
		default:
			t.Errorf("unexpected path/TR %s %s", r.URL.Path, r.Header.Get("api-id"))
		}
	}))
	defer upstream.Close()
	client := kiwoom.NewClient(&config.Config{KiwoomProdApp: "fixture", KiwoomProdSec: "fixture", KiwoomProdURL: upstream.URL})
	client.SetAccountInterval(10 * time.Millisecond) // same requests; only notice-68 spacing is shortened
	d := &Deps{Kiwoom: client}
	app := fiber.New()
	app.Get("/", func(c *fiber.Ctx) error {
		if endpoint == "balance" {
			return kiwoomBalance(c, d, "prod")
		}
		return kiwoomOrderAccount(c, d, "prod")
	})
	status, _ := sweepResponse(t, app, "/")
	if status != 502 || cashCalls != 0 {
		t.Fatal("holdings failure became success or requested cash")
	}
}
