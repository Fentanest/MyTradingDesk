package handlers

import "github.com/gofiber/fiber/v2"

// RegisterExecution wires /api/execution/* — execution-account discovery used by
// the watch-bot form to offer per-strategy account selection limited to the
// brokers/profiles actually configured via env.
func RegisterExecution(g fiber.Router, d *Deps) {
	g.Get("/providers", executionProviders(d))
	g.Get("/live-orders", func(c *fiber.Ctx) error {
		c.Set("Cache-Control", "no-store")
		return c.JSON(fiber.Map{"enabled": liveOrdersEnabled()})
	})
}

func executionProviders(d *Deps) fiber.Handler {
	return func(c *fiber.Ctx) error {
		cfg := d.Auth.Config()
		if cfg == nil {
			return c.JSON(fiber.Map{"providers": []any{}})
		}
		providers := cfg.ConfiguredProviders()
		for i := range providers {
			providers[i].FillKind = brokerFor(providers[i].Provider).Capabilities().FillKind
		}
		return c.JSON(fiber.Map{
			"providers":        providers,
			"default_provider": cfg.DefaultExecutionBroker(),
			"default_profile":  cfg.DefaultExecutionProfile(),
		})
	}
}
