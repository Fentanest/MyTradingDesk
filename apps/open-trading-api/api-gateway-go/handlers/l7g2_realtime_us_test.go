package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/ussession"
	"github.com/redis/go-redis/v9"
)

var l7g2USNow = time.Date(2026, 12, 1, 10, 10, 10, 0, ussession.Location())

func l7g2Get(t *testing.T, app *fiber.App, path string) (int, map[string]any) {
	t.Helper()
	resp, err := app.Test(httptest.NewRequest("GET", path, nil), testWaitLimitMS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var doc map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&doc)
	return resp.StatusCode, doc
}

func l7g2SeedUS(t *testing.T, now time.Time) (*fiber.App, *Deps, *redis.Client, func()) {
	t.Helper()
	rdb, d, app := rt3Fixture(t)
	d.OrderAuthority.Now = func() time.Time { return now }
	ctx := context.Background()
	quoteKey := "md:last:us:us-nyse:TEST:us-nyse"
	bookKey := "md:orderbook:us:us-nyse:TEST:us-nyse"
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
	cleanup := func() { _ = rdb.Del(ctx, quoteKey, bookKey).Err() }
	t.Cleanup(cleanup)
	return app, d, rdb, cleanup
}

func TestL7G2USRealtimeRequiresSession(t *testing.T) {
	app, _, _, _ := l7g2SeedUS(t, l7g2USNow)

	for _, tc := range []struct {
		name string
		path string
	}{
		{"prices no session", "/prices?codes=TEST&market=us"},
		{"prices garbage session", "/prices?codes=TEST&market=us&session=garbage"},
		{"prices pre alias rejected", "/prices?codes=TEST&market=us&session=pre"},
		{"orderbook no session", "/orderbook?codes=TEST&market=us"},
		{"orderbook pre alias rejected", "/orderbook?codes=TEST&market=us&session=pre"},
	} {
		status, doc := l7g2Get(t, app, tc.path)
		if status != 400 {
			t.Fatalf("%s: status=%d doc=%v", tc.name, status, doc)
		}
	}

	status, doc := l7g2Get(t, app, "/prices?codes=TEST&market=us&session=regular")
	if status != 200 {
		t.Fatalf("prices regular: status=%d doc=%v", status, doc)
	}
	quote := rt3First(t, doc, "quotes")
	if quote["present"] != true || quote["price"] != 201.0 {
		t.Fatalf("prices regular quote: %v", quote)
	}
	status, doc = l7g2Get(t, app, "/prices?codes=TEST&market=us&session=premarket")
	if status != 200 {
		t.Fatalf("prices premarket: status=%d doc=%v", status, doc)
	}
	if quote := rt3First(t, doc, "quotes"); quote["present"] != false {
		t.Fatalf("cross-session quote leaked: %v", quote)
	}

	status, doc = l7g2Get(t, app, "/orderbook?codes=TEST&market=us&session=regular")
	if status != 200 {
		t.Fatalf("orderbook regular: status=%d doc=%v", status, doc)
	}
	book := rt3First(t, doc, "orderbooks")
	if book["present"] != true || book["stock_code"] != "TEST" || len(book["ask_prices"].([]any)) != 1 || book["ask_prices"].([]any)[0] != 201.0 {
		t.Fatalf("orderbook regular book: %v", book)
	}
	status, doc = l7g2Get(t, app, "/orderbook?codes=TEST&market=us&session=premarket")
	if status != 200 {
		t.Fatalf("orderbook premarket: status=%d doc=%v", status, doc)
	}
	if book := rt3First(t, doc, "orderbooks"); book["present"] != false {
		t.Fatalf("cross-session book leaked: %v", book)
	}

	// include_stale is already owned by lastKnownRequestAxis; the new
	// non-stale session gate must not duplicate its 400.
	if status, doc := l7g2Get(t, app, "/orderbook?codes=TEST&market=us&session=premarket&include_stale=true"); status != 200 {
		t.Fatalf("orderbook stale path must keep its own contract: status=%d doc=%v", status, doc)
	}
	if status, doc := l7g2Get(t, app, "/prices?codes=TEST&market=us&session=premarket&include_stale=true"); status != 200 {
		t.Fatalf("prices stale path must keep its own contract: status=%d doc=%v", status, doc)
	}
}
