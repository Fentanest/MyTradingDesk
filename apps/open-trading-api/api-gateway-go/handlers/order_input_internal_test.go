package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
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
	if status != 422 || posts.Load() != 1 || !bytes.Contains(data, []byte(`"code":"order_input_expired"`)) ||
		!bytes.Contains(data, []byte(`"sent":false`)) || !bytes.Contains(data, []byte(`"phase":"admission_rejected"`)) {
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

func TestStopCancelPhysicalBoundaryAndDurableAttempt(t *testing.T) {
	now := time.Date(2026, 10, 6, 10, 0, 0, 0, kstZone)
	clock := &inputClock{now: now}
	var posts atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth2/token":
			_, _ = io.WriteString(w, `{"return_code":0,"token":"fixture","expires_in":3600}`)
		case "/api/dostk/ordr":
			posts.Add(1)
			_, _ = io.WriteString(w, `{"return_code":0,"ord_no":"0000012","base_orig_ord_no":"0000011","cncl_qty":"+00000000007"}`)
		default:
			t.Errorf("unexpected broker path %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	client := kiwoom.NewClient(&config.Config{KiwoomProdApp: "fixture", KiwoomProdSec: "fixture", KiwoomProdURL: server.URL})
	client.OrderGuard.Clock = clock
	body := map[string]any{"stk_cd": "005930", "dmst_stex_tp": "KRX", "orig_ord_no": "0000011", "cncl_qty": "0"}
	cancel := func(ctx context.Context) error {
		_, _, err := client.Call(ctx, "prod", "/api/dostk/ordr", "kt10003", body)
		return err
	}
	window := orderguard.ExecutionWindow{InputValidUntilUTC: now.Add(time.Second).Unix(), InputValidityReason: orderguard.DependentStopCancel}
	state := &orderguard.SubmissionState{PersistAttempt: func() error {
		clock.set(now.Add(time.Second))
		return nil
	}}
	ctx := orderguard.WithSubmissionState(orderguard.WithExecutionWindow(context.Background(), window), state)
	var denial *orderguard.Denial
	if err := cancel(ctx); !errors.As(err, &denial) || denial.Code != "order_input_expired" ||
		posts.Load() != 0 || state.Dispatched.Load() {
		t.Fatalf("dependent cancel expired at the persisted send boundary: err=%v posts=%d", err, posts.Load())
	}
	if err := cancel(context.Background()); err != nil || posts.Load() != 1 {
		t.Fatalf("independent cancellation must dispatch: err=%v posts=%d", err, posts.Load())
	}
	clock.set(now)
	broken := &orderguard.SubmissionState{PersistAttempt: func() error { return errors.New("fsync fixture") }}
	if err := cancel(orderguard.WithSubmissionState(context.Background(), broken)); err == nil ||
		posts.Load() != 1 || broken.Dispatched.Load() {
		t.Fatalf("failed attempt persistence permits no POST: err=%v posts=%d", err, posts.Load())
	}
}

func TestStopSignedCancelReplayKeepsNativeAckPrivate(t *testing.T) {
	now := time.Date(2026, 10, 6, 10, 0, 0, 0, kstZone)
	var posts atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth2/token":
			_, _ = io.WriteString(w, `{"return_code":0,"token":"fixture","expires_in":3600}`)
		case "/api/dostk/acnt":
			_, _ = io.WriteString(w, `{"return_code":0,"oso":[{"ord_no":"0000011","stk_cd":"005930","stex_tp":"1","oso_qty":"7"}]}`)
		case "/api/dostk/ordr":
			posts.Add(1)
			var wire map[string]any
			if err := json.NewDecoder(r.Body).Decode(&wire); err != nil ||
				r.Header.Get("api-id") != "kt10003" || wire["orig_ord_no"] != "0000011" ||
				wire["dmst_stex_tp"] != "KRX" || wire["cncl_qty"] != "0" {
				t.Errorf("native cancellation changed: %v %v", wire, err)
			}
			_, _ = io.WriteString(w, `{"return_code":0,"ord_no":"0000012","base_orig_ord_no":"0000011","cncl_qty":"+00000000007"}`)
		default:
			t.Errorf("unexpected broker request: %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	cfg := &config.Config{KiwoomProdApp: "fixture", KiwoomProdSec: "fixture", KiwoomProdURL: server.URL, KiwoomProdAccount: "9876543210"}
	client := kiwoom.NewClient(cfg)
	client.OrderGuard.Clock = &inputClock{now: now}
	key := bytes.Repeat([]byte("k"), 64)
	d := &Deps{DataRoot: t.TempDir(), FillStream: &FillStreamControl{key: key}, Kiwoom: client, Auth: auth.NewManager(cfg),
		OrderAuthority: &OrderAuthority{Now: func() time.Time { return now }}}
	ledger := stopLedgerAt(d.DataRoot)
	scope := `["fixture","job","kiwoom","prod","9876543210","005930","20261006"]`
	order := stopOrder{OrderNo: "0000011", Venue: "KRX", Ordered: 10, TriggerPrice: 93, LimitPrice: 92}
	ref, err := ledger.evidence(stopPreflightEvidence{
		Proof: stopPreflight{Scope: scope, Stop: order, Complete: true, PossibleQty: 7},
		Query: stopEvidence{Scope: scope, Complete: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	inputEnd := now.Add(time.Second).Unix()
	cmd := stopCommand{Scope: scope, Symbol: "005930", TradingDate: "20261006",
		OperationID: "cancel-fixture-1", Purpose: orderguard.DependentStopCancel, InputEnd: &inputEnd,
		Stop: &order, EvidenceRef: ref}
	if err := ledger.register(cmd, now); err != nil {
		t.Fatal(err)
	}
	app := fiber.New()
	RegisterOrderInputInternal(app, d)
	app.Post("/api/domestic-stock/order/cancel", func(c *fiber.Ctx) error {
		var body struct {
			OrderNo string `json:"order_no"`
			Code    string `json:"stock_code"`
		}
		if c.BodyParser(&body) != nil {
			return c.SendStatus(400)
		}
		result, err := cancelKiwoomOrder(c, d, "prod", brokerOrderCancelRequest{OrderNo: body.OrderNo, StockCode: body.Code})
		if err != nil {
			return formatBrokerErr(c, err)
		}
		return c.JSON(result)
	})
	brokerOrder, err := cmd.orderJSON()
	if err != nil {
		t.Fatal(err)
	}
	envelope, err := json.Marshal(orderInputEnvelope{Version: 1, RequestID: cmd.OperationID, OperationID: cmd.OperationID,
		IssuedAt: now.Unix(), Market: "kr", Provider: "kiwoom", Profile: "prod", UserID: "fixture",
		Reason: orderguard.DependentStopCancel, InputEnd: inputEnd, Order: brokerOrder})
	if err != nil {
		t.Fatal(err)
	}
	send := func() []byte {
		t.Helper()
		req := httptest.NewRequest("POST", "/internal/watch-bot/order", bytes.NewReader(envelope))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(orderInputSignature, orderguard.Sign(key, orderInputPurpose, envelope))
		res, err := app.Test(req, -1)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(res.Body)
		if res.StatusCode != 200 || bytes.Contains(raw, []byte("cncl_qty")) ||
			stopReceiptDecision(raw).Outcome != orderguard.ResponseAccepted {
			t.Fatalf("invalid cancellation receipt: %d %s", res.StatusCode, raw)
		}
		return raw
	}
	first, second := send(), send()
	record, err := ledger.read(cmd.OperationID)
	if err != nil || !record.Attempted || !bytes.Contains(record.KiwoomAck, []byte("+00000000007")) ||
		posts.Load() != 1 || !bytes.Equal(first, second) {
		t.Fatalf("cancel attempt or private ACK was lost: err=%v posts=%d", err, posts.Load())
	}

	t.Run("orphan with unavailable registration", func(t *testing.T) {
		orphan := cmd
		orphan.OperationID, orphan.Purpose, orphan.Endpoint, orphan.InputEnd = "unregistered", "orphan_cancel", "orphan_cancel", nil
		raw, err := json.Marshal(orphan)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("POST", "/internal/watch-bot/stop/orphan_cancel", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-User-Id", "fixture")
		req.Header.Set("X-Trade-Mode", "prod")
		req.Header.Set("X-Execution-Broker", "kiwoom")
		req.Header.Set("X-Execution-Profile", "prod")
		req.Header.Set(orderInputSignature, orderguard.Sign(key, orderInputPurpose, raw))
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != 200 || posts.Load() != 2 {
			t.Fatalf("independent cancellation dispatch: HTTP %d, cumulative POSTs %d", res.StatusCode, posts.Load())
		}
		if _, err := ledger.read(orphan.OperationID); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected issued cancellation without a registration, got %v", err)
		}
	})
}
