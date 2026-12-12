package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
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

func equityBalanceGet(t *testing.T, d *Deps, broker, query string) (int, map[string]any) {
	t.Helper()
	return equityBalanceGetProfile(t, d, broker, "prod", query)
}

func equityBalanceGetProfile(t *testing.T, d *Deps, broker, profile, query string) (int, map[string]any) {
	t.Helper()
	app := fiber.New()
	RegisterOverseasStockAccountGenerated(app.Group("/api/overseas-stock/account"), d)
	req := httptest.NewRequest(http.MethodGet, "/api/overseas-stock/account/inquire-balance?"+query, nil)
	req.Header.Set("X-Execution-Broker", broker)
	req.Header.Set("X-Execution-Profile", profile)
	resp, err := app.Test(req, testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, out
}

func requireEquity(t *testing.T, out map[string]any, wantComplete bool, wantEval, wantCash float64, wantBasis string) {
	t.Helper()
	summary := asMap(out["output2"])
	if summary["cash_basis"] != wantBasis {
		t.Fatalf("cash_basis=%v want %s: %v", summary["cash_basis"], wantBasis, summary)
	}
	cached, err := time.Parse(time.RFC3339Nano, asString(summary["cached_at"]))
	if err != nil || time.Since(cached) > time.Minute {
		t.Fatalf("cached_at invalid or stale: %v (%v)", summary["cached_at"], err)
	}
	if !wantComplete {
		if summary["valuation_status"] != "partial" || summary["total_eval"] != nil {
			t.Fatalf("expected fail-closed partial: %v", summary)
		}
		return
	}
	if summary["valuation_status"] != "complete" || summary["cash_state"] != "actual" ||
		summary["tot_evlu_amt"] != wantEval || summary["cash_amount"] != wantCash || summary["total_eval"] != wantEval+wantCash {
		t.Fatalf("complete contract mismatch: %v", summary)
	}
}

func kisEquityDeps(t *testing.T, overseas, present, margin string, presentStatus int, marginCalls *atomic.Int32, excg *atomic.Value) *Deps {
	t.Helper()
	expires := time.Now().In(kstZone).Add(2 * time.Hour).Format("2006-01-02 15:04:05")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path + " " + r.Header.Get("tr_id") {
		case "/oauth2/tokenP ":
			_, _ = w.Write([]byte(`{"access_token":"FIXTURE","access_token_token_expired":"` + expires + `"}`))
		case "/uapi/overseas-stock/v1/trading/inquire-balance TTTS3012R":
			if excg != nil {
				excg.Store(r.URL.Query().Get("OVRS_EXCG_CD"))
			}
			w.Header().Set("tr_cont", "E")
			_, _ = w.Write([]byte(overseas))
		case "/uapi/overseas-stock/v1/trading/inquire-present-balance CTRP6504R":
			if presentStatus != 0 {
				w.WriteHeader(presentStatus)
			}
			_, _ = w.Write([]byte(present))
		case "/uapi/overseas-stock/v1/trading/foreign-margin TTTC2101R":
			if marginCalls != nil {
				marginCalls.Add(1)
			}
			w.Header().Set("tr_cont", "D")
			_, _ = w.Write([]byte(margin))
		default:
			t.Errorf("unexpected request %s tr_id=%s", r.URL.Path, r.Header.Get("tr_id"))
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	manager := auth.NewManager(&config.Config{MyApp: "app", MySec: "secret", ProdUrl: server.URL, MyAcctStock: "12345678", MyProd: "01"})
	return &Deps{Auth: manager, KIS: kis.NewClient(manager), DataRoot: t.TempDir()}
}

const kisEquityHoldings = `{"rt_cd":"0","ctx_area_fk200":"","ctx_area_nk200":"","output1":[` +
	`{"ovrs_pdno":"AAPL","ovrs_cblc_qty":"10","pchs_avg_pric":"100","now_pric2":"110","ovrs_stck_evlu_amt":"1100.50","tr_crcy_cd":"USD","ovrs_excg_cd":"NASD"},` +
	`{"ovrs_pdno":"KO","ovrs_cblc_qty":"5","pchs_avg_pric":"60","now_pric2":"62","ovrs_stck_evlu_amt":"310","tr_crcy_cd":"USD","ovrs_excg_cd":"NYSE"}],` +
	`"output2":{"frcr_pchs_amt1":"1300","tot_evlu_pfls_amt":"110.5"}}`

func TestOverseasBalanceKISConfirmedEquity(t *testing.T) {
	const query = "OVRS_EXCG_CD=NASD&TR_CRCY_CD=USD"
	t.Run("CTRP6504R USD row", func(t *testing.T) {
		var margin atomic.Int32
		d := kisEquityDeps(t, kisEquityHoldings, `{"rt_cd":"0","output2":[{"crcy_cd":"USD","frcr_dncl_amt_2":"588.25"}]}`, "", 0, &margin, nil)
		status, out := equityBalanceGet(t, d, "kis", query)
		if status != 200 || len(asArray(out["output1"])) != 2 {
			t.Fatalf("status=%d out=%v", status, out)
		}
		requireEquity(t, out, true, 1410.5, 588.25, "kis_frcr_dncl_amt_2")
		if asMap(out["output2"])["frcr_pchs_amt1"] != "1300" || margin.Load() != 0 {
			t.Fatalf("legacy field lost or fallback used: %v margin=%d", out["output2"], margin.Load())
		}
	})
	t.Run("TTTC2101R fallback when no USD row", func(t *testing.T) {
		var margin atomic.Int32
		d := kisEquityDeps(t, kisEquityHoldings, `{"rt_cd":"0","output2":[],"output3":{}}`, kisMarginUSDZero, 0, &margin, nil)
		status, out := equityBalanceGet(t, d, "kis", query)
		if status != 200 {
			t.Fatalf("status=%d", status)
		}
		requireEquity(t, out, true, 1410.5, 0, "kis_frcr_dncl_amt1")
		if margin.Load() != 1 {
			t.Fatalf("margin calls=%d", margin.Load())
		}
	})
	t.Run("cash TR failure keeps holdings, equity unconfirmed", func(t *testing.T) {
		d := kisEquityDeps(t, kisEquityHoldings, `{"rt_cd":"1"}`, "", http.StatusInternalServerError, nil, nil)
		status, out := equityBalanceGet(t, d, "kis", query)
		if status != 200 || len(asArray(out["output1"])) != 2 {
			t.Fatalf("holdings must survive: %d %v", status, out)
		}
		requireEquity(t, out, false, 0, 0, "kis_frcr_dncl_amt_2")
		if asMap(out["output2"])["cash_state"] != "unavailable" {
			t.Fatalf("cash_state: %v", out["output2"])
		}
	})
	t.Run("invalid holding row is not summed", func(t *testing.T) {
		bad := `{"rt_cd":"0","output1":[{"ovrs_pdno":"AAPL","ovrs_cblc_qty":"10","ovrs_stck_evlu_amt":""}],"output2":{}}`
		d := kisEquityDeps(t, bad, `{"rt_cd":"0","output2":[{"crcy_cd":"USD","frcr_dncl_amt_2":"5"}]}`, "", 0, nil, nil)
		status, out := equityBalanceGet(t, d, "kis", query)
		if status != 200 {
			t.Fatalf("status=%d", status)
		}
		requireEquity(t, out, false, 0, 0, "kis_frcr_dncl_amt_2")
	})
	t.Run("non-USD row is not summed", func(t *testing.T) {
		mixed := `{"rt_cd":"0","output1":[{"ovrs_pdno":"X","ovrs_cblc_qty":"1","ovrs_stck_evlu_amt":"10","tr_crcy_cd":"HKD"}],"output2":{}}`
		d := kisEquityDeps(t, mixed, `{"rt_cd":"0","output2":[{"crcy_cd":"USD","frcr_dncl_amt_2":"5"}]}`, "", 0, nil, nil)
		_, out := equityBalanceGet(t, d, "kis", query)
		requireEquity(t, out, false, 0, 0, "kis_frcr_dncl_amt_2")
	})
	t.Run("NYSE query is passthrough, never confirmed", func(t *testing.T) {
		var excg atomic.Value
		d := kisEquityDeps(t, kisEquityHoldings, `{"rt_cd":"0","output2":[{"crcy_cd":"USD","frcr_dncl_amt_2":"5"}]}`, "", 0, nil, &excg)
		status, out := equityBalanceGet(t, d, "kis", "OVRS_EXCG_CD=NYSE&TR_CRCY_CD=USD")
		if status != 200 || excg.Load() != "NYSE" {
			t.Fatalf("status=%d excg=%v", status, excg.Load())
		}
		summary := asMap(out["output2"])
		if summary["valuation_status"] != "partial" || summary["total_eval"] != nil || summary["frcr_pchs_amt1"] != "1300" {
			t.Fatalf("passthrough summary: %v", summary)
		}
	})
}

// A paper execution profile must pick the paper TR (VTTS3012R) and never send
// the real-account TTTS3012R, even though the request mode is "prod". The KIS
// client accepts prod only, so the paper call is refused before any send: the
// route answers 502 with the paper TR id and the mock sees no balance request.
func TestOverseasBalanceKISPaperProfileNeverSendsRealTR(t *testing.T) {
	var excg atomic.Value
	d := kisEquityDeps(t, kisEquityHoldings, `{"rt_cd":"0","output2":[{"crcy_cd":"USD","frcr_dncl_amt_2":"5"}]}`, "", 0, nil, &excg)
	status, out := equityBalanceGetProfile(t, d, "kis", "paper", "OVRS_EXCG_CD=NASD&TR_CRCY_CD=USD")
	if excg.Load() != nil {
		t.Fatal("real-account TTTS3012R was sent for a paper profile")
	}
	if status != 502 || out["tr_id"] != "VTTS3012R" {
		t.Fatalf("paper profile: status=%d out=%v", status, out)
	}
	if asMap(out["output2"])["total_eval"] != nil {
		t.Fatalf("paper must never confirm total_eval: %v", out)
	}
}

func TestOverseasBalanceKiwoomConfirmedEquity(t *testing.T) {
	for _, tc := range []struct {
		name     string
		cashBody string
		cashFail bool
		complete bool
	}{
		{name: "complete", cashBody: `{"return_code":0,"d0_usd_fx_entr":"250.75"}`, complete: true},
		{name: "cash field missing", cashBody: `{"return_code":0}`},
		{name: "cash TR failure", cashFail: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case r.URL.Path == "/oauth2/token":
					_, _ = w.Write([]byte(`{"return_code":0,"token":"fixture","expires_in":3600}`))
				case r.Header.Get("api-id") == "ust21070":
					_, _ = w.Write([]byte(`{"return_code":0,"tot_pl_amt":"1","result_list":[` +
						`{"stk_cd":"AAPL","poss_qty":"2","now_pric":"110","evlt_amt":"220.25","crnc_code":"USD","stex_nm":"NASDAQ"},` +
						`{"stk_cd":"KO","poss_qty":"1","now_pric":"60","evlt_amt":"60","crnc_code":"USD","stex_nm":"NYSE"}]}`))
				case r.Header.Get("api-id") == "ust21160":
					if tc.cashFail {
						w.WriteHeader(http.StatusBadRequest)
						_, _ = w.Write([]byte(`{"return_code":1}`))
						return
					}
					_, _ = w.Write([]byte(tc.cashBody))
				default:
					t.Errorf("unexpected %s %s", r.URL.Path, r.Header.Get("api-id"))
				}
			}))
			t.Cleanup(server.Close)
			cfg := &config.Config{KiwoomProdApp: "fixture", KiwoomProdSec: "fixture", KiwoomProdURL: server.URL, KiwoomProdAccount: "12345678"}
			d := &Deps{Kiwoom: kiwoom.NewClient(cfg), Auth: auth.NewManager(cfg), DataRoot: t.TempDir()}
			status, out := equityBalanceGet(t, d, "kiwoom", "OVRS_EXCG_CD=NASD&TR_CRCY_CD=USD")
			if status != 200 || len(asArray(out["output1"])) != 2 {
				t.Fatalf("holdings must survive: %d %v", status, out)
			}
			requireEquity(t, out, tc.complete, 280.25, 250.75, "kiwoom_usd_d0_fx_entr")
			if asMap(out["output2"])["tot_pftrt"] == nil {
				t.Fatalf("legacy output2 field lost: %v", out["output2"])
			}
		})
	}
}

