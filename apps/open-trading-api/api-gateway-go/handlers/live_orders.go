package handlers

// One operator consent flag, shared by every broker and market. Only explicit
// true enables live writes; credentials and per-order confirmation cannot.
import (
	"encoding/json"
	"strings"

	"github.com/fentanest/mytradingdesk/pkg/svckit/envx"
	"github.com/gofiber/fiber/v2"
)

const liveOrdersDisabledCode = "live_orders_disabled"
const liveOrdersDisabledMessage = "실전 주문이 꺼져 있습니다. 설정에서 실전 주문을 켠 뒤 다시 시도해 주세요."

func liveOrdersEnabled() bool {
	return envx.BoolTrueOnly("WTS_LIVE_ORDERS_ENABLED")
}

func liveOrderDryRun(c *fiber.Ctx, queryAllowed bool) bool {
	var body map[string]any
	if json.Unmarshal(c.Body(), &body) != nil {
		return false
	}
	if queryAllowed {
		return mapBool(body, "dry_run") || strings.EqualFold(c.Query("dry_run"), "true")
	}
	return auditBool(body["dry_run"])
}

func rejectDisabledLiveOrder(c *fiber.Ctx, dryRun bool) bool {
	if dryRun || liveOrdersEnabled() {
		return false
	}
	_ = c.Status(fiber.StatusForbidden).JSON(fiber.Map{
		"status": "error", "sent": false, "code": liveOrdersDisabledCode,
		"reason_code": liveOrdersDisabledCode, "message": liveOrdersDisabledMessage,
	})
	return true
}
