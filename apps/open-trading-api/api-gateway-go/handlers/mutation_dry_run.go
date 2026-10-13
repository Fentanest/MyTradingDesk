package handlers

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/gofiber/fiber/v2"
)

func buildMutationDryRunResponse(
	c *fiber.Ctx,
	d *Deps,
	requestSnapshot map[string]any,
	operationLabel string,
) (int, []byte, string, error) {
	if d == nil || d.Auth == nil {
		return 0, nil, "", fiber.NewError(fiber.StatusBadGateway, "auth manager not configured")
	}

	userID := user(c)
	requestedMode := mode(c)
	resolvedMode := d.Auth.ActiveMode(userID, requestedMode)
	provider := normalizeExecutionProvider(asString(requestSnapshot["execution_provider"]))
	profile := normalizeExecutionProfile(asString(requestSnapshot["execution_profile"]))

	traceID := ensureMutationTraceID(c)
	checks := []string{
		"broker credentials ready",
		"payload normalized",
		"broker write skipped",
	}
	if provider == "kis" {
		if _, err := d.Auth.Token(executionKISContext(c), userID, resolvedMode); err != nil {
			return 0, nil, "", fiber.NewError(fiber.StatusUnauthorized, err.Error())
		}
		checks[0] = "KIS auth token ready"
	} else if !dryRunBrokerAvailable(d, provider, profile) {
		return 0, nil, "", fiber.NewError(fiber.StatusServiceUnavailable, fmt.Sprintf("%s credentials not configured", provider))
	}
	if resolvedMode == "prod" {
		checks = append(checks, "live confirmation can remain off because no live write was sent")
	}

	payload := fiber.Map{
		"status":   "success",
		"success":  true,
		"message":  fmt.Sprintf("dry-run preflight complete: %s was not sent to the broker", operationLabel),
		"trace_id": traceID,
		"dry_run":  true,
		"data": fiber.Map{
			"status":  "dry_run",
			"message": "no live broker write was sent",
		},
		"preflight": fiber.Map{
			"route":                      c.Path(),
			"requested_mode":             requestedMode,
			"resolved_mode":              resolvedMode,
			"live_confirmation_required": resolvedMode == "prod",
			"checked_at":                 time.Now().UTC().Format(time.RFC3339),
			"request":                    requestSnapshot,
			"checks":                     checks,
		},
	}
	if orderNo := firstNonEmptyFromMap(requestSnapshot, "order_no"); orderNo != "" {
		payload["order_no"] = orderNo
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return 0, nil, "", fiber.NewError(fiber.StatusInternalServerError, err.Error())
	}
	return fiber.StatusOK, body, fiber.MIMEApplicationJSON, nil
}

func dryRunBrokerAvailable(d *Deps, provider, profile string) bool {
	switch normalizeExecutionProvider(provider) {
	case "kiwoom":
		return d != nil && d.Kiwoom != nil && d.Kiwoom.Available(profile)
	case "ls":
		return d != nil && d.LS != nil && d.LS.Available(profile)
	case "toss":
		return d != nil && d.Toss != nil && d.Toss.Available(profile)
	default:
		return true
	}
}
