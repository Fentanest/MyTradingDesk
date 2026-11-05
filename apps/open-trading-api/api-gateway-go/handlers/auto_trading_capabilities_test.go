package handlers

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
)

func TestAutoTradingExecutionCapabilitiesProxy(t *testing.T) {
	const body = `{"status":"success","data":{"slicing":true,"cancel":false,"venue_candidates":[]}}`
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/auto-trading/execution-capabilities" ||
			r.URL.Query().Get("market") != "us" || r.URL.Query().Get("execution_provider") != "ls" {
			t.Errorf("unexpected capability query: %s %s", r.Method, r.URL.String())
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	}))
	defer upstream.Close()
	app := fiber.New()
	RegisterAutoTrading(app.Group("/api/auto-trading"), &Deps{RustEngine: upstream.URL})
	response, err := app.Test(httptest.NewRequest(http.MethodGet,
		"/api/auto-trading/dry-run/execution-capabilities?execution_provider=ls&market=us", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	got, err := io.ReadAll(response.Body)
	if err != nil || response.StatusCode != http.StatusOK || string(got) != body {
		t.Fatalf("capability response = %d %s, err=%v", response.StatusCode, got, err)
	}
}
