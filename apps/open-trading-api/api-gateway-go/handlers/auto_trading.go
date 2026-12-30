package handlers

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
)

func RegisterAutoTrading(g fiber.Router, d *Deps) {
	registerAutoTradingRoutes(g, d, "")
	registerAutoTradingRoutes(g.Group("/dry-run"), d, "dry-run")
	registerAutoTradingRoutes(g.Group("/live-order"), d, "live-order")
}

func registerAutoTradingRoutes(g fiber.Router, d *Deps, workspaceKind string) {
	g.Get("/execution-capabilities", autoTradingQueryProxy(d, "/api/auto-trading/execution-capabilities", workspaceKind))
	g.Get("/dashboard", autoTradingQueryProxy(d, "/api/auto-trading/dashboard", workspaceKind))
	g.Get("/jobs", autoTradingQueryProxy(d, "/api/auto-trading/jobs", workspaceKind))
	g.Post("/jobs", autoTradingJSONProxy(d, "/api/auto-trading/jobs", workspaceKind, nil))
	g.Get("/jobs/:job_id", autoTradingPathQueryProxy(d, "/api/auto-trading/jobs/:job_id", workspaceKind))
	g.Delete("/jobs/:job_id", autoTradingPathQueryProxy(d, "/api/auto-trading/jobs/:job_id", workspaceKind))
	g.Post("/jobs/:job_id/start", autoTradingPathJSONProxy(d, "/api/auto-trading/jobs/:job_id/start", workspaceKind, nil))
	g.Post("/jobs/:job_id/stop", autoTradingPathJSONProxy(d, "/api/auto-trading/jobs/:job_id/stop", workspaceKind, nil))
	g.Post("/jobs/:job_id/run-now", autoTradingPathJSONProxy(d, "/api/auto-trading/jobs/:job_id/run-now", workspaceKind, nil))
	g.Get("/jobs/:job_id/stocks/:stock_code", autoTradingPathQueryProxy(d, "/api/auto-trading/jobs/:job_id/stocks/:stock_code", workspaceKind))
	g.Get("/jobs/:job_id/stocks/:stock_code/indicator-series", autoTradingPathQueryProxy(d, "/api/auto-trading/jobs/:job_id/stocks/:stock_code/indicator-series", workspaceKind))
	g.Post("/jobs/:job_id/journal", autoTradingPathJSONProxy(d, "/api/auto-trading/jobs/:job_id/journal", workspaceKind, nil))
	g.Post("/jobs/:job_id/approvals/:candidate_id", autoTradingPathJSONProxy(d, "/api/auto-trading/jobs/:job_id/approvals/:candidate_id", workspaceKind, nil))
	g.Post("/jobs/:job_id/approval-policy", autoTradingPathJSONProxy(d, "/api/auto-trading/jobs/:job_id/approval-policy", workspaceKind, nil))
	g.Post("/jobs/:job_id/protect-rebase/:stock_code", autoTradingPathJSONProxy(d, "/api/auto-trading/jobs/:job_id/protect-rebase/:stock_code", workspaceKind, nil))
	g.Post("/jobs/:job_id/ownership/:stock_code", autoTradingPathJSONProxy(d, "/api/auto-trading/jobs/:job_id/ownership/:stock_code", workspaceKind, nil))
	g.Get("/research-outcomes/:run_id", autoTradingPathQueryProxy(d, "/api/auto-trading/research-outcomes/:run_id", workspaceKind))
	g.Get("/kill-switch", autoTradingQueryProxy(d, "/api/auto-trading/kill-switch", workspaceKind))
	g.Post("/kill-switch", autoTradingJSONProxy(d, "/api/auto-trading/kill-switch", workspaceKind, nil))
	g.Get("/settings", autoTradingQueryProxy(d, "/api/auto-trading/settings", workspaceKind))
	g.Post("/settings", autoTradingJSONProxy(d, "/api/auto-trading/settings", workspaceKind, nil))
	g.Get("/notification-settings", autoTradingQueryProxy(d, "/api/auto-trading/notification-settings", workspaceKind))
	g.Post("/notification-settings", autoTradingJSONProxy(d, "/api/auto-trading/notification-settings", workspaceKind, nil))
}

func autoTradingQueryProxy(d *Deps, upstreamPath string, workspaceKind string) fiber.Handler {
	return func(c *fiber.Ctx) error {
		return autoTradingForward(c, d, c.Method(), resolveFiberPath(upstreamPath, c), nil, false, workspaceKind)
	}
}

