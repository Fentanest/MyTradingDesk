// TradingAgents 프록시는 React 보드가 런타임의 내부 /agents 주소를 직접 알지
// 않게 한다. 조회는 공개 상태를 유지하되 run/cancel/requeue/watch-job mutation은
// 기존 operator bearer 경계에 합류한다. 별도 토큰·브라우저 저장 경로는 기각한다.
package handlers

import "github.com/gofiber/fiber/v2"

const tradingAgentsProxyHint = "tradingagents upstream unavailable"

func RegisterTradingAgents(g fiber.Router, d *Deps) {
	var requireOperator fiber.Handler
	if d == nil {
		requireOperator = (*OperatorControl)(nil).RequireOperator
	} else {
		requireOperator = d.Operator.RequireOperator
	}
	g.Get("/health", func(c *fiber.Ctx) error {
		return forward(c, d.TradingAgents, fiber.MethodGet, "/health", tradingAgentsProxyHint)
	})

	g.Get("/meta", func(c *fiber.Ctx) error {
		return forward(c, d.TradingAgents, fiber.MethodGet, "/api/meta", tradingAgentsProxyHint)
	})

	g.Get("/alpha-vantage/quota", func(c *fiber.Ctx) error {
		return forward(c, d.TradingAgents, fiber.MethodGet, "/api/alpha-vantage/quota", tradingAgentsProxyHint)
	})

	g.Get("/runs", func(c *fiber.Ctx) error {
		return forward(c, d.TradingAgents, fiber.MethodGet, "/api/runs", tradingAgentsProxyHint)
	})

	g.Post("/runs", requireOperator, func(c *fiber.Ctx) error {
		return forward(c, d.TradingAgents, fiber.MethodPost, "/api/runs", tradingAgentsProxyHint)
	})

	g.Get("/runs/:runId", func(c *fiber.Ctx) error {
		return forward(c, d.TradingAgents, fiber.MethodGet, "/api/runs/"+c.Params("runId"), tradingAgentsProxyHint)
	})

	g.Post("/runs/:runId/cancel", requireOperator, func(c *fiber.Ctx) error {
		return forward(c, d.TradingAgents, fiber.MethodPost, "/api/runs/"+c.Params("runId")+"/cancel", tradingAgentsProxyHint)
	})

	g.Post("/runs/:runId/requeue", requireOperator, func(c *fiber.Ctx) error {
		return forward(c, d.TradingAgents, fiber.MethodPost, "/api/runs/"+c.Params("runId")+"/requeue", tradingAgentsProxyHint)
	})

	g.Post("/runs/:runId/watch-job", requireOperator, func(c *fiber.Ctx) error {
		return forward(c, d.TradingAgents, fiber.MethodPost, "/api/runs/"+c.Params("runId")+"/watch-job", tradingAgentsProxyHint)
	})

	g.Get("/reports/lookup", func(c *fiber.Ctx) error {
		return forward(c, d.TradingAgents, fiber.MethodGet, "/api/reports/lookup", tradingAgentsProxyHint)
	})

	g.Get("/reports/:runId", func(c *fiber.Ctx) error {
		return forward(c, d.TradingAgents, fiber.MethodGet, "/api/runs/"+c.Params("runId")+"/report", tradingAgentsProxyHint)
	})

	g.Get("/reports/:runId/html", func(c *fiber.Ctx) error {
		return forward(c, d.TradingAgents, fiber.MethodGet, "/api/runs/"+c.Params("runId")+"/report/html", tradingAgentsProxyHint)
	})

	g.Get("/reports/:runId/docx", func(c *fiber.Ctx) error {
		return forward(c, d.TradingAgents, fiber.MethodGet, "/api/runs/"+c.Params("runId")+"/report/docx", tradingAgentsProxyHint)
	})

	g.Get("/reports/:runId/structured", func(c *fiber.Ctx) error {
		return forward(c, d.TradingAgents, fiber.MethodGet, "/api/runs/"+c.Params("runId")+"/report/structured", tradingAgentsProxyHint)
	})

	g.Get("/reports/:runId/sections/:sectionKey/docx", func(c *fiber.Ctx) error {
		return forward(c, d.TradingAgents, fiber.MethodGet, "/api/runs/"+c.Params("runId")+"/report/sections/"+c.Params("sectionKey")+"/docx", tradingAgentsProxyHint)
	})

	g.Get("/reports/:runId/agents/:agentKey/docx", func(c *fiber.Ctx) error {
		return forward(c, d.TradingAgents, fiber.MethodGet, "/api/runs/"+c.Params("runId")+"/report/agents/"+c.Params("agentKey")+"/docx", tradingAgentsProxyHint)
	})
}
