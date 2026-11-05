package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kis"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kiwoom"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/ls"
	p "github.com/koreainvestment/open-trading-api/api-gateway-go/portfolio"
)

func TestPortfolioMarketLegFailureIsolation(t *testing.T) {
	for _, broker := range []string{"kis", "kiwoom", "ls"} {
		for _, failed := range []string{"KRW", "USD", "both"} {
			t.Run(broker+"/"+failed, func(t *testing.T) {
				var mu sync.Mutex
				seen := map[string]bool{}
				source := portfolioMarketLegFixture(t, broker, func(currency string) bool {
					mu.Lock()
					defer mu.Unlock()
					seen[currency] = true
					return failed == currency || failed == "both"
				})
				service := p.NewService([]p.Source{source}, []byte(strings.Repeat("h", 32)), nil)
				overview, err := service.Fetch(context.Background(), p.Request{Mode: p.RefreshFastBalance})
				if err != nil {
					t.Fatal(err)
				}
				mu.Lock()
				bothRead := seen["KRW"] && seen["USD"]
				mu.Unlock()
				if !bothRead {
					t.Fatal("a failed market skipped the other market read")
				}
				if failed == "both" {
					if len(overview.Accounts) != 0 || len(overview.Errors) != 1 || overview.Errors[0].Broker != broker {
						t.Fatalf("total failure left the account-error path: %+v", overview)
					}
					return
				}
				if len(overview.Accounts) != 1 || len(overview.Errors) != 0 {
					t.Fatalf("healthy market was lost: %+v", overview)
				}
				a := overview.Accounts[0]
				if a.AccountRef == "" || a.ValuationStatus != "partial" || len(a.Holdings) != 1 || len(a.Cash) != 1 {
					t.Fatalf("partial account = %+v", a)
				}
				healthy := "USD"
				if failed == "USD" {
					healthy = "KRW"
				}
				if a.Holdings[0].Currency != healthy || a.Holdings[0].Quantity != 1 || a.Holdings[0].EvaluationAmount != 110 || a.Cash[0].Currency != healthy || a.Cash[0].Amount != 1000 {
					t.Fatalf("healthy holdings/cash changed: %+v", a)
				}
				for _, coverage := range a.NativeCoverage {
					want := "complete"
					if coverage.Currency == failed {
						want = "unavailable"
						if !coverage.AsOf.IsZero() {
							t.Fatalf("failed read acquired an observation time: %+v", coverage)
						}
					} else if coverage.AsOf.IsZero() {
						t.Fatal("healthy observation time missing")
					}
					if coverage.HoldingsStatus != want || coverage.CashStatus != want {
						t.Fatalf("coverage = %+v, want %s", coverage, want)
					}
				}
				for _, total := range p.NativeTotals(overview.Accounts, false, a.AsOf) {
					if total.Currency == failed && (total.CashAmount.Amount != nil || total.CashAmount.Status == "available" || total.EvaluationAmount.Status == "available") {
						t.Fatalf("unknown market became complete/zero: %+v", total)
					}
				}
				plan := p.EvaluationPlan{LogicalDate: "2026-11-05", Status: "final", Eligible: true}
				if snapshots, failures := p.BuildSnapshots(overview, plan, p.ExchangeRate{MidRate: 1400}); len(snapshots) != 0 || len(failures) != 1 || failures[0].ErrorClass != "partial_valuation" {
					t.Fatalf("partial account promoted to snapshot: %+v / %+v", snapshots, failures)
				}
			})
		}
	}
}

