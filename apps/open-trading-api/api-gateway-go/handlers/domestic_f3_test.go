package handlers

import (
	"fmt"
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

// A real successful read establishes the timestamp; fresh-cache and failed
// refreshes must retain it. All upstreams here are local synthetic transports.
func TestSWP2F3AccountObservationTime(t *testing.T) {
	for _, provider := range []string{"kis", "ls", "kiwoom", "toss"} {
		t.Run(provider, func(t *testing.T) {
			var failed atomic.Bool
			var calls, sentAt atomic.Int64
			var d *Deps
			if provider == "ls" {
				d = sweepLSDeps(t, func(_ map[string]any) (map[string]any, string, string) {
					calls.Add(1)
					if failed.Load() {
						return map[string]any{"rsp_cd": "99999"}, "N", ""
					}
					sentAt.Store(time.Now().UnixNano())
					return map[string]any{"rsp_cd": "00000", "t0424OutBlock": map[string]any{"sunamt1": 17, "cts_expcode": ""}, "t0424OutBlock1": []any{}}, "N", ""
				})
			} else {
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					switch r.URL.Path {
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
					calls.Add(1)
					if failed.Load() {
						w.WriteHeader(http.StatusBadGateway)
						fmt.Fprint(w, `{}`)
						return
					}
					sentAt.Store(time.Now().UnixNano())
					switch r.URL.Path {
					case "/uapi/domestic-stock/v1/trading/inquire-balance":
						w.Header().Set("tr_cont", "D")
						fmt.Fprint(w, `{"rt_cd":"0","output1":[],"output2":[{"dnca_tot_amt":"17","prvs_rcdl_excc_amt":"17"}]}`)
					case "/api/dostk/acnt":
						fmt.Fprint(w, `{"return_code":0,"entr":"17","d2_entra":"17","tot_evlt_amt":"0","acnt_evlt_remn_indv_tot":[]}`)
					case "/api/v1/holdings":
						fmt.Fprint(w, `{"result":{"items":[],"marketValue":{"amount":"0"}}}`)
					case "/api/v1/buying-power":
						fmt.Fprint(w, `{"result":{"currency":"KRW","cashBuyingPower":"17"}}`)
					default:
						t.Error("unexpected upstream path")
						w.WriteHeader(http.StatusNotFound)
					}
				}))
				t.Cleanup(server.Close)
				cfg := &config.Config{MyApp: "fixture", MySec: "fixture", MyAcctStock: "12345678", MyProd: "01", ProdUrl: server.URL,
					KiwoomProdApp: "fixture", KiwoomProdSec: "fixture", KiwoomProdURL: server.URL,
					TossProdAppKey: "fixture", TossProdSecretKey: "fixture", TossProdURL: server.URL}
				manager := auth.NewManager(cfg)
				d = &Deps{Auth: manager, KIS: kis.NewClient(manager), Kiwoom: kiwoom.NewClient(cfg), Toss: toss.NewClient(cfg)}
				if provider == "kiwoom" {
					// Same reads and timestamps; only notice-68 request spacing is shortened.
					d.Kiwoom.SetAccountInterval(10 * time.Millisecond)
				}
			}
			brokers := map[string]AccountBroker{"kis": kisBroker{}, "ls": lsBroker{}, "kiwoom": kiwoomBroker{}, "toss": tossBroker{}}
			broker := brokers[provider]
			app := fiber.New()
			app.Get("/account", func(c *fiber.Ctx) error { return broker.OrderAccount(c, d, "prod") })
			app.Get("/balance", func(c *fiber.Ctx) error { return broker.Balance(c, d, "prod") })
			key := marketCacheKey("order-account", t.Name(), "prod", provider, "prod")
			balanceKey := marketCacheKey("order-account", t.Name(), "prod", provider, "prod", "balance")
			t.Cleanup(func() {
				marketDataCache.mu.Lock()
				delete(marketDataCache.items, key)
				delete(marketDataCache.items, balanceKey)
				marketDataCache.mu.Unlock()
			})
			checkTime := func(body map[string]any) string {
				t.Helper()
				stamp := asString(asMap(body["data"])["cached_at"])
				at, err := time.Parse(time.RFC3339Nano, stamp)
				if err != nil || at.UnixNano() < sentAt.Load() || at.After(time.Now()) {
					t.Fatal("cached_at must be a zoned receipt time after the upstream response")
				}
				return stamp
			}
			status, body := sweepResponse(t, app, "/balance?execution_provider="+provider)
			if status != 200 {
				t.Fatalf("balance status=%d", status)
			}
			balanceStamp := checkTime(body)
			status, body = sweepResponse(t, app, "/account?execution_provider="+provider)
			if status != 200 {
				t.Fatalf("account status=%d", status)
			}
			stamp := checkTime(body)
			reads := calls.Load()
			status, body = sweepResponse(t, app, "/account?execution_provider="+provider)
			if status != 200 || asMap(body["data"])["cached_at"] != stamp || calls.Load() != reads {
				t.Fatal("fresh cache changed the original observation")
			}
			marketDataCache.mu.Lock()
			entry, ok := marketDataCache.items[key]
			entry.expiresAt = time.Now().Add(-time.Second)
			marketDataCache.items[key] = entry
			marketDataCache.mu.Unlock()
			if !ok {
				t.Fatal("account cache not stored")
			}
			failed.Store(true)
			status, body = sweepResponse(t, app, "/account?execution_provider="+provider)
			if status != 502 || body["stale"] != true || body["status"] != "error" || asMap(body["data"])["cached_at"] != stamp || calls.Load() <= reads {
				t.Fatal("failed refresh lost or replaced the last successful observation")
			}
			if summary := asMap(asMap(body["data"])["deposit"]); summary["settlement_deposit"] != nil || summary["settlement_deposit_state"] != "unavailable" {
				t.Fatal("failed account refresh retained executable settlement cash")
			}
			status, body = sweepResponse(t, app, "/balance?execution_provider="+provider)
			if summary := asMap(body["data"]); summary["settlement_deposit"] != nil || summary["settlement_deposit_state"] != "unavailable" {
				t.Fatal("failed balance refresh retained executable settlement cash")
			}
			if status != 502 || body["stale"] != true || body["status"] != "error" || asMap(body["data"])["cached_at"] != balanceStamp {
				t.Fatal("failed balance refresh lost or replaced the last successful observation")
			}
			retained, ok := loadStaleMarketCache(key)
			if !ok || asMap(retained.payload["data"])["cached_at"] != stamp {
				t.Fatal("failed refresh rewrote the cached observation")
			}
		})
	}
}
