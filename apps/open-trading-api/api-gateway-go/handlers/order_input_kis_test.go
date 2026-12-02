package handlers

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/gofiber/fiber/v2"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fentanest/mytradingdesk/order-guard-go/reconcile"
	authpkg "github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kiwoom"
	lsbroker "github.com/koreainvestment/open-trading-api/api-gateway-go/ls"
	tossbroker "github.com/koreainvestment/open-trading-api/api-gateway-go/toss"
)

func TestOrderInputKISOriginalProofRoundtripAndReplay(t *testing.T) {
	t.Setenv("WTS_LIVE_ORDERS_ENABLED", "true")
	now := time.Date(2026, 10, 6, 21, 0, 0, 0, kstZone)
	clock := &inputClock{now: now}
	key := bytes.Repeat([]byte("k"), 64)
	var coreCalls atomic.Int64
	var failRPC atomic.Bool
	type expectedProof struct {
		raw       []byte
		signature string
	}
	var expected atomic.Pointer[expectedProof]
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		coreCalls.Add(1)
		var req map[string]json.RawMessage
		json.NewDecoder(r.Body).Decode(&req)
		var proof orderInputRoundtrip
		if err := json.Unmarshal(req[orderInputRPCField], &proof); err != nil {
			t.Errorf("private proof missing: %v", err)
		}
		raw, err := base64.StdEncoding.DecodeString(proof.RawBase64)
		want := expected.Load()
		if err != nil || want == nil || !bytes.Equal(raw, want.raw) || proof.Signature != want.signature || !orderguard.Verify(key, orderInputPurpose, raw, proof.Signature) {
			t.Error("original bytes/signature rewritten")
		}
		var tr string
		json.Unmarshal(req["tr_id_real"], &tr)
		if tr != "TTTT1006U" {
			t.Errorf("explicit US sell TR=%s", tr)
		}
		if req["ord_dv"] != nil || req["order_dv"] != nil {
			t.Error("selector was forwarded to broker body")
		}
		if failRPC.Load() {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
			} else {
				conn.Close()
			}
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"status":"error","blocked":true,"code":"order_input_expired","sent":false,"message":"전송 안 됨(판정 입력 만료)"}`)
	}))
	defer core.Close()
	d := &Deps{DataRoot: t.TempDir(), Auth: newDryRunTestManager(t), RustEngine: core.URL, FillStream: &FillStreamControl{key: key}, OrderAuthority: &OrderAuthority{Now: clock.Wall}}
	app := fiber.New()
	RegisterOrderInputInternal(app, d)
	RegisterOverseasStockOrderGenerated(app.Group("/api/overseas-stock/order"), d)
	order := json.RawMessage(`{"PDNO":"AAPL","OVRS_EXCG_CD":"NASD","ORD_QTY":"1","OVRS_ORD_UNPR":"100.0000","ORD_DVSN":"00","ORD_SVR_DVSN_CD":"0","CTAC_TLNO":"","MGCO_APTM_ODNO":"","SLL_TYPE":"00","ord_dv":"sell","order_dv":"sell","session":"pre"}`)
	expectedRaw, _ := json.MarshalIndent(orderInputEnvelope{Version: 1, RequestID: "kis-us-fixture", IssuedAt: now.Unix(), SessionEnd: now.Add(time.Hour).Unix(), InputEnd: now.Add(time.Second).Unix(), Reason: "decision_input", Market: "us", Provider: "kis", Profile: "prod", UserID: "fixture", Order: order}, "", " ")
	expectedSignature := orderguard.Sign(key, orderInputPurpose, expectedRaw)
	expected.Store(&expectedProof{raw: expectedRaw, signature: expectedSignature})
	call := func(raw []byte, sig string) (int, []byte) {
		req := httptest.NewRequest("POST", "/internal/watch-bot/order", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(orderInputSignature, sig)
		resp, err := app.Test(req, -1)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, body
	}
	_, body := call(expectedRaw, expectedSignature)
	if coreCalls.Load() != 1 || !bytes.Contains(body, []byte(`"sent":false`)) || !bytes.Contains(body, []byte(`order_input_expired`)) {
		t.Fatalf("no-send lost: %s calls=%d", body, coreCalls.Load())
	}
	_, replayed := call(expectedRaw, expectedSignature)
	if coreCalls.Load() != 1 || !bytes.Equal(body, replayed) {
		t.Fatal("replay resubmitted core RPC")
	}
	if bytes.Contains(body, []byte(expectedSignature)) || bytes.Contains(body, []byte("raw_base64")) {
		t.Fatal("signature/proof echoed")
	}
	for _, sig := range []string{"", strings.Repeat("0", 64)} {
		status, out := call(expectedRaw, sig)
		if status != 403 || !bytes.Contains(out, []byte(`"sent":null`)) || coreCalls.Load() != 1 {
			t.Fatal("bad signature became known no-send or dispatched")
		}
	}
	failRPC.Store(true)
	var frame orderInputEnvelope
	json.Unmarshal(expectedRaw, &frame)
	frame.RequestID = "kis-us-rpc-unknown"
	expectedRaw, _ = json.MarshalIndent(frame, "", " ")
	expectedSignature = orderguard.Sign(key, orderInputPurpose, expectedRaw)
	expected.Store(&expectedProof{raw: expectedRaw, signature: expectedSignature})
	_, unknown := call(expectedRaw, expectedSignature)
	if coreCalls.Load() != 2 || !bytes.Contains(unknown, []byte(`"sent":null`)) || !bytes.Contains(unknown, []byte("outcome_unknown")) {
		t.Fatalf("RPC entry became no-send: %s calls=%d", unknown, coreCalls.Load())
	}
	_, again := call(expectedRaw, expectedSignature)
	if coreCalls.Load() != 2 || !bytes.Equal(unknown, again) {
		t.Fatal("unknown replay was retried")
	}
	filepath.Walk(d.DataRoot, func(path string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			data, _ := os.ReadFile(path)
			if bytes.Contains(data, []byte(expectedSignature)) || bytes.Contains(data, []byte("raw_base64")) {
				t.Error("proof leaked into persistent audit/result")
			}
		}
		return err
	})
	// A public caller cannot inject a captured internal proof at either level.
	for _, payload := range []string{`{"ord_dv":"buy","OVRS_EXCG_CD":"NASD","_watch_bot_order_input":{}}`, `{"request":{"ord_dv":"buy","OVRS_EXCG_CD":"NASD","_WATCH_BOT_ORDER_INPUT":{}}}`} {
		_, _, _, err := prepareOrderProxyPayload([]byte(payload), "/uapi/overseas-stock/v1/trading/order", "prod", TRID{})
		if err == nil {
			t.Fatal("public proof injection accepted")
		}
	}

	// Re-resolve the token on a new fixture account and cross the signed input
	// expiry during OAuth. The gateway must not enter the core RPC this time.
	token := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/oauth2/tokenP" {
			t.Errorf("unexpected %s", r.URL.Path)
			w.WriteHeader(404)
			return
		}
		clock.set(now.Add(time.Second))
		expires := time.Now().In(kstZone).Add(2 * time.Hour).Format("2006-01-02 15:04:05")
		io.WriteString(w, `{"access_token":"fixture","access_token_token_expired":"`+expires+`"}`)
	}))
	defer token.Close()
	d.Auth = authpkg.NewManager(&config.Config{MyApp: "fixture", MySec: "fixture", ProdUrl: token.URL})
	frame.RequestID = "kis-us-token-window-expired"
	expectedRaw, _ = json.Marshal(frame)
	expectedSignature = orderguard.Sign(key, orderInputPurpose, expectedRaw)
	expected.Store(&expectedProof{raw: expectedRaw, signature: expectedSignature})
	status, expired := call(expectedRaw, expectedSignature)
	if status != 422 || coreCalls.Load() != 2 ||
		!bytes.Contains(expired, []byte(`"code":"order_input_expired"`)) ||
		!bytes.Contains(expired, []byte(`"sent":false`)) {
		t.Fatalf("OAuth wait lost the signed expiry: HTTP %d core calls=%d %s", status, coreCalls.Load(), expired)
	}
}

func TestKISUSExplicitMatrixSharedDecisions(t *testing.T) {
	for _, tc := range []struct{ path, side, real, paper string }{
		{"order", "buy", "TTTT1002U", "VTTT1002U"}, {"order", "sell", "TTTT1006U", "VTTT1001U"},
		{"daytime-order", "buy", "TTTS6036U", "VTTS6036U"}, {"daytime-order", "sell", "TTTS6037U", "VTTS6037U"},
	} {
		for _, exchange := range []string{"NASD", "NYSE", "AMEX"} {
			raw, _ := json.Marshal(map[string]string{"ord_dv": tc.side, "OVRS_EXCG_CD": exchange})
			_, real, paper, err := prepareOrderProxyPayload(raw, "/uapi/overseas-stock/v1/trading/"+tc.path, "prod", TRID{})
			if err != nil || real != tc.real || paper != tc.paper {
				t.Fatalf("%+v/%s real=%s paper=%s err=%v", tc, exchange, real, paper, err)
			}
		}
	}
}

type wave2GatewayFixture struct {
	app    *fiber.App
	clock  *inputClock
	posts  atomic.Int64
	late   atomic.Bool
	closed atomic.Bool
	reset  func()
}

type wave2OrderCalendar struct{ closed *atomic.Bool }

func (c wave2OrderCalendar) MarketLiveEntry(market, venue, date string) (marketCalendarLedgerEntry, error) {
	if c.closed.Load() {
		return (n6Calendar{state: map[string]string{venue: "KnownClosed"}}).MarketLiveEntry(market, venue, date)
	}
	return (n6Calendar{}).MarketLiveEntry(market, venue, date)
}

// The test fixture supplies the route the broker-specific admission selected.
// The window calculation, signed order receiver, client and wire gates are real.
func newWave2GatewayFixture(t *testing.T, root string, key []byte, at time.Time, offhours bool) *wave2GatewayFixture {
	t.Helper()
	f := &wave2GatewayFixture{clock: &inputClock{now: at}}
	kiwoomPeer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth2/token":
			if f.late.Load() {
				f.clock.set(at.Add(time.Second))
			}
			io.WriteString(w, `{"return_code":0,"token":"fixture","expires_in":3600}`)
		case "/api/dostk/ordr":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil ||
				(offhours && (body["trde_tp"] != "81" || body["dmst_stex_tp"] != "KRX" || body["ord_uv"] != "0")) {
				t.Errorf("unexpected native Kiwoom order: %v (%v)", body, err)
			}
			f.posts.Add(1)
			io.WriteString(w, `{"return_code":0,"ord_no":"0000017"}`)
		default:
			t.Errorf("unexpected fixture path %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(kiwoomPeer.Close)

	tossPeer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth2/token":
			io.WriteString(w, `{"access_token":"fixture-token","expires_in":3600}`)
		case "/api/v1/accounts":
			if f.late.Load() {
				f.clock.set(f.clock.Wall().Add(time.Second))
			}
			io.WriteString(w, `{"result":[{"accountNo":"fixture","accountSeq":77,"accountType":"BROKERAGE"}]}`)
		case "/api/v1/orders":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil ||
				r.Method != http.MethodPost || body["symbol"] != "005930" || body["side"] != "SELL" ||
				body["quantity"] != "5" || body["price"] != "92" {
				t.Errorf("unexpected Toss order: %v (%v)", body, err)
			}
			f.posts.Add(1)
			io.WriteString(w, `{"result":{"orderId":"fixture-order"}}`)
		default:
			t.Errorf("unexpected fixture path %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(tossPeer.Close)

	// Stand in for the loopback coordinator endpoint. Its real own last-Do
	// boundary is covered by the coordinator's R6 regression.
	lsGate := orderguard.NewGate()
	lsGate.Clock = f.clock
	lsPeer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/execute" {
			t.Errorf("unexpected LS fixture path %s", r.URL.Path)
			w.WriteHeader(404)
			return
		}
		var input struct {
			TR        string                      `json:"tr"`
			RequestID string                      `json:"request_id"`
			Window    *orderguard.ExecutionWindow `json:"execution_window"`
			Body      json.RawMessage             `json:"body"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		if f.late.Load() {
			f.clock.set(at.Add(time.Second))
		}
		result := map[string]any{"request_id": input.RequestID, "tr": input.TR}
		if err := lsGate.Wire("ls", http.MethodPost, "/stock/order", input.TR, input.Body, input.Window); err != nil {
			denial, ok := err.(*orderguard.Denial)
			if !ok {
				t.Error(err)
				w.WriteHeader(400)
				return
			}
			result["result"], result["sent"], result["code"], result["error"] = "blocked", false, denial.Code, denial.Message
		} else {
			f.posts.Add(1)
			result["result"], result["status"] = "success", 200
			result["payload"] = json.RawMessage(`{"rsp_cd":"00000","CSPAT00601OutBlock2":{"OrdNo":17}}`)
		}
		if err := json.NewEncoder(w).Encode(result); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(lsPeer.Close)
	lsKey := filepath.Join(root, "ls-fixture-key")
	if err := os.WriteFile(lsKey, key, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LS_COORDINATOR_URL", lsPeer.URL)
	t.Setenv("LS_COORDINATOR_AUTH_SECRET_FILE", lsKey)
	cfg := &config.Config{KiwoomProdApp: "fixture", KiwoomProdSec: "fixture", KiwoomProdURL: kiwoomPeer.URL,
		KiwoomProdAccount: "1234567890", LSProdAccount: "1234567890", LSProdAccountPassword: "fixture",
		TossProdAppKey: "fixture", TossProdSecretKey: "fixture", TossProdURL: tossPeer.URL}
	d := &Deps{Auth: authpkg.NewManager(cfg), DataRoot: root, FillStream: &FillStreamControl{key: key},
		LS: lsbroker.NewClient(cfg), OrderAuthority: &OrderAuthority{Calendar: wave2OrderCalendar{&f.closed}, Now: f.clock.Wall}}
	f.reset = func() {
		f.clock.set(at)
		d.Kiwoom = kiwoom.NewClient(cfg)
		d.Kiwoom.OrderGuard.Clock = f.clock
		d.Toss = tossbroker.NewClient(cfg)
		d.Toss.OrderGuard.Clock = f.clock
	}
	f.reset()
	f.app = fiber.New(fiber.Config{DisableStartupMessage: true})
	RegisterOrderInputInternal(f.app, d)
	f.app.Get("/api/domestic-stock/order/capability", func(c *fiber.Ctx) error {
		return c.JSON(fiber.Map{"allowed_venues": []string{"KRX"}, "capability_revision": "fixture"})
	})
	f.app.Post("/api/domestic-stock/order/execute-prepared", func(c *fiber.Ctx) error {
		var frame struct {
			Code     string `json:"stock_code"`
			Action   string `json:"action"`
			Type     string `json:"order_type"`
			Venue    string `json:"venue"`
			Quantity int    `json:"quantity"`
			Price    int    `json:"price"`
		}
		if err := c.BodyParser(&frame); err != nil {
			return err
		}
		req := brokerOrderExecuteRequest{StockCode: frame.Code, Action: frame.Action, OrderType: frame.Type,
			Quantity: frame.Quantity, Price: frame.Price, Venue: frame.Venue}
		var result fiber.Map
		var err error
		switch executionProvider(c, d) {
		case "ls":
			req.Resolution = &OrderResolution{CapabilityRevision: "fixture", ResolvedVenue: "KRX", ResolvedOrderTypeCode: "81"}
			result, err = executeLSOrder(c, d, "prod", req)
		case "toss":
			result, err = executeTossOrder(c, d, "prod", req)
		default:
			route := kiwoomRouting{DmstStex: "KRX", TrdeTp: "0"}
			if offhours {
				route.TrdeTp, route.ZeroPrice = "81", true
			}
			apiID := "kt10000"
			if req.Action == "SELL" {
				apiID = "kt10001"
			}
			result, err = executeKiwoomRoutedOrder(c, d, "prod", req, route, apiID)
		}
		if err != nil {
			return formatBrokerErr(c, err)
		}
		return c.JSON(result)
	})
	return f
}

