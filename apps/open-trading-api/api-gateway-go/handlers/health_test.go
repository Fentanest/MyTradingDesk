package handlers

import (
	"encoding/json"
	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
)

func TestRegisterHealthReportsStructuredUpstreamStatus(t *testing.T) {
	t.Parallel()

	healthyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"healthy","service":"ok"}`))
	}))
	defer healthyServer.Close()

	okServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","service":"ok"}`))
	}))
	defer okServer.Close()

	degradedServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"error","message":"upstream down"}`))
	}))
	defer degradedServer.Close()

	app := fiber.New()
	RegisterHealth(app, &Deps{
		RustEngine:     healthyServer.URL,
		TradingAgents:  okServer.URL,
		ContextService: degradedServer.URL,
		LSCoordinator:  okServer.URL,
	}, true)

	req := httptest.NewRequest(http.MethodGet, "/health/ready", nil)
	resp, err := app.Test(req, -1)
	if err != nil {
		t.Fatalf("health request failed: %v", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected 503, got %d body=%s", resp.StatusCode, string(body))
	}
	bodyText := string(body)
	if !strings.Contains(bodyText, `"status":"degraded"`) {
		t.Fatalf("expected degraded status, got %s", bodyText)
	}
	if !strings.Contains(bodyText, `"name":"context_service"`) {
		t.Fatalf("expected context upstream entry, got %s", bodyText)
	}
	if !strings.Contains(bodyText, `"http_status":503`) {
		t.Fatalf("expected failing upstream status code, got %s", bodyText)
	}
	if !strings.Contains(bodyText, `"health_path":"/health/ready"`) {
		t.Fatalf("expected health path in response, got %s", bodyText)
	}
}

func TestRegisterHealthKeepsLivenessLocalAndLegacyReadinessAlias(t *testing.T) {
	t.Parallel()

	app := fiber.New()
	RegisterHealth(app, &Deps{}, false)

	live, err := app.Test(httptest.NewRequest(http.MethodGet, "/health/live", nil), -1)
	if err != nil {
		t.Fatalf("liveness request failed: %v", err)
	}
	defer live.Body.Close()
	liveBody, _ := io.ReadAll(live.Body)
	if live.StatusCode != http.StatusOK || !strings.Contains(string(liveBody), `"status":"live"`) {
		t.Fatalf("unexpected liveness response: status=%d body=%s", live.StatusCode, liveBody)
	}

	legacy, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/health", nil), -1)
	if err != nil {
		t.Fatalf("legacy readiness request failed: %v", err)
	}
	defer legacy.Body.Close()
	legacyBody, _ := io.ReadAll(legacy.Body)
	if legacy.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(legacyBody), `"status":"degraded"`) {
		t.Fatalf("unexpected legacy readiness response: status=%d body=%s", legacy.StatusCode, legacyBody)
	}
}

func TestProbeUpstreamHandlesMissingConfiguration(t *testing.T) {
	t.Parallel()

	probe := probeUpstream("context_service", "", "/health")
	if probe.Status != "not_configured" {
		t.Fatalf("expected not_configured, got %s", probe.Status)
	}
	if probe.Message == "" {
		t.Fatalf("expected explanatory message")
	}
}

// WTS core readiness, dependency failures and policy gates fail closed.
func TestHealthPropagatesWTSReadiness(t *testing.T) {
	if !orderguard.DefaultPolicy().Supported {
		t.Fatal("canonical order policy required")
	}
	for _, mode := range []string{"ready", "core_unready", "other_dependency", "policy"} {
		t.Run(mode, func(t *testing.T) {
			status, code := "ready", http.StatusOK
			if mode == "core_unready" {
				status, code = "not_ready", http.StatusServiceUnavailable
			}
			core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				policy := orderguard.DefaultPolicy().Readiness()
				if mode == "policy" {
					policy = map[string]any{"supported": false}
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(code)
				_ = json.NewEncoder(w).Encode(map[string]any{"status": status, "temporary_order_policy": policy})
			}))
			defer core.Close()
			other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if mode == "other_dependency" {
					w.WriteHeader(http.StatusServiceUnavailable)
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"status": "ready", "temporary_order_policy": orderguard.DefaultPolicy().Readiness()})
			}))
			defer other.Close()
			app := fiber.New()
			RegisterHealth(app, &Deps{RustEngine: core.URL, TradingAgents: other.URL, ContextService: other.URL, LSCoordinator: other.URL}, true)
			want := http.StatusOK
			if mode != "ready" {
				want = http.StatusServiceUnavailable
			}
			for _, path := range []string{"/health/ready", "/api/health"} {
				response, err := app.Test(httptest.NewRequest(http.MethodGet, path, nil), -1)
				if err != nil {
					t.Fatal(err)
				}
				var body struct {
					Status   string           `json:"status"`
					Upstream []UpstreamHealth `json:"upstream"`
				}
				err = json.NewDecoder(response.Body).Decode(&body)
				response.Body.Close()
				if err != nil {
					t.Fatal(err)
				}
				if response.StatusCode != want {
					t.Fatalf("%s code=%d want=%d payload=%+v", path, response.StatusCode, want, body)
				}
				if want == 200 && body.Status != "healthy" {
					t.Fatalf("unexpected status %s", body.Status)
				}
				if len(body.Upstream) != 4 {
					t.Fatalf("missing upstreams: %+v", body)
				}
				if body.Upstream[0].Payload["status"] != status {
					t.Fatalf("lost core readiness details: %+v", body.Upstream[0])
				}
			}
		})
	}
}
