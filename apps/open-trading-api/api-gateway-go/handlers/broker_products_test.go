package handlers

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
)

func TestOptionalRevisionPreservesNonLSPendingFields(t *testing.T) {
	// B2/CM-02 Phase 1: KIS Resolve evaluates the shared domestic routing contract
	// directly in Go from the same calendar snapshot — no Rust HTTP roundtrip.
	engineCalls := 0
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		engineCalls++
		t.Errorf("unexpected core-engine HTTP request: %s", r.URL.Path)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer engine.Close()
	a := &OrderAuthority{Calendar: n6Calendar{}, Now: func() time.Time { return time.Date(2026, 9, 4, 1, 0, 0, 0, time.UTC) }}
	d := &Deps{DataRoot: t.TempDir(), RustEngine: engine.URL, OrderAuthority: a}
	app := fiber.New()
	app.Post("/prepare", func(c *fiber.Ctx) error {
		req := OrderResolutionRequest{Operation: "new", Market: "kr", StockCode: "005930", Action: "BUY", OrderType: "market", Quantity: 1, Price: 70000}
		preview, err := a.Resolve(c, d, req)
		if err != nil {
			return err
		}
		if preview.ResolvedVenue != "KRX" || preview.ResolvedOrderTypeCode != "01" || preview.NormalizedPrice != 0 {
			t.Errorf("unexpected KIS direct resolution: %+v", preview)
		}
		resolution, err := a.Prepare(c, d, req, preview.CapabilityRevision, false, false, false)
		if err != nil || resolution != nil {
			t.Errorf("%s: optional revision must not populate orderReq.Resolution: %+v, %v", executionProvider(c, d), resolution, err)
		}
		if _, err := a.Prepare(c, d, req, "stale", false, false, false); err == nil {
			t.Error("optional revision validation was bypassed")
		}
		return c.SendStatus(204)
	})
	req := httptest.NewRequest(http.MethodPost, "/prepare", nil)
	req.Header.Set("X-Execution-Broker", "kis")
	res, err := app.Test(req, testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 204 {
		t.Fatalf("KIS preparation failed: %d", res.StatusCode)
	}
	if engineCalls != 0 {
		t.Fatalf("KIS Resolve made %d core-engine HTTP calls, want 0", engineCalls)
	}
}

func TestKISProductAccountCapabilitiesMatchDispatch(t *testing.T) {
	d := &Deps{DataRoot: t.TempDir()}
	app := fiber.New()
	calls := 0
	for product, operations := range map[BrokerProduct][]string{
		DomesticFutureOption: {"inquire-ccnl", "inquire-ccnl", "inquire-psbl-order"},
		DomesticBond:         {"inquire-daily-ccld", "inquire-psbl-rvsecncl", "inquire-psbl-order"},
		OverseasFutureOption: {"inquire-daily-ccld", "inquire-unpd", "inquire-psamount"},
	} {
		cap := brokerFor("kis").Capabilities().Products[product]
		if !cap.History || !cap.Pending || !cap.DepositOrderable {
			t.Fatalf("%s understates existing KIS account routes: %+v", product, cap)
		}
		for _, operation := range operations {
			path := "/" + string(product) + "/" + operation
			app.Get(path, brokerProductAccount(d, product, operation, func(c *fiber.Ctx) error {
				calls++
				return c.SendStatus(204)
			}))
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req.Header.Set("X-Execution-Broker", "kis")
			res, err := app.Test(req, testWaitLimitMS(t))
			if err != nil {
				t.Fatal(err)
			}
			res.Body.Close()
			if res.StatusCode != 204 {
				t.Fatalf("%s: KIS proxy not reached: %d", path, res.StatusCode)
			}
		}
	}
	if calls != 9 {
		t.Fatalf("KIS account proxy calls = %d, want 9", calls)
	}
}

// One contract matrix: unchanged KIS proxy payloads, existing overseas
// serializers and explicit unsupported products. Deps has no live clients.
func TestBrokerProductContract(t *testing.T) {
	for _, provider := range []string{"kis", "kiwoom", "ls", "toss"} {
		t.Run(provider, func(t *testing.T) {
			d := &Deps{DataRoot: t.TempDir()}
			app := fiber.New()
			calls := 0
			proxy := func(c *fiber.Ctx) error {
				calls++
				c.Set("Content-Type", "application/json")
				return c.Status(202).SendString(`{"fixture":"unchanged"}`)
			}
			for _, product := range []BrokerProduct{OverseasStock, DomesticFutureOption, DomesticBond, OverseasFutureOption} {
				app.Post("/"+string(product), brokerProductOrder(d, product, "order", proxy))
				app.Get("/"+string(product), brokerProductAccount(d, product, "inquire-balance", proxy))
				cap := brokerFor(provider).Capabilities().Products[product]
				supported := provider == "kis" || product == OverseasStock
				if cap.Order != supported || cap.ReviseCancel != supported || cap.Balance != supported {
					t.Fatalf("capability %s: %+v", product, cap)
				}
				for _, method := range []string{http.MethodPost, http.MethodGet} {
					body := `{"PDNO":"AAPL","OVRS_EXCG_CD":"NASD","ORD_QTY":"2","OVRS_ORD_UNPR":"201.25","ord_dv":"buy","session":"regular","dry_run":true}`
					req := httptest.NewRequest(method, "/"+string(product), strings.NewReader(body))
					req.Header.Set("Content-Type", "application/json")
					req.Header.Set("X-Execution-Broker", provider)
					res, err := app.Test(req, testWaitLimitMS(t))
					if err != nil {
						t.Fatal(err)
					}
					raw, _ := io.ReadAll(res.Body)
					res.Body.Close()
					if provider == "kis" {
						if res.StatusCode != 202 || string(raw) != `{"fixture":"unchanged"}` {
							t.Fatalf("KIS passthrough: %d %s", res.StatusCode, raw)
						}
						continue
					}
					if !supported {
						if res.StatusCode != 501 || !strings.Contains(string(raw), `"error_code":"broker_feature_unsupported"`) {
							t.Fatalf("unsupported %s: %d %s", product, res.StatusCode, raw)
						}
						continue
					}
					if method == http.MethodGet { // Existing adapter error, never a KIS fallback.
						if res.StatusCode != 502 || !strings.Contains(string(raw), `"message":"해외 잔고 조회 지연"`) {
							t.Fatalf("account adapter: %d %s", res.StatusCode, raw)
						}
						continue
					}
					var result struct {
						Data struct {
							AdapterRequest overseasPreparedCall `json:"adapter_request"`
						} `json:"data"`
					}
					if err := json.Unmarshal(raw, &result); err != nil {
						t.Fatal(err)
					}
					call := result.Data.AdapterRequest
					want := map[string]overseasPreparedCall{
						"kiwoom": {Provider: "kiwoom", Operation: "order", Resource: "/api/us/ordr", Selector: "ust20000", HTTPMethod: "POST", Body: map[string]any{"stex_tp": "ND", "stk_cd": "AAPL", "ord_qty": "2", "ord_uv": "201.25", "trde_tp": "00"}},
						"ls":     {Provider: "ls", Operation: "order", Resource: "/overseas-stock/order", Selector: "COSAT00301", HTTPMethod: "POST", Body: map[string]any{"COSAT00301InBlock1": map[string]any{"RecCnt": float64(1), "OrdPtnCode": "02", "OrgOrdNo": "", "OrdMktCode": "82", "IsuNo": "AAPL", "OrdQty": float64(2), "OvrsOrdPrc": 201.25, "OrdprcPtnCode": "00", "BrkTpCode": ""}}},
						"toss":   {Provider: "toss", Operation: "order", Resource: "/api/v1/orders", HTTPMethod: "POST", Body: map[string]any{"symbol": "AAPL", "side": "BUY", "orderType": "LIMIT", "timeInForce": "DAY", "quantity": "2", "price": "201.25", "confirmHighValueOrder": true}},
					}[provider]
					if provider == "toss" {
						if call.Body["clientOrderId"] == "" {
							t.Fatal("clientOrderId missing")
						}
						delete(call.Body, "clientOrderId")
					}
					if res.StatusCode != 200 || !reflect.DeepEqual(call, want) {
						t.Fatalf("serialization changed: %d %+v want %+v", res.StatusCode, call, want)
					}
				}
			}
			wantCalls := 0
			if provider == "kis" {
				wantCalls = 8
			}
			if calls != wantCalls {
				t.Fatalf("KIS calls=%d want=%d", calls, wantCalls)
			}
		})
	}
}

// Exact LS upstream request/response equivalence between the previous two-step
// client flow and gateway-owned preparation, using the existing loopback only.
func TestPreparedExecutionPreservesLSCallAndRevisionRecheck(t *testing.T) {
	t.Setenv("WTS_LIVE_ORDERS_ENABLED", "true")
	_, app, transport, _ := n6Harness(t)
	req := n6Snapshot()
	preview := n6Preview(t, app, req)
	body := map[string]any{"stock_code": req.StockCode, "action": req.Action, "order_type": req.OrderType, "price": req.Price, "quantity": req.Quantity, "venue": req.RequestedVenue, "capability_revision": preview.CapabilityRevision}
	status, before := n6Request(t, app, "/api/domestic-stock/order/execute", "ls", body)
	delete(body, "capability_revision")
	afterStatus, after := n6Request(t, app, "/api/domestic-stock/order/execute-prepared", "ls", body)
	if status != 200 || afterStatus != 200 || len(transport.bodies) != 2 {
		t.Fatalf("before=%d after=%d calls=%d %s", status, afterStatus, len(transport.bodies), after)
	}
	// Coordinator request IDs are transport-generated; compare business tuples.
	for _, key := range []string{"tr", "body", "profile"} {
		if !reflect.DeepEqual(transport.bodies[0][key], transport.bodies[1][key]) {
			t.Fatalf("%s changed", key)
		}
	}
	var a, b map[string]any
	_ = json.Unmarshal(before, &a)
	_ = json.Unmarshal(after, &b)
	delete(a, "trace_id")
	delete(b, "trace_id")
	// Business wire/result equivalence remains exact. The authenticated input
	// deadline is new diagnostic metadata and is separately asserted.
	window := asMap(transport.bodies[1]["execution_window"])
	if window["input_valid_until_utc"] == nil || window["input_validity_reason"] != "decision_input" {
		t.Fatal("authenticated input limit was lost before signed coordinator request")
	}
	for _, result := range []map[string]any{a, b} {
		delete(asMap(asMap(asMap(result["ls"])["_ls_transport"])["session"]), "input_valid_until_utc")
	}

	if !reflect.DeepEqual(a, b) {
		t.Fatalf("response changed: %s / %s", before, after)
	}
	// A supplied stale revision also fails on the prepared endpoint.
	body["capability_revision"] = "stale"
	status, _ = n6Request(t, app, "/api/domestic-stock/order/execute-prepared", "ls", body)
	if status != 400 || len(transport.bodies) != 2 {
		t.Fatalf("stale revision sent: status=%d calls=%d", status, len(transport.bodies))
	}
	normalized, err := lsNormalizeOrders(map[string]any{"t0425OutBlock1": []any{map[string]any{"ordno": "123", "orgordno": "17", "qty": 2, "cheqty": 1, "ordrem": 1, "price": 1000}}}, true)
	if err != nil || len(normalized) != 1 || normalized[0]["org_no"] != "17" {
		t.Fatalf("org_no: %+v", normalized)
	}
}
