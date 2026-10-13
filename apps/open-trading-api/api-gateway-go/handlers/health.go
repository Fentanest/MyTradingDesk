package handlers

// Track 12 health contract: liveness reports only this process, while
// readiness aggregates the gateway's hard application dependencies. Optional
// broker/data buses are deliberately excluded; duplicating their own
// fail-closed policies here would make an otherwise usable gateway unready.

import (
	"encoding/json"
	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"net/http"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
)

type UpstreamHealth struct {
	Name       string         `json:"name"`
	URL        string         `json:"url"`
	HealthPath string         `json:"health_path"`
	Status     string         `json:"status"`
	HTTPStatus int            `json:"http_status,omitempty"`
	Message    string         `json:"message,omitempty"`
	Payload    map[string]any `json:"payload,omitempty"`
}

func RegisterHealth(app *fiber.App, d *Deps, configLoaded bool) {
	app.Get("/health/live", func(c *fiber.Ctx) error {
		return c.JSON(fiber.Map{
			"status":        "live",
			"service":       "api-gateway",
			"config_loaded": configLoaded,
		})
	})

	ready := func(c *fiber.Ctx) error {
		upstreams := []UpstreamHealth{
			probeUpstream("rust", d.RustEngine, "/health/ready"),
			probeUpstream("tradingagents", d.TradingAgents, "/health/ready"),
			probeUpstream("context_service", d.ContextService, "/health/ready"),
			probeUpstream("ls_coordinator", d.LSCoordinator, "/health/ready"),
		}
		for i := range upstreams {
			u := &upstreams[i]
			if u.Name == "rust" || u.Name == "ls_coordinator" {
				p, ok := u.Payload["temporary_order_policy"].(map[string]any)
				if !ok || p["supported"] != true || p["policy_revision"] != orderguard.DefaultPolicy().Revision {
					u.Status = "unhealthy"
					u.Message = "주문 차단 정책 revision이 일치하지 않습니다"
				}
			}
		}

		overallStatus := "healthy"
		for _, upstream := range upstreams {
			if upstream.Status != "healthy" {
				overallStatus = "degraded"
				break
			}
		}

		if !orderguard.DefaultPolicy().Supported {
			overallStatus = "degraded"
		}
		statusCode := fiber.StatusOK
		if overallStatus != "healthy" {
			statusCode = fiber.StatusServiceUnavailable
		}
		return c.Status(statusCode).JSON(fiber.Map{
			"status":                 overallStatus,
			"service":                "api-gateway",
			"config_loaded":          configLoaded,
			"calendar_reader":        calendarReaderReadiness(),
			"temporary_order_policy": orderguard.DefaultPolicy().Readiness(),
			"n18_supervised":         d.N18.Readiness(),
			"checked_at":             time.Now().UTC().Format(time.RFC3339),
			"upstream":               upstreams,
		})
	}

	app.Get("/health/ready", ready)
	// Legacy API clients and local tooling retain the original aggregate path.
	app.Get("/api/health", ready)
}

func probeUpstream(name, baseURL, healthPath string) UpstreamHealth {
	if strings.TrimSpace(baseURL) == "" {
		return UpstreamHealth{
			Name:       name,
			URL:        baseURL,
			HealthPath: healthPath,
			Status:     "not_configured",
			Message:    "upstream not configured",
		}
	}

	client := &http.Client{Timeout: 1500 * time.Millisecond}
	req, err := http.NewRequest(http.MethodGet, strings.TrimRight(baseURL, "/")+healthPath, nil)
	if err != nil {
		return UpstreamHealth{
			Name:       name,
			URL:        baseURL,
			HealthPath: healthPath,
			Status:     "error",
			Message:    err.Error(),
		}
	}

	resp, err := client.Do(req)
	if err != nil {
		return UpstreamHealth{
			Name:       name,
			URL:        baseURL,
			HealthPath: healthPath,
			Status:     "error",
			Message:    err.Error(),
		}
	}
	defer resp.Body.Close()

	payload := map[string]any{}
	_ = json.NewDecoder(resp.Body).Decode(&payload)

	status := "healthy"
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		status = "error"
	} else if rawStatus, ok := payload["status"].(string); ok {
		normalized := strings.ToLower(strings.TrimSpace(rawStatus))
		if normalized != "" && normalized != "ok" && normalized != "healthy" && normalized != "ready" {
			status = normalized
		}
	}

	message := ""
	if status != "healthy" {
		if rawMessage, ok := payload["message"].(string); ok {
			message = rawMessage
		} else {
			message = http.StatusText(resp.StatusCode)
		}
	}

	return UpstreamHealth{
		Name:       name,
		URL:        baseURL,
		HealthPath: healthPath,
		Status:     status,
		HTTPStatus: resp.StatusCode,
		Message:    message,
		Payload:    payload,
	}
}
