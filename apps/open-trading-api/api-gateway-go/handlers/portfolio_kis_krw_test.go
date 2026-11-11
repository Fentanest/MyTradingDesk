package handlers

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kis"
	portfoliomodel "github.com/koreainvestment/open-trading-api/api-gateway-go/portfolio"
)

func TestSWP2F7KISSettlementCash(t *testing.T) {
	// Official workbook: 주식잔고조회 G80 = D+2 cash; G92 = securities + D+2.
	// All amounts and credentials below are synthetic; no broker is contacted.
	for _, tc := range []struct {
		name                    string
		d0, d2, evaluation, nav int
		d2Field                 string
		cashMissing, cashFailed bool
		balanceFailed           bool
	}{
		{name: "unsettled_buy_after_weekend", d0: 125, d2: 25, evaluation: 100, nav: 125, d2Field: `,"prvs_rcdl_excc_amt":"25"`},
		{name: "settled_control", d0: 25, d2: 25, evaluation: 100, nav: 125, d2Field: `,"prvs_rcdl_excc_amt":"25"`},
		{name: "unsettled_sell", d0: 25, d2: 125, evaluation: 100, nav: 225, d2Field: `,"prvs_rcdl_excc_amt":"125"`},
		{name: "missing_d2", d0: 125, evaluation: 100, nav: 125, cashMissing: true},
		{name: "invalid_d2", d0: 125, evaluation: 100, nav: 125, d2Field: `,"prvs_rcdl_excc_amt":"invalid"`, cashMissing: true},
		{name: "explicit_zero_d2", d0: 100, evaluation: 100, nav: 100, d2Field: `,"prvs_rcdl_excc_amt":"0"`},
		{name: "cash_query_failure_keeps_holdings", d0: 25, d2: 25, evaluation: 100, nav: 125, d2Field: `,"prvs_rcdl_excc_amt":"25"`, cashFailed: true},
		{name: "shared_balance_query_failure", balanceFailed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			domestic := fmt.Sprintf(`{"rt_cd":"0","output1":[{"pdno":"005930","prdt_name":"fixture","hldg_qty":"1","pchs_avg_pric":"100","prpr":"%d","evlu_amt":"%d"}],"output2":[{"dnca_tot_amt":"%d"%s,"tot_evlu_amt":"%d","tot_loan_amt":"0"}]}`,
				tc.evaluation, tc.evaluation, tc.d0, tc.d2Field, tc.nav)
			expires := time.Now().In(time.FixedZone("KST", 9*3600)).Add(2 * time.Hour).Format("2006-01-02 15:04:05")
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("tr_cont", "D")
				switch r.URL.Path {
				case "/oauth2/tokenP":
					fmt.Fprintf(w, `{"access_token":"FIXTURE","access_token_token_expired":%q}`, expires)
				case "/uapi/domestic-stock/v1/trading/inquire-balance":
					if tc.balanceFailed {
						w.WriteHeader(http.StatusBadGateway)
						return
					}
					fmt.Fprint(w, domestic)
				case "/uapi/overseas-stock/v1/trading/inquire-balance":
					fmt.Fprint(w, `{"rt_cd":"0","output1":[],"output2":{"frcr_pchs_amt1":"0","tot_evlu_pfls_amt":"0"}}`)
				case "/uapi/overseas-stock/v1/trading/inquire-present-balance":
					if tc.cashFailed {
						w.WriteHeader(http.StatusBadGateway)
						return
					}
					fmt.Fprint(w, `{"rt_cd":"0","output2":[{"crcy_cd":"USD","frcr_dncl_amt_2":"0"}]}`)
				default:
					t.Errorf("unexpected request: %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()
			manager := auth.NewManager(&config.Config{MyApp: "app", MySec: "secret", ProdUrl: server.URL, MyAcctStock: "12345678", MyProd: "01"})
			// Monday observation after closed days: D+2 is the broker's settlement
			// field, never a client-calculated calendar offset or D+0 fallback.
			source := gatewayPortfolioSource{provider: "kis", deps: &Deps{Auth: manager, KIS: kis.NewClient(manager)},
				now: func() time.Time { return time.Date(2026, 10, 19, 0, 0, 0, 0, time.UTC) }}
			got, err := source.fetchKIS(context.Background(), "fixture")
			if tc.balanceFailed {
				// The shared KR holdings/cash failure must not discard the
				// independently confirmed empty US leg or become complete NAV.
				a := got.Account
				if err != nil || got.Identity == "" || a.ValuationStatus != "partial" || len(a.Holdings) != 0 || len(a.Cash) != 1 || a.Cash[0].Currency != "USD" || a.Cash[0].Amount != 0 {
					t.Fatalf("failed KR leg lost confirmed US zero: account=%+v err=%v", a, err)
				}
				for _, c := range a.NativeCoverage {
					want := "complete"
					if c.Currency == "KRW" {
						want = "unavailable"
					}
					if c.HoldingsStatus != want || c.CashStatus != want {
						t.Fatalf("market coverage=%+v, want %s", c, want)
					}
				}
				snapshots, failures := portfoliomodel.BuildSnapshots(portfoliomodel.Overview{Accounts: []portfoliomodel.Account{a}},
					portfoliomodel.EvaluationPlan{LogicalDate: "2026-10-19", Eligible: true, Status: "final"}, portfoliomodel.ExchangeRate{MidRate: 1400})
				if len(snapshots) != 0 || len(failures) != 1 || failures[0].ErrorClass != "partial_valuation" {
					t.Fatalf("failed KR leg passed snapshot gate: snapshots=%+v failures=%+v", snapshots, failures)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			a := got.Account
			if len(a.Holdings) != 1 || a.Holdings[0].EvaluationAmount != float64(tc.evaluation) {
				t.Fatalf("holdings not preserved: %+v", a.Holdings)
			}
			var krw portfoliomodel.NativeSourceCoverage
			for _, c := range a.NativeCoverage {
				if c.Currency == "KRW" {
					krw = c
				}
			}
			wantCashStatus := "complete"
			if tc.cashMissing {
				wantCashStatus = "unavailable"
			}
			if krw.CashBasis != "kis_prvs_rcdl_excc_amt" || krw.CashStatus != wantCashStatus || krw.HoldingsStatus != "complete" {
				t.Fatalf("KRW coverage=%+v", krw)
			}
			foundCash := false
			for _, cash := range a.Cash {
				if cash.Currency == "KRW" {
					foundCash = true
					if cash.Amount != float64(tc.d2) {
						t.Fatalf("cash=%v, want D+2=%d", cash.Amount, tc.d2)
					}
				}
			}
			if foundCash == tc.cashMissing {
				t.Fatalf("KRW cash present=%v, missing=%v", foundCash, tc.cashMissing)
			}
			_, display, err := balanceParts([]byte(domestic))
			if err != nil || display["deposit"] != tc.d0 || display["total_eval"] != tc.nav {
				t.Fatalf("display changed: %+v err=%v", display, err)
			}
			snapshots, errs := portfoliomodel.BuildSnapshots(portfoliomodel.Overview{Accounts: []portfoliomodel.Account{a}},
				portfoliomodel.EvaluationPlan{LogicalDate: "2026-10-19", Eligible: true, Status: "final"}, portfoliomodel.ExchangeRate{MidRate: 1400})
			if tc.cashMissing || tc.cashFailed {
				if a.ValuationStatus != "partial" || len(snapshots) != 0 || len(errs) != 1 || errs[0].ErrorClass != "partial_valuation" {
					t.Fatalf("unconfirmed cash passed snapshot gate: status=%s snapshots=%+v errs=%+v", a.ValuationStatus, snapshots, errs)
				}
				return
			}
			if a.ValuationStatus != "complete" || len(errs) != 0 || len(snapshots) != 3 {
				t.Fatalf("complete valuation failed: status=%s snapshots=%+v errs=%+v", a.ValuationStatus, snapshots, errs)
			}
			for _, snapshot := range snapshots {
				if snapshot.Scope != "us-regular" && *snapshot.NAVKRW != float64(tc.nav) {
					t.Fatalf("%s NAV=%v, official total=%d", snapshot.Scope, snapshot.NAVKRW, tc.nav)
				}
			}
		})
	}
}
