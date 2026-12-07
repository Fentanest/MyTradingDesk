package handlers

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/toss"
)

func TestOverseasTossBalanceUsesMarketValuePurchaseAmount(t *testing.T) {
	// Official holdings filteredByUsSymbol example, with one counterexample per failure mode.
	const example = `{"symbol":"AAPL","name":"Apple Inc.","marketCountry":"US","currency":"USD","quantity":"10","lastPrice":"170.00","averagePurchasePrice":"150.00","marketValue":{"purchaseAmount":"1500.00","amount":"1700.00","amountAfterCost":"1650.00"},"profitLoss":{"amount":"200.00","amountAfterCost":"150.00","rate":"0.1333","rateAfterCost":"0.10"}}`
	for _, tc := range []struct {
		name                      string
		missing, invalid, partial bool
	}{
		{name: "MissingAll", missing: true},
		{name: "MissingSome", missing: true, partial: true},
		{name: "NonNumeric", invalid: true},
		{name: "SpecExample"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var row map[string]any
			if err := json.Unmarshal([]byte(example), &row); err != nil {
				t.Fatal(err)
			}
			rows := []any{}
			if tc.partial {
				var valid map[string]any
				if err := json.Unmarshal([]byte(example), &valid); err != nil {
					t.Fatal(err)
				}
				rows = append(rows, valid)
				row["symbol"] = "MSFT"
			}
			if tc.missing {
				delete(asMap(row["marketValue"]), "purchaseAmount")
			}
			if tc.invalid {
				asMap(row["marketValue"])["purchaseAmount"] = "not-a-number"
				row["totalPurchaseAmount"], row["purchaseAmount"] = "invalid", "unknown"
			}
			if tc.missing && !tc.partial {
				delete(row, "profitLoss")
			}
			rows = append(rows, row)
			payload, err := json.Marshal(map[string]any{"result": map[string]any{"items": rows}})
			if err != nil {
				t.Fatal(err)
			}
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/oauth2/token":
					_, _ = w.Write([]byte(`{"access_token":"test-only","expires_in":3600}`))
				case "/api/v1/accounts":
					_, _ = w.Write([]byte(`{"result":[{"accountNo":"fixture-account","accountSeq":1,"accountType":"BROKERAGE"}]}`))
				case "/api/v1/buying-power":
					if r.Method != "GET" || r.URL.Query().Get("currency") != "USD" {
						t.Error("wrong cash request")
					}
					if tc.invalid {
						_, _ = w.Write([]byte(`{"result":{"currency":"USD","cashBuyingPower":null}}`))
					} else {
						_, _ = w.Write([]byte(`{"result":{"currency":"USD","cashBuyingPower":"250.50"}}`))
					}
				case "/api/v1/holdings":
					if r.Method != http.MethodGet {
						t.Errorf("holdings method = %s, want GET", r.Method)
					}
					_, _ = w.Write(payload)
				default:
					t.Errorf("unexpected upstream path %q", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(upstream.Close)
			client := toss.NewClient(&config.Config{TossProdAppKey: "test-only", TossProdSecretKey: "test-only", TossProdURL: upstream.URL})
			app := fiber.New()
			RegisterOverseasStockAccountGenerated(app.Group("/api/overseas-stock/account"), &Deps{Toss: client})
			req := httptest.NewRequest(http.MethodGet, "/api/overseas-stock/account/inquire-balance?OVRS_EXCG_CD=NAS&TR_CRCY_CD=USD", nil)
			req.Header.Set("X-Execution-Broker", "toss")
			req.Header.Set("X-Execution-Profile", "prod")
			resp, err := app.Test(req, testWaitLimitMS(t))
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			var result map[string]any
			if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status=%d, want 200", resp.StatusCode)
			}
			summary := asMap(result["output2"])
			if tc.invalid {
				// SW-INT2 G1: unknown cash leaves the account total unknown (null).
				if summary["valuation_status"] != "partial" || summary["cash_amount"] != nil || summary["total_eval"] != nil {
					t.Fatal("missing cash fabricated")
				}
			} else if summary["cash_amount"] != 250.5 || summary["valuation_status"] != "complete" || summary["total_eval"] != summary["tot_evlu_amt"].(float64)+250.5 {
				t.Fatal("cash not included")
			}
			var wantBuy, wantRate any
			if !tc.missing && !tc.invalid {
				wantBuy, wantRate = float64(1500), 200.0/1500*100
			}
			var wantPnl any = float64(200 * len(rows))
			if tc.missing && !tc.partial {
				wantPnl = nil // a missing profit is unknown, not 0
			}

			for key, want := range map[string]any{
				"frcr_buy_amt_smtl2": wantBuy, "tot_evlu_amt": float64(1700 * len(rows)),
				"tot_evlu_pfls_amt": wantPnl, "tot_pftrt": wantRate,
			} {
				if got, exists := summary[key]; !exists || got != want {
					t.Errorf("%s=%v (exists=%v), want %v", key, got, exists, want)
				}
			}
			output := asArray(result["output1"])
			if len(output) != len(rows) {
				t.Fatalf("holdings=%d, want %d", len(output), len(rows))
			}
			for i, item := range output {
				var rowBuy, rowPnl, rowRate any = wantBuy, float64(200), 0.1333 * 100
				if tc.partial && i == 0 {
					rowBuy = float64(1500)
				}
				if tc.missing && !tc.partial {
					rowPnl, rowRate = nil, nil
				}
				for key, want := range map[string]any{"pchs_frcr_amt": rowBuy, "frcr_evlu_pfls_amt": rowPnl, "evlu_pfls_rt": rowRate} {
					if got, exists := asMap(item)[key]; !exists || got != want {
						t.Errorf("row %d %s=%v (exists=%v), want %v", i, key, got, exists, want)
					}
				}
			}
		})
	}
}

