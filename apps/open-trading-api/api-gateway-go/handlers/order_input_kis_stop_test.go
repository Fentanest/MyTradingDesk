package handlers

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"github.com/fentanest/mytradingdesk/order-guard-go/reconcile"
	authpkg "github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/gofiber/fiber/v2"
)

// The physical KIS sender (execute/cancel RPC) must check the reason-specific
// deadline, persist the attempt, and only then enter the core RPC.
func TestKISCorePathProofDeadlinePersistBeforeRPC(t *testing.T) {
	t.Setenv("WTS_LIVE_ORDERS_ENABLED", "true")
	now := time.Date(2026, 10, 6, 10, 0, 0, 0, kstZone)
	var rpc atomic.Int64
	var gotProof atomic.Bool
	var order []string
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rpc.Add(1)
		order = append(order, "rpc")
		var req map[string]json.RawMessage
		_ = json.NewDecoder(r.Body).Decode(&req)
		if string(req[orderInputRPCField]) != "" {
			gotProof.Store(true)
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"status":"success"}`)
	}))
	defer core.Close()
	d := &Deps{DataRoot: t.TempDir(), Auth: newDryRunTestManager(t), RustEngine: core.URL,
		OrderAuthority: &OrderAuthority{Now: func() time.Time { return now }}}

	run := func(path string, bounds trustedInputBounds, persist func() error) (state *orderguard.SubmissionState, err error) {
		state = &orderguard.SubmissionState{PersistAttempt: persist}
		app := fiber.New()
		app.Post("/x", func(c *fiber.Ctx) error {
			c.SetUserContext(orderguard.WithSubmissionState(c.UserContext(), state))
			c.Locals(orderInputKey{}, bounds)
			c.Locals(orderInputRoundtripKey{}, orderInputRoundtrip{RawBase64: "cmF3", Signature: "sig"})
			_, _, _, err = callJSONWithAuthMutate(c, d.RustEngine, d, path, nil)
			return c.SendStatus(200)
		})
		req := httptest.NewRequest("POST", "/x", strings.NewReader(`{"order_no":"1"}`))
		req.Header.Set("Content-Type", "application/json")
		if res, e := app.Test(req, -1); e != nil {
			t.Fatal(e)
		} else {
			res.Body.Close()
		}
		return state, err
	}
	ok := func() error { order = append(order, "persist"); return nil }
	future, past := now.Add(time.Minute).Unix(), now.Add(-time.Second).Unix()

	for _, tc := range []struct {
		name   string
		path   string
		bounds trustedInputBounds
		sent   bool
	}{
		{"cancel-dependent-valid", "/api/orders/cancel", trustedInputBounds{Reason: orderguard.DependentStopCancel, InputEnd: future}, true},
		{"cancel-dependent-expired", "/api/orders/cancel", trustedInputBounds{Reason: orderguard.DependentStopCancel, InputEnd: past}, false},
		{"cancel-dependent-no-bound", "/api/orders/cancel", trustedInputBounds{Reason: orderguard.DependentStopCancel}, false},
		{"execute-restore-ended", "/api/orders/execute", trustedInputBounds{Reason: orderguard.StopRestore, SessionEnd: past}, false},
		{"execute-restore-valid", "/api/orders/execute", trustedInputBounds{Reason: orderguard.StopRestore, SessionEnd: future}, true},
		{"cancel-orphan-no-deadline", "/api/orders/cancel", trustedInputBounds{Reason: "orphan_cancel"}, true},
		{"execute-decision-expired", "/api/orders/execute", trustedInputBounds{Reason: orderguard.DecisionInput, SessionEnd: future, InputEnd: past}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rpc.Store(0)
			gotProof.Store(false)
			order = nil
			state, err := run(tc.path, tc.bounds, ok)
			if tc.sent {
				if err != nil || rpc.Load() != 1 || !gotProof.Load() || !state.Dispatched.Load() || strings.Join(order, ",") != "persist,rpc" {
					t.Fatalf("err=%v rpc=%d proof=%v dispatched=%v order=%v", err, rpc.Load(), gotProof.Load(), state.Dispatched.Load(), order)
				}
				return
			}
			if err == nil || rpc.Load() != 0 || state.Dispatched.Load() || len(order) != 0 {
				t.Fatalf("blocked path leaked: err=%v rpc=%d dispatched=%v order=%v", err, rpc.Load(), state.Dispatched.Load(), order)
			}
		})
	}

	t.Run("persist-failure-sends-nothing", func(t *testing.T) {
		rpc.Store(0)
		state, err := run("/api/orders/cancel", trustedInputBounds{Reason: orderguard.DependentStopCancel, InputEnd: future},
			func() error { return errors.New("disk full") })
		if err == nil || rpc.Load() != 0 || state.Dispatched.Load() {
			t.Fatalf("attempt not persisted yet sent: err=%v rpc=%d", err, rpc.Load())
		}
	})
}

func TestKISStopOrderJSONForCancelCarriesVenueAndStopDivision(t *testing.T) {
	cmd := stopCommand{Symbol: "005930", Stop: &stopOrder{OrderNo: "0000123", OrganizationNo: "06010", Venue: "NXT"}}
	raw, err := cmd.orderJSONFor("kis", "kr")
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	_ = json.Unmarshal(raw, &got)
	for k, want := range map[string]any{"venue": "NXT", "ord_dvsn": "22", "krx_fwdg_ord_orgno": "06010", "orgn_odno": "0000123", "org_no": "06010", "order_no": "0000123", "rvse_cncl_dvsn_cd": "02", "qty_all_ord_yn": "Y", "stock_code": "005930"} {
		if got[k] != want {
			t.Errorf("%s=%v want %v", k, got[k], want)
		}
	}
}

func TestNormalizedPendingPreservesOrdDvsnCode(t *testing.T) {
	raw := []byte(`{"output1":[{"odno":"1","pdno":"005930","ord_qty":"2","rmn_qty":"2","ord_unpr":"70000","tot_ccld_qty":"0","ord_dvsn_cd":"00"},{"odno":"2","pdno":"005930","ord_qty":"1","rmn_qty":"1","ord_unpr":"70000","tot_ccld_qty":"0","ord_dvsn_cd":"22"}]}`)
	out, err := normalizedPending("TTTC0081R", raw)
	if err != nil {
		t.Fatal(err)
	}
	orders := out["data"].(fiber.Map)["orders"].([]fiber.Map)
	if len(orders) != 2 || orders[0]["ord_dvsn_cd"] != "00" || orders[1]["ord_dvsn_cd"] != "22" {
		t.Fatalf("ord_dvsn_cd lost: %#v", orders)
	}
}

// KIS domestic ordinary decision input: receiver -> execute-prepared ->
// kisBroker.PlaceOrder -> core /api/orders/execute with the original proof.
func TestOrderInputKISDomesticProofUserReplayExpiryAndUnknown(t *testing.T) {
	t.Setenv("WTS_LIVE_ORDERS_ENABLED", "true")
	now := time.Date(2026, 10, 6, 10, 0, 0, 0, kstZone)
	clock := &inputClock{now: now}
	key := bytes.Repeat([]byte("k"), 64)
	var calls atomic.Int64
	var failRPC atomic.Bool
	var wantRaw atomic.Value
	var wantSig atomic.Value
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/api/orders/execute" {
			t.Errorf("unexpected core path %s", r.URL.Path)
		}
		if r.Header.Get("X-User-Id") != "fixture" {
			t.Errorf("X-User-Id=%q", r.Header.Get("X-User-Id"))
		}
		var req map[string]json.RawMessage
		_ = json.NewDecoder(r.Body).Decode(&req)
		var proof orderInputRoundtrip
		if err := json.Unmarshal(req[orderInputRPCField], &proof); err != nil {
			t.Errorf("proof missing: %v", err)
		}
		raw, err := base64.StdEncoding.DecodeString(proof.RawBase64)
		if err != nil || !bytes.Equal(raw, wantRaw.Load().([]byte)) || proof.Signature != wantSig.Load().(string) {
			t.Error("original proof rewritten")
		}
		if failRPC.Load() {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				conn.Close()
			}
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"status":"success","sent":true,"data":{"order_no":"0000001"}}`)
	}))
	defer core.Close()
	d := &Deps{DataRoot: t.TempDir(), Auth: newDryRunTestManager(t), RustEngine: core.URL, FillStream: &FillStreamControl{key: key},
		OrderAuthority: &OrderAuthority{Calendar: n6Calendar{}, Now: clock.Wall}}
	app := fiber.New(fiber.Config{DisableStartupMessage: true})
	RegisterOrderInputInternal(app, d)
	RegisterOrders(app.Group("/api/domestic-stock/order"), d)
	order := json.RawMessage(`{"stock_code":"005930","action":"SELL","order_type":"limit","quantity":1,"price":70000,"venue":"KRX"}`)
	sign := func(id string) ([]byte, string) {
		raw, _ := json.MarshalIndent(orderInputEnvelope{Version: 1, RequestID: id, IssuedAt: now.Unix(), SessionEnd: now.Add(time.Hour).Unix(),
			InputEnd: now.Add(10 * time.Second).Unix(), Reason: "decision_input", Market: "kr", Provider: "kis", Profile: "prod", UserID: "fixture", Order: order}, "", " ")
		sig := orderguard.Sign(key, orderInputPurpose, raw)
		wantRaw.Store(raw)
		wantSig.Store(sig)
		return raw, sig
	}
	call := func(raw []byte, sig string) []byte {
		req := httptest.NewRequest("POST", "/internal/watch-bot/order", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(orderInputSignature, sig)
		res, err := app.Test(req, -1)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return body
	}
	raw, sig := sign("kis-kr-ok")
	first := call(raw, sig)
	if calls.Load() != 1 || !bytes.Contains(first, []byte("0000001")) {
		t.Fatalf("calls=%d body=%s", calls.Load(), first)
	}
	if again := call(raw, sig); calls.Load() != 1 || !bytes.Equal(first, again) {
		t.Fatalf("replay resubmitted: calls=%d %s", calls.Load(), again)
	}

	failRPC.Store(true)
	raw, sig = sign("kis-kr-unknown")
	unknown := call(raw, sig)
	if calls.Load() != 2 || !bytes.Contains(unknown, []byte(`"sent":null`)) || !bytes.Contains(unknown, []byte("outcome_unknown")) {
		t.Fatalf("calls=%d %s", calls.Load(), unknown)
	}
	if again := call(raw, sig); calls.Load() != 2 || !bytes.Equal(unknown, again) {
		t.Fatalf("unknown replay retried: calls=%d", calls.Load())
	}
	failRPC.Store(false)

	// The token lookup crosses the signed input expiry: no core RPC.
	token := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		clock.set(now.Add(11 * time.Second))
		expires := time.Now().In(kstZone).Add(2 * time.Hour).Format("2006-01-02 15:04:05")
		io.WriteString(w, `{"access_token":"fixture","access_token_token_expired":"`+expires+`"}`)
	}))
	defer token.Close()
	d.Auth = authpkg.NewManager(&config.Config{MyApp: "fixture", MySec: "fixture", ProdUrl: token.URL})
	raw, sig = sign("kis-kr-expired")
	expired := call(raw, sig)
	if calls.Load() != 2 || !bytes.Contains(expired, []byte(`"sent":false`)) || !bytes.Contains(expired, []byte("order_input_expired")) {
		t.Fatalf("calls=%d %s", calls.Load(), expired)
	}
}

