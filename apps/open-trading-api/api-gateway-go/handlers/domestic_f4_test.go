package handlers

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kis"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kiwoom"
	portfoliomodel "github.com/koreainvestment/open-trading-api/api-gateway-go/portfolio"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/toss"
)

// The upstream advances a synthetic clock before each response. Failed reads
// advance it too, so retimestamping an error cannot pass as a successful receipt.
func TestSWP2F4PortfolioReceiptTime(t *testing.T) {
	for _, provider := range []string{"kis", "kiwoom", "ls", "toss"} {
		for _, fail := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/failure=%v", provider, fail), func(t *testing.T) {
				base := time.Date(2026, 10, 20, 14, 59, 59, 0, time.UTC)
				var clock, krw, usd, commission atomic.Int64
				var calls atomic.Int64
				stamp := func(currency string, success bool) {
					at := calls.Add(1)
					clock.Store(at)
					if success {
						if currency == "KRW" {
							krw.Store(at)
						}
						if currency == "USD" {
							usd.Store(at)
						}
					}
				}
				var d *Deps
				if provider == "ls" {
					d = sweepLSDeps(t, func(req map[string]any) (map[string]any, string, string) {
						if req["tr"] == "t0424" {
							input := asMap(asMap(req["body"])["t0424InBlock"])
							if asString(input["charge"]) == "1" {
								stamp("KRW", false)
								return map[string]any{"rsp_cd": "99999"}, "N", ""
							}
							second := asString(input["cts_expcode"]) != ""
							stamp("KRW", !(fail && second))
							if fail && second {
								return map[string]any{"rsp_cd": "99999"}, "N", ""
							}
							cursor, cont, key := "P1", "Y", "next"
							if second {
								cursor, cont, key = "", "N", ""
							}
							return map[string]any{"rsp_cd": "00000", "t0424OutBlock": map[string]any{"sunamt1": 17, "cts_expcode": cursor}, "t0424OutBlock1": []any{}}, cont, key
						}
						stamp("USD", !fail)
						if fail {
							return map[string]any{"rsp_cd": "99999"}, "N", ""
						}
						return map[string]any{"rsp_cd": "00000", "COSOQ00201OutBlock3": []any{map[string]any{"CrcyCode": "USD", "FcurrDps": 3}}, "COSOQ00201OutBlock4": []any{}}, "N", "unused-final-key"
					})
				} else {
					server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						path := r.URL.Path
						switch path {
						case "/oauth2/tokenP":
							fmt.Fprintf(w, `{"access_token":"fixture","access_token_token_expired":%q}`, time.Now().In(kstZone).Add(time.Hour).Format("2006-01-02 15:04:05"))
							return
						case "/oauth2/token":
							fmt.Fprint(w, `{"return_code":0,"token":"fixture","access_token":"fixture","expires_in":3600}`)
							return
						case "/api/v1/accounts":
							fmt.Fprint(w, `{"result":[{"accountNo":"fixture","accountSeq":1,"accountType":"BROKERAGE"}]}`)
							return
						}
						currency := "USD"
						isDomestic := path == "/uapi/domestic-stock/v1/trading/inquire-balance" || path == "/api/dostk/acnt"
						if isDomestic || path == "/api/v1/holdings" || r.URL.Query().Get("currency") == "KRW" {
							currency = "KRW"
						}
						second := r.URL.Query().Get("CTX_AREA_NK100") != "" || r.Header.Get("next-key") != ""
						failure := fail && path != "/api/v1/holdings" && (!isDomestic || second || r.Header.Get("api-id") == "kt00001")
						stamp(currency, !failure)
						if failure {
							w.WriteHeader(502)
							fmt.Fprint(w, `{}`)
							return
						}
						switch path {
						case "/uapi/domestic-stock/v1/trading/inquire-balance":
							next := "P1"
							w.Header().Set("tr_cont", "M")
							if second {
								next = ""
								w.Header().Set("tr_cont", "D")
							}
							fmt.Fprintf(w, `{"rt_cd":"0","ctx_area_fk100":"F","ctx_area_nk100":%q,"output1":[],"output2":[{"dnca_tot_amt":"17"}]}`, next)
						case "/uapi/overseas-stock/v1/trading/inquire-balance":
							w.Header().Set("tr_cont", "D")
							fmt.Fprint(w, `{"rt_cd":"0","output1":[],"output2":{"frcr_pchs_amt1":"0","tot_evlu_pfls_amt":"0"}}`)
						case "/uapi/overseas-stock/v1/trading/inquire-present-balance":
							fmt.Fprint(w, `{"rt_cd":"0","output2":[{"crcy_cd":"USD","frcr_dncl_amt_2":"3"}]}`)
						case "/api/dostk/acnt":
							if r.Header.Get("api-id") == "kt00018" && !second {
								w.Header().Set("cont-yn", "Y")
								w.Header().Set("next-key", "next")
							}
							fmt.Fprint(w, `{"return_code":0,"d2_entra":"17","acnt_evlt_remn_indv_tot":[]}`)
						case "/api/us/acnt":
							fmt.Fprint(w, `{"return_code":0,"result_list":[],"d0_usd_fx_entr":"3"}`)
						case "/api/v1/holdings":
							usd.Store(clock.Load())
							fmt.Fprint(w, `{"result":{"items":[]}}`)
						case "/api/v1/commissions":
							// Commission observation is independent of holdings/cash coverage.
							usd.Store(krw.Load())
							commission.Store(clock.Load())
							fmt.Fprint(w, `{"result":[{"marketCountry":"KR","commissionRate":"0.001"}]}`)
						case "/api/v1/buying-power":
							fmt.Fprintf(w, `{"result":{"currency":%q,"cashBuyingPower":"3"}}`, r.URL.Query().Get("currency"))
						default:
							t.Error("unexpected read path")
							w.WriteHeader(404)
						}
					}))
					t.Cleanup(server.Close)
					cfg := &config.Config{MyApp: "fixture", MySec: "fixture", MyAcctStock: "12345678", MyProd: "01", ProdUrl: server.URL, KiwoomProdAccount: "fixture", KiwoomProdApp: "fixture", KiwoomProdSec: "fixture", KiwoomProdURL: server.URL, TossProdAppKey: "fixture", TossProdSecretKey: "fixture", TossProdURL: server.URL}
					manager := auth.NewManager(cfg)
					d = &Deps{Auth: manager, KIS: kis.NewClient(manager), Kiwoom: kiwoom.NewClient(cfg), Toss: toss.NewClient(cfg), DataRoot: t.TempDir()}
				}
				source := gatewayPortfolioSource{provider: provider, deps: d, now: func() time.Time { return base.Add(time.Duration(clock.Load()) * time.Second) }}
				got, err := source.Fetch(context.Background(), portfoliomodel.Request{})
				if err != nil && provider == "kiwoom" && fail {
					return // every Kiwoom leg failed and a failed paged read keeps no partial balance
				}
				if err != nil {
					t.Fatal(err)
				}
				want := krw.Load()
				if usd.Load() > want {
					want = usd.Load()
				}
				if !got.Account.AsOf.Equal(base.Add(time.Duration(want) * time.Second)) {
					t.Fatalf("account receipt=%v want step=%d", got.Account.AsOf, want)
				}
				for _, c := range got.Account.NativeCoverage {
					step := krw.Load()
					if c.Currency == "USD" {
						step = usd.Load()
					}
					expected := time.Time{}
					if step > 0 {
						expected = base.Add(time.Duration(step) * time.Second)
					}
					if !c.AsOf.Equal(expected) {
						t.Errorf("%s receipt=%v want=%v", c.Currency, c.AsOf, expected)
					}
				}
				if provider == "toss" && !fail {
					if len(got.Account.BrokerCommissionRates) != 1 || !got.Account.BrokerCommissionRates[0].ObservedAt.Equal(base.Add(time.Duration(commission.Load())*time.Second)) {
						t.Fatal("commission must use its own receipt time")
					}
				}
			})
		}
	}
}

