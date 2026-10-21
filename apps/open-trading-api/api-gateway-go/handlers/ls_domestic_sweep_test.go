package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kiwoom"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/ls"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/toss"
)

func sweepLSDeps(t *testing.T, page func(map[string]any) (map[string]any, string, string)) *Deps {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		payload, cont, key := page(req)
		json.NewEncoder(w).Encode(map[string]any{"request_id": req["request_id"], "tr": req["tr"],
			"status": 200, "result": "success", "payload": payload, "headers": map[string]string{"tr_cont": cont, "tr_cont_key": key}})
	}))
	t.Cleanup(server.Close)
	secret := filepath.Join(t.TempDir(), "synthetic-coordinator-key")
	if err := os.WriteFile(secret, []byte(strings.Repeat("f", 32)), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LS_COORDINATOR_AUTH_SECRET_FILE", secret)
	t.Setenv("LS_COORDINATOR_URL", server.URL)
	cfg := &config.Config{LSProdAccount: "fixture", LSProdAccountPassword: "fixture"}
	return &Deps{Auth: auth.NewManager(cfg), LS: ls.NewClient(cfg), DataRoot: t.TempDir()}
}

func TestSWP2LSPagesAndCursorFailure(t *testing.T) {
	for _, tr := range []string{"t0424", "t0425"} {
		t.Run(tr, func(t *testing.T) {
			loop := true
			calls := 0
			d := sweepLSDeps(t, func(req map[string]any) (map[string]any, string, string) {
				if req["tr"] == "COSOQ00201" {
					return map[string]any{"rsp_cd": "00000", "COSOQ00201OutBlock3": []any{map[string]any{"CrcyCode": "USD", "FcurrDps": 0}},
						"COSOQ00201OutBlock4": []any{}}, "N", ""
				}
				calls++
				input := asMap(asMap(req["body"])[tr+"InBlock"])
				cursorField := "cts_expcode"
				if tr == "t0425" {
					cursorField = "cts_ordno"
				}
				second := asString(input[cursorField]) == "P1"
				id, cursor, cont, key := "1", "P1", "Y", "next"
				if second {
					id = "2"
					if !loop {
						cursor, cont, key = "", "N", ""
					}
				}
				rows := []any{map[string]any{"expcode": "00000" + id, "janqty": 1, "appamt": 1000, "price": 1000, "pamt": 1000, "ordno": id, "qty": 1, "cheqty": 0, "ordrem": 1}}
				return map[string]any{"rsp_cd": "00000", tr + "OutBlock": map[string]any{cursorField: cursor, "sunamt1": 1000},
					tr + "OutBlock1": rows}, cont, key
			})
			app := fiber.New()
			app.Get("/", func(c *fiber.Ctx) error {
				if tr == "t0424" {
					return lsOrderAccount(c, d, "prod")
				}
				return lsPending(c, d, "prod")
			})
			status, _ := sweepResponse(t, app, "/")
			if status != 502 || calls != 2 {
				t.Fatalf("cursor loop accepted: status=%d calls=%d", status, calls)
			}
			loop = false
			status, body := sweepResponse(t, app, "/")
			field := "holdings"
			if tr == "t0425" {
				field = "orders"
			}
			if status != 200 || len(asArray(asMap(body["data"])[field])) != 2 || calls != 4 {
				t.Fatalf("retry did not complete pages: status=%d body=%v calls=%d", status, body, calls)
			}
			if tr == "t0424" {
				for _, repeat := range []bool{false, true} {
					loop = repeat
					got, err := (gatewayPortfolioSource{deps: d, provider: "ls"}).fetchLS(context.Background())
					want := "complete"
					if repeat {
						want = "partial"
					}
					if err != nil || len(got.Account.Holdings) != 2 || got.Account.NativeCoverage[0].HoldingsStatus != want {
						t.Fatalf("portfolio page coverage: err=%v rows=%d coverage=%+v", err, len(got.Account.Holdings), got.Account.NativeCoverage)
					}
				}
			}
		})
	}
}