func TestOverseasSessionPolicyMatrix(t *testing.T) {
	t.Parallel()

	if policy := overseasPolicy("ls", "daytime"); policy.Enabled || policy.Verification != "blocked" {
		t.Fatalf("LS daytime must be blocked: %+v", policy)
	}
	if policy := overseasPolicy("kiwoom", "daytime"); !policy.Enabled || policy.Verification != "verified" {
		t.Fatalf("Kiwoom daytime must be officially verified: %+v", policy)
	}
	if policy := overseasPolicy("kiwoom", "pre"); !policy.Enabled || policy.Verification != "verified" {
		t.Fatalf("Kiwoom premarket must be verified by seqid=70 (23.5h): %+v", policy)
	}
	if policy := overseasPolicy("kiwoom", "after"); !policy.Enabled || policy.Verification != "verified" {
		t.Fatalf("Kiwoom after-hours must be verified by seqid=70 (23.5h): %+v", policy)
	}
	if policy := overseasPolicy("toss", "after"); !policy.Enabled || policy.Verification != "unverified" {
		t.Fatalf("Toss after-hours must be pass-through/unverified: %+v", policy)
	}
}

func TestOverseasLSBalancePreservesKRWConvertedAndUSDFields(t *testing.T) {
	d, app, transport, _ := n6Harness(t)
	transport.reply = func(req map[string]any) (map[string]any, map[string]string) {
		if req["tr"] != "COSOQ00201" {
			t.Errorf("unexpected TR: %v", req["tr"])
		}
		return map[string]any{
			"rsp_cd":              "00000",
			"COSOQ00201OutBlock2": map[string]any{"ConvEvalPnlAmt": 1364304},
			"COSOQ00201OutBlock3": []any{map[string]any{"CrcyCode": "USD", "FcurrEvalPnlAmt": "12.34", "FcurrBuyAmt": "1234.56", "PnlRat": "1"}},
			"COSOQ00201OutBlock4": []any{map[string]any{"CrcyCode": "USD", "ShtnIsuNo": "AAPL", "AstkBalQty": 2, "FcstckUprc": "617.28", "OvrsScrtsCurpri": "623.45", "FcurrEvalAmt": "1246.90", "FcurrEvalPnlAmt": "12.34"}},
		}, nil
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
	var result map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		t.Fatal(err)
	}
	summary := asMap(result["output2"])
	if resp.StatusCode != http.StatusOK || summary["ovrs_rlzt_pfls_amt2"] != "1364304" || summary["ovrs_rlzt_pfls_crcy_cd"] != "KRW" || summary["ovrs_rlzt_pfls_label"] != "원화 환산 평가손익" {
		t.Fatalf("converted source metadata/value lost: %v", result)
	}
	if summary["tot_evlu_pfls_amt"] != "12.34" || summary["frcr_buy_amt_smtl2"] != "1234.56" {
		t.Fatalf("USD summary changed: %v", summary)
	}
	row := firstArrayObjectsByKeys(result, "output1")[0]
	for key, want := range map[string]string{"tr_crcy_cd": "USD", "pchs_avg_pric": "617.28", "now_pric2": "623.45", "ovrs_stck_evlu_amt": "1246.90", "frcr_evlu_pfls_amt": "12.34"} {
		if row[key] != want {
			t.Errorf("%s=%v, want %s", key, row[key], want)
		}
	}
	if transport.calls.Load() != 1 {
		t.Fatalf("mock calls=%d, want 1", transport.calls.Load())
	}
}

