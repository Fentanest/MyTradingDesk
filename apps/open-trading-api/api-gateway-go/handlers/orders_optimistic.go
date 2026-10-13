package handlers

import (
	"sync"
	"time"

	"github.com/gofiber/fiber/v2"
)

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

func mergeOptimisticPending(userID, tradeMode string, payload fiber.Map) fiber.Map {
	optimisticPendingState.mu.Lock()
	defer optimisticPendingState.mu.Unlock()

	key := optimisticPendingKey(userID, tradeMode)
	bucket, ok := optimisticPendingState.items[key]
	if !ok || len(bucket) == 0 {
		return payload
	}

	now := time.Now()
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

	for orderNo, entry := range bucket {
		if now.Sub(entry.addedAt) >= optimisticPendingGrace {
			delete(bucket, orderNo)
			continue
		}
		if _, exists := seen[orderNo]; exists {
			delete(bucket, orderNo)
			continue
		}
		currentOrders = append(currentOrders, cloneMarketPayload(entry.order))
	}
	if len(bucket) == 0 {
		delete(optimisticPendingState.items, key)
	}

	data["orders"] = currentOrders
	data["total_count"] = len(currentOrders)
	return payload
}
