package handlers

import (
	"encoding/json"
	"github.com/gofiber/fiber/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLiveOrdersDefaultLockBeforeCredentials(t *testing.T) {
	t.Setenv("WTS_LIVE_ORDERS_ENABLED", "")
	app := fiber.New()
	// Nil deps are deliberate: the consent check must precede credentials, reads,
	// pending-order lookups, and any transport in all mutation entry points.
	RegisterOrders(app.Group("/api/domestic-stock/order"), nil)
	RegisterN18Supervised(app.Group("/api"), nil)
	RegisterOverseasStockOrderGenerated(app.Group("/api/overseas-stock/order"), nil)
	RegisterAutoTrading(app.Group("/api/auto-trading"), nil)
	for _, tc := range []struct{ path, body string }{
		{"/api/n18/orders/prepare", `{}`},
		{"/api/n18/orders/submit", `{}`},
		{"/api/domestic-stock/order/execute", `{}`},
		{"/api/domestic-stock/order/cancel", `{"rvse_cncl_dvsn_cd":"01"}`},
		{"/api/domestic-stock/order/cancel", `{"rvse_cncl_dvsn_cd":"02"}`},
		{"/api/domestic-stock/order/order-resv", `{}`},
		{"/api/overseas-stock/order/order", `{}`},
		{"/api/auto-trading/live-order/jobs/demo/start", `{}`},
		{"/api/auto-trading/live-order/jobs/demo/run-now", `{}`},
	} {
		t.Run(tc.path+tc.body, func(t *testing.T) {
			req := httptest.NewRequest("POST", tc.path, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Confirm-Live", "yes")
			req.Header.Set("X-Execution-Broker", "kis")
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			var body map[string]any
			if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != 403 || body["code"] != liveOrdersDisabledCode || body["sent"] != false || body["message"] != liveOrdersDisabledMessage {
				t.Fatalf("%d: %v", resp.StatusCode, body)
			}
		})
	}
}

func TestLiveOrdersEnabledAndSimulationUseMockOnly(t *testing.T) {
	type mockCall struct {
		method string
		path   string
		kind   string
	}
	var calls []mockCall
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		kind := r.URL.Query().Get("workspace_kind")
		if r.Method == http.MethodPost {
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode %s %s: %v", r.Method, r.URL.Path, err)
			}
			kind, _ = body["workspace_kind"].(string)
		}
		calls = append(calls, mockCall{method: r.Method, path: r.URL.Path, kind: kind})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"success"}`))
	}))
	defer mock.Close()
	app := fiber.New()
	// Auth and broker deps remain nil so any real broker transport would fail;
	// every call for both live-order (enabled) and dry-run must hit only the mock engine.
	RegisterAutoTrading(app.Group("/api/auto-trading"), &Deps{RustEngine: mock.URL})
	for _, tc := range []struct{ flag, kind string }{{"true", "live-order"}, {"false", "dry-run"}} {
		calls = calls[:0]
		t.Setenv("WTS_LIVE_ORDERS_ENABLED", tc.flag)
		req := httptest.NewRequest("POST", "/api/auto-trading/"+tc.kind+"/jobs/demo/start", strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("%s: status = %d", tc.kind, resp.StatusCode)
		}
		want := []mockCall{
			{method: http.MethodGet, path: "/api/auto-trading/jobs/demo", kind: tc.kind},
			{method: http.MethodPost, path: "/api/auto-trading/jobs/demo/start", kind: tc.kind},
		}
		if len(calls) != len(want) {
			t.Fatalf("%s: mock calls = %+v, want %+v", tc.kind, calls, want)
		}
		for i := range want {
			if calls[i] != want[i] {
				t.Fatalf("%s: call[%d] = %+v, want %+v", tc.kind, i, calls[i], want[i])
			}
		}
	}
}

func TestLiveOrdersOffKeepsPreviewAndDryRun(t *testing.T) {
	t.Setenv("WTS_LIVE_ORDERS_ENABLED", "false")
	app := fiber.New()
	RegisterOrders(app.Group("/api/domestic-stock/order"), &Deps{Auth: newDryRunTestManager(t), OrderAuthority: fixedOrderTestAuthority()})
	req := httptest.NewRequest("POST", "/api/domestic-stock/order/execute", strings.NewReader(`{"stock_code":"005930","action":"BUY","price":70000,"quantity":1,"dry_run":true}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Execution-Broker", "kis")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&body)
	if resp.StatusCode != 200 || body["dry_run"] != true {
		t.Fatalf("%d %v", resp.StatusCode, body)
	}
	RegisterExecution(app.Group("/api/execution"), nil)
	resp, err = app.Test(httptest.NewRequest("GET", "/api/execution/live-orders", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body = nil
	_ = json.NewDecoder(resp.Body).Decode(&body)
	if resp.StatusCode != 200 || body["enabled"] != false {
		t.Fatalf("%d %v", resp.StatusCode, body)
	}
}

func TestLiveOrdersTrueAllowsOrderMock(t *testing.T) {
	t.Setenv("WTS_LIVE_ORDERS_ENABLED", "true")
	calls := 0
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/orders/proxy" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		calls++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"success","data":{"order_id":"mock-only"}}`))
	}))
	defer mock.Close()
	app := fiber.New()
	RegisterOverseasStockOrderGenerated(app.Group("/api/overseas-stock/order"), &Deps{Auth: newDryRunTestManager(t), RustEngine: mock.URL, DataRoot: t.TempDir()})
	req := httptest.NewRequest("POST", "/api/overseas-stock/order/order", strings.NewReader(`{"PDNO":"AAPL","OVRS_EXCG_CD":"NASD","ORD_QTY":"1","OVRS_ORD_UNPR":"200","ord_dv":"buy"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Execution-Broker", "kis")
	req.Header.Set("X-Confirm-Live", "yes")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || calls != 1 {
		t.Fatalf("status=%d mock calls=%d body=%s", resp.StatusCode, calls, mustReadBody(t, resp.Body))
	}
}
