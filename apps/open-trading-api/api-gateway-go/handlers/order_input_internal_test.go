package handlers

import (
	"bytes"
	"encoding/json"
	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kiwoom"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type inputClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *inputClock) Wall() time.Time     { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *inputClock) Mono() time.Duration { return 0 }
func (c *inputClock) set(v time.Time)     { c.mu.Lock(); c.now = v; c.mu.Unlock() }
func TestOrderInputSignedReplayAndDeadlineBoundary(t *testing.T) {
	now := time.Date(2026, 9, 14, 19, 0, 0, 0, time.FixedZone("KST", 9*3600))
	clock := &inputClock{now: now}
	key := bytes.Repeat([]byte("k"), 64)
	var posts, oauth atomic.Int64
	var expire atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/token" {
			oauth.Add(1)
			if expire.Load() {
				clock.set(now.Add(3 * time.Second))
			}
			w.Write([]byte(`{"return_code":0,"token":"fixture","expires_in":3600}`))
			return
		}
		posts.Add(1)
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["ord_qty"] != "1" {
			t.Errorf("signed quantity changed")
		}
		w.Write([]byte(`{"return_code":0,"ord_no":"0000017"}`))
	}))
	defer upstream.Close()
	cfg := &config.Config{KiwoomProdApp: "fixture", KiwoomProdSec: "fixture", KiwoomProdURL: upstream.URL}
	client := func() *kiwoom.Client { c := kiwoom.NewClient(cfg); c.OrderGuard.Clock = clock; return c }
	d := &Deps{DataRoot: t.TempDir(), FillStream: &FillStreamControl{key: key}, Kiwoom: client(), OrderAuthority: &OrderAuthority{Calendar: fullDayOrderFixtureCalendar{}, Now: clock.Wall}}
	makeApp := func() *fiber.App {
		app := fiber.New()
		RegisterOrderInputInternal(app, d)
		app.Post("/api/domestic-stock/order/execute-prepared", func(c *fiber.Ctx) error {
			if _, ok := c.Locals(orderInputKey{}).(trustedInputBounds); !ok {
				return n18Error(c, orderguard.SessionUnavailable())
			}
			var order struct {
				Code  string `json:"stock_code"`
				Qty   int    `json:"quantity"`
				Price int    `json:"price"`
			}
			if c.BodyParser(&order) != nil {
				return c.SendStatus(400)
			}
			result, err := executeKiwoomRoutedOrder(c, d, "prod", brokerOrderExecuteRequest{StockCode: order.Code, Quantity: order.Qty, Price: order.Price, OrderType: "limit", Action: "BUY"}, kiwoomRouting{DmstStex: "NXT", TrdeTp: "0"}, "kt10000")
			if err != nil {
				return formatBrokerErr(c, err)
			}
			return c.JSON(result)
		})
		return app
	}
	app := makeApp()
	body, _ := json.Marshal(orderInputEnvelope{Version: 1, RequestID: "fixture-attempt-1", IssuedAt: now.Unix(), SessionEnd: now.Add(time.Hour).Unix(), Market: "kr", Provider: "kiwoom", Profile: "prod", UserID: "fixture", InputEnd: now.Add(30 * time.Second).Unix(), Reason: "decision_input", Order: json.RawMessage(`{"stock_code":"005930","quantity":1,"price":100}`)})
	call := func(app *fiber.App, path string, raw []byte, sig string) (int, []byte) {
		t.Helper()
		req := httptest.NewRequest("POST", path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		if sig != "" {
			req.Header.Set(orderInputSignature, sig)
		}
		res, err := app.Test(req, -1)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		return res.StatusCode, data
	}
	for _, sig := range []string{"", strings.Repeat("0", 64), orderguard.Sign(key, "consume", body)} {
		status, data := call(app, "/internal/watch-bot/order", body, sig)
		if status != 403 || oauth.Load() != 0 || posts.Load() != 0 || bytes.Contains(data, []byte(sig)) && sig != "" {
			t.Fatal("unsigned/mismatched purpose accepted or signature echoed")
		}
	}
	sig := orderguard.Sign(key, orderInputPurpose, body)
	status, first := call(app, "/internal/watch-bot/order", body, sig)
	if status != 200 || posts.Load() != 1 {
		t.Fatalf("signed send status=%d posts=%d body=%s", status, posts.Load(), first)
	}
	for _, field := range []string{"end_utc", "input_valid_until_utc", "issued_at_utc"} {
		var changed map[string]any
		_ = json.Unmarshal(body, &changed)
		changed[field] = changed[field].(float64) + 1
		tampered, _ := json.Marshal(changed)
		status, _ := call(app, "/internal/watch-bot/order", tampered, sig)
		if status != 403 || posts.Load() != 1 {
			t.Fatal("unsigned limit/timestamp tampering reached sender")
		}
	}
	status, second := call(app, "/internal/watch-bot/order", body, sig)
	if status != 200 || posts.Load() != 1 || !bytes.Equal(first, second) {
		t.Fatal("signature replay transmitted twice or changed outcome")
	}
	changed := bytes.Replace(body, []byte(`"quantity":1`), []byte(`"quantity":2`), 1)
	status, data := call(app, "/internal/watch-bot/order", changed, orderguard.Sign(key, orderInputPurpose, changed))
	if status != 409 || posts.Load() != 1 || !bytes.Contains(data, []byte(`"sent":null`)) {
		t.Fatal("ID conflict invented no-send or retransmitted")
	}
	// A claimed attempt with no terminal result remains unknown across restart.
	pending := bytes.Replace(body, []byte("fixture-attempt-1"), []byte("fixture-attempt-pending"), 1)
	replayDir := d.DataRoot + "/order-input-replay/"
	if err := claimInputRecord(replayDir+orderguard.Digest([]byte("fixture-attempt-pending"))+".json", orderInputRecord{Digest: orderguard.Digest(pending), Phase: "claimed"}); err != nil {
		t.Fatal(err)
	}
	status, data = call(makeApp(), "/internal/watch-bot/order", pending, orderguard.Sign(key, orderInputPurpose, pending))
	if status != 409 || !bytes.Contains(data, []byte(`"sent":null`)) || posts.Load() != 1 {
		t.Fatal("pending replay was reported not-sent")
	}
	clock.set(now.Add(2 * time.Hour))
	status, data = call(makeApp(), "/internal/watch-bot/order", body, sig)
	if status != 422 || !bytes.Contains(data, []byte(`"sent":null`)) || posts.Load() != 1 {
		t.Fatal("expired purged replay retransmitted or invented not-sent")
	}
	// Input validity expires while waiting for OAuth; session is still open.
	clock.set(now)
	expire.Store(true)
	d.Kiwoom = client()
	var frame orderInputEnvelope
	_ = json.Unmarshal(body, &frame)
	frame.RequestID = "fixture-attempt-input-end"
	frame.InputEnd = now.Add(2 * time.Second).Unix()
	expired, _ := json.Marshal(frame)
	status, data = call(app, "/internal/watch-bot/order", expired, orderguard.Sign(key, orderInputPurpose, expired))
	if status != 422 || posts.Load() != 1 || !bytes.Contains(data, []byte(`"code":"order_input_expired"`)) || !bytes.Contains(data, []byte(`"sent":false`)) {
		t.Fatalf("input end lost: status=%d posts=%d body=%s", status, posts.Load(), data)
	}
	status, again := call(makeApp(), "/internal/watch-bot/order", expired, orderguard.Sign(key, orderInputPurpose, expired))
	if status != 422 || !bytes.Equal(data, again) || posts.Load() != 1 {
		t.Fatal("no-send replay/restart changed original outcome")
	}
}
func TestOrderInputPublicPreparedAndProxyBoundary(t *testing.T) {
	app := fiber.New()
	RegisterOrders(app.Group("/api/domestic-stock/order"), &Deps{})
	req := httptest.NewRequest("POST", "/api/domestic-stock/order/execute-prepared", strings.NewReader(`{"input_valid_until_utc":9999999999}`))
	req.Header.Set("Content-Type", "application/json")
	response, err := app.Test(req, -1)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	if response.StatusCode != 422 || !bytes.Contains(body, []byte(`"sent":null`)) {
		t.Fatal("plain automated path accepted")
	}
	raw, err := os.ReadFile("../../../web-gateway/nginx.conf")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(raw, []byte("location ^~ /internal/")) || !bytes.Contains(raw, []byte("return 404;")) {
		t.Fatal("public proxy exposes service-only input path")
	}
}
