package handlers

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http/httptest"
	"sync"
	"testing"

	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/gofiber/fiber/v2"
)

// stopHarnessBase carries the shared fields and signed request transport for
// the Kiwoom and Toss stop HTTP harnesses.
type stopHarnessBase struct {
	t      *testing.T
	d      *Deps
	app    *fiber.App
	key    []byte
	ledger stopLedger
	clock  *inputClock
	mu     sync.Mutex
	posts  []map[string]any
}

func (h *stopHarnessBase) submitStop(endpoint, broker string, cmd stopCommand) (int, string) {
	h.t.Helper()
	cmd.Endpoint = endpoint
	raw, _ := json.Marshal(cmd)
	req := httptest.NewRequest("POST", "/internal/watch-bot/stop/"+endpoint, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-User-Id", "fixture")
	req.Header.Set("X-Trade-Mode", "prod")
	req.Header.Set("X-Execution-Broker", broker)
	req.Header.Set("X-Execution-Profile", "prod")
	req.Header.Set(orderInputSignature, orderguard.Sign(h.key, orderInputPurpose, raw))
	res, err := h.app.Test(req, -1)
	if err != nil {
		h.t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(body)
}

func (h *stopHarnessBase) postStop(endpoint, broker string, cmd stopCommand) (int, map[string]any) {
	status, body := h.submitStop(endpoint, broker, cmd)
	var decoded map[string]any
	_ = json.Unmarshal([]byte(body), &decoded)
	return status, decoded
}
