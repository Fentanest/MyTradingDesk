package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	authpkg "github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	lspkg "github.com/koreainvestment/open-trading-api/api-gateway-go/ls"
)

func newDryRunTestManager(t *testing.T) *authpkg.Manager {
	t.Helper()

	expiresAt := time.Now().In(kstZone).Add(2 * time.Hour).Format("2006-01-02 15:04:05")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/oauth2/tokenP" {
			t.Fatalf("unexpected token path: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"TOK","access_token_token_expired":"` + expiresAt + `"}`))
	}))
	t.Cleanup(server.Close)

	return authpkg.NewManager(&config.Config{
		MyApp:   "prod-app",
		MySec:   "prod-sec",
		ProdUrl: server.URL,
	})
}

func fixedOrderTestAuthority() *OrderAuthority {
	return &OrderAuthority{Now: func() time.Time {
		return time.Date(2026, 9, 21, 5, 0, 0, 0, time.UTC)
	}}
}

func TestRegisterOrdersExecuteReturnsStructuredAuthError(t *testing.T) {
	t.Setenv("WTS_LIVE_ORDERS_ENABLED", "true")

	app := fiber.New()
	RegisterOrders(app.Group("/api/domestic-stock/order"), &Deps{Auth: authpkg.NewManager(nil), RustEngine: "http://core-engine:2998", OrderAuthority: fixedOrderTestAuthority()})

	req := httptest.NewRequest(http.MethodPost, "/api/domestic-stock/order/execute", strings.NewReader(`{"stock_code":"005930","action":"BUY","price":70000,"quantity":1}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Confirm-Live", "yes")
	req.Header.Set("X-Execution-Broker", "kis")
	resp, err := app.Test(req, testWaitLimitMS(t))
	if err != nil {
		t.Fatalf("execute request failed: %v", err)
	}
	defer resp.Body.Close()

	body := mustReadBody(t, resp.Body)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d body=%s", resp.StatusCode, body)
	}
	assertBodyContains(t, body, `"error_code":"config_missing"`)
	assertBodyContains(t, body, `"retryable":false`)
	assertBodyContains(t, body, `"trace_id":"`)
}

func TestRegisterOrdersLiveMutationsStopAt403WithoutConfirmation(t *testing.T) {
	t.Setenv("WTS_LIVE_ORDERS_ENABLED", "true")

	app := fiber.New()
	RegisterOrders(
		app.Group("/api/domestic-stock/order"),
		&Deps{Auth: authpkg.NewManager(nil), RustEngine: "http://must-not-be-called.invalid", OrderAuthority: fixedOrderTestAuthority()},
	)

	for _, tc := range []struct {
		name, path, body string
	}{
		{"execute", "/api/domestic-stock/order/execute", `{"stock_code":"005930","action":"BUY","price":70000,"quantity":1}`},
		{"cancel", "/api/domestic-stock/order/cancel", `{"order_no":"12345"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			resp, err := app.Test(req, testWaitLimitMS(t))
			if err != nil {
				t.Fatalf("protected mutation request failed: %v", err)
			}
			defer resp.Body.Close()
			body := mustReadBody(t, resp.Body)
			if resp.StatusCode != http.StatusForbidden {
				t.Fatalf("expected 403 before auth/session/broker, got %d body=%s", resp.StatusCode, body)
			}
			assertBodyContains(t, body, "X-Confirm-Live")
		})
	}
}

func TestRegisterOrdersCancelReturnsStructuredAuthError(t *testing.T) {
	t.Setenv("WTS_LIVE_ORDERS_ENABLED", "true")

	app := fiber.New()
	RegisterOrders(app.Group("/api/domestic-stock/order"), &Deps{Auth: authpkg.NewManager(nil), RustEngine: "http://core-engine:2998", OrderAuthority: fixedOrderTestAuthority()})

	req := httptest.NewRequest(http.MethodPost, "/api/domestic-stock/order/cancel", strings.NewReader(`{"order_no":"12345"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Confirm-Live", "yes")
	req.Header.Set("X-Execution-Broker", "kis")
	resp, err := app.Test(req, testWaitLimitMS(t))
	if err != nil {
		t.Fatalf("cancel request failed: %v", err)
	}
	defer resp.Body.Close()

	body := mustReadBody(t, resp.Body)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d body=%s", resp.StatusCode, body)
	}
	assertBodyContains(t, body, `"error_code":"config_missing"`)
	assertBodyContains(t, body, `"retryable":false`)
	assertBodyContains(t, body, `"trace_id":"`)
}

func TestRegisterOrdersExecuteWritesAuditEvent(t *testing.T) {
	t.Setenv("WTS_LIVE_ORDERS_ENABLED", "true")

	tmp := t.TempDir()
	app := fiber.New()
	RegisterOrders(app.Group("/api/domestic-stock/order"), &Deps{
		Auth:           authpkg.NewManager(nil),
		RustEngine:     "http://core-engine:2998",
		DataRoot:       tmp,
		OrderAuthority: fixedOrderTestAuthority(),
	})

	req := httptest.NewRequest(http.MethodPost, "/api/domestic-stock/order/execute", strings.NewReader(`{"stock_code":"005930","action":"BUY","price":70000,"quantity":1}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Confirm-Live", "yes")
	req.Header.Set("X-Execution-Broker", "kis")
	resp, err := app.Test(req, testWaitLimitMS(t))
	if err != nil {
		t.Fatalf("execute request failed: %v", err)
	}
	resp.Body.Close()

	raw, err := os.ReadFile(filepath.Join(tmp, "diagnostics", "api-gateway", "write-audit", "write-events.jsonl"))
	if err != nil {
		t.Fatalf("read audit log failed: %v", err)
	}
	body := string(raw)
	assertBodyContains(t, body, `"category":"order"`)
	assertBodyContains(t, body, `"operation":"execute"`)
	assertBodyContains(t, body, `"outcome":"error"`)
	assertBodyContains(t, body, `"stock_code":"005930"`)
	assertBodyContains(t, body, `"trace_id":"`)
}

func TestRegisterOrdersExecuteDryRunReturnsSuccessWithoutLiveHeader(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	app := fiber.New()
	RegisterOrders(app.Group("/api/domestic-stock/order"), &Deps{
		Auth:           newDryRunTestManager(t),
		DataRoot:       tmp,
		OrderAuthority: fixedOrderTestAuthority(),
	})

	req := httptest.NewRequest(http.MethodPost, "/api/domestic-stock/order/execute?mode=prod", strings.NewReader(`{"stock_code":"005930","action":"BUY","price":70000,"quantity":1,"dry_run":true}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req, testWaitLimitMS(t))
	if err != nil {
		t.Fatalf("execute dry-run request failed: %v", err)
	}
	defer resp.Body.Close()

	body := mustReadBody(t, resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", resp.StatusCode, body)
	}
	assertBodyContains(t, body, `"status":"success"`)
	assertBodyContains(t, body, `"dry_run":true`)
	assertBodyContains(t, body, `"live_confirmation_required":true`)

	raw, err := os.ReadFile(filepath.Join(tmp, "diagnostics", "api-gateway", "write-audit", "write-events.jsonl"))
	if err != nil {
		t.Fatalf("read audit log failed: %v", err)
	}
	audit := string(raw)
	assertBodyContains(t, audit, `"operation":"execute"`)
	assertBodyContains(t, audit, `"dry_run":true`)
	assertBodyContains(t, audit, `"outcome":"success"`)
}

func TestRegisterOrdersCancelDryRunKeepsCancelContract(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	app := fiber.New()
	RegisterOrders(app.Group("/api/domestic-stock/order"), &Deps{
		Auth:           newDryRunTestManager(t),
		DataRoot:       tmp,
		OrderAuthority: fixedOrderTestAuthority(),
	})

	req := httptest.NewRequest(http.MethodPost, "/api/domestic-stock/order/cancel?mode=prod", strings.NewReader(`{"order_no":"12345","rvse_cncl_dvsn_cd":"01","qty":2,"price":71000,"dry_run":true}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req, testWaitLimitMS(t))
	if err != nil {
		t.Fatalf("cancel dry-run request failed: %v", err)
	}
	defer resp.Body.Close()

	body := mustReadBody(t, resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", resp.StatusCode, body)
	}
	assertBodyContains(t, body, `"status":"success"`)
	assertBodyContains(t, body, `"success":true`)
	assertBodyContains(t, body, `"order_no":"12345"`)
	assertBodyContains(t, body, `"dry_run":true`)
}

func TestNormalizeMutationPayloadBytesAddsStructuredFields(t *testing.T) {
	t.Parallel()

	body := normalizeMutationPayloadBytes(
		[]byte(`{"status":"error","message":"generic order failed: status=429 body={}"}`),
		http.StatusOK,
		"mut-test",
	)

	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("unmarshal normalized payload failed: %v", err)
	}
	if got := asString(payload["error_code"]); got != "upstream_rate_limited" {
		t.Fatalf("expected upstream_rate_limited, got %q", got)
	}
	if got := asString(payload["trace_id"]); got != "mut-test" {
		t.Fatalf("expected trace_id mut-test, got %q", got)
	}
	if retryable, ok := payload["retryable"].(bool); !ok || retryable {
		t.Fatalf("a broker 429 is a received rejection, not a pre-send retry: %#v", payload["retryable"])
	}
	if got := asString(payload["upstream_status"]); got != "429" {
		t.Fatalf("expected upstream_status=429, got %q", got)
	}
}

func TestLSResultIndeterminateIsStructuredAndForbidsRetry(t *testing.T) {
	t.Parallel()
	app := fiber.New()
	app.Post("/order", func(c *fiber.Ctx) error {
		return formatBrokerErr(c, &lspkg.ResultIndeterminateError{
			TR: "CSPAT00601", Result: "transport_error",
		})
	})

	resp, err := app.Test(httptest.NewRequest(http.MethodPost, "/order", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body := mustReadBody(t, resp.Body)
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("status=%d body=%s", resp.StatusCode, body)
	}
	assertBodyContains(t, body, `"error_code":"result_indeterminate"`)
	assertBodyContains(t, body, `"result_status":"indeterminate"`)
	assertBodyContains(t, body, `"retryable":false`)
	assertBodyContains(t, body, `"upstream_result":"transport_error"`)
	assertBodyContains(t, body, "같은 주문을 다시 보내지 말고")
}

func TestProxyPostTRReturnsStructuredAuthErrorAndAudit(t *testing.T) {
	t.Setenv("WTS_LIVE_ORDERS_ENABLED", "true")

	tmp := t.TempDir()
	app := fiber.New()
	app.Post(
		"/api/overseas-stock/order/order",
		proxyPostTR(
			&Deps{
				Auth:       authpkg.NewManager(nil),
				RustEngine: "http://core-engine:2998",
				DataRoot:   tmp,
			},
			"/uapi/overseas-stock/v1/trading/order",
			TRID{Real: "TTTT1002U", Paper: "TTTS1002U"},
		),
	)

	req := httptest.NewRequest(http.MethodPost, "/api/overseas-stock/order/order", strings.NewReader(`{"ord_dv":"sell","OVRS_EXCG_CD":"NASD","PDNO":"AAPL","ORD_QTY":"2","OVRS_ORD_UNPR":"161.5"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Confirm-Live", "yes")
	resp, err := app.Test(req, testWaitLimitMS(t))
	if err != nil {
		t.Fatalf("proxy order request failed: %v", err)
	}
	defer resp.Body.Close()

	body := mustReadBody(t, resp.Body)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d body=%s", resp.StatusCode, body)
	}
	assertBodyContains(t, body, `"error_code":"config_missing"`)
	assertBodyContains(t, body, `"trace_id":"`)

	raw, err := os.ReadFile(filepath.Join(tmp, "diagnostics", "api-gateway", "write-audit", "write-events.jsonl"))
	if err != nil {
		t.Fatalf("read audit log failed: %v", err)
	}
	audit := string(raw)
	assertBodyContains(t, audit, `"operation":"order"`)
	assertBodyContains(t, audit, `"stock_code":"AAPL"`)
	assertBodyContains(t, audit, `"exchange":"NASD"`)
	assertBodyContains(t, audit, `"trace_id":"`)
}

func TestProxyPostTRStopsAt403WithoutConfirmation(t *testing.T) {
	t.Setenv("WTS_LIVE_ORDERS_ENABLED", "true")

	app := fiber.New()
	app.Post(
		"/api/overseas-stock/order/order",
		proxyPostTR(
			&Deps{Auth: authpkg.NewManager(nil), RustEngine: "http://must-not-be-called.invalid"},
			"/uapi/overseas-stock/v1/trading/order",
			TRID{Real: "TTTT1002U", Paper: "TTTS1002U"},
		),
	)
	req := httptest.NewRequest(
		http.MethodPost,
		"/api/overseas-stock/order/order",
		strings.NewReader(`{"ord_dv":"buy","OVRS_EXCG_CD":"NASD","PDNO":"AAPL","ORD_QTY":"1","OVRS_ORD_UNPR":"100"}`),
	)
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req, testWaitLimitMS(t))
	if err != nil {
		t.Fatalf("protected overseas mutation request failed: %v", err)
	}
	defer resp.Body.Close()
	body := mustReadBody(t, resp.Body)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 before auth/upstream, got %d body=%s", resp.StatusCode, body)
	}
	assertBodyContains(t, body, "X-Confirm-Live")
}

func TestProxyPostTRDryRunReturnsSuccessWithoutLiveHeader(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	app := fiber.New()
	app.Post(
		"/api/overseas-stock/order/order",
		proxyPostTR(
			&Deps{
				Auth:     newDryRunTestManager(t),
				DataRoot: tmp,
			},
			"/uapi/overseas-stock/v1/trading/order",
			TRID{Real: "TTTT1002U", Paper: "TTTS1002U"},
		),
	)

	req := httptest.NewRequest(http.MethodPost, "/api/overseas-stock/order/order?mode=prod", strings.NewReader(`{"ord_dv":"sell","OVRS_EXCG_CD":"NASD","PDNO":"AAPL","ORD_QTY":"2","OVRS_ORD_UNPR":"161.5","dry_run":true}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req, testWaitLimitMS(t))
	if err != nil {
		t.Fatalf("proxy dry-run request failed: %v", err)
	}
	defer resp.Body.Close()

	body := mustReadBody(t, resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", resp.StatusCode, body)
	}
	assertBodyContains(t, body, `"status":"success"`)
	assertBodyContains(t, body, `"dry_run":true`)

	raw, err := os.ReadFile(filepath.Join(tmp, "diagnostics", "api-gateway", "write-audit", "write-events.jsonl"))
	if err != nil {
		t.Fatalf("read audit log failed: %v", err)
	}
	audit := string(raw)
	assertBodyContains(t, audit, `"operation":"order"`)
	assertBodyContains(t, audit, `"dry_run":true`)
	assertBodyContains(t, audit, `"stock_code":"AAPL"`)
}