func TestSWP2F4LSOrderDate(t *testing.T) {
	for _, tc := range []struct{ name, response, request, want string }{
		{"response has priority", "20261019", "20261020", "20261019"},
		{"midnight retains requested book", "", "20261020", "20261020"},
		{"unknown stays empty", "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := map[string]any{"t0425OutBlock1": []any{map[string]any{"ordno": "1", "qty": 1, "cheqty": 0, "ordrem": 1, "price": 1000, "orddt": tc.response}}}
			got, err := lsNormalizeOrders(raw, true, tc.request)
			if err != nil || len(got) != 1 || got[0]["order_date"] != tc.want {
				t.Fatalf("order date=%v want=%s", got, tc.want)
			}
		})
	}
}

func TestSWP2F4LSOverseasPages(t *testing.T) {
	for _, tc := range []struct {
		name    string
		pages   int
		mode    string
		wantErr bool
	}{
		{"second page and terminal key", 2, "final", false},
		{"single page terminal key", 1, "final", false},
		{"Y requires key", 1, "empty", true},
		{"Y rejects repeated key", 2, "repeat", true},
		{"ten call limit", 10, "limit", true},
		{"later error preserves receipt", 2, "error", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			received := 0
			d := sweepLSDeps(t, func(req map[string]any) (map[string]any, string, string) {
				calls++
				if req["tr"] != "COSOQ00201" {
					t.Fatal("unexpected TR")
				}
				input := asMap(asMap(req["body"])["COSOQ00201InBlock1"])
				if input["BaseDt"] != "20261020" {
					t.Error("request date drifted")
				}
				if calls > 1 && asString(req["continuation_key"]) == "" {
					t.Error("missing continuation key")
				}
				if tc.mode == "error" && calls == 2 {
					return map[string]any{"rsp_cd": "99999"}, "N", ""
				}
				raw := map[string]any{"rsp_cd": "00000", "COSOQ00201OutBlock3": []any{map[string]any{"CrcyCode": "USD", "FcurrDps": 3}}, "COSOQ00201OutBlock4": []any{map[string]any{"CrcyCode": "USD", "ShtnIsuNo": fmt.Sprintf("S%d", calls), "AstkBalQty": 1}}}
				cont, key := "Y", fmt.Sprintf("P%d", calls)
				if tc.mode == "final" && calls == tc.pages {
					cont = "N"
				}
				if tc.mode == "empty" {
					key = ""
				}
				if tc.mode == "repeat" {
					key = "P1"
				}
				return raw, cont, key
			})
			source := gatewayPortfolioSource{deps: d}
			raw, err := source.lsPortfolioOverseasPages(context.Background(), "20261020", func() { received++ })
			if (err != nil) != tc.wantErr || calls != tc.pages {
				t.Fatalf("err=%v calls=%d", err, calls)
			}
			wantRows := tc.pages
			if tc.mode == "error" {
				wantRows--
			}
			if len(asArray(raw["COSOQ00201OutBlock4"])) != wantRows || received != wantRows {
				t.Fatal("lost rows or observed failed page")
			}
			if !tc.wantErr {
				if cash, ok := portfolioLSUSDCash(raw); !ok || cash != 3 {
					t.Fatal("duplicated currency summary changed cash")
				}
			}
		})
	}
}

