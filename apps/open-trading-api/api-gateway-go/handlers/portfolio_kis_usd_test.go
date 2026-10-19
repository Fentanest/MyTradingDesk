package handlers

// TWR-T2: KIS USD cash is confirmed only by an explicit broker value. Fixture
// shapes follow the 2026-10-19 workbook and a masked live read (CTRP6504R
// output2 [], TTTC2101R USD rows for 미국/영국/홍콩 with frcr_dncl_amt1 "0.000000").
import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kis"
	portfoliomodel "github.com/koreainvestment/open-trading-api/api-gateway-go/portfolio"
)

const kisMarginUSDZero = `{"rt_cd":"0","msg_cd":"KIOK0510","output":[` +
	`{"natn_name":"미국","crcy_cd":"USD","frcr_dncl_amt1":"0.000000"},` +
	`{"natn_name":"영국","crcy_cd":"USD","frcr_dncl_amt1":"0.000000"},` +
	`{"natn_name":"홍콩","crcy_cd":"HKD","frcr_dncl_amt1":"0.000000"},` +
	`{"natn_name":"","crcy_cd":"","frcr_dncl_amt1":"0.000000"}]}`

func TestPortfolioKISUSDCashExplicitOnly(t *testing.T) {
	var domestic, overseas, present, margin, marginTRCont string
	var marginCalls atomic.Int32
	expires := time.Now().In(time.FixedZone("KST", 9*3600)).Add(2 * time.Hour).Format("2006-01-02 15:04:05")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path + " " + r.Header.Get("tr_id") {
		case "/oauth2/tokenP ":
			_, _ = w.Write([]byte(`{"access_token":"FIXTURE","access_token_token_expired":"` + expires + `"}`))
		case "/uapi/domestic-stock/v1/trading/inquire-balance TTTC8434R":
			_, _ = w.Write([]byte(domestic))
		case "/uapi/overseas-stock/v1/trading/inquire-balance TTTS3012R":
			_, _ = w.Write([]byte(overseas))
		case "/uapi/overseas-stock/v1/trading/inquire-present-balance CTRP6504R":
			_, _ = w.Write([]byte(present))
		case "/uapi/overseas-stock/v1/trading/foreign-margin TTTC2101R":
			marginCalls.Add(1)
			if marginTRCont != "" {
				w.Header().Set("tr_cont", marginTRCont)
			}
			_, _ = w.Write([]byte(margin))
		default:
			t.Errorf("unexpected request %s tr_id=%s", r.URL.Path, r.Header.Get("tr_id"))
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	manager := auth.NewManager(&config.Config{MyApp: "app", MySec: "secret", ProdUrl: server.URL, MyAcctStock: "12345678", MyProd: "01"})
	source := gatewayPortfolioSource{provider: "kis", deps: &Deps{Auth: manager, KIS: kis.NewClient(manager), DataRoot: t.TempDir()}}

	const domesticOK = `{"rt_cd":"0","output1":[],"output2":[{"dnca_tot_amt":"1000"}]}`
	const overseasEmpty = `{"rt_cd":"0","msg_cd":"KIOK0560","output1":[],"output2":{"frcr_pchs_amt1":"0.00","tot_evlu_pfls_amt":"0.00"}}`
	const presentNoUSD = `{"rt_cd":"0","output1":[],"output2":[],"output3":{"tot_dncl_amt":"0"}}`
	for _, tc := range []struct {
		name                                  string
		domestic, overseas, present, margin   string
		trCont                                string
		wantStatus, wantUSDCash, wantUSDBasis string
		wantMarginCalls                       int32
		wantUSDHoldings                       string
	}{
		{"explicit USD zero confirms cash", domesticOK, overseasEmpty, presentNoUSD, kisMarginUSDZero, "", "complete", "complete", "kis_frcr_dncl_amt1", 1, "complete"},
		// Error bodies are never evidence, even if they carry a USD row.
		{"service-not-applied error stays partial", domesticOK, overseasEmpty, presentNoUSD, `{"rt_cd":"1","msg_cd":"OPSQ0002","msg1":"해외주식 서비스 미신청","output":[{"crcy_cd":"USD","frcr_dncl_amt1":"0"}]}`, "", "partial", "unavailable", "kis_frcr_dncl_amt_2", 1, "complete"},
		{"no USD row stays partial", domesticOK, overseasEmpty, presentNoUSD, `{"rt_cd":"0","output":[{"crcy_cd":"HKD","frcr_dncl_amt1":"0"},{"crcy_cd":"","frcr_dncl_amt1":"0"}]}`, "", "partial", "unavailable", "kis_frcr_dncl_amt_2", 1, "complete"},
		{"pending continuation stays partial", domesticOK, overseasEmpty, presentNoUSD, kisMarginUSDZero, "M", "partial", "unavailable", "kis_frcr_dncl_amt_2", 1, "complete"},
		{"domestic cash missing stays partial", `{"rt_cd":"0","output1":[],"output2":[{}]}`, overseasEmpty, presentNoUSD, kisMarginUSDZero, "", "partial", "complete", "kis_frcr_dncl_amt1", 1, "complete"},
		// USD cash zero says nothing about USD holdings.
		{"holdings unconfirmed stays partial", domesticOK, `{"rt_cd":"1","msg_cd":"OPSQ0002","msg1":"x"}`, presentNoUSD, kisMarginUSDZero, "", "partial", "complete", "kis_frcr_dncl_amt1", 1, "unavailable"},
		{"existing USD row needs no extra call", domesticOK, overseasEmpty, `{"rt_cd":"0","output2":[{"crcy_cd":"USD","frcr_dncl_amt_2":"5"}]}`, kisMarginUSDZero, "", "complete", "complete", "kis_frcr_dncl_amt_2", 0, "complete"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			domestic, overseas, present, margin, marginTRCont = tc.domestic, tc.overseas, tc.present, tc.margin, tc.trCont
			marginCalls.Store(0)
			got, err := source.fetchKIS(context.Background(), "test")
			if err != nil {
				t.Fatal(err)
			}
			a := got.Account
			var usd portfoliomodel.NativeSourceCoverage
			for _, c := range a.NativeCoverage {
				if c.Currency == "USD" {
					usd = c
				}
			}
			if a.ValuationStatus != tc.wantStatus || usd.CashStatus != tc.wantUSDCash || usd.CashBasis != tc.wantUSDBasis || usd.HoldingsStatus != tc.wantUSDHoldings || marginCalls.Load() != tc.wantMarginCalls {
				t.Fatalf("status=%s usd=%+v marginCalls=%d", a.ValuationStatus, usd, marginCalls.Load())
			}
			// source -> coverage -> snapshot: only a complete account may pass the partial gate.
			_, errs := portfoliomodel.BuildSnapshots(portfoliomodel.Overview{Accounts: []portfoliomodel.Account{a}},
				portfoliomodel.EvaluationPlan{LogicalDate: "2026-10-16", Eligible: true, Status: "final"},
				portfoliomodel.ExchangeRate{MidRate: 1400})
			partialRejected := len(errs) > 0 && errs[0].ErrorClass == "partial_valuation"
			if partialRejected != (tc.wantStatus == "partial") {
				t.Fatalf("snapshot gate errs=%+v for status %s", errs, tc.wantStatus)
			}
		})
	}
}
