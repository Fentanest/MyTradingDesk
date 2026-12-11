package handlers

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/fentanest/mytradingdesk/order-guard-go/reconcile"
	"github.com/gofiber/fiber/v2"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/auth"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/kiwoom"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/ussession"
	"github.com/valyala/fasthttp"
)

const usStopScopeFixture = `["fixture","job","kiwoom","prod","9876543210","AAPL","20261210","us"]`

func etInstant(t *testing.T, value string) time.Time {
	t.Helper()
	at, err := time.ParseInLocation("2006-01-02 15:04:05", value, ussession.Location())
	if err != nil {
		t.Fatal(err)
	}
	return at
}

func TestKiwoomUSStopScaledUSDIsExact(t *testing.T) {
	for _, tc := range []struct {
		text  string
		value uint64
		ok    bool
	}{
		{"210.05", 2_100_500, true}, {"210.0500", 2_100_500, true}, {"210", 2_100_000, true},
		{"0.0001", 1, true}, {"0.29", 2_900, true}, {"1.005000", 10_050, true}, {"19.99", 199_900, true},
		{"1.00005", 0, false}, {"", 0, false}, {".5", 0, false}, {"5.", 0, false}, {"-1", 0, false},
		{"1e3", 0, false}, {"1,000", 0, false}, {"18446744073709551615", 0, false},
	} {
		got, ok := parseScaledUSD4(tc.text)
		if ok != tc.ok || got != tc.value {
			t.Fatalf("parseScaledUSD4(%q)=%d,%v want %d,%v", tc.text, got, ok, tc.value, tc.ok)
		}
	}
	for value, want := range map[uint64]string{2_100_500: "210.05", 2_100_000: "210", 1: "0.0001", 0: "0", 199_900: "19.99", 10_050: "1.005"} {
		if got := formatScaledUSD4(value); got != want {
			t.Fatalf("formatScaledUSD4(%d)=%q want %q", value, got, want)
		}
		if back, ok := parseScaledUSD4(formatScaledUSD4(value)); !ok || back != value {
			t.Fatalf("round trip %d -> %d", value, back)
		}
	}
}