// Synthetic read-only broker/coordinator responses; no configured credentials or
// external broker endpoints are used. Each broker supplies the same values.
func portfolioMarketLegFixture(t *testing.T, broker string, fail func(string) bool) gatewayPortfolioSource {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/oauth2/tokenP" {
			expires := time.Now().In(kstZone).Add(time.Hour).Format("2006-01-02 15:04:05")
			_, _ = w.Write([]byte(`{"access_token":"fixture","access_token_token_expired":"` + expires + `"}`))
			return
		}
		if r.URL.Path == "/oauth2/token" {
			_, _ = w.Write([]byte(`{"return_code":0,"token":"fixture","expires_in":3600}`))
			return
		}
		tr := r.Header.Get("tr_id")
		if broker == "kiwoom" {
			tr = r.Header.Get("api-id")
		}
		var req map[string]any
		if broker == "ls" {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
			}
			tr, _ = req["tr"].(string)
		}
		currency := "USD"
		switch tr {
		case "TTTC8434R", "kt00018", "kt00001", "t0424":
			currency = "KRW"
		}
		if fail(currency) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"rt_cd":"1","return_code":1,"message":"fixture failure"}`))
			return
		}
		body := ""
		switch tr {
		case "TTTC8434R":
			w.Header().Set("tr_cont", "D")
			body = kisDomesticPage("", "005930")
		case "TTTS3012R":
			w.Header().Set("tr_cont", "E")
			body = strings.ReplaceAll(strings.ReplaceAll(kisOverseasPage("", "AAPL"), `"11"`, `"110"`), `"10"`, `"100"`)
		case "CTRP6504R":
			body = `{"rt_cd":"0","output2":[{"crcy_cd":"USD","frcr_dncl_amt_2":"1000"}]}`
		case "kt00018":
			body = `{"return_code":0,"acnt_evlt_remn_indv_tot":[{"stk_cd":"005930","rmnd_qty":"1","pur_pric":"100","cur_prc":"110","evlt_amt":"110"}]}`
		case "kt00001":
			body = `{"return_code":0,"d2_entra":"1000"}`
		case "ust21070":
			body = `{"return_code":0,"result_list":[{"stk_cd":"AAPL","poss_qty":"1","frgn_stk_book_uv":"100","now_pric":"110","evlt_amt":"110","crnc_code":"USD","stex_nm":"NASDAQ"}]}`
		case "ust21160":
			body = `{"return_code":0,"d0_usd_fx_entr":"1000"}`
		case "t0424":
			body = `{"rsp_cd":"00000","t0424OutBlock":{"sunamt1":1000},"t0424OutBlock1":[{"expcode":"005930","janqty":1,"pamt":100,"price":110,"appamt":110}]}`
		case "COSOQ00201":
			body = `{"rsp_cd":"00000","COSOQ00201OutBlock3":[{"CrcyCode":"USD","FcurrDps":1000}],"COSOQ00201OutBlock4":[{"ShtnIsuNo":"AAPL","AstkBalQty":1,"FcstckUprc":100,"OvrsScrtsCurpri":110,"FcurrEvalAmt":110,"CrcyCode":"USD","FcurrMktCode":"81"}]}`
		default:
			t.Errorf("unexpected read TR %q at %s", tr, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if broker == "ls" {
			var payload map[string]any
			if err := json.Unmarshal([]byte(body), &payload); err != nil {
				t.Error(err)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"request_id": req["request_id"], "tr": tr, "status": 200, "result": "success", "payload": payload, "headers": map[string]string{"tr_cont": "N"}})
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	cfg := &config.Config{MyApp: "fixture", MySec: "fixture", ProdUrl: server.URL, MyAcctStock: "12345678", MyProd: "01", KiwoomProdApp: "fixture", KiwoomProdSec: "fixture", KiwoomProdURL: server.URL, KiwoomProdAccount: "12345678", LSProdAccount: "12345678", LSProdAccountPassword: "fixture"}
	manager := auth.NewManager(cfg)
	deps := &Deps{Auth: manager, DataRoot: t.TempDir()}
	switch broker {
	case "kis":
		deps.KIS = kis.NewClient(manager)
	case "kiwoom":
		deps.Kiwoom = kiwoom.NewClient(cfg)
	case "ls":
		secret := filepath.Join(t.TempDir(), "synthetic-coordinator-key")
		if err := os.WriteFile(secret, []byte(strings.Repeat("f", 32)), 0600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("LS_COORDINATOR_AUTH_SECRET_FILE", secret)
		t.Setenv("LS_COORDINATOR_URL", server.URL)
		deps.LS = ls.NewClient(cfg)
	}
	return gatewayPortfolioSource{provider: broker, deps: deps}
}
