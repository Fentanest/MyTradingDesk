package handlers

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http/httptest"
	"testing"
	"time"

	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/gofiber/fiber/v2"
)

func TestN18A1FConfirmedCatalogCodesCannotBypassA0(t *testing.T) {
	t.Setenv("WTS_LIVE_ORDERS_ENABLED", "true")
	now := time.Date(2026, 9, 14, 18, 0, 0, 0, time.FixedZone("KST", 9*60*60))
	app := fiber.New()
	RegisterOrders(app.Group("/orders"), &Deps{OrderAuthority: &OrderAuthority{Now: func() time.Time { return now }}})

	requests := 0
	for _, provider := range []string{"kis", "kiwoom", "ls", "toss"} {
		for _, orderCode := range n18KISOrderCodes {
			body, _ := json.Marshal(map[string]any{
				"stock_code": "005930", "action": "BUY", "quantity": 1, "price": 70000,
				"venue": orderCode.Venue, "ord_dvsn": orderCode.Code,
			})
			request := httptest.NewRequest("POST", "/orders/execute", bytes.NewReader(body))
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("X-Execution-Broker", provider)
			response, err := app.Test(request, testWaitLimitMS(t))
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := io.ReadAll(response.Body)
			_ = response.Body.Close()
			if response.StatusCode != 422 || !bytes.Contains(raw, []byte(`"code":"n18_domestic_evening_blocked"`)) || !bytes.Contains(raw, []byte(`"sent":false`)) {
				t.Fatalf("provider=%s code=%s status=%d body=%s", provider, orderCode.Code, response.StatusCode, raw)
			}
			requests++
		}
	}
	if requests != 4*len(n18KISOrderCodes) {
		t.Fatalf("requests=%d", requests)
	}
	policy := orderguard.DefaultPolicy()
	if err := policy.Check(now, orderguard.Domestic, orderguard.Cancel); err != nil {
		t.Fatalf("cancel changed: %v", err)
	}
	if err := policy.Check(now, orderguard.Foreign, orderguard.New); err != nil {
		t.Fatalf("foreign classification changed: %v", err)
	}
}