func TestKiwoomUSStopScopeKeepsSevenElementKRAndAddsUS(t *testing.T) {
	kr, err := parseStopScope(`["fixture","job","kiwoom","prod","9876543210","005930","20261006"]`)
	if err != nil || kr.Market != "kr" || kr.Symbol != "005930" {
		t.Fatalf("seven-element KR scope: %+v %v", kr, err)
	}
	us, err := parseStopScope(usStopScopeFixture)
	if err != nil || us.Market != "us" || us.Symbol != "AAPL" || us.TradingDate != "20261210" {
		t.Fatalf("eight-element US scope: %+v %v", us, err)
	}
	for _, bad := range []string{
		`["fixture","job","kis","prod","9876543210","AAPL","20261210","us"]`,      // kis/us unsupported
		`["fixture","job","ls","prod","9876543210","AAPL","20261210","us"]`,       // ls/us unsupported
		`["fixture","job","kiwoom","prod","9876543210","aapl","20261210","us"]`,   // not canonical
		`["fixture","job","kiwoom","prod","9876543210","AAPL!","20261210","us"]`,  // bad ticker
		`["fixture","job","kiwoom","prod","9876543210","005930","20261210","jp"]`, // unknown market
		`["fixture","job","kiwoom","prod","9876543210","AAPL","20261210","kr"]`,   // US ticker as KR code
	} {
		if _, err := parseStopScope(bad); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
	// A US ticker such as BRK.B only passes under the US market.
	if _, err := parseStopScope(`["fixture","job","kiwoom","prod","9876543210","BRK.B","20261210","us"]`); err != nil {
		t.Fatal(err)
	}
}

// The Kiwoom order date rolls over at ET 20:30. The expectations are absolute
// instants, so the result must not depend on the process TZ (matrix runs UTC,
// Asia/Seoul and America/New_York).
func TestKiwoomUSStopTradingDateRollsOverAtET2030(t *testing.T) {
	us := stopScope{Provider: "kiwoom", Market: "us"}
	kr := stopScope{Provider: "kiwoom", Market: "kr"}
	for _, tc := range []struct{ et, want string }{
		{"2026-12-10 11:00:00", "20261210"},
		{"2026-12-10 20:29:59", "20261210"},
		{"2026-12-10 20:30:00", "20261211"},
		{"2026-12-10 23:59:59", "20261211"},
		{"2026-12-11 00:00:00", "20261211"},
	} {
		if got := stopTradingDate(us, etInstant(t, tc.et)); got != tc.want {
			t.Fatalf("US %s -> %s want %s", tc.et, got, tc.want)
		}
	}
	// KR keeps the KST calendar date.
	if got := stopTradingDate(kr, time.Date(2026, 12, 10, 16, 0, 0, 0, time.UTC)); got != "20261211" {
		t.Fatalf("KR date %s", got)
	}
}

func usStopRaw(mod func(map[string]any)) map[string]any {
	raw := map[string]any{"PDNO": "AAPL", "OVRS_EXCG_CD": "NAS", "ORD_QTY": "5", "OVRS_ORD_UNPR": "209.95",
		"ORD_DVSN": "00", "ord_dv": "sell", "stop_price": "210.05", "session": "regular"}
	if mod != nil {
		mod(raw)
	}
	return raw
}

func TestKiwoomUSStopPrepareBuildsUst20001AndRejectsEverythingElse(t *testing.T) {
	call, err := prepareOverseasCall(nil, "kiwoom", "order", usStopRaw(nil))
	if err != nil {
		t.Fatal(err)
	}
	wantBody := map[string]any{"stex_tp": "ND", "stk_cd": "AAPL", "ord_qty": "5", "ord_uv": "209.95", "stop_pric": "210.05", "trde_tp": "34"}
	if call.Resource != "/api/us/ordr" || call.Selector != "ust20001" || !call.BrokerStop || call.Session != "34" ||
		len(call.Body) != len(wantBody) {
		t.Fatalf("stop call %+v", call)
	}
	for key, want := range wantBody {
		if call.Body[key] != want {
			t.Fatalf("body[%s]=%v want %v (%v)", key, call.Body[key], want, call.Body)
		}
	}
	for name, tc := range map[string]struct {
		op  string
		mod func(map[string]any)
		msg string
	}{
		"buy":             {"order", func(r map[string]any) { r["ord_dv"] = "buy" }, kiwoomUSStopRegularOnly},
		"premarket":       {"order", func(r map[string]any) { r["session"] = "pre" }, kiwoomUSStopRegularOnly},
		"aftermarket":     {"order", func(r map[string]any) { r["session"] = "after" }, kiwoomUSStopRegularOnly},
		"daytime":         {"order", func(r map[string]any) { r["session"] = "daytime" }, kiwoomUSStopRegularOnly},
		"daytime route":   {"daytime-order", nil, kiwoomUSStopRegularOnly},
		"stop zero":       {"order", func(r map[string]any) { r["stop_price"] = "0.0000" }, ""},
		"limit zero":      {"order", func(r map[string]any) { r["OVRS_ORD_UNPR"] = "0" }, ""},
		"limit missing":   {"order", func(r map[string]any) { delete(r, "OVRS_ORD_UNPR") }, ""},
		"limit non-num":   {"order", func(r map[string]any) { r["OVRS_ORD_UNPR"] = "abc" }, ""},
		"fractional qty":  {"order", func(r map[string]any) { r["ORD_QTY"] = "1.5" }, ""},
		"unknown venue":   {"order", func(r map[string]any) { r["OVRS_EXCG_CD"] = "TSE" }, ""},
		"no venue":        {"order", func(r map[string]any) { delete(r, "OVRS_EXCG_CD") }, ""},
		"flag no trigger": {"order", func(r map[string]any) { delete(r, "stop_price"); r["use_broker_stop"] = true }, ""},
	} {
		if _, err := prepareOverseasCall(nil, "kiwoom", tc.op, usStopRaw(tc.mod)); err == nil ||
			(tc.msg != "" && !strings.Contains(err.Error(), tc.msg)) {
			t.Fatalf("%s accepted or wrong error: %v", name, err)
		}
	}
	revise := usStopRaw(func(r map[string]any) { r["RVSE_CNCL_DVSN_CD"] = "01"; r["ORGN_ODNO"] = "1" })
	if _, err := prepareOverseasCall(nil, "kiwoom", "revise-cancel", revise); err == nil {
		t.Fatal("stop modification accepted")
	}
	// Other US providers keep rejecting broker stops (toss/us is active since #13-3).
	for _, provider := range []string{"kis", "ls"} {
		if _, err := prepareOverseasCall(nil, provider, "order", usStopRaw(nil)); err == nil || !strings.Contains(err.Error(), "스톱") {
			t.Fatalf("%s/us stop not rejected: %v", provider, err)
		}
	}
	// An ordinary limit order is untouched.
	plain, err := prepareOverseasCall(nil, "kiwoom", "order", usStopRaw(func(r map[string]any) { delete(r, "stop_price") }))
	if err != nil || plain.BrokerStop || plain.Selector != "ust20001" || plain.Body["trde_tp"] != "00" || plain.Body["stop_pric"] != nil {
		t.Fatalf("plain order changed: %+v %v", plain, err)
	}
}

type usStopHarness struct {
	t      *testing.T
	d      *Deps
	app    *fiber.App
	key    []byte
	ledger stopLedger
	clock  *inputClock
	mu     sync.Mutex
	posts  []map[string]any
	ids    []string
	pages  map[string]string
}

func newUSStopHarness(t *testing.T, at time.Time, calendar LiveCalendarReader) *usStopHarness {
	t.Helper()
	t.Setenv("WTS_LIVE_ORDERS_ENABLED", "true")
	h := &usStopHarness{t: t, clock: &inputClock{now: at}, key: bytes.Repeat([]byte("k"), 64), pages: map[string]string{}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth2/token":
			_, _ = io.WriteString(w, `{"return_code":0,"token":"fixture","expires_in":3600}`)
		case "/api/us/ordr":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			h.mu.Lock()
			h.posts, h.ids = append(h.posts, body), append(h.ids, r.Header.Get("api-id"))
			h.mu.Unlock()
			if r.Header.Get("api-id") == "ust20003" {
				_, _ = io.WriteString(w, `{"return_code":0,"return_msg":"ok","ord_no":"000000284","cncl_ord_qty":"5"}`)
				return
			}
			_, _ = io.WriteString(w, `{"return_code":0,"return_msg":"ok","ord_no":"000000283"}`)
		case "/api/us/acnt":
			h.mu.Lock()
			page := h.pages[r.Header.Get("api-id")]
			h.mu.Unlock()
			_, _ = io.WriteString(w, page)
		default:
			t.Errorf("unexpected broker path %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(server.Close)
	cfg := &config.Config{KiwoomProdApp: "fixture", KiwoomProdSec: "fixture", KiwoomProdURL: server.URL, KiwoomProdAccount: "9876543210"}
	client := kiwoom.NewClient(cfg)
	client.OrderGuard.Clock = h.clock
	h.d = &Deps{DataRoot: t.TempDir(), FillStream: &FillStreamControl{key: h.key}, Kiwoom: client, Auth: auth.NewManager(cfg),
		OrderAuthority: &OrderAuthority{Calendar: calendar, Now: h.clock.Wall}}
	h.ledger = stopLedgerAt(h.d.DataRoot)
	h.app = fiber.New(fiber.Config{DisableStartupMessage: true})
	RegisterOrderInputInternal(h.app, h.d)
	RegisterOverseasStockOrderGenerated(h.app.Group("/api/overseas-stock/order"), h.d)
	return h
}

func (h *usStopHarness) wire() ([]string, []map[string]any) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.ids...), append([]map[string]any(nil), h.posts...)
}

func (h *usStopHarness) send(cmd stopCommand) (int, string) {
	h.t.Helper()
	cmd.Endpoint = cmd.Purpose
	raw, _ := json.Marshal(cmd)
	req := httptest.NewRequest("POST", "/internal/watch-bot/stop/"+cmd.Endpoint, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-User-Id", "fixture")
	req.Header.Set("X-Trade-Mode", "prod")
	req.Header.Set("X-Execution-Broker", "kiwoom")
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

func (h *usStopHarness) initialStop(id string, end int64) stopCommand {
	h.t.Helper()
	cmd := stopCommand{Scope: usStopScopeFixture, OperationID: id, Purpose: orderguard.DecisionInput, Symbol: "AAPL",
		TradingDate: "20261210", Venue: "NAS", Side: "SELL", Quantity: 5, TriggerPrice: 2_100_500, LimitPrice: 2_099_500, InputEnd: &end}
	if err := h.ledger.register(cmd, h.clock.Wall()); err != nil {
		h.t.Fatal(err)
	}
	return cmd
}

// Signed initial stop: one ust20001 trde_tp=34 with exact USD strings in the
// regular session; zero sends in every other session, with the operator message.
func TestKiwoomUSStopSignedInitialStopRegularOnly(t *testing.T) {
	regular := etInstant(t, "2026-12-10 11:00:00")
	h := newUSStopHarness(t, regular, n6Calendar{})
	cmd := h.initialStop("us-stop-1", regular.Add(time.Minute).Unix())
	status, body := h.send(cmd)
	ids, posts := h.wire()
	record, _ := h.ledger.read("us-stop-1")
	if status != 200 || len(posts) != 1 || ids[0] != "ust20001" || !record.Attempted {
		t.Fatalf("regular stop HTTP %d posts=%d ids=%v %s", status, len(posts), ids, body)
	}
	want := map[string]any{"stex_tp": "ND", "stk_cd": "AAPL", "ord_qty": "5", "trde_tp": "34", "stop_pric": "210.05", "ord_uv": "209.95"}
	for key, value := range want {
		if posts[0][key] != value {
			t.Fatalf("wire[%s]=%v want %v (%v)", key, posts[0][key], value, posts[0])
		}
	}
	if status, _ = h.send(cmd); len(h.posts) != 1 {
		t.Fatalf("replay re-sent: HTTP %d posts=%d", status, len(h.posts))
	}

	for name, tc := range map[string]struct {
		at       string
		calendar LiveCalendarReader
	}{
		"premarket":      {"2026-12-10 08:00:00", n6Calendar{}},
		"after hours":    {"2026-12-10 17:00:00", n6Calendar{}},
		"daytime":        {"2026-12-10 22:00:00", n6Calendar{}},
		"settlement gap": {"2026-12-10 20:15:00", n6Calendar{}},
		"holiday":        {"2026-12-10 11:00:00", n6Calendar{state: map[string]string{"regular": "KnownClosed"}}},
		"calendar gone":  {"2026-12-10 11:00:00", n6Calendar{state: map[string]string{"regular": "Unknown"}}},
		"weekend":        {"2026-12-12 11:00:00", n6Calendar{}},
	} {
		t.Run(name, func(t *testing.T) {
			h := newUSStopHarness(t, etInstant(t, tc.at), tc.calendar)
			cmd := h.initialStop("closed-"+name, h.clock.Wall().Add(time.Minute).Unix())
			status, body := h.send(cmd)
			ids, _ := h.wire()
			record, _ := h.ledger.read(cmd.OperationID)
			if len(ids) != 0 || record.Attempted || strings.Contains(body, `"sent":true`) ||
				!strings.Contains(body, "order_session_unavailable") || !strings.Contains(body, kiwoomUSStopRegularOnly) {
				t.Fatalf("%s: HTTP %d sends=%d attempted=%v %s", name, status, len(ids), record.Attempted, body)
			}
		})
	}
}

// The direct gateway route also fails closed with the operator message.
func TestKiwoomUSStopExecuteOverseasCallFailsClosedOutsideRegular(t *testing.T) {
	for name, at := range map[string]string{"pre": "2026-12-10 08:00:00", "after": "2026-12-10 17:00:00",
		"daytime": "2026-12-10 22:00:00", "gap": "2026-12-10 20:15:00"} {
		h := newUSStopHarness(t, etInstant(t, at), n6Calendar{})
		call, err := prepareOverseasCall(nil, "kiwoom", "order", usStopRaw(nil))
		if err != nil {
			t.Fatal(err)
		}
		ctx := h.app.AcquireCtx(&fasthttp.RequestCtx{})
		_, err = executeOverseasCall(ctx, h.d, "prod", call)
		h.app.ReleaseCtx(ctx)
		ids, _ := h.wire()
		var denial *orderguard.Denial
		if err == nil || len(ids) != 0 || !strings.Contains(err.Error(), kiwoomUSStopRegularOnly) ||
			!errorsAs(err, &denial) || denial.Code != "order_session_unavailable" {
			t.Fatalf("%s: err=%v sends=%d", name, err, len(ids))
		}
	}
	h := newUSStopHarness(t, etInstant(t, "2026-12-10 10:00:00"), n6Calendar{})
	call, _ := prepareOverseasCall(nil, "kiwoom", "order", usStopRaw(nil))
	ctx := h.app.AcquireCtx(&fasthttp.RequestCtx{})
	defer h.app.ReleaseCtx(ctx)
	if _, err := executeOverseasCall(ctx, h.d, "prod", call); err != nil {
		t.Fatal(err)
	}
	if ids, posts := h.wire(); len(ids) != 1 || ids[0] != "ust20001" || posts[0]["trde_tp"] != "34" {
		t.Fatalf("regular stop wire %v %v", ids, posts)
	}
}

func TestKiwoomUSStopEgressBindsWireToRegisteredCommand(t *testing.T) {
	regular := etInstant(t, "2026-12-10 11:00:00")
	h := newUSStopHarness(t, regular, n6Calendar{})
	cmd := h.initialStop("bind-1", regular.Add(time.Minute).Unix())
	stop := stopEgress{h.ledger, cmd.OperationID, cmd.Scope}
	call, _ := prepareOverseasCall(nil, "kiwoom", "order", usStopRaw(nil))
	if err := verifyKiwoomUSStopEgress(stop, call); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(map[string]any){
		"trigger": func(b map[string]any) { b["stop_pric"] = "210.06" },
		"limit":   func(b map[string]any) { b["ord_uv"] = "209.96" },
		"qty":     func(b map[string]any) { b["ord_qty"] = "6" },
		"venue":   func(b map[string]any) { b["stex_tp"] = "NY" },
		"symbol":  func(b map[string]any) { b["stk_cd"] = "MSFT" },
		"kind":    func(b map[string]any) { b["trde_tp"] = "00" },
	} {
		changed := call
		changed.Body = map[string]any{}
		for key, value := range call.Body {
			changed.Body[key] = value
		}
		mutate(changed.Body)
		if verifyKiwoomUSStopEgress(stop, changed) == nil {
			t.Fatalf("%s drift reached the wire", name)
		}
	}
}

// dependent_stop_cancel -> ust20003 with orig_ord_no/stex_tp/stk_cd; the native ACK stays private.
func TestKiwoomUSStopDependentCancelSendsUst20003(t *testing.T) {
	regular := etInstant(t, "2026-12-10 11:00:00")
	h := newUSStopHarness(t, regular, n6Calendar{})
	order := stopOrder{OrderNo: "000000283", Venue: "NAS", Ordered: 5, TriggerPrice: 2_100_500, LimitPrice: 2_099_500}
	ref, err := h.ledger.evidence(stopPreflightEvidence{
		Proof: stopPreflight{Scope: usStopScopeFixture, Stop: order, Complete: true, PossibleQty: 5},
		Query: stopEvidence{Scope: usStopScopeFixture, Complete: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	end := regular.Add(time.Minute).Unix()
	cmd := stopCommand{Scope: usStopScopeFixture, OperationID: "us-cancel-1", Purpose: orderguard.DependentStopCancel,
		Symbol: "AAPL", TradingDate: "20261210", Stop: &order, EvidenceRef: ref, InputEnd: &end}
	if err := h.ledger.register(cmd, regular); err != nil {
		t.Fatal(err)
	}
	status, body := h.send(cmd)
	ids, posts := h.wire()
	record, _ := h.ledger.read(cmd.OperationID)
	if status != 200 || len(ids) != 1 || ids[0] != "ust20003" || posts[0]["orig_ord_no"] != "000000283" ||
		posts[0]["stex_tp"] != "ND" || posts[0]["stk_cd"] != "AAPL" || !record.Attempted ||
		!bytes.Contains(record.KiwoomAck, []byte("cncl_ord_qty")) || strings.Contains(body, "cncl_ord_qty") {
		t.Fatalf("US cancel HTTP %d ids=%v posts=%v attempted=%v ack=%s body=%s", status, ids, posts, record.Attempted, record.KiwoomAck, body)
	}
	// A cancellation of another order number than the registered stop never leaves.
	call, _ := prepareOverseasCall(nil, "kiwoom", "revise-cancel", map[string]any{"PDNO": "AAPL", "OVRS_EXCG_CD": "NAS",
		"RVSE_CNCL_DVSN_CD": "02", "ORGN_ODNO": "000000999"})
	if call.Selector != "ust20003" || call.Body["orig_ord_no"] != "000000999" {
		t.Fatalf("cancel body %+v", call)
	}
	if verifyKiwoomUSStopEgress(stopEgress{h.ledger, cmd.OperationID, cmd.Scope}, call) == nil {
		t.Fatal("foreign order number cancellation reached the wire")
	}
}

func TestKiwoomUSStopSessionWindowIsRegularOnly(t *testing.T) {
	for _, tc := range []struct {
		at      string
		allowed bool
	}{
		{"2026-12-10 09:29:59", false}, {"2026-12-10 09:30:00", true}, {"2026-12-10 15:59:59", true},
		{"2026-12-10 16:00:00", false}, {"2026-12-10 19:59:59", false}, {"2026-12-10 20:15:00", false},
		{"2026-12-10 20:30:00", false}, {"2026-12-10 03:00:00", false}, {"2026-12-12 11:00:00", false},
	} {
		authority := &OrderAuthority{Calendar: n6Calendar{}}
		window, err := authority.executionWindow("kiwoom", "us", "", "34", orderguard.New, etInstant(t, tc.at))
		if (err == nil) != tc.allowed {
			t.Fatalf("%s: window=%+v err=%v", tc.at, window, err)
		}
		if err == nil && window.EndUTC != etInstant(t, "2026-12-10 16:00:00").Unix() {
			t.Fatalf("%s: end=%s", tc.at, time.Unix(window.EndUTC, 0).In(ussession.Location()))
		}
	}
	// Other US phases stay open for the non-stop kinds, and kind 34 is Kiwoom-only.
	authority := &OrderAuthority{Calendar: n6Calendar{}}
	if _, err := authority.executionWindow("kiwoom", "us", "", "non_daytime", orderguard.New, etInstant(t, "2026-12-10 08:00:00")); err != nil {
		t.Fatalf("premarket limit order regressed: %v", err)
	}
	if _, err := authority.executionWindow("kis", "us", "", "34", orderguard.New, etInstant(t, "2026-12-10 11:00:00")); err == nil {
		t.Fatal("kind 34 admitted for another provider")
	}
}

func usPendingPage(t *testing.T, contract reconcile.Contract, row string) stopEvidence {
	t.Helper()
	page := preserveStopFixture(t, contract, "kiwoom_us_pending", `{"return_code":0,"result_list":[`+row+`]}`)
	return stopEvidence{Scope: usStopScopeFixture, Complete: true, Pages: []reconcile.Page{page}}
}

func TestKiwoomUSStopPreflightProvesNativeUst21050Row(t *testing.T) {
	scope, err := parseStopScope(usStopScopeFixture)
	if err != nil {
		t.Fatal(err)
	}
	contract, err := readStopContract()
	if err != nil {
		t.Fatal(err)
	}
	row := func(mod string) string {
		return `{"ord_no":"000000283","stk_cd":"AAPL","slby_tp":"1","frgn_trde_tp":"34","stop_pric":"210.0500",
			"ord_uv":"209.9500","ord_qty":"5","cntr_qty":"0","ord_remnq":"5","cncl_qty":"0","stex_nm":"미국"` + mod + `}`
	}
	proof, err := proveStopPreflight(scope, usPendingPage(t, contract, row("")), "000000283", "", "NAS")
	if err != nil || proof.Stop.Venue != "NAS" || proof.Stop.Ordered != 5 || proof.PossibleQty != 5 ||
		proof.Stop.TriggerPrice != 2_100_500 || proof.Stop.LimitPrice != 2_099_500 || proof.Side != "SELL" {
		t.Fatalf("US stop identity and exact USD prices: %+v %v", proof, err)
	}
	for name, tc := range map[string]struct {
		row   string
		venue string
	}{
		"plain limit order":  {strings.Replace(row(""), `"frgn_trde_tp":"34"`, `"frgn_trde_tp":"00"`, 1), "NAS"},
		"buy side":           {strings.Replace(row(""), `"slby_tp":"1"`, `"slby_tp":"2"`, 1), "NAS"},
		"other symbol":       {strings.Replace(row(""), `"AAPL"`, `"MSFT"`, 1), "NAS"},
		"unsupported venue":  {row(""), "KRX"},
		"missing venue":      {row(""), ""},
		"named other venue":  {strings.Replace(row(""), `"미국"`, `"NYSE"`, 1), "NAS"},
		"zero trigger":       {strings.Replace(row(""), `"210.0500"`, `"0"`, 1), "NAS"},
		"fractional price 5": {strings.Replace(row(""), `"210.0500"`, `"210.05001"`, 1), "NAS"},
		"remaining > order":  {strings.Replace(row(""), `"ord_remnq":"5"`, `"ord_remnq":"6"`, 1), "NAS"},
	} {
		if _, err := proveStopPreflight(scope, usPendingPage(t, contract, tc.row), "000000283", "", tc.venue); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
	twice := usPendingPage(t, contract, row("")+","+row(""))
	if _, err := proveStopPreflight(scope, twice, "000000283", "", "NAS"); err == nil {
		t.Fatal("ambiguous duplicate rows accepted")
	}
}

// ust21150 keeps row_key_status=unverified (result_list vs result_lsit): the real
// reader fails closed. The assembly logic itself is exercised on a contract copy
// whose row key is declared, so cancel/fill classification is still pinned.
func TestKiwoomUSStopHistoryIsFailClosedUntilRowKeyVerified(t *testing.T) {
	contract, err := readStopContract()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reconcile.PreservePage(contract, "kiwoom_us_history", []byte(`{"result_list":[]}`)); err == nil {
		t.Fatal("unverified ust21150 row key was accepted by the production contract")
	}
	verified := contract
	verified.Profiles = map[string]reconcile.Profile{}
	for name, profile := range contract.Profiles {
		verified.Profiles[name] = profile
	}
	profile := verified.Profiles["kiwoom_us_history"]
	profile.RowKeyStatus = ""
	verified.Profiles["kiwoom_us_history"] = profile

	scope, _ := parseStopScope(usStopScopeFixture)
	order := stopOrder{OrderNo: "000000283", Venue: "NAS", Ordered: 5, TriggerPrice: 2_100_500, LimitPrice: 2_099_500}
	cancel := stopRecord{Command: stopCommand{Scope: usStopScopeFixture, OperationID: "c1", Purpose: orderguard.DependentStopCancel,
		Symbol: "AAPL", Stop: &order}}
	history := func(rowText string) stopEvidence {
		page, err := reconcile.PreservePage(verified, "kiwoom_us_history", []byte(`{"result_list":[`+rowText+`]}`))
		if err != nil {
			t.Fatal(err)
		}
		return stopEvidence{Scope: usStopScopeFixture, QueryVenue: "NAS", Complete: true, Pages: []reconcile.Page{page}}
	}
	base := func(state, filled, remaining, cancelled string) string {
		return `{"ord_no":"000000283","stk_cd":"AAPL","slby_tp_nm":"현금매도","frgn_trde_tp":"34","stop_pric":"210.05",
			"ord_uv":"209.95","ord_qty":"5","cntr_qty":"` + filled + `","ord_remnq":"` + remaining + `","cncl_qty":"` + cancelled +
			`","ord_stat_nm":"` + state + `","stex_nm":"미국"}`
	}
	observation := assembleStopObservation(verified, scope, cancel, history(base("취소확인", "0", "0", "5")))
	if observation.Decision.Status != "confirmed" || observation.CancelledQty == nil || *observation.CancelledQty != 5 ||
		observation.FilledQty == nil || *observation.FilledQty != 0 || observation.Input.State != "cancelled" {
		t.Fatalf("cancelled stop: %+v", observation)
	}
	live := assembleStopObservation(verified, scope, cancel, history(base("접수", "0", "5", "0")))
	if live.Input.State != "live" || live.Decision.Status == "confirmed" {
		t.Fatalf("live stop reported as cancelled: %+v", live)
	}
	newStop := stopRecord{Command: stopCommand{Scope: usStopScopeFixture, OperationID: "n1", Purpose: orderguard.DecisionInput,
		Symbol: "AAPL", Quantity: 5, TriggerPrice: 2_100_500, LimitPrice: 2_099_500, Venue: "NAS"},
		Attempted: true, Receipt: json.RawMessage(`{"order_response":{"version":1,"outcome":"accepted","reason":"accepted","order_id":"000000283"}}`)}
	filled := assembleStopObservation(verified, scope, newStop, history(base("체결", "5", "0", "0")))
	if filled.Input.State != "filled" || filled.FilledQty == nil || *filled.FilledQty != 5 {
		t.Fatalf("filled stop: %+v", filled)
	}
	// A different trigger/limit than the registered command conflicts.
	newStop.Command.TriggerPrice++
	if drift := assembleStopObservation(verified, scope, newStop, history(base("접수", "0", "5", "0"))); !drift.Input.Conflicting {
		t.Fatalf("price drift not flagged: %+v", drift)
	}
}

func TestKiwoomUSStopOrderJSONUsesExactDecimals(t *testing.T) {
	cmd := stopCommand{Symbol: "AAPL", Venue: "NAS", Quantity: 5, TriggerPrice: 2_100_500, LimitPrice: 2_099_500}
	raw, err := cmd.orderJSONFor("kiwoom", "us")
	if err != nil {
		t.Fatal(err)
	}
	var order map[string]any
	_ = json.Unmarshal(raw, &order)
	if order["stop_price"] != "210.05" || order["OVRS_ORD_UNPR"] != "209.95" || order["ORD_QTY"] != "5" ||
		order["OVRS_EXCG_CD"] != "NAS" || order["PDNO"] != "AAPL" || order["session"] != "regular" || order["ord_dv"] != "sell" {
		t.Fatalf("US stop order JSON %s", raw)
	}
	for name, bad := range map[string]stopCommand{
		"no venue":  {Symbol: "AAPL", Quantity: 5, TriggerPrice: 1, LimitPrice: 1},
		"no limit":  {Symbol: "AAPL", Venue: "NAS", Quantity: 5, TriggerPrice: 1},
		"no qty":    {Symbol: "AAPL", Venue: "NAS", TriggerPrice: 1, LimitPrice: 1},
		"bad order": {Symbol: "AAPL", Venue: "NAS", Quantity: 5, OrderType: "stop"},
	} {
		if _, err := bad.orderJSONFor("kiwoom", "us"); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
	if cancel, err := (stopCommand{Symbol: "AAPL", Stop: &stopOrder{OrderNo: "9", Venue: "NYS"}}).orderJSONFor("kiwoom", "us"); err != nil ||
		!strings.Contains(string(cancel), `"RVSE_CNCL_DVSN_CD":"02"`) || !strings.Contains(string(cancel), `"ORGN_ODNO":"9"`) ||
		!strings.Contains(string(cancel), `"OVRS_EXCG_CD":"NYS"`) {
		t.Fatalf("US cancel JSON %s %v", cancel, err)
	}
}

func errorsAs(err error, target **orderguard.Denial) bool {
	for err != nil {
		if denial, ok := err.(*orderguard.Denial); ok {
			*target = denial
			return true
		}
		unwrapped, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = unwrapped.Unwrap()
	}
	return false
}

func (h *usStopHarness) request(endpoint string, cmd stopCommand) (int, map[string]any) {
	h.t.Helper()
	cmd.Endpoint = endpoint
	raw, _ := json.Marshal(cmd)
	req := httptest.NewRequest("POST", "/internal/watch-bot/stop/"+endpoint, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-User-Id", "fixture")
	req.Header.Set("X-Trade-Mode", "prod")
	req.Header.Set("X-Execution-Broker", "kiwoom")
	req.Header.Set("X-Execution-Profile", "prod")
	req.Header.Set(orderInputSignature, orderguard.Sign(h.key, orderInputPurpose, raw))
	res, err := h.app.Test(req, -1)
	if err != nil {
		h.t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	var decoded map[string]any
	_ = json.Unmarshal(body, &decoded)
	return res.StatusCode, decoded
}

func TestKiwoomUSStopSessionAndPreflightEndpoints(t *testing.T) {
	regular := etInstant(t, "2026-12-10 11:00:00")
	h := newUSStopHarness(t, regular, n6Calendar{})
	status, body := h.request("stop_session", stopCommand{Scope: usStopScopeFixture, Venue: "NAS"})
	if status != 200 || body["session_end_utc"] != float64(etInstant(t, "2026-12-10 16:00:00").Unix()) {
		t.Fatalf("regular stop_session %d %v", status, body)
	}
	if status, _ = h.request("stop_session", stopCommand{Scope: usStopScopeFixture, Venue: "KRX"}); status != 422 {
		t.Fatalf("KRX accepted as a US stop venue: %d", status)
	}
	for name, at := range map[string]string{"pre": "2026-12-10 08:00:00", "after": "2026-12-10 17:00:00",
		"daytime": "2026-12-10 22:00:00", "gap": "2026-12-10 20:15:00"} {
		closed := newUSStopHarness(t, etInstant(t, at), n6Calendar{})
		status, body := closed.request("stop_session", stopCommand{Scope: usStopScopeFixture, Venue: "NAS"})
		if status != 200 || body["session_end_utc"] != nil {
			t.Fatalf("%s stop_session must be null: %d %v", name, status, body)
		}
	}
	// A scope dated for the previous broker day is refused after the ET 20:30 rollover.
	rolled := newUSStopHarness(t, etInstant(t, "2026-12-10 20:30:00"), n6Calendar{})
	if status, _ = rolled.request("stop_session", stopCommand{Scope: usStopScopeFixture, Venue: "NAS"}); status != 200 {
		t.Fatalf("stop_session status %d", status)
	}
	if status, _ = rolled.request("preflight", stopCommand{Scope: usStopScopeFixture, OrderNo: "000000283", Venue: "NAS"}); status != 422 {
		t.Fatalf("stale-date preflight not refused: %d", status)
	}

	h.mu.Lock()
	h.pages["ust21050"] = `{"return_code":0,"result_list":[{"ord_no":"000000283","stk_cd":"AAPL","slby_tp":"1","frgn_trde_tp":"34",
		"stop_pric":"210.05","ord_uv":"209.95","ord_qty":"5","cntr_qty":"0","ord_remnq":"5","cncl_qty":"0","stex_nm":"미국"}]}`
	h.mu.Unlock()
	status, body = h.request("preflight", stopCommand{Scope: usStopScopeFixture, OrderNo: "000000283", Venue: "NAS"})
	stop, _ := body["stop"].(map[string]any)
	if status != 200 || stop["venue"] != "NAS" || stop["trigger_price"] != float64(2_100_500) || stop["limit_price"] != float64(2_099_500) ||
		body["possible_qty"] != float64(5) || body["side"] != "SELL" {
		t.Fatalf("preflight %d %v", status, body)
	}
	h.mu.Lock()
	h.pages["ust21050"] = strings.Replace(h.pages["ust21050"], `"frgn_trde_tp":"34"`, `"frgn_trde_tp":"00"`, 1)
	h.mu.Unlock()
	if status, _ = h.request("preflight", stopCommand{Scope: usStopScopeFixture, OrderNo: "000000283", Venue: "NAS"}); status != 422 {
		t.Fatalf("plain limit order authorized as a stop: %d", status)
	}
}

// reconcile never confirms from ust21150 while its row key is unverified.
func TestKiwoomUSStopReconcileFailsClosedOnUnverifiedHistory(t *testing.T) {
	regular := etInstant(t, "2026-12-10 11:00:00")
	h := newUSStopHarness(t, regular, n6Calendar{})
	cmd := h.initialStop("recon-1", regular.Add(time.Minute).Unix())
	h.mu.Lock()
	h.pages["ust21150"] = `{"return_code":0,"result_list":[{"ord_no":"000000283","stk_cd":"AAPL","slby_tp_nm":"현금매도","ord_qty":"5"}]}`
	h.mu.Unlock()
	status, body := h.request("reconcile", stopCommand{Scope: cmd.Scope, OperationID: cmd.OperationID})
	decision, _ := body["decision"].(map[string]any)
	if status != 200 || decision["status"] == "confirmed" {
		t.Fatalf("reconcile on unverified history: %d %v", status, body)
	}
}

func TestKiwoomUSStopRestoreSendsStopOnlyInRegularSession(t *testing.T) {
	regular := etInstant(t, "2026-12-10 11:00:00")
	for _, tc := range []struct {
		name, at string
		sent     bool
	}{{"regular", "2026-12-10 11:00:00", true}, {"after", "2026-12-10 17:00:00", false}, {"premarket", "2026-12-10 08:00:00", false}} {
		t.Run(tc.name, func(t *testing.T) {
			h := newUSStopHarness(t, etInstant(t, tc.at), n6Calendar{})
			now := h.clock.Wall()
			future := now.Add(time.Minute).Unix()
			qty, zero := uint64(5), uint64(0)
			stop := &stopOrder{OrderNo: "000000283", Venue: "NAS", Ordered: 5, TriggerPrice: 2_100_500, LimitPrice: 2_099_500}
			base := func(id, purpose string) stopCommand {
				return stopCommand{Scope: usStopScopeFixture, OperationID: id, Purpose: purpose, Symbol: "AAPL", TradingDate: "20261210"}
			}
			parent := base("dep-r", orderguard.DependentStopCancel)
			parent.Stop, parent.InputEnd = stop, &future
			obs := stopObservation{Decision: reconcile.Decision{Status: "confirmed"}, OrderNo: "000000283", ChildrenComplete: true,
				FilledQty: &zero, CancelledQty: &qty, Revision: 1}
			exit := base("exit-r", orderguard.DecisionInput)
			exit.OwnerAck = &stopOwnerAck{OrderNo: "000000283", CancelledQuantity: &qty, OwnerAccountingRevision: 1}
			for _, record := range []stopRecord{
				{Command: parent, Observation: &obs, ExitOperation: "exit-r", RestoreID: "restore-1"},
				{Command: exit},
			} {
				if err := h.ledger.write(record); err != nil {
					t.Fatal(err)
				}
			}
			restore := base("restore-1", orderguard.StopRestore)
			restore.Permit = &stopPermit{CancelOperationID: "dep-r", ResolvedObservationRevision: 1}
			restore.Venue, restore.Side, restore.Quantity, restore.TriggerPrice, restore.LimitPrice, restore.OwnerRevision =
				"NAS", "SELL", qty, 2_100_500, 2_099_500, 1
			if err := h.ledger.write(stopRecord{Command: restore}); err != nil {
				t.Fatal(err)
			}
			status, body := h.send(restore)
			ids, posts := h.wire()
			if tc.sent {
				if status != 200 || len(ids) != 1 || ids[0] != "ust20001" || posts[0]["trde_tp"] != "34" ||
					posts[0]["stop_pric"] != "210.05" || posts[0]["ord_uv"] != "209.95" || posts[0]["stex_tp"] != "ND" {
					t.Fatalf("restore HTTP %d ids=%v posts=%v %s", status, ids, posts, body)
				}
				return
			}
			if len(ids) != 0 || strings.Contains(body, `"sent":true`) || !strings.Contains(body, kiwoomUSStopRegularOnly) {
				t.Fatalf("restore outside regular sent or lacked the message: HTTP %d %s", status, body)
			}
		})
	}
	_ = regular
}