func autoTradingPathQueryProxy(d *Deps, upstreamPath string, workspaceKind string) fiber.Handler {
	return autoTradingQueryProxy(d, upstreamPath, workspaceKind)
}

func autoTradingJSONProxy(d *Deps, upstreamPath string, workspaceKind string, mutate func(map[string]any)) fiber.Handler {
	return func(c *fiber.Ctx) error {
		payload := map[string]any{}
		if len(c.Body()) > 0 {
			if err := json.Unmarshal(c.Body(), &payload); err != nil {
				return errJSON(c, fiber.StatusBadRequest, "invalid json body")
			}
		}
		payload["user_id"] = user(c)
		payload["mode"] = mode(c)
		if workspaceKind != "" {
			payload["workspace_kind"] = workspaceKind
		}
		if mutate != nil {
			mutate(payload)
		}
		kind, _ := payload["workspace_kind"].(string)
		live := strings.EqualFold(kind, "live-order") || strings.EqualFold(kind, "live")
		activates := strings.HasSuffix(upstreamPath, "/start") || strings.HasSuffix(upstreamPath, "/run-now") || (strings.HasSuffix(upstreamPath, "/jobs") && auditBool(payload["enabled"]))
		if live && activates && rejectDisabledLiveOrder(c, false) {
			return nil
		}
		if status, message := guardAutoTradingActivation(c, d, resolveFiberPath(upstreamPath, c), payload, workspaceKind); status != 0 {
			return errJSON(c, status, message)
		}
		body, err := json.Marshal(payload)
		if err != nil {
			return errJSON(c, fiber.StatusInternalServerError, err.Error())
		}
		if c.Method() == fiber.MethodPost && (strings.HasSuffix(upstreamPath, "/jobs") || strings.HasSuffix(upstreamPath, "/start")) {
			sid := ""
			if strings.HasSuffix(upstreamPath, "/jobs") {
				sid, _ = payload["strategy_id"].(string)
				sid = strings.TrimSpace(sid)
			}
			leave := enterAutoTradingActivation(sid)
			defer leave()
		}
		return autoTradingForward(c, d, c.Method(), resolveFiberPath(upstreamPath, c), body, true, workspaceKind)
	}
}

func autoTradingPathJSONProxy(d *Deps, upstreamPath string, workspaceKind string, mutate func(map[string]any)) fiber.Handler {
	return autoTradingJSONProxy(d, upstreamPath, workspaceKind, mutate)
}

func autoTradingForward(
	c *fiber.Ctx,
	d *Deps,
	method string,
	upstreamPath string,
	body []byte,
	isJSON bool,
	workspaceKind string,
) error {
	if d.RustEngine == "" {
		return errJSON(c, fiber.StatusBadGateway, "rust engine not configured")
	}
	targetURL := strings.TrimRight(d.RustEngine, "/") + upstreamPath
	if !isJSON {
		parsed, err := url.Parse(targetURL)
		if err != nil {
			return errJSON(c, fiber.StatusBadGateway, err.Error())
		}
		query := parsed.Query()
		for key, values := range c.Queries() {
			for _, value := range strings.Split(values, ",") {
				query.Add(key, value)
			}
		}
		query.Set("user_id", user(c))
		query.Set("mode", mode(c))
		if workspaceKind != "" {
			query.Set("workspace_kind", workspaceKind)
		}
		parsed.RawQuery = query.Encode()
		targetURL = parsed.String()
	}

	req, err := http.NewRequestWithContext(c.Context(), method, targetURL, bytes.NewReader(body))
	if err != nil {
		return errJSON(c, fiber.StatusBadGateway, err.Error())
	}
	if isJSON {
		req.Header.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
	}

	client := httpClientFactory(45 * time.Second)
	resp, err := client.Do(req)
	if err != nil {
		return errJSON(c, fiber.StatusBadGateway, err.Error())
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return errJSON(c, fiber.StatusBadGateway, err.Error())
	}
	if contentType := resp.Header.Get(fiber.HeaderContentType); contentType != "" {
		c.Set(fiber.HeaderContentType, contentType)
	}
	return c.Status(resp.StatusCode).Send(respBody)
}

func resolveFiberPath(pattern string, c *fiber.Ctx) string {
	resolved := pattern
	for key, value := range c.AllParams() {
		resolved = strings.ReplaceAll(resolved, ":"+key, url.PathEscape(value))
	}
	return resolved
}
