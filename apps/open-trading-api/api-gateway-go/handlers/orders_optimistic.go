package handlers

import (
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v2"
)

// E07 (2026-12-11): the 15-second in-memory projection is a display aid for a
// local accepted order, never an expiry of an unresolved broker result. When the
// persistent reconcile ledger is injected, unresolved rows are projected from
// it and merged by order number/operation id. Synthetic rows are marked so
// quantity/sellable calculations never consume them.

const optimisticPendingGrace = 15 * time.Second

type optimisticPendingEntry struct {
	order   fiber.Map
	addedAt time.Time
}

var optimisticPendingState = struct {
	mu    sync.Mutex
	items map[string]map[string]optimisticPendingEntry
}{
	items: map[string]map[string]optimisticPendingEntry{},
}

type reconcileMergeContext struct {
	d        *Deps
	provider string
	profile  string
	market   string
}

func optimisticPendingKey(userID, tradeMode string) string {
	return userID + "|" + tradeMode
}

func rememberOptimisticPending(userID, tradeMode string, order fiber.Map) {
	orderNo := asString(order["order_no"])
	if orderNo == "" {
		return
	}
	optimisticPendingState.mu.Lock()
	defer optimisticPendingState.mu.Unlock()
	key := optimisticPendingKey(userID, tradeMode)
	if optimisticPendingState.items[key] == nil {
		optimisticPendingState.items[key] = map[string]optimisticPendingEntry{}
	}
	optimisticPendingState.items[key][orderNo] = optimisticPendingEntry{
		order:   cloneMarketPayload(order),
		addedAt: time.Now(),
	}
}

func discardOptimisticPending(userID, tradeMode, orderNo string) {
	if orderNo == "" {
		return
	}
	optimisticPendingState.mu.Lock()
	defer optimisticPendingState.mu.Unlock()
	key := optimisticPendingKey(userID, tradeMode)
	if bucket, ok := optimisticPendingState.items[key]; ok {
		delete(bucket, orderNo)
		if len(bucket) == 0 {
			delete(optimisticPendingState.items, key)
		}
	}
}

func mergeOptimisticPending(userID, tradeMode string, payload fiber.Map, rc ...reconcileMergeContext) fiber.Map {
	optimisticPendingState.mu.Lock()
	defer optimisticPendingState.mu.Unlock()

	key := optimisticPendingKey(userID, tradeMode)
	bucket := optimisticPendingState.items[key]

	data := asMap(payload["data"])
	if data == nil {
		data = map[string]any{}
		payload["data"] = data
	}
	currentOrders := make([]fiber.Map, 0)
	seen := map[string]struct{}{}
	for _, item := range asArray(data["orders"]) {
		row := asMap(item)
		if row == nil {
			continue
		}
		orderNo := asString(row["order_no"])
		if orderNo != "" {
			seen[orderNo] = struct{}{}
		}
		currentOrders = append(currentOrders, fiber.Map(row))
	}

	// Legacy accepted-local projection. Time alone never removes it; only a
	// broker-confirmed appearance replaces the row.
	for orderNo, entry := range bucket {
		if _, exists := seen[orderNo]; exists {
			delete(bucket, orderNo)
			continue
		}
		currentOrders = append(currentOrders, cloneMarketPayload(entry.order))
		delete(bucket, orderNo)
	}
	if len(bucket) == 0 {
		delete(optimisticPendingState.items, key)
	}

	if len(rc) > 0 && rc[0].d != nil && rc[0].d.OrderReconcile != nil && rc[0].d.OrderReconcile.Writable() {
		currentOrders = mergeReconcileLedgerRows(rc[0], userID, currentOrders, seen)
	}

	data["orders"] = currentOrders
	data["total_count"] = len(currentOrders)
	return payload
}

func mergeReconcileLedgerRows(rc reconcileMergeContext, userID string, rows []fiber.Map, seen map[string]struct{}) []fiber.Map {
	operations := rc.d.OrderReconcile.Unresolved(userID, "", rc.provider, rc.profile, rc.market)
	byOrderNo := map[string]int{}
	for index, row := range rows {
		if orderNo := asString(row["order_no"]); orderNo != "" {
			byOrderNo[orderNo] = index
		}
	}
	synthetic := map[string]struct{}{}
	for _, row := range rows {
		if flag, _ := row["synthetic_reconcile_row"].(bool); flag {
			if opID := asString(row["reconcile_operation_id"]); opID != "" {
				synthetic[opID] = struct{}{}
			}
		}
	}
	for _, op := range operations {
		if _, already := synthetic[op.OperationID]; already {
			continue
		}
		// An unresolved cancellation keeps the original order row and only shows
		// progress; it never replaces or deletes the original.
		if op.Operation == reconcileOperationCancel || op.Operation == reconcileOperationOrphanCancel {
			for index := range rows {
				if op.OriginalOrderNo != "" && asString(rows[index]["order_no"]) == op.OriginalOrderNo {
					rows[index]["cancel_in_progress"] = true
					rows[index]["cancel_status_label"] = "취소 확인 중"
				}
			}
			continue
		}
		orderNo := op.BrokerOrderNo
		if orderNo != "" {
			if index, exists := byOrderNo[orderNo]; exists {
				rows[index]["reconcile_status_label"] = operationStatusLabel(&op)
				rows[index]["reconcile_operation_id"] = op.OperationID
				continue
			}
		}
		label := "주문 결과 미확인"
		if op.C1Outcome == "accepted" {
			label = "접수됨 · 잔량 확인 중"
		}
		row := fiber.Map{
			"order_no":                orderNo,
			"stock_code":              op.Symbol,
			"stock_name":              "",
			"order_type":              map[string]string{"BUY": "매수", "SELL": "매도"}[strings.ToUpper(op.Side)],
			"order_qty":               reconcileLooseNumber(op.Quantity),
			"order_price":             reconcileLooseNumber(op.Price),
			"filled_qty":              0,
			"unfilled_qty":            nil,
			"status_label":            label,
			"reconcile_status_label":  label,
			"reconcile_operation_id":  op.OperationID,
			"synthetic_reconcile_row": true,
		}
		rows = append(rows, row)
		if orderNo != "" {
			seen[orderNo] = struct{}{}
		}
	}
	return rows
}

// reconcileLooseNumber keeps an integer quantity/price as a JSON number and an
// absent value as nil; anything else stays the original string.
func reconcileLooseNumber(raw string) any {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	for _, ch := range raw {
		if ch < '0' || ch > '9' {
			return raw
		}
	}
	var value int64
	for _, ch := range raw {
		value = value*10 + int64(ch-'0')
	}
	return value
}