func TestPrepareOverseasCancelQuantity(t *testing.T) {
	app := fiber.New()
	app.Post("/prepare", func(c *fiber.Ctx) error {
		raw := map[string]any{
			"PDNO": "AAPL", "OVRS_EXCG_CD": "NASD", "ORGN_ODNO": "17", "RVSE_CNCL_DVSN_CD": "02",
		}
		for _, qty := range []string{"", "0", "-2", "1.5", "unknown"} {
			raw["ORD_QTY"] = qty
			_, err := prepareOverseasCall(c, "ls", "revise-cancel", raw)
			want := "ORD_QTY must be greater than 0"
			if qty == "1.5" {
				want = "ORD_QTY must be a positive whole number"
			}
			if err == nil || err.Error() != want {
				t.Errorf("LS cancel quantity %q: got %v, want %s", qty, err, want)
			}
		}
		raw["ORD_QTY"] = "3"
		ls, err := prepareOverseasCall(c, "ls", "revise-cancel", raw)
		block := asMap(ls.Body["COSAT00301InBlock1"])
		if err != nil || ls.Selector != "COSAT00301" || block["OrdPtnCode"] != "08" || block["OrdQty"] != int64(3) {
			t.Fatalf("LS cancel request: %+v, %v", ls, err)
		}
		delete(raw, "ORD_QTY")
		for _, route := range []struct{ provider, selector, path string }{
			{"kiwoom", "ust20003", "/api/us/ordr"},
			{"toss", "", "/api/v1/orders/17/cancel"},
		} {
			call, err := prepareOverseasCall(c, route.provider, "revise-cancel", raw)
			if err != nil || call.Selector != route.selector || call.Resource != route.path {
				t.Fatalf("%s cancel without quantity: %+v, %v", route.provider, call, err)
			}
			if len(call.Body) != 0 && (route.provider == "toss" || len(call.Body) != 3 || call.Body["orig_ord_no"] != "17") {
				t.Fatalf("%s cancel body must omit quantity: %v", route.provider, call.Body)
			}
		}
		raw["RVSE_CNCL_DVSN_CD"] = "01"
		raw["OVRS_ORD_UNPR"] = "10"
		ls, err = prepareOverseasCall(c, "ls", "revise-cancel", raw)
		block = asMap(ls.Body["COSAT00311InBlock1"])
		if err != nil || ls.Selector != "COSAT00311" || block["OrdPtnCode"] != "07" || block["OrdQty"] != int64(0) {
			t.Fatalf("LS modify request: %+v, %v", ls, err)
		}
		return c.SendStatus(http.StatusOK)
	})
	resp, err := app.Test(httptest.NewRequest(http.MethodPost, "/prepare", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("prepare fixture returned HTTP %d", resp.StatusCode)
	}
}

func TestPrepareOverseasCallsUseDocumentedBrokerFields(t *testing.T) {
	t.Parallel()

	app := fiber.New()
	app.Post("/prepare", func(c *fiber.Ctx) error {
		tests := []struct {
			provider  string
			wantID    string
			wantPath  string
			wantKey   string
			wantValue string
		}{
			{"kiwoom", "ust20000", "/api/us/ordr", "stex_tp", "ND"},
			{"ls", "COSAT00301", "/overseas-stock/order", "OrdMktCode", "82"},
			{"toss", "", "/api/v1/orders", "symbol", "AAPL"},
		}
		base := map[string]any{"PDNO": "AAPL", "OVRS_EXCG_CD": "NAS", "ORD_QTY": "2", "OVRS_ORD_UNPR": "201.25", "ord_dv": "buy"}
		for _, tc := range tests {
			prepared, err := prepareOverseasCall(c, tc.provider, "order", base)
			if err != nil {
				t.Fatalf("%s prepare failed: %v", tc.provider, err)
			}
			if prepared.Selector != tc.wantID || prepared.Resource != tc.wantPath {
				t.Fatalf("%s route mismatch: %+v", tc.provider, prepared)
			}
			body := prepared.Body
			if tc.provider == "ls" {
				body = asMap(body["COSAT00301InBlock1"])
			}
			if got := mapString(body, tc.wantKey); got != tc.wantValue {
				t.Fatalf("%s %s=%q, want %q (body=%v)", tc.provider, tc.wantKey, got, tc.wantValue, body)
			}
		}
		return c.SendStatus(http.StatusNoContent)
	})

	req := httptest.NewRequest(http.MethodPost, "/prepare", nil)
	resp, err := app.Test(req, testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("unexpected status %d", resp.StatusCode)
	}
}

func TestPrepareOverseasCallRejectsUndocumentedLSAmex(t *testing.T) {
	t.Parallel()

	app := fiber.New()
	app.Post("/prepare", func(c *fiber.Ctx) error {
		_, err := prepareOverseasCall(c, "ls", "order", map[string]any{"PDNO": "XYZ", "OVRS_EXCG_CD": "AMS", "ORD_QTY": "1", "OVRS_ORD_UNPR": "10", "ord_dv": "buy"})
		if err == nil || !strings.Contains(err.Error(), "AMEX") {
			t.Fatalf("expected explicit LS AMEX rejection, got %v", err)
		}
		return c.SendStatus(http.StatusNoContent)
	})
	resp, err := app.Test(httptest.NewRequest(http.MethodPost, "/prepare", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
}

func TestOverseasOrderMiddlewareDryRunNeverCallsBroker(t *testing.T) {
	t.Parallel()

	app := fiber.New()
	d := &Deps{DataRoot: t.TempDir()}
	group := app.Group("/api/overseas-stock/order")
	RegisterOverseasStockOrderGenerated(group, d)
	group.Post("/order", func(c *fiber.Ctx) error {
		t.Fatal("non-KIS dry-run must be consumed before generated KIS handler")
		return nil
	})
	req := httptest.NewRequest(http.MethodPost, "/api/overseas-stock/order/order", strings.NewReader(`{"PDNO":"AAPL","OVRS_EXCG_CD":"NAS","ORD_QTY":"2","OVRS_ORD_UNPR":"201.25","ord_dv":"buy","session":"regular","dry_run":true}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Execution-Broker", "kiwoom")
	resp, err := app.Test(req, testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d body=%s", resp.StatusCode, body)
	}
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatal(err)
	}
	if payload["status"] != "success" || payload["dry_run"] != true || payload["broker"] != "kiwoom" {
		t.Fatalf("unexpected dry-run envelope: %s", body)
	}
	data := asMap(payload["data"])
	prepared := asMap(data["adapter_request"])
	if mapString(prepared, "Selector") != "ust20000" && mapString(prepared, "selector") != "ust20000" {
		t.Fatalf("dry-run must disclose ust20000 adapter request: %s", body)
	}
}

func TestOverseasOrderMiddlewareBlocksLSDaytimeBeforeBroker(t *testing.T) {
	t.Parallel()

	app := fiber.New()
	group := app.Group("/api/overseas-stock/order")
	RegisterOverseasStockOrderGenerated(group, &Deps{})
	group.Post("/daytime-order", func(c *fiber.Ctx) error { return c.SendStatus(http.StatusTeapot) })
	req := httptest.NewRequest(http.MethodPost, "/api/overseas-stock/order/daytime-order", strings.NewReader(`{"PDNO":"AAPL","OVRS_EXCG_CD":"NASD","ORD_QTY":"1","OVRS_ORD_UNPR":"200","order_dv":"buy","dry_run":true}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Execution-Broker", "ls")
	resp, err := app.Test(req, testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(string(body), "주간거래") {
		t.Fatalf("expected explicit LS daytime block, status=%d body=%s", resp.StatusCode, body)
	}
}

func TestOverseasCapabilitiesUsesAccountBrokerCapability(t *testing.T) {
	t.Parallel()

	app := fiber.New()
	RegisterOverseasBrokerCapabilities(app.Group("/api/overseas-stock"), &Deps{})
	req := httptest.NewRequest(http.MethodGet, "/api/overseas-stock/capabilities?session=pre", nil)
	req.Header.Set("X-Execution-Broker", "toss")
	resp, err := app.Test(req, testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"overseas":true`) || !strings.Contains(string(body), `"reservation":false`) || !strings.Contains(string(body), `"broker":"toss"`) {
		t.Fatalf("capability response must come from brokerFor(...).Capabilities(): status=%d body=%s", resp.StatusCode, body)
	}
}

func TestOverseasCapabilitiesExposeKISReservationSupport(t *testing.T) {
	t.Parallel()

	app := fiber.New()
	RegisterOverseasBrokerCapabilities(app.Group("/api/overseas-stock"), &Deps{})
	req := httptest.NewRequest(http.MethodGet, "/api/overseas-stock/capabilities?session=regular", nil)
	req.Header.Set("X-Execution-Broker", "kis")
	resp, err := app.Test(req, testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"reservation":true`) || !strings.Contains(string(body), `"broker":"kis"`) {
		t.Fatalf("KIS reservation capability missing: status=%d body=%s", resp.StatusCode, body)
	}
}
