package handlers

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gofiber/fiber/v2"
)

func TestRegisterTradingAgentsStructuredReportProxy(t *testing.T) {
	t.Parallel()

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", r.Method)
		}
		if r.URL.Path != "/api/runs/run-structured/report/structured" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"trade_plan":{"entry_price":81500.0},"ticker":"005930"}`))
	}))
	defer upstream.Close()

	app := fiber.New()
	RegisterTradingAgents(app.Group("/api/trading-agents"), &Deps{TradingAgents: upstream.URL})

	req := httptest.NewRequest(http.MethodGet, "/api/trading-agents/reports/run-structured/structured", nil)
	resp, err := app.Test(req, testWaitLimitMS(t))
	if err != nil {
		t.Fatalf("structured proxy request failed: %v", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", resp.StatusCode, string(body))
	}
	if !bytes.Contains(body, []byte(`"entry_price":81500.0`)) {
		t.Fatalf("unexpected body: %s", string(body))
	}
}

func TestRegisterTradingAgentsExecutionAndArtifactProxies(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		method       string
		gatewayPath  string
		upstreamPath string
		body         string
	}{
		{name: "meta", method: http.MethodGet, gatewayPath: "/api/trading-agents/meta?fresh=1", upstreamPath: "/api/meta?fresh=1"},
		{name: "alpha quota", method: http.MethodGet, gatewayPath: "/api/trading-agents/alpha-vantage/quota", upstreamPath: "/api/alpha-vantage/quota"},
		{name: "cancel", method: http.MethodPost, gatewayPath: "/api/trading-agents/runs/run-1/cancel", upstreamPath: "/api/runs/run-1/cancel", body: `{}`},
		{name: "requeue", method: http.MethodPost, gatewayPath: "/api/trading-agents/runs/run-2/requeue", upstreamPath: "/api/runs/run-2/requeue", body: `{}`},
		{name: "watch job", method: http.MethodPost, gatewayPath: "/api/trading-agents/runs/run-3/watch-job", upstreamPath: "/api/runs/run-3/watch-job", body: `{"targets":["dry"],"execution_provider":"ls","quantity_per_trade":2}`},
		{name: "section docx", method: http.MethodGet, gatewayPath: "/api/trading-agents/reports/run-4/sections/final_trade_decision/docx", upstreamPath: "/api/runs/run-4/report/sections/final_trade_decision/docx"},
		{name: "agent docx", method: http.MethodGet, gatewayPath: "/api/trading-agents/reports/run-5/agents/portfolio_manager/docx", upstreamPath: "/api/runs/run-5/report/agents/portfolio_manager/docx"},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			control, _ := newTestOperatorControl(t)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != tt.method {
					t.Errorf("expected %s, got %s", tt.method, r.Method)
				}
				actualPath := r.URL.Path
				if r.URL.RawQuery != "" {
					actualPath += "?" + r.URL.RawQuery
				}
				if actualPath != tt.upstreamPath {
					t.Errorf("expected upstream path %s, got %s", tt.upstreamPath, actualPath)
				}
				body, _ := io.ReadAll(r.Body)
				if string(body) != tt.body {
					t.Errorf("expected body %q, got %q", tt.body, string(body))
				}
				w.Header().Set("Content-Disposition", `attachment; filename="artifact.docx"`)
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(w, `{"path":%q}`, actualPath)
			}))
			defer upstream.Close()

			app := fiber.New()
			RegisterTradingAgents(app.Group("/api/trading-agents"), &Deps{TradingAgents: upstream.URL, Operator: control})
			req := httptest.NewRequest(tt.method, tt.gatewayPath, bytes.NewBufferString(tt.body))
			if tt.body != "" {
				req.Header.Set("Content-Type", "application/json")
			}
			if tt.method == http.MethodPost {
				req.Header.Set(fiber.HeaderAuthorization, "Bearer "+strings.Repeat("a", 64))
			}
			resp, err := app.Test(req, testWaitLimitMS(t))
			if err != nil {
				t.Fatalf("proxy request failed: %v", err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				body, _ := io.ReadAll(resp.Body)
				t.Fatalf("expected 200, got %d body=%s", resp.StatusCode, string(body))
			}
			if got := resp.Header.Get("Content-Disposition"); got != `attachment; filename="artifact.docx"` {
				t.Fatalf("content-disposition not preserved: %q", got)
			}
		})
	}
}

func TestTradingAgentsMutationsRequireOperatorWhileReadsStayPublic(t *testing.T) {
	t.Parallel()
	control, _ := newTestOperatorControl(t)
	var upstreamCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		upstreamCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{}`)
	}))
	defer upstream.Close()

	app := fiber.New()
	RegisterTradingAgents(app.Group("/api/trading-agents"), &Deps{
		TradingAgents: upstream.URL,
		Operator:      control,
	})

	for _, path := range []string{
		"/api/trading-agents/runs",
		"/api/trading-agents/runs/run-1/cancel",
		"/api/trading-agents/runs/run-1/requeue",
		"/api/trading-agents/runs/run-1/watch-job",
	} {
		response, err := app.Test(httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(`{}`)), testWaitLimitMS(t))
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != http.StatusUnauthorized {
			t.Fatalf("POST %s without operator token = %d, want 401", path, response.StatusCode)
		}
	}
	if got := upstreamCalls.Load(); got != 0 {
		t.Fatalf("unauthorized mutations reached upstream %d times", got)
	}

	response, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/trading-agents/runs", nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("public GET /runs = %d, want 200", response.StatusCode)
	}
}