func TestSWP2CashBuyableUnknownAndEstimated(t *testing.T) {
	for _, broker := range []string{"ls", "kiwoom", "toss"} {
		t.Run(broker, func(t *testing.T) {
			d := &Deps{}
			if broker == "ls" {
				d = sweepLSDeps(t, func(req map[string]any) (map[string]any, string, string) {
					return map[string]any{"rsp_cd": "00000", "CSPAQ12200OutBlock2": map[string]any{"MnyOrdAbleAmt": 1000}}, "N", ""
				})
			} else {
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					switch r.URL.Path {
					case "/oauth2/token":
						fmt.Fprint(w, `{"return_code":0,"token":"fixture","access_token":"fixture","expires_in":86400}`)
					case "/api/v1/accounts":
						fmt.Fprint(w, `{"result":[{"accountNo":"fixture","accountSeq":1,"accountType":"BROKERAGE"}]}`)
					case "/api/v1/buying-power":
						fmt.Fprint(w, `{"result":{"currency":"KRW","cashBuyingPower":"1000"}}`)
					case "/api/dostk/acnt":
						fmt.Fprint(w, `{"return_code":0,"ord_alowa":"1000"}`)
					default:
						t.Errorf("unexpected path %s", r.URL.Path)
					}
				}))
				defer server.Close()
				cfg := &config.Config{KiwoomProdApp: "fixture", KiwoomProdSec: "fixture", KiwoomProdURL: server.URL,
					TossProdAppKey: "fixture", TossProdSecretKey: "fixture", TossProdURL: server.URL}
				d.Kiwoom, d.Toss = kiwoom.NewClient(cfg), toss.NewClient(cfg)
			}
			app := fiber.New()
			app.Get("/", func(c *fiber.Ctx) error {
				price := c.QueryInt("price")
				switch broker {
				case "ls":
					return lsBuyable(c, d, "prod", "005930", price)
				case "kiwoom":
					return kiwoomBuyable(c, d, "prod", "005930", price)
				default:
					return tossBuyable(c, d, "prod", "005930", price)
				}
			})
			for _, price := range []int{0, 2000} {
				status, body := sweepResponse(t, app, fmt.Sprintf("/?price=%d", price))
				data := asMap(body["data"])
				if status != 200 || data["amount"] != float64(1000) {
					t.Fatalf("status=%d data=%v", status, data)
				}
				if price == 0 && (data["quantity"] != nil || data["quantity_state"] != "unavailable") {
					t.Fatalf("unknown market quantity became zero: %v", data)
				}
				if price > 0 && (data["quantity"] != float64(0) || data["quantity_state"] != "estimated") {
					t.Fatalf("computed zero lost: %v", data)
				}
			}
		})
	}
}

func TestSWP2LSMissingUSDIsNotConfirmedZero(t *testing.T) {
	for _, available := range []bool{false, true} {
		t.Run(fmt.Sprint(available), func(t *testing.T) {
			d := sweepLSDeps(t, func(req map[string]any) (map[string]any, string, string) {
				if req["tr"] == "t0424" {
					return map[string]any{"rsp_cd": "00000", "t0424OutBlock": map[string]any{"sunamt1": 0, "cts_expcode": ""},
						"t0424OutBlock1": []any{}}, "N", ""
				}
				if !available {
					return map[string]any{"rsp_cd": "99999"}, "N", ""
				}
				return map[string]any{"rsp_cd": "00000", "COSOQ00201OutBlock3": []any{map[string]any{"CrcyCode": "USD", "FcurrDps": 0}},
					"COSOQ00201OutBlock4": []any{}}, "N", ""
			})
			got, err := (gatewayPortfolioSource{deps: d, provider: "ls"}).fetchLS(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			usd := got.Account.NativeCoverage[1]
			want := "unavailable"
			if available {
				want = "complete"
			}
			if usd.CashStatus != want || usd.HoldingsStatus != want || got.Account.NativeCoverage[0].HoldingsStatus != "complete" {
				t.Fatalf("currency coverage: %+v", got.Account.NativeCoverage)
			}
			if !available {
				for _, cash := range got.Account.Cash {
					if cash.Currency == "USD" {
						t.Fatalf("unqueried USD became cash: %+v", cash)
					}
				}
				if got.Account.ValuationStatus != "partial" {
					t.Fatal("failed USD became complete account")
				}
			}

		})
	}
}
