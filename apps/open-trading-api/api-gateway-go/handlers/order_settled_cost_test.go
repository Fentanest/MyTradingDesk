package handlers

import "testing"

// AU-W-COST-F3: broker-settled per-order costs pass through when present and
// stay absent (never 0) when the broker leaves them null.
func TestTossOrdersCarrySettledCostOnlyWhenPresent(t *testing.T) {
	raw := map[string]any{"result": map[string]any{"orders": []any{
		map[string]any{"orderId": "A1", "symbol": "005930", "side": "SELL", "orderType": "LIMIT", "price": "70000", "quantity": "10", "status": "FILLED", "orderedAt": "2026-10-22T09:30:00+09:00",
			"execution": map[string]any{"filledQuantity": "10", "averageFilledPrice": "70000", "filledAmount": "700000", "commission": "105", "tax": "1400"}},
		map[string]any{"orderId": "A2", "symbol": "005930", "side": "BUY", "orderType": "LIMIT", "price": "70000", "quantity": "1", "status": "OPEN", "orderedAt": "2026-10-22T09:31:00+09:00",
			"execution": map[string]any{"filledQuantity": "0", "averageFilledPrice": nil, "filledAmount": nil, "commission": nil, "tax": nil}},
	}}}
	orders, err := tossNormalizeOrders(raw)
	if err != nil || len(orders) != 2 {
		t.Fatalf("orders=%v err=%v", orders, err)
	}
	if orders[0]["fee_amount"] != 105 || orders[0]["tax_amount"] != 1400 {
		t.Fatalf("settled cost: %#v", orders[0])
	}
	if _, ok := orders[1]["fee_amount"]; ok {
		t.Fatalf("null cost must stay absent: %#v", orders[1])
	}
}
