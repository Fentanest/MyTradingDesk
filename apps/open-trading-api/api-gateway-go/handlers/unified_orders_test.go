package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kis"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kiwoom"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/toss"
)

// uoEnv is one gateway with mock KIS REST, mock core-engine proxy, mock Kiwoom
// and mock Toss. Every URL is a local httptest server; no broker is reachable.
type uoEnv struct {
	app          *fiber.App
	d            *Deps
	mu           sync.Mutex
	proxyBodies  []map[string]any
	proxyCalls   atomic.Int64
	kisReadFail  atomic.Bool
	kisNoOutput  atomic.Bool
	kisReadCalls atomic.Int64
	kiwoomCalls  atomic.Int64
	tossCalls    atomic.Int64
}

func newUOEnv(t *testing.T) *uoEnv {
	t.Helper()
	t.Setenv("WTS_LIVE_ORDERS_ENABLED", "true")
	e := &uoEnv{}
	expires := time.Now().In(time.FixedZone("KST", 9*3600)).Add(2 * time.Hour).Format("2006-01-02 15:04:05")
	rust := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/orders/proxy" {
			t.Errorf("unexpected core-engine path %s", r.URL.Path)
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		e.mu.Lock()
		e.proxyBodies = append(e.proxyBodies, body)
		e.mu.Unlock()
		e.proxyCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"status":"success","kis":{"output":{"ODNO":"0000123456"}}}`)
	}))
	t.Cleanup(rust.Close)
	kisREST := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/oauth2/tokenP":
			fmt.Fprintf(w, `{"access_token":"test-only","access_token_token_expired":"%s"}`, expires)
		case "/uapi/overseas-stock/v1/trading/inquire-psamount":
			e.kisReadCalls.Add(1)
			if e.kisReadFail.Load() {
				w.WriteHeader(http.StatusInternalServerError)
				fmt.Fprint(w, `{"rt_cd":"1","msg1":"fixture"}`)
				return
			}
			if e.kisNoOutput.Load() {
				fmt.Fprint(w, `{"rt_cd":"0","msg1":"fixture"}`)
				return
			}
			fmt.Fprint(w, `{"rt_cd":"0","output":{"ovrs_ord_psbl_amt":"1000.50","max_ord_psbl_qty":"7","exrt":"1380.5","tr_crcy_cd":"USD"}}`)
		case "/uapi/domestic-stock/v1/trading/inquire-psbl-order":
			fmt.Fprint(w, `{"rt_cd":"0","output":{"nrcvb_buy_amt":"1000000","nrcvb_buy_qty":"14"}}`)
		default:
			t.Errorf("unexpected KIS path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(kisREST.Close)
	kiwoomSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/oauth2/token" {
			fmt.Fprint(w, `{"token":"fixture-token","expires_in":3600,"return_code":0}`)
			return
		}
		e.kiwoomCalls.Add(1)
		if r.Header.Get("api-id") != "ust31490" {
			t.Errorf("kiwoom order write reached upstream: %s", r.Header.Get("api-id"))
		}
		fmt.Fprint(w, `{"return_code":0,"min_ord_alowa":"500","min_ord_alowq":"5","exch_rate":"1300"}`)
	}))
	t.Cleanup(kiwoomSrv.Close)
	tossSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/oauth2/token":
			fmt.Fprint(w, `{"access_token":"test-only","expires_in":3600}`)
		case "/api/v1/accounts":
			fmt.Fprint(w, `{"result":[{"accountNo":"fixture","accountSeq":1,"accountType":"BROKERAGE"}]}`)
		case "/api/v1/buying-power":
			e.tossCalls.Add(1)
			fmt.Fprint(w, `{"result":{"cashBuyingPower":"1000"}}`)
		default:
			t.Errorf("toss path reached upstream: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(tossSrv.Close)
	cfg := &config.Config{MyApp: "fixture", MySec: "fixture", MyAcctStock: "12345678", MyProd: "01", ProdUrl: kisREST.URL,
		KiwoomProdApp: "fixture", KiwoomProdSec: "fixture", KiwoomProdURL: kiwoomSrv.URL,
		TossProdAppKey: "fixture", TossProdSecretKey: "fixture", TossProdURL: tossSrv.URL}
	manager := auth.NewManager(cfg)
	now, _ := time.Parse(time.RFC3339, "2026-09-04T14:00:00Z") // US regular session
	e.d = &Deps{Auth: manager, KIS: kis.NewClient(manager), Kiwoom: kiwoom.NewClient(cfg), Toss: toss.NewClient(cfg), RustEngine: rust.URL, DataRoot: t.TempDir(),
		OrderAuthority: &OrderAuthority{Calendar: n6Calendar{}, Now: func() time.Time { return now }}}
	e.app = fiber.New()
	RegisterUnifiedOrders(e.app.Group("/api/orders", RequireExecutionProvider(e.d)), e.d)
	RegisterOrders(e.app.Group("/api/domestic-stock/order", RequireExecutionProvider(e.d)), e.d)
	RegisterAccount(e.app.Group("/api/domestic-stock/account", RequireExecutionProvider(e.d)), e.d)
	return e
}

func (e *uoEnv) proxy(i int) map[string]any {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.proxyBodies[i]
}

func uoDo(t *testing.T, app *fiber.App, method, path, provider string, body any) (int, map[string]any, []byte) {
	t.Helper()
	var reader *strings.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		reader = strings.NewReader(string(raw))
	} else {
		reader = strings.NewReader("")
	}
	req := httptest.NewRequest(method, path, reader)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Execution-Broker", provider)
	req.Header.Set("X-Execution-Profile", "prod")
	req.Header.Set("X-Confirm-Live", "yes")
	resp, err := app.Test(req, 15000)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw := []byte(mustReadBody(t, resp.Body))
	var parsed map[string]any
	_ = json.Unmarshal(raw, &parsed)
	return resp.StatusCode, parsed, raw
}

func uoUSExecute(extra map[string]any) map[string]any {
	body := map[string]any{"market": "us", "stock_code": "AAPL", "action": "BUY", "order_type": "limit", "price": 201.25, "quantity": 2, "venue": "NASD", "session": "regular"}
	for k, v := range extra {
		body[k] = v
	}
	return body
}

// uoStripVolatile drops the per-request fields (trace id, clock, request path).
func uoStripVolatile(m map[string]any) map[string]any {
	delete(m, "trace_id")
	if preflight := asMap(m["preflight"]); preflight != nil {
		delete(preflight, "route")
		delete(preflight, "checked_at")
	}
	return m
}

// KR delegation: unified routes give the same answers as the legacy domestic
// routes (same dry-run envelope, same cancel/modify handler, same buyable).
func TestUnifiedKRDelegationMatchesLegacy(t *testing.T) {
	e := newUOEnv(t)
	e.d.OrderAuthority = fixedOrderTestAuthority()
	exec := map[string]any{"stock_code": "005930", "action": "BUY", "order_type": "limit", "price": 70000, "quantity": 1, "dry_run": true}
	legacyStatus, legacy, _ := uoDo(t, e.app, "POST", "/api/domestic-stock/order/execute", "kis", exec)
	exec["market"] = "kr"
	status, unified, _ := uoDo(t, e.app, "POST", "/api/orders/execute", "kis", exec)
	if legacyStatus != 200 || status != legacyStatus || fmt.Sprint(uoStripVolatile(unified)) != fmt.Sprint(uoStripVolatile(legacy)) || unified["dry_run"] != true {
		t.Fatalf("execute: legacy %d %v unified %d %v", legacyStatus, legacy, status, unified)
	}
	for _, kind := range []string{"cancel", "modify"} {
		legacyBody := map[string]any{"order_no": "0001", "stock_code": "005930", "qty": 1, "price": 70000, "rvse_cncl_dvsn_cd": map[string]string{"cancel": "02", "modify": "01"}[kind], "dry_run": true}
		if kind == "modify" {
			legacyBody["ord_dvsn"], legacyBody["action"], legacyBody["order_type"] = "00", "BUY", "limit"
		}
		legacyStatus, legacy, _ = uoDo(t, e.app, "POST", "/api/domestic-stock/order/cancel", "kis", legacyBody)
		delete(legacyBody, "rvse_cncl_dvsn_cd")
		legacyBody["market"] = "kr"
		status, unified, _ = uoDo(t, e.app, "POST", "/api/orders/"+kind, "kis", legacyBody)
		if legacyStatus != 200 || status != legacyStatus || fmt.Sprint(uoStripVolatile(unified)) != fmt.Sprint(uoStripVolatile(legacy)) {
			t.Fatalf("%s: legacy %d %v unified %d %v", kind, legacyStatus, legacy, status, unified)
		}
	}
	legacyStatus, legacy, _ = uoDo(t, e.app, "GET", "/api/domestic-stock/account/buyable/005930?price=70000", "kis", nil)
	status, unified, _ = uoDo(t, e.app, "GET", "/api/orders/buyable?market=kr&stock_code=005930&price=70000", "kis", nil)
	if legacyStatus != 200 || status != 200 || fmt.Sprint(unified) != fmt.Sprint(legacy) {
		t.Fatalf("buyable: legacy %d %v unified %d %v", legacyStatus, legacy, status, unified)
	}
	if status, _, _ = uoDo(t, e.app, "POST", "/api/orders/execute", "kis", map[string]any{"stock_code": "005930"}); status != 400 {
		t.Fatalf("missing market must fail closed, got %d", status)
	}
	if status, body, _ := uoDo(t, e.app, "POST", "/api/orders/account/clear-cache", "kis", nil); status != 200 || body["status"] != "success" {
		t.Fatalf("clear-cache: %d %v", status, body)
	}
}

// KIS US: the client sends only the shared DTO; the server builds the KIS
// packet with its own account and sends it through proxyPostTR.
func TestUnifiedUSKISExecuteCancelModify(t *testing.T) {
	e := newUOEnv(t)
	status, body, raw := uoDo(t, e.app, "POST", "/api/orders/execute", "kis", uoUSExecute(map[string]any{"CANO": "99999999", "ACNT_PRDT_CD": "99"}))
	data := asMap(body["data"])
	if status != 200 || data["order_id"] != "0000123456" || data["status"] != "submitted" || data["message"] == "" {
		t.Fatalf("execute: %d %s", status, raw)
	}
	sent := e.proxy(0)
	for key, want := range map[string]any{"api_url": "/uapi/overseas-stock/v1/trading/order", "tr_id_real": "TTTT1002U", "CANO": "12345678", "ACNT_PRDT_CD": "01", "OVRS_EXCG_CD": "NASD", "PDNO": "AAPL", "ORD_QTY": "2", "OVRS_ORD_UNPR": "201.25", "ORD_DVSN": "00"} {
		if sent[key] != want {
			t.Fatalf("proxy %s = %v, want %v (%v)", key, sent[key], want, sent)
		}
	}
	// KIS US market orders are not an authorised order type: blocked, never sent as 07.
	status, _, raw = uoDo(t, e.app, "POST", "/api/orders/execute", "kis", uoUSExecute(map[string]any{"order_type": "market", "price": 0}))
	if status != 400 || e.proxyCalls.Load() != 1 {
		t.Fatalf("market order: %d %s", status, raw)
	}
	for i, kind := range []string{"cancel", "modify"} {
		req := map[string]any{"market": "us", "order_no": "0000777", "stock_code": "AAPL", "venue": "NASD", "action": "BUY", "order_type": "limit", "qty": 2, "price": 202.5}
		status, body, raw = uoDo(t, e.app, "POST", "/api/orders/"+kind, "kis", req)
		if status != 200 || body["success"] != true || body["order_no"] != "0000123456" || asMap(body["data"])["order_id"] == "" {
			t.Fatalf("%s: %d %s", kind, status, raw)
		}
		sent = e.proxy(1 + i)
		want := map[string]string{"cancel": "02", "modify": "01"}[kind]
		if sent["api_url"] != "/uapi/overseas-stock/v1/trading/order-rvsecncl" || sent["RVSE_CNCL_DVSN_CD"] != want || sent["ORGN_ODNO"] != "0000777" || sent["ORD_QTY"] != "2" || sent["CANO"] != "12345678" {
			t.Fatalf("%s proxy body: %v", kind, sent)
		}
	}
	// Daytime routes follow the official packets: no SLL_TYPE on the order,
	// CTAC_TLNO on the revise/cancel.
	if status, _, raw = uoDo(t, e.app, "POST", "/api/orders/execute", "kis", uoUSExecute(map[string]any{"route_kind": "daytime-order"})); status != 200 {
		t.Fatalf("daytime execute: %d %s", status, raw)
	}
	day := e.proxy(int(e.proxyCalls.Load()) - 1)
	if _, has := day["SLL_TYPE"]; has || day["api_url"] != "/uapi/overseas-stock/v1/trading/daytime-order" || day["tr_id_real"] != "TTTS6036U" {
		t.Fatalf("daytime order packet: %v", day)
	}
	if status, _, raw = uoDo(t, e.app, "POST", "/api/orders/cancel", "kis", map[string]any{"market": "us", "order_no": "0000777", "stock_code": "AAPL", "venue": "NASD", "action": "BUY", "qty": 2, "route_kind": "daytime-order"}); status != 200 {
		t.Fatalf("daytime cancel: %d %s", status, raw)
	}
	day = e.proxy(int(e.proxyCalls.Load()) - 1)
	if v, has := day["CTAC_TLNO"]; !has || v != "" || day["api_url"] != "/uapi/overseas-stock/v1/trading/daytime-order-rvsecncl" {
		t.Fatalf("daytime cancel packet: %v", day)
	}
	// dry_run: no upstream write; X-Confirm-Live missing on a live order: 403.
	before := e.proxyCalls.Load()
	if status, body, _ = uoDo(t, e.app, "POST", "/api/orders/execute", "kis", uoUSExecute(map[string]any{"dry_run": true})); status != 200 || body["dry_run"] != true || asMap(body["data"])["status"] != "dry_run" || e.proxyCalls.Load() != before {
		t.Fatalf("dry_run: %d %v proxy calls %d->%d", status, body, before, e.proxyCalls.Load())
	}
	raw2, _ := json.Marshal(uoUSExecute(nil))
	req := httptest.NewRequest("POST", "/api/orders/execute", strings.NewReader(string(raw2)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Execution-Broker", "kis")
	resp, err := e.app.Test(req, 15000)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 403 || e.proxyCalls.Load() != before {
		t.Fatalf("missing X-Confirm-Live: status %d, proxy calls %d", resp.StatusCode, e.proxyCalls.Load())
	}
}

// Kiwoom and Toss US go through handleOverseasBrokerOrder (dry-run discloses
// the adapter request); the live write mocks above fail the test if reached.
func TestUnifiedUSNonKISDelegation(t *testing.T) {
	e := newUOEnv(t)
	for provider, selector := range map[string]string{"kiwoom": "ust20000", "toss": "/api/v1/orders"} {
		status, body, raw := uoDo(t, e.app, "POST", "/api/orders/execute", provider, uoUSExecute(map[string]any{"dry_run": true}))
		adapter := asMap(asMap(body["data"])["adapter_request"])
		if status != 200 || body["broker"] != provider || asMap(body["data"])["status"] != "validated" || (mapString(adapter, "Selector", "selector") != selector && mapString(adapter, "Resource", "resource") != selector) {
			t.Fatalf("%s execute dry-run: %d %s", provider, status, raw)
		}
	}
	// #48: Kiwoom/Toss cancel without qty is valid; Toss without venue too.
	for provider, venue := range map[string]string{"kiwoom": "NASD", "toss": ""} {
		status, body, raw := uoDo(t, e.app, "POST", "/api/orders/cancel", provider, map[string]any{"market": "us", "order_no": "A1", "stock_code": "AAPL", "venue": venue, "action": "BUY", "dry_run": true})
		if status != 200 || body["success"] != true || body["order_no"] != "A1" {
			t.Fatalf("%s cancel without qty/venue: %d %s", provider, status, raw)
		}
	}
	if e.proxyCalls.Load() != 0 {
		t.Fatalf("non-KIS orders reached the KIS proxy")
	}
}

// Bypass-zero contracts: each blocked request leaves every upstream untouched.
func TestUnifiedUSGuardsBlockBeforeUpstream(t *testing.T) {
	e := newUOEnv(t)
	cancel := func(extra map[string]any) map[string]any {
		body := map[string]any{"market": "us", "order_no": "0000777", "stock_code": "AAPL", "venue": "NASD", "action": "BUY", "order_type": "limit", "qty": 2, "price": 202.5}
		for k, v := range extra {
			body[k] = v
		}
		return body
	}
	for _, tc := range []struct {
		name, path, provider string
		body                 map[string]any
	}{
		{"execute revision mismatch", "execute", "kis", uoUSExecute(map[string]any{"capability_revision": "stale-revision"})},
		{"modify revision mismatch", "modify", "kis", cancel(map[string]any{"capability_revision": "stale-revision"})},
		{"cancel venue missing kis", "cancel", "kis", cancel(map[string]any{"venue": ""})},
		{"cancel venue missing ls", "cancel", "ls", cancel(map[string]any{"venue": ""})},
		{"cancel venue missing kiwoom", "cancel", "kiwoom", cancel(map[string]any{"venue": ""})},
		{"modify venue missing", "modify", "kis", cancel(map[string]any{"venue": ""})},
		{"cancel qty missing kis", "cancel", "kis", cancel(map[string]any{"qty": nil})},
		{"cancel qty zero kiwoom", "cancel", "kiwoom", cancel(map[string]any{"qty": 0})},
		{"cancel qty negative toss", "cancel", "toss", cancel(map[string]any{"qty": -1, "venue": ""})},
		{"cancel qty zero kis", "cancel", "kis", cancel(map[string]any{"qty": 0})},
		{"broker stop", "execute", "kis", uoUSExecute(map[string]any{"stop_price": 190})},
		{"execute venue missing", "execute", "kis", uoUSExecute(map[string]any{"venue": ""})},
		{"reservation route cannot cancel", "cancel", "kis", cancel(map[string]any{"route_kind": "order-resv"})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, body, raw := uoDo(t, e.app, "POST", "/api/orders/"+tc.path, tc.provider, tc.body)
			if status != 400 || body["status"] == "success" || e.proxyCalls.Load() != 0 || e.kiwoomCalls.Load() != 0 || e.tossCalls.Load() != 0 {
				t.Fatalf("not blocked: %d %s (proxy=%d)", status, raw, e.proxyCalls.Load())
			}
			if tc.name == "cancel venue missing kis" && !strings.Contains(string(raw), "원주문 거래소 확인 실패") {
				t.Fatalf("#118 message lost: %s", raw)
			}
		})
	}
}

func TestUnifiedUSBuyableKISKiwoomToss(t *testing.T) {
	e := newUOEnv(t)
	query := func(provider, q string) (int, map[string]any) {
		status, body, _ := uoDo(t, e.app, "GET", "/api/orders/buyable?market=us&stock_code=AAPL&"+q, provider, nil)
		return status, body
	}
	status, body := query("kis", "exchange=NASD&price=200")
	data := asMap(body["data"])
	if status != 200 || data["amount"] != 1000.5 || data["quantity"] != 7.0 || data["amount_state"] != "actual" || data["quantity_state"] != "actual" || data["currency"] != "USD" || data["exchange_rate"] != 1380.5 {
		t.Fatalf("kis: %d %v", status, body)
	}
	if status, body = query("kiwoom", "exchange=NASD&price=100"); status != 200 || asMap(body["data"])["quantity_state"] != "actual" || asMap(body["data"])["quantity"] != 5.0 {
		t.Fatalf("kiwoom: %d %v", status, body)
	}
	if status, body = query("toss", "price=100"); status != 200 || asMap(body["data"])["quantity_state"] != "estimated" || asMap(body["data"])["quantity"] != 10.0 || asMap(body["data"])["amount_state"] != "actual" {
		t.Fatalf("toss priced: %d %v", status, body)
	}
	// price 0: the estimate is unknown, never 0.
	if status, body = query("toss", "price=0"); status != 200 || asMap(body["data"])["quantity_state"] != "unavailable" || asMap(body["data"])["quantity"] != nil {
		t.Fatalf("toss unpriced: %d %v", status, body)
	}
	if status, _ = query("kis", "price=200"); status != 400 {
		t.Fatalf("exchange is required for non-Toss: %d", status)
	}
	// Fresh cache answers without a second KIS read; clear-cache forces one.
	reads := e.kisReadCalls.Load()
	query("kis", "exchange=NASD&price=200")
	if e.kisReadCalls.Load() != reads {
		t.Fatalf("fresh cache not used")
	}
	uoDo(t, e.app, "POST", "/api/orders/account/clear-cache", "kis", nil)
	query("kis", "exchange=NASD&price=200")
	if e.kisReadCalls.Load() != reads+1 {
		t.Fatalf("clear-cache did not drop the cached buyable")
	}
	// A 200 without output is a read failure, not an empty answer.
	uoExpireFreshBuyable()
	e.kisNoOutput.Store(true)
	if status, body = query("kis", "exchange=NASD&price=200"); status != 502 || body["stale"] != true || asMap(body["data"])["amount"] != 1000.5 {
		t.Fatalf("missing output must fall back to stale data: %d %v", status, body)
	}
	e.kisNoOutput.Store(false)
	// Upstream failure after a good read: 502 with the last confirmed data.
	e.kisReadFail.Store(true)
	status, body = query("kis", "exchange=NASD&price=200")
	if status != 502 || body["stale"] != true || body["status"] != "error" || asMap(body["data"])["amount"] != 1000.5 {
		t.Fatalf("stale fallback lost: %d %v", status, body)
	}
}

// uoExpireFreshBuyable ends the fresh window of cached buyable entries while
// keeping them inside their stale window.
func uoExpireFreshBuyable() {
	marketDataCache.mu.Lock()
	defer marketDataCache.mu.Unlock()
	for key, entry := range marketDataCache.items {
		if strings.HasPrefix(key, "buyable|") {
			entry.expiresAt = time.Now().Add(-time.Second)
			marketDataCache.items[key] = entry
		}
	}
}

// LS US: the shared DTO reaches the LS coordinator through
// handleOverseasBrokerOrder; buyable estimates/unavailable follow the KR contract.
func TestUnifiedUSLS(t *testing.T) {
	t.Setenv("WTS_LIVE_ORDERS_ENABLED", "true")
	d, app, transport, _ := n6Harness(t)
	now, _ := time.Parse(time.RFC3339, "2026-09-04T14:00:00Z")
	d.OrderAuthority.Now = func() time.Time { return now }
	RegisterUnifiedOrders(app.Group("/api/orders", RequireExecutionProvider(d)), d)
	status, body, raw := uoDo(t, app, "POST", "/api/orders/execute", "ls", uoUSExecute(nil))
	if status != 200 || asMap(body["data"])["order_id"] != "123" || len(transport.bodies) != 1 {
		t.Fatalf("ls execute: %d %s", status, raw)
	}
	sent := asMap(transport.bodies[0]["body"])
	if mapString(asMap(sent["COSAT00301InBlock1"]), "IsuNo") != "AAPL" {
		t.Fatalf("ls wire: %v", transport.bodies[0])
	}
	// #48: LS cancel without quantity is blocked before the coordinator.
	calls := len(transport.bodies)
	status, _, raw = uoDo(t, app, "POST", "/api/orders/cancel", "ls", map[string]any{"market": "us", "order_no": "0000777", "stock_code": "AAPL", "venue": "NASD", "action": "BUY"})
	if status != 400 || len(transport.bodies) != calls {
		t.Fatalf("ls cancel without qty: %d %s", status, raw)
	}
	failing := false
	transport.reply = func(map[string]any) (map[string]any, map[string]string) {
		if failing {
			return map[string]any{"rsp_cd": "99999", "rsp_msg": "fixture failure"}, map[string]string{"tr_cont": "N"}
		}
		return map[string]any{"rsp_cd": "00000", "COSOQ02701OutBlock3": []any{map[string]any{"CrcyCode": "USD", "FcurrOrdAbleAmt": "1000", "BaseXchrat": "1300"}}}, map[string]string{"tr_cont": "N"}
	}
	buyable := func(price string) (int, map[string]any) {
		status, body, _ := uoDo(t, app, "GET", "/api/orders/buyable?market=us&stock_code=AAPL&exchange=NASD&price="+price, "ls", nil)
		return status, body
	}
	if status, body := buyable("200"); status != 200 || asMap(body["data"])["quantity"] != 5.0 || asMap(body["data"])["quantity_state"] != "estimated" || asMap(body["data"])["amount_state"] != "actual" {
		t.Fatalf("ls priced: %d %v", status, body)
	}
	if status, body := buyable("0"); status != 200 || asMap(body["data"])["quantity"] != nil || asMap(body["data"])["quantity_state"] != "unavailable" {
		t.Fatalf("ls unpriced: %d %v", status, body)
	}
	uoExpireFreshBuyable()
	failing = true
	if status, body := buyable("200"); status != 502 || body["stale"] != true || asMap(body["data"])["amount"] != 1000.0 {
		t.Fatalf("ls stale: %d %v", status, body)
	}
}

// #16: the unified routes reach the same reconcile pre-registration as the
// legacy ones. A halted/unwritable ledger blocks new and modify before any
// upstream write, an independent cancel is still sent and recorded, and a
// normal new order leaves its operation in the ledger.
func TestUnifiedRoutesPassThroughReconcilePreRegistration(t *testing.T) {
	krNow := time.Date(2026, 9, 14, 17, 0, 0, 0, kstZone)
	usNow := time.Date(2026, 9, 14, 14, 0, 0, 0, time.UTC)
	krState := map[string]string{"krx": "KnownClosed", "nxt": "KnownOpen"}
	usState := map[string]string{"krx": "KnownOpen", "nxt": "KnownOpen", "regular": "KnownOpen"}
	kr := func(extra map[string]any) map[string]any {
		body := map[string]any{"market": "kr", "stock_code": "005930", "action": "BUY", "order_type": "limit", "quantity": 1, "qty": 1, "price": 70000, "venue": "NXT", "order_no": "17"}
		for k, v := range extra {
			body[k] = v
		}
		return body
	}
	us := func(extra map[string]any) map[string]any {
		body := map[string]any{"market": "us", "stock_code": "AAPL", "action": "BUY", "order_type": "limit", "quantity": 1, "qty": 1, "price": 100, "venue": "NAS", "session": "regular", "order_no": "17"}
		for k, v := range extra {
			body[k] = v
		}
		return body
	}
	blockedStatus := func(status int) bool { return status == 409 || status == 503 }
	for _, mode := range []string{"halt", "ledger_unwritable"} {
		breakLedger := func(d *Deps) {
			if mode == "halt" {
				haltReconcileConnection(d.OrderReconcile, "toss", "prod")
			} else {
				d.OrderReconcile.writable = false
			}
		}
		for _, market := range []string{"kr", "us"} {
			t.Run(mode+"/"+market+"/toss", func(t *testing.T) {
				at, state, body := krNow, krState, kr
				if market == "us" {
					at, state, body = usNow, usState, us
				}
				app, d, sends := reconcileSendFixture(t, at, state)
				RegisterUnifiedOrders(app.Group("/orders", RequireExecutionProvider(d)), d)
				breakLedger(d)
				for _, route := range []string{"execute", "modify"} {
					extra := map[string]any{}
					if route == "execute" && market == "kr" {
						extra["capability_revision"] = ""
					}
					status, raw := n6Request(t, app, "/orders/"+route, "toss", body(extra))
					if !blockedStatus(status) || sends.Load() != 0 {
						t.Fatalf("%s %s %s: status=%d sends=%d %s", mode, market, route, status, sends.Load(), raw)
					}
				}
				status, raw := n6Request(t, app, "/orders/cancel", "toss", body(nil))
				if status != 200 || sends.Load() != 1 {
					t.Fatalf("%s %s independent cancel: status=%d sends=%d %s", mode, market, status, sends.Load(), raw)
				}
				if mode == "halt" && reconcileOpsByKind(d.OrderReconcile, reconcileOperationCancel) != 1 {
					t.Fatalf("%s cancel must be recorded in the ledger", market)
				}
			})
		}
	}
	for _, market := range []string{"kr", "us"} {
		t.Run("normal/"+market+"/toss", func(t *testing.T) {
			at, state, body := krNow, krState, kr
			if market == "us" {
				at, state, body = usNow, usState, us
			}
			app, d, sends := reconcileSendFixture(t, at, state)
			RegisterUnifiedOrders(app.Group("/orders", RequireExecutionProvider(d)), d)
			status, raw := n6Request(t, app, "/orders/execute", "toss", body(nil))
			if status != 200 || sends.Load() != 1 || reconcileOpsByKind(d.OrderReconcile, reconcileOperationNew) != 1 {
				t.Fatalf("%s normal execute: status=%d sends=%d new ops=%d %s", market, status, sends.Load(), reconcileOpsByKind(d.OrderReconcile, reconcileOperationNew), raw)
			}
		})
	}
	// US KIS goes through proxyPostTR's preRegisterProxyOrder.
	for _, mode := range []string{"halt", "ledger_unwritable"} {
		t.Run(mode+"/us/kis", func(t *testing.T) {
			e := newUOEnv(t)
			e.d.OrderReconcile = NewOrderReconcileService(e.d.DataRoot)
			if mode == "halt" {
				haltReconcileConnection(e.d.OrderReconcile, "kis", "prod")
			} else {
				e.d.OrderReconcile.writable = false
			}
			for _, route := range []string{"execute", "modify"} {
				body := uoUSExecute(map[string]any{"order_no": "17", "qty": 1, "quantity": 1, "price": 201.25})
				status, _, raw := uoDo(t, e.app, "POST", "/api/orders/"+route, "kis", body)
				if !blockedStatus(status) || e.proxyCalls.Load() != 0 {
					t.Fatalf("kis %s %s: status=%d proxy=%d %s", mode, route, status, e.proxyCalls.Load(), raw)
				}
			}
			status, _, raw := uoDo(t, e.app, "POST", "/api/orders/cancel", "kis", uoUSExecute(map[string]any{"order_no": "17", "qty": 1}))
			if status != 200 || e.proxyCalls.Load() != 1 {
				t.Fatalf("kis %s independent cancel: status=%d proxy=%d %s", mode, status, e.proxyCalls.Load(), raw)
			}
		})
	}
	t.Run("normal/us/kis", func(t *testing.T) {
		e := newUOEnv(t)
		e.d.OrderReconcile = NewOrderReconcileService(e.d.DataRoot)
		status, _, raw := uoDo(t, e.app, "POST", "/api/orders/execute", "kis", uoUSExecute(nil))
		if status != 200 || e.proxyCalls.Load() != 1 || reconcileOpsByKind(e.d.OrderReconcile, reconcileOperationNew) != 1 {
			t.Fatalf("kis normal execute: status=%d proxy=%d new ops=%d %s", status, e.proxyCalls.Load(), reconcileOpsByKind(e.d.OrderReconcile, reconcileOperationNew), raw)
		}
	})
}
