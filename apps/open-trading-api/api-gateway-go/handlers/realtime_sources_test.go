package handlers

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
)

func TestRealtimeSourcesUSBookSSEPreservesSession(t *testing.T) {
	rdb, bus := os3Redis(t)
	app := fiber.New()
	app.Get("/stream", marketRedisOrderbookStream(&Deps{MarketData: bus}))
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = app.Listener(listener) }()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	t.Cleanup(func() { _ = app.ShutdownWithTimeout(time.Second) })
	req, _ := http.NewRequestWithContext(ctx, "GET", "http://"+listener.Addr().String()+"/stream?codes=AAPL&market=us&session=premarket", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatal(resp.Status)
	}
	for {
		n, err := rdb.PubSubNumSub(ctx, "md:obtick:AAPL").Result()
		if err != nil {
			t.Fatal(err)
		}
		if n["md:obtick:AAPL"] > 0 {
			break
		}
		if ctx.Err() != nil {
			t.Fatal(ctx.Err())
		}
		time.Sleep(time.Millisecond)
	}
	for _, row := range []struct{ session, price string }{{"regular", "999"}, {"premarket", "252"}} {
		fields := map[string]string{"shcode": "AAPL", "market": "us-nasdaq", "session_code": row.session, "date": "20261112", "hotime": "080002", "tz": "America/New_York", "ask_prices": "[" + row.price + "]", "ask_volumes": "[7]", "bid_prices": "[250]", "bid_volumes": "[6]"}
		payload, _ := json.Marshal(fields)
		if err := rdb.Publish(ctx, "md:obtick:AAPL", payload).Err(); err != nil {
			t.Fatal(err)
		}
	}
	reader := bufio.NewScanner(resp.Body)
	name := ""
	for reader.Scan() {
		line := reader.Text()
		if strings.HasPrefix(line, "event: ") {
			name = strings.TrimPrefix(line, "event: ")
		}
		if name == "orderbook" && strings.HasPrefix(line, "data: ") {
			var book marketdata.Orderbook
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &book); err != nil {
				t.Fatal(err)
			}
			if book.Code != "AAPL" || book.SessionCode != "premarket" || len(book.AskPrices) != 1 || book.AskPrices[0] != 252 || book.Hotime != "080002" {
				t.Fatalf("cross-session or lost GSH: %+v", book)
			}
			return
		}
	}
	t.Fatalf("missing book event: %v", reader.Err())
}
