package handlers

import (
	"time"

	"github.com/gofiber/fiber/v2"
)

const contextServiceProxyHint = "context-service upstream unavailable"
const contextServiceProxyTimeout = 60 * time.Second
const contextServiceProxyAttempts = 7
const contextServiceProxyRetryDelay = 250 * time.Millisecond

func RegisterContextService(g fiber.Router, d *Deps) {
	g.Get("/health/live", func(c *fiber.Ctx) error {
		return forwardWithTimeoutAndRetries(c, d.ContextService, fiber.MethodGet, "/health/live", contextServiceProxyHint, contextServiceProxyTimeout, contextServiceProxyAttempts, contextServiceProxyRetryDelay)
	})

	g.Get("/health/ready", func(c *fiber.Ctx) error {
		return forwardWithTimeoutAndRetries(c, d.ContextService, fiber.MethodGet, "/health/ready", contextServiceProxyHint, contextServiceProxyTimeout, contextServiceProxyAttempts, contextServiceProxyRetryDelay)
	})

	g.Get("/health", func(c *fiber.Ctx) error {
		return forwardWithTimeoutAndRetries(c, d.ContextService, fiber.MethodGet, "/health", contextServiceProxyHint, contextServiceProxyTimeout, contextServiceProxyAttempts, contextServiceProxyRetryDelay)
	})

	g.Get("/health/sources", func(c *fiber.Ctx) error {
		return forwardWithTimeoutAndRetries(c, d.ContextService, fiber.MethodGet, "/health/sources", contextServiceProxyHint, contextServiceProxyTimeout, contextServiceProxyAttempts, contextServiceProxyRetryDelay)
	})

	g.Get("/health/board", func(c *fiber.Ctx) error {
		return forwardWithTimeoutAndRetries(c, d.ContextService, fiber.MethodGet, "/health/board", contextServiceProxyHint, contextServiceProxyTimeout, contextServiceProxyAttempts, contextServiceProxyRetryDelay)
	})

	g.Get("/health/profiles", func(c *fiber.Ctx) error {
		return forwardWithTimeoutAndRetries(c, d.ContextService, fiber.MethodGet, "/health/profiles", contextServiceProxyHint, contextServiceProxyTimeout, contextServiceProxyAttempts, contextServiceProxyRetryDelay)
	})

	g.Get("/:market/:ticker/bundle", func(c *fiber.Ctx) error {
		path := "/api/context/" + c.Params("market") + "/" + c.Params("ticker") + "/bundle"
		return forwardWithTimeoutAndRetries(c, d.ContextService, fiber.MethodGet, path, contextServiceProxyHint, contextServiceProxyTimeout, contextServiceProxyAttempts, contextServiceProxyRetryDelay)
	})

	// Lightweight poll for newer revisions (background refresher → "show new data as it
	// arrives"). Cheap DB read upstream, so it returns fast.
	g.Get("/:market/:ticker/updates", func(c *fiber.Ctx) error {
		path := "/api/context/" + c.Params("market") + "/" + c.Params("ticker") + "/updates"
		return forwardWithTimeoutAndRetries(c, d.ContextService, fiber.MethodGet, path, contextServiceProxyHint, contextServiceProxyTimeout, contextServiceProxyAttempts, contextServiceProxyRetryDelay)
	})

	g.Get("/:market/:ticker/headlines", func(c *fiber.Ctx) error {
		path := "/api/context/" + c.Params("market") + "/" + c.Params("ticker") + "/headlines"
		return forwardWithTimeoutAndRetries(c, d.ContextService, fiber.MethodGet, path, contextServiceProxyHint, contextServiceProxyTimeout, contextServiceProxyAttempts, contextServiceProxyRetryDelay)
	})

	g.Get("/:market/:ticker/community", func(c *fiber.Ctx) error {
		path := "/api/context/" + c.Params("market") + "/" + c.Params("ticker") + "/community"
		return forwardWithTimeoutAndRetries(c, d.ContextService, fiber.MethodGet, path, contextServiceProxyHint, contextServiceProxyTimeout, contextServiceProxyAttempts, contextServiceProxyRetryDelay)
	})

	g.Get("/:market/:ticker/financials", func(c *fiber.Ctx) error {
		path := "/api/context/" + c.Params("market") + "/" + c.Params("ticker") + "/financials"
		return forwardWithTimeoutAndRetries(c, d.ContextService, fiber.MethodGet, path, contextServiceProxyHint, contextServiceProxyTimeout, contextServiceProxyAttempts, contextServiceProxyRetryDelay)
	})

	g.Get("/:market/:ticker/reports", func(c *fiber.Ctx) error {
		path := "/api/context/" + c.Params("market") + "/" + c.Params("ticker") + "/reports"
		return forwardWithTimeoutAndRetries(c, d.ContextService, fiber.MethodGet, path, contextServiceProxyHint, contextServiceProxyTimeout, contextServiceProxyAttempts, contextServiceProxyRetryDelay)
	})

	g.Get("/:market/:ticker/official", func(c *fiber.Ctx) error {
		path := "/api/context/" + c.Params("market") + "/" + c.Params("ticker") + "/official"
		return forwardWithTimeoutAndRetries(c, d.ContextService, fiber.MethodGet, path, contextServiceProxyHint, contextServiceProxyTimeout, contextServiceProxyAttempts, contextServiceProxyRetryDelay)
	})

	g.Get("/:market/:ticker/company-overview", func(c *fiber.Ctx) error {
		path := "/api/context/" + c.Params("market") + "/" + c.Params("ticker") + "/company-overview"
		return forwardWithTimeoutAndRetries(c, d.ContextService, fiber.MethodGet, path, contextServiceProxyHint, contextServiceProxyTimeout, contextServiceProxyAttempts, contextServiceProxyRetryDelay)
	})

	g.Get("/sources/:market/:ticker/:scope", func(c *fiber.Ctx) error {
		path := "/sources/" + c.Params("market") + "/" + c.Params("ticker") + "/" + c.Params("scope")
		return forwardWithTimeoutAndRetries(c, d.ContextService, fiber.MethodGet, path, contextServiceProxyHint, contextServiceProxyTimeout, contextServiceProxyAttempts, contextServiceProxyRetryDelay)
	})

	g.Post("/:market/:ticker/refresh", func(c *fiber.Ctx) error {
		path := "/api/context/" + c.Params("market") + "/" + c.Params("ticker") + "/refresh"
		return forwardWithTimeoutAndRetries(c, d.ContextService, fiber.MethodPost, path, contextServiceProxyHint, contextServiceProxyTimeout, contextServiceProxyAttempts, contextServiceProxyRetryDelay)
	})

	g.Post("/:market/:ticker/prefetch", func(c *fiber.Ctx) error {
		path := "/api/context/" + c.Params("market") + "/" + c.Params("ticker") + "/prefetch"
		return forwardWithTimeoutAndRetries(c, d.ContextService, fiber.MethodPost, path, contextServiceProxyHint, contextServiceProxyTimeout, contextServiceProxyAttempts, contextServiceProxyRetryDelay)
	})
}
