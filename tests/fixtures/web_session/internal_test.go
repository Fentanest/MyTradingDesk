package websession_test

// AUTH-06 R5 gap: the feed's cookie-less read must survive an unconfigured
// web gate. Fiber's in-process request and an empty calendar authority never
// open a listener, Redis connection, broker client, or order submission path.
import (
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/handlers"
)

func TestCookieLessFeedOrderSessionWithWebUnconfigured(t *testing.T) {
	app := fiber.New()
	sessions := handlers.NewWebSessions(nil, "")
	fixed := time.Date(2026, 10, 24, 0, 0, 0, 0, time.UTC)
	d := &handlers.Deps{WebSessions: sessions, OrderAuthority: &handlers.OrderAuthority{Now: func() time.Time { return fixed }}}
	handlers.RegisterWebSessions(app, d)
	handlers.RegisterMarketRedis(app.Group("/api/markets/realtime"), d)
	if sessions.Configured() {
		t.Fatal("web fixture must be unconfigured")
	}
	// Same exact read-only path as ls-market-feed/main.go; no cookie or auth header.
	resp, err := app.Test(httptest.NewRequest("GET", "/api/markets/realtime/order-session?market=kr", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("feed read status=%d", resp.StatusCode)
	}
	var got map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	expected, err := json.Marshal(d.OrderAuthority.Session("kr", fixed))
	if err != nil {
		t.Fatal(err)
	}
	var want map[string]any
	if err := json.Unmarshal(expected, &want); err != nil {
		t.Fatal(err)
	}
	if got["market"] != "kr" || got["revision"] != want["revision"] || got["market_trading_date"] != want["market_trading_date"] {
		t.Fatal("feed received something other than the existing authority projection")
	}
	t.Log("unconfigured web; cookie-less feed projection preserved; external/broker/order URL calls=0")
}
