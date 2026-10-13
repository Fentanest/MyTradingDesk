package handlers

import (
	"fmt"
	"io"
	"net/url"
	"strings"
	"sync"

	fhws "github.com/fasthttp/websocket"
	"github.com/gofiber/contrib/websocket"
	"github.com/gofiber/fiber/v2"
)

// RegisterWS wires /api/realtime/:tr_id/:tr_key to the Rust core-engine WS.
func RegisterWS(app *fiber.App, d *Deps) {
	app.Get("/api/realtime/catalog", func(c *fiber.Ctx) error {
		return proxyToRust(c, d, fiber.MethodGet, "/api/realtime/catalog")
	})

	app.Get("/api/realtime/catalog/:id", func(c *fiber.Ctx) error {
		return proxyToRust(c, d, fiber.MethodGet, "/api/realtime/catalog/"+c.Params("id"))
	})

	handler := websocket.New(func(client *websocket.Conn) {
		trID := strings.ToUpper(client.Params("tr_id"))
		trKey := client.Params("tr_key")
		upstreamPath, err := realtimeUpstreamPath(
			trID,
			trKey,
			client.Query("mode", ""),
			client.Query("user", "default"),
		)
		if err != nil {
			_ = client.WriteMessage(websocket.TextMessage, []byte(`{"type":"error","message":"`+err.Error()+`"}`))
			_ = client.Close()
			return
		}
		bridge(client, d, upstreamPath)
	})
	app.Get("/api/realtime", handler)
	app.Get("/api/realtime/:tr_id/:tr_key", handler)
}

func realtimeUpstreamPath(trID, trKey, tradeMode, userID string) (string, error) {
	values := url.Values{}
	if tradeMode != "" {
		values.Set("mode", tradeMode)
	}
	if userID != "" {
		values.Set("user", userID)
	}

	if trID == "" && trKey == "" {
		if encoded := values.Encode(); encoded != "" {
			return "/api/ws?" + encoded, nil
		}
		return "/api/ws", nil
	}
	if trID == "" || trKey == "" {
		return "", fmt.Errorf("tr_id and tr_key must be provided together")
	}

	// FHKST01010200(REST 호가) → ?code= 별칭은 폐기: core-engine이 1초 KIS 폴링
	// 경로를 제거해 ?code= 연결을 거부한다. 호가창 실시간은 LS SSE
	// (/api/markets/realtime/orderbook-stream)가 담당하고, WS는 실스트림 구독
	// (tr_id/tr_key)만 중계한다.
	values.Set("tr_id", trID)
	values.Set("tr_key", trKey)
	return "/api/ws?" + values.Encode(), nil
}

// bridge proxies messages between the browser WebSocket and the upstream Rust engine.
func bridge(client *websocket.Conn, d *Deps, upstreamPath string) {
	if d.RustEngine == "" {
		_ = client.Close()
		return
	}
	wsURL := strings.Replace(strings.TrimRight(d.RustEngine, "/"), "http", "ws", 1) + upstreamPath

	upstream, resp, err := fhws.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		if resp != nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
		}
		_ = client.WriteMessage(websocket.TextMessage, []byte(`{"error":"upstream connect failed: `+err.Error()+`"}`))
		_ = client.Close()
		return
	}
	defer upstream.Close()

	var wg sync.WaitGroup
	wg.Add(2)

	// client → upstream
	go func() {
		defer wg.Done()
		for {
			mt, msg, err := client.ReadMessage()
			if err != nil {
				_ = upstream.Close()
				return
			}
			if err := upstream.WriteMessage(mt, msg); err != nil {
				return
			}
		}
	}()

	// upstream → client
	go func() {
		defer wg.Done()
		for {
			mt, msg, err := upstream.ReadMessage()
			if err != nil {
				_ = client.Close()
				return
			}
			if err := client.WriteMessage(mt, msg); err != nil {
				return
			}
		}
	}()
	wg.Wait()
}
