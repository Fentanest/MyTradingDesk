package main

import (
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/logger"
	"github.com/gofiber/fiber/v2/middleware/recover"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/handlers"
)

// The retired-routes observe middleware was removed, but the five product
// groups it used to register are now unconditional. These assertions keep the
// former register-mode regressions: LS futures routes first, CORS and the
// legacy-mode gate on the LS aliases, and execution-provider gates on the
// order/account groups.
func productGroupTestApp() *fiber.App {
	deps := &handlers.Deps{}
	app := fiber.New()
	app.Use(handlers.StandardizeHTTPErrors)
	app.Use(recover.New())
	app.Use(logger.New())
	app.Use(gatewayCORS())
	app.Use(handlers.RejectLegacyTradeMode)
	registerProductGroupRoutes(app.Group("/api"), deps)
	return app
}

func productGroupStack(app *fiber.App) string {
	var b strings.Builder
	for _, method := range app.Stack() {
		for _, route := range method {
			b.WriteString(route.Method)
			b.WriteByte(' ')
			b.WriteString(route.Path)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

func TestProductGroupRoutesAlwaysRegistered(t *testing.T) {
	app := productGroupTestApp()
	stack := productGroupStack(app)
	for _, route := range []string{
		"GET /api/domestic-bond/quote/inquire-price",
		"POST /api/domestic-bond/order/buy",
		"GET /api/domestic-bond/account/inquire-balance",
		"GET /api/domestic-fo/quote/ls-summary",
		"GET /api/domestic-fo/quote/inquire-price",
		"GET /api/overseas-fo/quote/ls-proxy/:product",
		"GET /api/elw/quote/indicator",
		"GET /api/etfetn/quote/inquire-price",
	} {
		if !strings.Contains(stack, route+"\n") {
			t.Fatalf("missing %s\n%s", route, stack)
		}
	}
	if strings.Index(stack, "GET /api/domestic-fo/quote/ls-summary") > strings.Index(stack, "GET /api/domestic-fo/quote/inquire-price") {
		t.Fatalf("LS summary registered after the generated KIS route\n%s", stack)
	}
	if strings.Index(stack, "GET /api/overseas-fo/quote/ls-proxy/:product") > strings.Index(stack, "GET /api/overseas-fo/quote/inquire-price") {
		t.Fatalf("LS proxy registered after the generated KIS route\n%s", stack)
	}
}

func TestProductGroupLSRoutesKeepCORSAndLegacyGate(t *testing.T) {
	app := productGroupTestApp()
	for _, path := range []string{
		"/api/domestic-fo/quote/ls-summary",
		"/api/overseas-fo/quote/ls-proxy/NQ",
	} {
		get := httptest.NewRequest("GET", path, nil)
		get.Header.Set("Origin", "https://example.test")
		res, err := app.Test(get, -1)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode != 503 || res.Header.Get("Access-Control-Allow-Origin") != "*" {
			t.Fatalf("%s GET: status=%d origin=%q", path, res.StatusCode, res.Header.Get("Access-Control-Allow-Origin"))
		}
		legacy := httptest.NewRequest("GET", path+"?mode=paper", nil)
		res, err = app.Test(legacy, -1)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if res.StatusCode != 400 || !strings.Contains(string(body), "실전 계좌 연결만 지원합니다") || strings.Contains(string(body), "paper") {
			t.Fatalf("%s legacy: status=%d body=%s", path, res.StatusCode, body)
		}
		preflight := httptest.NewRequest("OPTIONS", path, nil)
		preflight.Header.Set("Origin", "https://example.test")
		preflight.Header.Set("Access-Control-Request-Method", "GET")
		res, err = app.Test(preflight, -1)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode != 204 || res.Header.Get("Access-Control-Allow-Origin") != "*" {
			t.Fatalf("%s OPTIONS: status=%d origin=%q", path, res.StatusCode, res.Header.Get("Access-Control-Allow-Origin"))
		}
	}
}

func TestProductGroupOrderAndAccountRequireExecutionProvider(t *testing.T) {
	app := productGroupTestApp()
	for _, target := range []struct{ method, path string }{
		{"POST", "/api/domestic-bond/order/buy"},
		{"GET", "/api/domestic-bond/account/inquire-balance"},
		{"POST", "/api/domestic-fo/order/order"},
		{"GET", "/api/domestic-fo/account/inquire-balance"},
		{"POST", "/api/overseas-fo/order/order"},
		{"GET", "/api/overseas-fo/account/inquire-ccld"},
	} {
		res, err := app.Test(httptest.NewRequest(target.method, target.path, nil), -1)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if res.StatusCode != 400 || !strings.Contains(string(body), "사용할 증권사를 계좌 설정에서 선택해 주세요") {
			t.Fatalf("%s %s: status=%d body=%s", target.method, target.path, res.StatusCode, body)
		}
	}
}
