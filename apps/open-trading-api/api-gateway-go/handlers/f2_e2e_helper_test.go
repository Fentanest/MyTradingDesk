package handlers

import (
	"github.com/fentanest/mytradingdesk/pkg/svckit/testkit"
	"net"
	"os"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/marketdata"
)

// TestF2E2EGatewayHelper runs as a Rust test child. It serves the production
// HMAC/SSE route against DB 15; a stopped child drops every SSE connection.
func TestF2E2EGatewayHelper(t *testing.T) {
	ready := os.Getenv("F2_E2E_GATEWAY_READY")
	if ready == "" {
		t.Skip("F2 E2E child process only")
	}
	redisURL := testkit.RedisURL(t)
	bus, err := marketdata.New(redisURL)
	if err != nil {
		t.Fatal(err)
	}
	defer bus.Close()
	secretPath := os.Getenv("F2_E2E_SECRET_FILE")
	if secretPath == "" {
		t.Fatal("F2_E2E_SECRET_FILE required")
	}
	app := fiber.New()
	ctl := NewFillStreamControl(secretPath)
	ctl.Heartbeat = 50 * time.Millisecond
	if os.Getenv("F2_E2E_NO_HB") == "1" {
		// A connected, half-open gateway keeps the SSE socket but stops hb.
		ctl.Heartbeat = time.Hour
	}
	RegisterFillStreamInternal(app, &Deps{FillBus: bus, FillStream: ctl})
	addr := os.Getenv("F2_E2E_GATEWAY_ADDR")
	if addr == "" {
		addr = "127.0.0.1:0"
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() { _ = app.Listener(listener) }()
	defer app.Shutdown()
	if err := os.WriteFile(ready, []byte("http://"+listener.Addr().String()), 0o600); err != nil {
		t.Fatal(err)
	}
	select {}
}