func TestSWP2F4LSOverseasTimeBudget(t *testing.T) {
	release := make(chan struct{})
	var calls atomic.Int64
	d := sweepLSDeps(t, func(_ map[string]any) (map[string]any, string, string) {
		calls.Add(1)
		<-release
		return map[string]any{"rsp_cd": "00000", "COSOQ00201OutBlock4": []any{}}, "N", ""
	})
	// The production budget is 12s and the original window was 11~14s. The
	// injected budget keeps the same ratio: 11/12 .. 14/12 of the budget.
	const budget = 3 * time.Second
	d.OverseasRequestTimeout = budget
	if got := (&Deps{}).overseasRequestBudget(); got != 12*time.Second {
		t.Fatalf("production overseas budget=%s, want 12s", got)
	}
	// Release before sweepLSDeps closes its test server, including on assertion failure.
	defer close(release)
	started := time.Now()
	_, err := (gatewayPortfolioSource{deps: d}).lsPortfolioOverseasPages(context.Background(), "20261020", func() { t.Error("timed out response observed") })
	elapsed := time.Since(started)
	if err == nil || calls.Load() != 1 || elapsed < budget*11/12 || elapsed > budget*14/12 {
		t.Fatalf("budget err=%v calls=%d elapsed=%s", err, calls.Load(), elapsed)
	}
}
