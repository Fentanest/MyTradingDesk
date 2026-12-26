package handlers

import (
	"context"
	"fmt"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/ussession"
	"github.com/redis/go-redis/v9"
)

func l7g2OverseasApp(t *testing.T) (*fiber.App, *Deps, *redis.Client) {
	t.Helper()
	app, d, rdb, _ := l7g2SeedUS(t, l7g2USNow)
	app.Get("/overseas/orderbook/:symbol", marketOverseasOrderbookLS(d))
	return app, d, rdb
}

func TestL7G2OverseasOrderbookUsesV2Coordinate(t *testing.T) {
	app, _, _ := l7g2OverseasApp(t)
	status, doc := fiberGetJSON(t, app, "/overseas/orderbook/TEST")
	if status != 200 {
		t.Fatalf("status=%d doc=%v", status, doc)
	}
	if doc["status"] != "success" {
		t.Fatalf("status body: %v", doc)
	}
	data, _ := doc["data"].(map[string]any)
	asks, _ := data["ask_prices"].([]any)
	if len(asks) != 1 || asks[0] != 201.0 {
		t.Fatalf("v2 coordinate book not used: %v", data)
	}
	if data["quote_model"] != "ls_realtime_gsc_gsh_10_level" || data["session_code"] != "regular" {
		t.Fatalf("response shape changed: %v", data)
	}
}

func TestL7G2OverseasOrderbookListingFailureShape(t *testing.T) {
	app, _, rdb := l7g2OverseasApp(t)
	ctx := context.Background()
	quoteKey, bookKey := "md:last:NOPE", "md:orderbook:NOPE"
	now := l7g2USNow
	quote := map[string]string{
		"market": "us-nyse", "verified_axis": "us-nyse", "session_code": "regular",
		"date": now.Format("20060102"), "trade_time": now.Format("150405"),
		"tz": ussession.ZoneName, "recv_ts": fmt.Sprint(now.UnixMilli()), "price": "201",
	}
	book := map[string]string{
		"market": "us-nyse", "verified_axis": "us-nyse", "session_code": "regular",
		"date": now.Format("20060102"), "hotime": now.Format("150405"),
		"tz": ussession.ZoneName, "recv_ts": fmt.Sprint(now.UnixMilli()),
		"ask_prices": "[201]", "ask_volumes": "[7]", "bid_prices": "[200]", "bid_volumes": "[6]",
		"total_ask_volume": "7", "total_bid_volume": "6",
	}
	if err := rdb.HSet(ctx, quoteKey, quote).Err(); err != nil {
		t.Fatal(err)
	}
	if err := rdb.HSet(ctx, bookKey, book).Err(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rdb.Del(ctx, quoteKey, bookKey).Err() })

	status, doc := fiberGetJSON(t, app, "/overseas/orderbook/NOPE")
	if status != 503 {
		t.Fatalf("listing-less symbol must not fall back to the legacy key: status=%d doc=%v", status, doc)
	}
	if doc["status"] != "error" || doc["unavailable"] != true {
		t.Fatalf("failure shape: %v", doc)
	}
	if message, _ := doc["message"].(string); message == "" {
		t.Fatalf("failure reason missing: %v", doc)
	}
}

func TestL7G2OverseasOrderbookLegacyCompatible(t *testing.T) {
	app, _, _ := l7g2OverseasApp(t)
	status, doc := fiberGetJSON(t, app, "/overseas/orderbook/TEST")
	if status != 200 || doc["status"] != "success" {
		t.Fatalf("no-session legacy call: status=%d doc=%v", status, doc)
	}
	data, _ := doc["data"].(map[string]any)
	if asks, _ := data["ask_prices"].([]any); len(asks) != 1 {
		t.Fatalf("legacy response shape: %v", data)
	}
	if status, doc := fiberGetJSON(t, app, "/overseas/orderbook/TEST?session=pre"); status != 400 {
		t.Fatalf("pre alias must be rejected, not normalized: status=%d doc=%v", status, doc)
	}
	// The route now accepts an optional session; it must actually filter the
	// book, not merely validate the token. Only a regular row is seeded.
	if status, doc := fiberGetJSON(t, app, "/overseas/orderbook/TEST?session=premarket"); status != 503 {
		t.Fatalf("foreign session must not reuse the regular book: status=%d doc=%v", status, doc)
	}
}