func TestOverseasBalanceLSConfirmedEquity(t *testing.T) {
	for _, tc := range []struct {
		name     string
		block3   string
		block4   string
		complete bool
	}{
		{name: "complete, other currency ignored", block3: `[{"CrcyCode":"USD","FcurrDps":"300.5"},{"CrcyCode":"HKD","FcurrDps":"9"}]`,
			block4: `[{"CrcyCode":"USD","ShtnIsuNo":"AAPL","FcurrEvalAmt":"1000"},{"CrcyCode":"HKD","ShtnIsuNo":"0700","FcurrEvalAmt":"5000"}]`, complete: true},
		{name: "cash missing", block3: `[{"CrcyCode":"USD"}]`, block4: `[{"CrcyCode":"USD","ShtnIsuNo":"AAPL","FcurrEvalAmt":"1000"}]`},
		{name: "blank-currency row", block3: `[{"CrcyCode":"USD","FcurrDps":"300.5"}]`, block4: `[{"CrcyCode":"","ShtnIsuNo":"AAPL","FcurrEvalAmt":"1000"}]`},
		{name: "missing eval amount", block3: `[{"CrcyCode":"USD","FcurrDps":"300.5"}]`, block4: `[{"CrcyCode":"USD","ShtnIsuNo":"AAPL"}]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, app, transport, _ := n6Harness(t)
			transport.reply = func(req map[string]any) (map[string]any, map[string]string) {
				var b3, b4 []any
				_ = json.Unmarshal([]byte(tc.block3), &b3)
				_ = json.Unmarshal([]byte(tc.block4), &b4)
				return map[string]any{"rsp_cd": "00000", "COSOQ00201OutBlock2": map[string]any{"ConvEvalPnlAmt": 7},
					"COSOQ00201OutBlock3": b3, "COSOQ00201OutBlock4": b4}, nil
			}
			RegisterOverseasStockAccountGenerated(app.Group("/api/overseas-stock/account"), d)
			req := httptest.NewRequest(http.MethodGet, "/api/overseas-stock/account/inquire-balance?OVRS_EXCG_CD=NAS&TR_CRCY_CD=USD", nil)
			req.Header.Set("X-Execution-Broker", "ls")
			req.Header.Set("X-Execution-Profile", "prod")
			resp, err := app.Test(req, testWaitLimitMS(t))
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			var out map[string]any
			_ = json.NewDecoder(resp.Body).Decode(&out)
			var wantRows []any
			_ = json.Unmarshal([]byte(tc.block4), &wantRows)
			if resp.StatusCode != 200 || len(asArray(out["output1"])) != len(wantRows) || transport.calls.Load() != 1 {
				t.Fatalf("status=%d calls=%d out=%v", resp.StatusCode, transport.calls.Load(), out)
			}
			requireEquity(t, out, tc.complete, 1000, 300.5, "ls_cosoq00201_fcurr_dps")
			if asMap(out["output2"])["ovrs_rlzt_pfls_amt2"] != "7" {
				t.Fatalf("legacy field lost: %v", out["output2"])
			}
		})
	}
}

func TestOverseasBalanceTossCachedAtAndFailClosed(t *testing.T) {
	holdings := `{"result":{"items":[{"symbol":"AAPL","marketCountry":"US","currency":"USD","quantity":"2","marketValue":{"purchaseAmount":"100","amount":"120"},"profitLoss":{"amount":"20","rate":"0.2"}}]}}`
	for _, tc := range []struct {
		name, cash string
		complete   bool
	}{
		{name: "complete", cash: `"250.50"`, complete: true},
		{name: "null cash", cash: `null`},
		{name: "negative cash", cash: `"-1"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/oauth2/token":
					_, _ = w.Write([]byte(`{"access_token":"test-only","expires_in":3600}`))
				case "/api/v1/accounts":
					_, _ = w.Write([]byte(`{"result":[{"accountNo":"fixture-account","accountSeq":1,"accountType":"BROKERAGE"}]}`))
				case "/api/v1/buying-power":
					_, _ = w.Write([]byte(`{"result":{"currency":"USD","cashBuyingPower":` + tc.cash + `}}`))
				case "/api/v1/holdings":
					_, _ = w.Write([]byte(holdings))
				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(upstream.Close)
			client := toss.NewClient(&config.Config{TossProdAppKey: "test-only", TossProdSecretKey: "test-only", TossProdURL: upstream.URL})
			status, out := equityBalanceGet(t, &Deps{Toss: client}, "toss", "OVRS_EXCG_CD=NAS&TR_CRCY_CD=USD")
			if status != 200 || len(asArray(out["output1"])) != 1 {
				t.Fatalf("holdings must survive: %d %v", status, out)
			}
			requireEquity(t, out, tc.complete, 120, 250.5, "toss_usd_buying_power")
		})
	}
}
