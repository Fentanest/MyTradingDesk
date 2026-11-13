package handlers

import (
	"errors"
	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"

	"github.com/gofiber/fiber/v2"
	lspkg "github.com/koreainvestment/open-trading-api/api-gateway-go/ls"
)

// Common order results are already classified at the response boundary.
func maybeCommonOrderResponseJSON(c *fiber.Ctx, err error) (error, bool) {
	var result *orderguard.ResponseError
	if !errors.As(err, &result) {
		return nil, false
	}
	status, payload := brokerOrderFailure(err)
	payload["trace_id"] = ensureMutationTraceID(c)
	return c.Status(status).JSON(payload), true
}

func maybeLSResultIndeterminateJSON(c *fiber.Ctx, err error) (error, bool) {
	if response, ok := maybeCommonOrderResponseJSON(c, err); ok {
		return response, true
	}
	var indeterminate *lspkg.ResultIndeterminateError
	if !errors.As(err, &indeterminate) {
		return nil, false
	}
	payload := fiber.Map{
		"status":          "error",
		"message":         "LS 주문 전송 후 브로커 응답을 확인하지 못해 결과가 미확정입니다.",
		"error_code":      "result_indeterminate",
		"result_status":   "indeterminate",
		"retryable":       false,
		"hint":            "같은 주문을 다시 보내지 말고 LS 주문·체결 내역을 먼저 확인해 주세요.",
		"trace_id":        ensureMutationTraceID(c),
		"upstream_result": indeterminate.Result,
	}
	if indeterminate.UpstreamStatus != "" {
		payload["upstream_status"] = indeterminate.UpstreamStatus
	}
	return c.Status(fiber.StatusBadGateway).JSON(payload), true
}

func mutateErrJSON(c *fiber.Ctx, err error) error {
	status, payload := brokerOrderFailure(err)
	payload["trace_id"] = ensureMutationTraceID(c)
	return c.Status(status).JSON(payload)
}