func TestWave2GatewayLoopbackPeer(t *testing.T) {
	root := os.Getenv("WTS_WAVE2_PEER_ROOT")
	if root == "" {
		t.Skip("Rust signed sender starts this loopback peer")
	}
	key, err := os.ReadFile(filepath.Join(root, "fixture-key"))
	if err != nil || len(key) != 64 {
		t.Fatalf("fixture key unavailable: %v", err)
	}
	at := time.Date(2026, 10, 6, 15, 45, 59, 0, kstZone)
	f := newWave2GatewayFixture(t, root, key, at, true)
	f.app.Post("/fixture/:mode", func(c *fiber.Ctx) error {
		mode := c.Params("mode")
		f.closed.Store(mode == "closed")
		f.late.Store(mode == "late" || mode == "regular-late")
		f.reset()
		if strings.HasPrefix(mode, "regular-") {
			f.clock.set(time.Date(2026, 10, 6, 10, 0, 59, 0, kstZone))
		}
		return c.JSON(fiber.Map{"posts": f.posts.Load()})
	})
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	ready := filepath.Join(root, "wave2-ready")
	if err := os.WriteFile(ready+".tmp", []byte(listener.Addr().String()), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(ready+".tmp", ready); err != nil {
		t.Fatal(err)
	}
	if err := f.app.Listener(listener); err != nil {
		t.Fatal(err)
	}
}

func TestProtectedExitDeadlineCanOnlyNarrowAndReachesKiwoomWire(t *testing.T) {
	root := t.TempDir()
	key := bytes.Repeat([]byte("k"), 64)
	at := time.Date(2026, 10, 6, 10, 0, 59, 0, kstZone)
	f := newWave2GatewayFixture(t, root, key, at, false)
	ledger := stopLedgerAt(root)
	const scope = `["fixture","job","kiwoom","prod","1234567890","005930","20261006"]`
	oldEnd, shortEnd, longerEnd, zero, negative := at.Add(10*time.Second).Unix(), at.Add(time.Second).Unix(), at.Add(11*time.Second).Unix(), int64(0), int64(-1)
	qty, filled := uint64(5), uint64(0)
	send := func(t *testing.T, action string, raw []byte) (int, []byte) {
		t.Helper()
		req := httptest.NewRequest("POST", "/internal/watch-bot/stop/"+action, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-User-Id", "fixture")
		req.Header.Set("X-Trade-Mode", "prod")
		req.Header.Set("X-Execution-Broker", "kiwoom")
		req.Header.Set("X-Execution-Profile", "prod")
		req.Header.Set(orderInputSignature, orderguard.Sign(key, orderInputPurpose, raw))
		res, err := f.app.Test(req, -1)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		return res.StatusCode, body
	}
	for _, tc := range []struct {
		name, requestScope string
		until              *int64
		want               int
	}{
		{"equal", scope, &oldEnd, 200}, {"shorter", scope, &shortEnd, 200},
		{"later", scope, &longerEnd, 422}, {"fractional-millisecond", scope, &oldEnd, 400},
		{"zero", scope, &zero, 422}, {"negative", scope, &negative, 422}, {"omitted", scope, nil, 422},
		{"other-account", strings.Replace(scope, "1234567890", "9876543210", 1), &shortEnd, 422},
		{"other-job", strings.Replace(scope, `"job"`, `"other-job"`, 1), &shortEnd, 422},
		{"other-cancellation", scope, &shortEnd, 422},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id, cancelID := "sell-"+tc.name, "cancel-"+tc.name
			number := "0000011"
			if tc.name == "other-cancellation" {
				number = "0000012"
			}
			obs := stopObservation{Decision: reconcile.Decision{Status: "confirmed"},
				OrderNo: number, ChildrenComplete: true, FilledQty: &filled, CancelledQty: &qty, Revision: 1}
			record := stopRecord{Command: stopCommand{Scope: scope, OperationID: cancelID,
				Purpose: orderguard.DependentStopCancel, InputEnd: &oldEnd}, Observation: &obs}
			if err := ledger.write(record); err != nil {
				t.Fatal(err)
			}
			cmd := stopCommand{Endpoint: "register", OperationID: id, Purpose: orderguard.DecisionInput,
				Scope: tc.requestScope, Symbol: "005930", TradingDate: "20261006", CancelOperationID: cancelID,
				InputEnd: tc.until, OwnerAck: &stopOwnerAck{OrderNo: "0000011", CancelledQuantity: &qty, OwnerAccountingRevision: 1},
				Side: "SELL", OrderType: "limit", Quantity: qty, LimitPrice: 92, Venue: "KRX"}
			raw, err := json.Marshal(cmd)
			if err != nil {
				t.Fatal(err)
			}
			if tc.name == "fractional-millisecond" {
				raw = bytes.Replace(raw, []byte(fmt.Sprintf(`"input_valid_until_utc":%d`, oldEnd)),
					[]byte(fmt.Sprintf(`"input_valid_until_utc":%d.001`, oldEnd)), 1)
			}
			status, body := send(t, "register", raw)
			if status != tc.want {
				t.Fatalf("registration HTTP %d, want %d: %s", status, tc.want, body)
			}
			stored, err := ledger.read(id)
			if tc.want != 200 {
				if !errors.Is(err, os.ErrNotExist) || f.posts.Load() != 0 {
					t.Fatalf("rejected registration exists or dispatched: %v POSTs=%d", err, f.posts.Load())
				}
				return
			}
			if err != nil || stored.Command.InputEnd == nil || *stored.Command.InputEnd != *tc.until {
				t.Fatalf("lost registered deadline: %+v, %v", stored.Command.InputEnd, err)
			}
			if tc.name == "shorter" {
				cmd.Endpoint = orderguard.DecisionInput
				f.late.Store(true)
				raw, err := json.Marshal(cmd)
				if err != nil {
					t.Fatal(err)
				}
				status, body := send(t, cmd.Endpoint, raw)
				if status != 422 || !bytes.Contains(body, []byte(`"code":"order_input_expired"`)) ||
					!bytes.Contains(body, []byte(`"sent":false`)) || f.posts.Load() != 0 {
					t.Fatalf("final adapter lost short deadline: HTTP %d POSTs=%d %s", status, f.posts.Load(), body)
				}
			}
		})
	}
}
