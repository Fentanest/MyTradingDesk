package handlers

import (
	"testing"

	"github.com/gofiber/fiber/v2"
)

func TestMergeOptimisticPendingAppendsRecentOrder(t *testing.T) {
	t.Parallel()

	userID := "alice"
	tradeMode := "vps"
	orderNo := "12345"
	discardOptimisticPending(userID, tradeMode, orderNo)
	rememberOptimisticPending(userID, tradeMode, fiber.Map{
		"order_no":     orderNo,
		"stock_code":   "005930",
		"stock_name":   "삼성전자",
		"order_type":   "매수",
		"order_qty":    1,
		"order_price":  70000,
		"filled_qty":   0,
		"unfilled_qty": 1,
	})
	defer discardOptimisticPending(userID, tradeMode, orderNo)

	payload := successEnvelope("VTTC8001R", fiber.Map{
		"orders":      []fiber.Map{},
		"total_count": 0,
	})
	merged := mergeOptimisticPending(userID, tradeMode, payload)
	data := asMap(merged["data"])
	if got := len(asArray(data["orders"])); got != 1 {
		t.Fatalf("expected 1 optimistic order, got %d", got)
	}
	if got := asInt(data["total_count"]); got != 1 {
		t.Fatalf("expected total_count=1, got %d", got)
	}
}