// KIS domestic broker-resident stop: the four signed stop endpoints reach the
// core execute/cancel RPC through the shared gateway path.
func TestKISDomesticStopFourEndpointsReachCoreThroughGateway(t *testing.T) {
	t.Setenv("WTS_LIVE_ORDERS_ENABLED", "true")
	now := time.Date(2026, 10, 6, 10, 0, 0, 0, kstZone)
	clock := &inputClock{now: now}
	key := bytes.Repeat([]byte("k"), 64)
	type hit struct {
		path, user string
		body       map[string]any
	}
	var mu sync.Mutex
	var hits []hit
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		hits = append(hits, hit{r.URL.Path, r.Header.Get("X-User-Id"), body})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"status":"success","sent":true,"data":{"order_no":"0000777"}}`)
	}))
	defer core.Close()
	root := t.TempDir()
	cfg := &config.Config{MyApp: "fixture", MySec: "fixture", MyAcctStock: "12345678", MyProd: "01"}
	token := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		expires := time.Now().In(kstZone).Add(2 * time.Hour).Format("2006-01-02 15:04:05")
		io.WriteString(w, `{"access_token":"fixture","access_token_token_expired":"`+expires+`"}`)
	}))
	defer token.Close()
	cfg.ProdUrl = token.URL
	d := &Deps{DataRoot: root, Auth: authpkg.NewManager(cfg), RustEngine: core.URL, FillStream: &FillStreamControl{key: key},
		OrderAuthority: &OrderAuthority{Calendar: n6Calendar{}, Now: clock.Wall}}
	app := fiber.New(fiber.Config{DisableStartupMessage: true})
	RegisterOrderInputInternal(app, d)
	RegisterOrders(app.Group("/api/domestic-stock/order"), d)
	ledger := stopLedgerAt(root)

	const scope = `["fixture","job","kis","prod","12345678","005930","20261006"]`
	venue := brokerStopSpecFor("kis", "kr").InitialDefaultVenue
	future, past := now.Add(time.Minute).Unix(), now.Add(-time.Second).Unix()
	qty := uint64(5)
	stop := &stopOrder{OrderNo: "0000123", OrganizationNo: "06010", Venue: "KRX"}
	base := func(id, purpose string) stopCommand {
		return stopCommand{Scope: scope, OperationID: id, Purpose: purpose, Symbol: "005930", TradingDate: "20261006"}
	}
	put := func(cmd stopCommand) stopCommand {
		if err := ledger.write(stopRecord{Command: cmd}); err != nil {
			t.Fatal(err)
		}
		return cmd
	}
	decision := func(id string, end int64) stopCommand {
		c := base(id, orderguard.DecisionInput)
		c.Venue, c.Side, c.Quantity, c.TriggerPrice, c.LimitPrice, c.InputEnd = venue, "SELL", qty, 70000, 69000, &end
		return put(c)
	}
	cancel := func(id, purpose string, end *int64) stopCommand {
		c := base(id, purpose)
		c.Stop, c.InputEnd = stop, end
		return put(c)
	}
	send := func(cmd stopCommand) (int, string) {
		cmd.Endpoint = cmd.Purpose
		raw, _ := json.Marshal(cmd)
		req := httptest.NewRequest("POST", "/internal/watch-bot/stop/"+cmd.Purpose, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-User-Id", "fixture")
		req.Header.Set("X-Trade-Mode", "prod")
		req.Header.Set("X-Execution-Broker", "kis")
		req.Header.Set("X-Execution-Profile", "prod")
		req.Header.Set(orderInputSignature, orderguard.Sign(key, orderInputPurpose, raw))
		res, err := app.Test(req, -1)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(body)
	}
	count := func() int { mu.Lock(); defer mu.Unlock(); return len(hits) }
	last := func() hit { mu.Lock(); defer mu.Unlock(); return hits[len(hits)-1] }
	attempted := func(id string) bool {
		r, err := ledger.read(id)
		return err == nil && r.Attempted
	}
	proofSent := func(h hit) bool { _, ok := h.body[orderInputRPCField]; return ok }

	// decision_input -> /api/orders/execute with the broker-resident stop.
	cmd := decision("dec-1", future)
	status, body := send(cmd)
	if status != 200 || count() != 1 || last().path != "/api/orders/execute" || last().user != "fixture" || !proofSent(last()) ||
		last().body["venue"] != venue || last().body["stop_price"] != float64(70000) || !attempted("dec-1") {
		t.Fatalf("decision_input HTTP %d hits=%d %+v %s", status, count(), last(), body)
	}
	if status, _ = send(cmd); count() != 1 {
		t.Fatalf("decision_input replay re-sent: HTTP %d hits=%d", status, count())
	}

	// dependent_stop_cancel and orphan_cancel -> /api/orders/cancel.
	for _, tc := range []struct{ id, purpose string }{{"dep-1", orderguard.DependentStopCancel}, {"orph-1", "orphan_cancel"}} {
		var end *int64
		if tc.purpose == orderguard.DependentStopCancel {
			end = &future
		}
		before := count()
		status, body := send(cancel(tc.id, tc.purpose, end))
		h := last()
		if status != 200 || count() != before+1 || h.path != "/api/orders/cancel" || h.user != "fixture" || !proofSent(h) ||
			h.body["venue"] != "KRX" || h.body["ord_dvsn"] != "22" || h.body["krx_fwdg_ord_orgno"] != "06010" ||
			h.body["orgn_odno"] != "0000123" || !attempted(tc.id) {
			t.Fatalf("%s HTTP %d hits=%d %+v %s", tc.purpose, status, count(), h, body)
		}
	}

	// A dependent cancel past its input deadline sends nothing.
	before := count()
	status, body = send(cancel("dep-expired", orderguard.DependentStopCancel, &past))
	if count() != before || strings.Contains(body, `"sent":true`) {
		t.Fatalf("expired dependent cancel dispatched: HTTP %d %s", status, body)
	}

	// stop_restore, with its parent cancellation and owner accounting.
	zero := uint64(0)
	parent := base("dep-r", orderguard.DependentStopCancel)
	parent.Stop, parent.InputEnd = stop, &future
	obs := stopObservation{Decision: reconcile.Decision{Status: "confirmed"}, OrderNo: "0000123", ChildrenComplete: true,
		FilledQty: &zero, CancelledQty: &qty, Revision: 1}
	exit := base("exit-r", orderguard.DecisionInput)
	exit.OwnerAck = &stopOwnerAck{OrderNo: "0000123", CancelledQuantity: &qty, OwnerAccountingRevision: 1}
	if err := ledger.write(stopRecord{Command: parent, Observation: &obs, ExitOperation: "exit-r", RestoreID: "restore-1"}); err != nil {
		t.Fatal(err)
	}
	if err := ledger.write(stopRecord{Command: exit}); err != nil {
		t.Fatal(err)
	}
	restore := base("restore-1", orderguard.StopRestore)
	restore.Permit = &stopPermit{CancelOperationID: "dep-r", ResolvedObservationRevision: 1}
	restore.Venue, restore.Side, restore.Quantity, restore.TriggerPrice, restore.LimitPrice, restore.OwnerRevision = venue, "SELL", qty, 70000, 69000, 1
	put(restore)
	before = count()
	status, body = send(restore)
	if status != 200 || count() != before+1 || last().path != "/api/orders/execute" || last().user != "fixture" || !proofSent(last()) ||
		last().body["stop_price"] != float64(70000) || !attempted("restore-1") {
		t.Fatalf("stop_restore HTTP %d hits=%d %+v %s", status, count(), last(), body)
	}
	if status, _ = send(restore); count() != before+1 {
		t.Fatalf("stop_restore replay re-sent: HTTP %d", status)
	}

	// Session closed: a no-send receipt is recorded and nothing is sent.
	clock.set(time.Date(2026, 10, 6, 16, 30, 0, 0, kstZone))
	before = count()
	late := decision("dec-late", clock.Wall().Add(time.Minute).Unix())
	status, body = send(late)
	record, _ := ledger.read("dec-late")
	if status != 422 || count() != before || !strings.Contains(body, "order_session_unavailable") ||
		!bytes.Contains(record.Receipt, []byte("order_session_unavailable")) || record.Attempted {
		t.Fatalf("closed session: HTTP %d hits=%d %s receipt=%s", status, count(), body, record.Receipt)
	}
}
