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
	"github.com/koreainvestment/open-trading-api/api-gateway-go/config"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/toss"
	"github.com/valyala/fasthttp"
)

const tossStopScopeFixture = `["fixture","job","toss","prod","TEST-ACCT","005930","20261211","kr"]`

func kstInstant(t *testing.T, value string) time.Time {
	t.Helper()
	parsed, err := time.ParseInLocation("2006-01-02 15:04:05", value, kstZone)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

type tossStopHarness struct {
	t            *testing.T
	d            *Deps
	app          *fiber.App
	key          []byte
	ledger       stopLedger
	clock        *inputClock
	mu           sync.Mutex
	calls        []string
	posts        []map[string]any
	deleteStatus int
	lists        map[string]string
}

func newTossStopHarness(t *testing.T, at time.Time, calendar LiveCalendarReader) *tossStopHarness {
	t.Helper()
	t.Setenv("WTS_LIVE_ORDERS_ENABLED", "true")
	h := &tossStopHarness{t: t, clock: &inputClock{now: at}, key: bytes.Repeat([]byte("k"), 64), deleteStatus: 204,
		lists: map[string]string{}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		h.mu.Lock()
		defer h.mu.Unlock()
		switch {
		case r.URL.Path == "/oauth2/token":
			_, _ = io.WriteString(w, `{"access_token":"fixture-token","expires_in":3600}`)
		case r.URL.Path == "/api/v1/accounts":
			_, _ = io.WriteString(w, `{"result":[{"accountNo":"TEST-ACCT","accountSeq":77,"accountType":"BROKERAGE"}]}`)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/conditional-orders":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			h.calls, h.posts = append(h.calls, "POST "+r.URL.Path), append(h.posts, body)
			_, _ = io.WriteString(w, `{"result":{"conditionalOrderId":"CO-1","clientOrderId":null}}`)
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/v1/conditional-orders/"):
			h.calls = append(h.calls, "DELETE "+r.URL.Path)
			if h.deleteStatus == 204 {
				w.WriteHeader(204)
				return
			}
			w.WriteHeader(h.deleteStatus)
			_, _ = io.WriteString(w, `{"error":{"requestId":"r","code":"already-processing","message":"busy"}}`)
		case r.Method == http.MethodGet && (r.URL.Path == "/api/v1/conditional-orders" || r.URL.Path == "/api/v1/orders"):
			key := r.URL.Path + "?" + r.URL.Query().Get("status")
			h.calls = append(h.calls, "GET "+key)
			page, ok := h.lists[key]
			if !ok {
				page = `{"result":{"` + map[string]string{"/api/v1/conditional-orders": "conditionalOrders", "/api/v1/orders": "orders"}[r.URL.Path] + `":[],"hasNext":false,"nextCursor":null}}`
			}
			_, _ = io.WriteString(w, page)
		default:
			t.Errorf("unexpected broker request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(server.Close)
	client := toss.NewClient(&config.Config{TossProdAppKey: "fixture-key", TossProdSecretKey: "fixture-secret", TossProdURL: server.URL})
	client.OrderGuard.Clock = h.clock
	h.d = &Deps{DataRoot: t.TempDir(), FillStream: &FillStreamControl{key: h.key}, Toss: client,
		OrderAuthority: &OrderAuthority{Calendar: calendar, Now: h.clock.Wall, Membership: &NxtOrderMembership{snapshot: NxtMembershipSnapshot{
			MembershipAsOfTradingDate: "20261211", KSPComplete: true, KSDComplete: true, SnapshotRevision: "membership-test",
			Codes: map[string]bool{"005930": false}}}}}
	h.ledger = stopLedgerAt(h.d.DataRoot)
	h.app = fiber.New(fiber.Config{DisableStartupMessage: true})
	RegisterOrderInputInternal(h.app, h.d)
	RegisterOrders(h.app.Group("/api/domestic-stock/order"), h.d)
	return h
}

func (h *tossStopHarness) wire() ([]string, []map[string]any) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.calls...), append([]map[string]any(nil), h.posts...)
}

func (h *tossStopHarness) mutations() []string {
	calls, _ := h.wire()
	var out []string
	for _, call := range calls {
		if !strings.HasPrefix(call, "GET ") {
			out = append(out, call)
		}
	}
	return out
}

func (h *tossStopHarness) request(endpoint string, cmd stopCommand) (int, string) {
	h.t.Helper()
	cmd.Endpoint = endpoint
	raw, _ := json.Marshal(cmd)
	req := httptest.NewRequest("POST", "/internal/watch-bot/stop/"+endpoint, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-User-Id", "fixture")
	req.Header.Set("X-Trade-Mode", "prod")
	req.Header.Set("X-Execution-Broker", "toss")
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

func (h *tossStopHarness) initialStop(id string, end int64) stopCommand {
	h.t.Helper()
	cmd := stopCommand{Scope: tossStopScopeFixture, OperationID: id, Purpose: orderguard.DecisionInput, Symbol: "005930",
		TradingDate: "20261211", Venue: "KRX", Side: "SELL", Quantity: 10, TriggerPrice: 69000, LimitPrice: 68900, InputEnd: &end}
	if err := h.ledger.register(cmd, h.clock.Wall()); err != nil {
		h.t.Fatal(err)
	}
	return cmd
}

func (h *tossStopHarness) registeredCancel(id string, end int64) stopCommand {
	h.t.Helper()
	order := stopOrder{OrderNo: "CO-1", Venue: "KRX", Ordered: 10, TriggerPrice: 69000, LimitPrice: 68900}
	ref, err := h.ledger.evidence(stopPreflightEvidence{
		Proof: stopPreflight{Scope: tossStopScopeFixture, Stop: order, Complete: true, PossibleQty: 10},
		Query: stopEvidence{Scope: tossStopScopeFixture, Complete: true},
	})
	if err != nil {
		h.t.Fatal(err)
	}
	cmd := stopCommand{Scope: tossStopScopeFixture, OperationID: id, Purpose: orderguard.DependentStopCancel,
		Symbol: "005930", TradingDate: "20261211", Stop: &order, EvidenceRef: ref, InputEnd: &end}
	if err := h.ledger.register(cmd, h.clock.Wall()); err != nil {
		h.t.Fatal(err)
	}
	return cmd
}

// Toss domestic stops: one conditional order in the KRX regular session, with
// zero sends and the operator message in every other session.
func TestTossKRStopSignedInitialStopRegularOnly(t *testing.T) {
	regular := kstInstant(t, "2026-12-11 10:00:00")
	h := newTossStopHarness(t, regular, n6Calendar{})
	cmd := h.initialStop("toss-stop-1", regular.Add(time.Minute).Unix())
	status, body := h.request(cmd.Purpose, cmd)
	calls, posts := h.wire()
	record, _ := h.ledger.read("toss-stop-1")
	if status != 200 || len(posts) != 1 || !record.Attempted {
		t.Fatalf("regular stop HTTP %d calls=%v %s", status, calls, body)
	}
	first, _ := posts[0]["first"].(map[string]any)
	if posts[0]["symbol"] != "005930" || posts[0]["type"] != "SINGLE" || posts[0]["orderType"] != "LIMIT" ||
		posts[0]["quantity"] != "10" || posts[0]["expireDate"] != "2026-12-11" || posts[0]["second"] != nil ||
		first["orderSide"] != "SELL" || first["triggerPrice"] != "69000" || first["orderPrice"] != "68900" ||
		len(first) != 3 || posts[0]["clientOrderId"] == "" {
		t.Fatalf("conditional order wire: %v", posts[0])
	}
	if !strings.Contains(string(record.Receipt), "CO-1") {
		t.Fatalf("receipt lacks the conditionalOrderId: %s", record.Receipt)
	}
	if _, _ = h.request(cmd.Purpose, cmd); len(h.mutations()) != 1 {
		t.Fatalf("replay re-sent: %v", h.mutations())
	}

	for name, tc := range map[string]struct {
		at       string
		calendar LiveCalendarReader
	}{
		"nxt premarket":   {"2026-12-11 08:30:00", n6Calendar{}},
		"closing auction": {"2026-12-11 15:25:00", n6Calendar{}},
		"after hours":     {"2026-12-11 16:30:00", n6Calendar{}},
		"holiday":         {"2026-12-11 10:00:00", n6Calendar{state: map[string]string{"krx": "KnownClosed"}}},
		"calendar gone":   {"2026-12-11 10:00:00", n6Calendar{state: map[string]string{"krx": "Unknown"}}},
	} {
		t.Run(name, func(t *testing.T) {
			closed := newTossStopHarness(t, kstInstant(t, tc.at), tc.calendar)
			c := closed.initialStop("closed-"+name, closed.clock.Wall().Add(time.Minute).Unix())
			status, body := closed.request(c.Purpose, c)
			record, _ := closed.ledger.read(c.OperationID)
			if len(closed.mutations()) != 0 || record.Attempted || strings.Contains(body, `"sent":true`) ||
				!strings.Contains(body, "order_session_unavailable") || !strings.Contains(body, tossStopRegularOnly) {
				t.Fatalf("%s: HTTP %d sends=%v attempted=%v %s", name, status, closed.mutations(), record.Attempted, body)
			}
		})
	}
}

func TestTossKRStopOrderWindowKindStopIsKRXRegularOnly(t *testing.T) {
	for phase, want := range map[string]bool{"regular": true, "closing_auction": false, "opening_auction": false,
		"pre": false, "after_execution": false} {
		if got := orderWindowPhaseAllowed("toss", "kr", "krx", "KRX", "STOP", phase); got != want {
			t.Fatalf("krx/%s: %v", phase, got)
		}
	}
	if orderWindowPhaseAllowed("toss", "kr", "nxt", "NXT", "STOP", "main") || orderWindowPhaseAllowed("toss", "kr", "krx", "NXT", "STOP", "regular") || orderWindowPhaseAllowed("kiwoom", "kr", "krx", "KRX", "STOP", "regular") {
		t.Fatal("STOP kind opened on another axis/provider")
	}
	if !orderWindowPhaseAllowed("toss", "kr", "krx", "KRX", "LIMIT", "closing_auction") || !orderWindowPhaseAllowed("toss", "kr", "nxt", "NXT", "MARKET", "main") {
		t.Fatal("ordinary toss orders regressed")
	}
}

// DELETE /api/v1/conditional-orders/{id}: 204 No Content (empty body) is the
// accepted receipt; 409 already-processing is never an accepted cancellation.
func TestTossKRStopDependentCancelAccepts204AndKeeps409Unconfirmed(t *testing.T) {
	regular := kstInstant(t, "2026-12-11 10:00:00")
	for _, tc := range []struct {
		name   string
		status int
		ok     bool
	}{{"204", 204, true}, {"409", 409, false}} {
		t.Run(tc.name, func(t *testing.T) {
			h := newTossStopHarness(t, regular, n6Calendar{})
			h.deleteStatus = tc.status
			cmd := h.registeredCancel("toss-cancel-"+tc.name, regular.Add(time.Minute).Unix())
			status, body := h.request(cmd.Purpose, cmd)
			record, _ := h.ledger.read(cmd.OperationID)
			decision := stopReceiptDecision(record.Receipt)
			if got := h.mutations(); len(got) != 1 || got[0] != "DELETE /api/v1/conditional-orders/CO-1" || !record.Attempted {
				t.Fatalf("cancel wire %v attempted=%v HTTP %d %s", got, record.Attempted, status, body)
			}
			if tc.ok && (status != 200 || decision.Outcome != orderguard.ResponseAccepted) {
				t.Fatalf("204 not accepted: HTTP %d %+v %s", status, decision, body)
			}
			if !tc.ok && (status == 200 || decision.Outcome == orderguard.ResponseAccepted) {
				t.Fatalf("409 accepted as cancelled: HTTP %d %+v %s", status, decision, body)
			}
		})
	}
	// An expired dependent-cancel input never reaches the wire.
	h := newTossStopHarness(t, regular, n6Calendar{})
	cmd := h.registeredCancel("toss-cancel-late", regular.Add(time.Minute).Unix())
	h.clock.set(regular.Add(2 * time.Minute))
	h.request(cmd.Purpose, cmd)
	if len(h.mutations()) != 0 {
		t.Fatalf("expired cancel sent %v", h.mutations())
	}
}

func tossConditionalRow(id, state, legState, triggered string, extra string) string {
	trig := "null"
	if triggered != "" {
		trig = `"` + triggered + `"`
	}
	return `{"conditionalOrderId":"` + id + `","type":"SINGLE","status":"` + state + `","symbol":"005930","market":"KR","quantity":"10","orderType":"LIMIT",` +
		`"expireDate":"2026-12-11","first":{"type":"STOP","status":"` + legState + `","orderSide":"SELL","triggerPrice":"69000","orderPrice":"68900","triggeredOrderId":` + trig + `}` + extra +
		`,"createdAt":"2026-12-11T09:10:00+09:00"}`
}

func tossConditionalPage(rows ...string) string {
	return `{"result":{"conditionalOrders":[` + strings.Join(rows, ",") + `],"hasNext":false,"nextCursor":null}}`
}

func tossOrderRow(id, state string, filled int) string {
	amount := "0"
	if filled > 0 {
		amount = "690000"
	}
	return `{"orderId":"` + id + `","symbol":"005930","side":"SELL","orderType":"LIMIT","status":"` + state + `","price":"68900","quantity":"10",` +
		`"currency":"KRW","orderedAt":"2026-12-11T09:30:00+09:00","execution":{"filledQuantity":"` + strconvItoa(filled) + `","filledAmount":"` + amount + `"}}`
}

func strconvItoa(n int) string { return string(rune('0'+n/10)) + string(rune('0'+n%10)) }

func TestTossKRStopPreflightProvesOnlyAWatchingSingleSellStop(t *testing.T) {
	regular := kstInstant(t, "2026-12-11 10:00:00")
	h := newTossStopHarness(t, regular, n6Calendar{})
	preflight := func(page string) (int, string) {
		h.mu.Lock()
		h.lists["/api/v1/conditional-orders?OPEN"] = page
		h.mu.Unlock()
		return h.request("preflight", stopCommand{Scope: tossStopScopeFixture, OrderNo: "CO-1", Venue: "KRX"})
	}
	status, body := preflight(tossConditionalPage(tossConditionalRow("CO-1", "WATCHING", "WATCHING", "", "")))
	var proof struct {
		Stop        stopOrder `json:"stop"`
		PossibleQty uint64    `json:"possible_qty"`
		Side        string    `json:"side"`
	}
	_ = json.Unmarshal([]byte(body), &proof)
	if status != 200 || proof.Stop.OrderNo != "CO-1" || proof.Stop.Venue != "KRX" || proof.Stop.TriggerPrice != 69000 ||
		proof.Stop.LimitPrice != 68900 || proof.Stop.Ordered != 10 || proof.PossibleQty != 10 || proof.Side != "SELL" {
		t.Fatalf("preflight %d %s", status, body)
	}
	for name, page := range map[string]string{
		"triggered":   tossConditionalPage(tossConditionalRow("CO-1", "ORDERED", "ORDERED", "ORD-9", "")),
		"paused":      tossConditionalPage(tossConditionalRow("CO-1", "PAUSED", "PAUSED", "", "")),
		"other id":    tossConditionalPage(tossConditionalRow("CO-2", "WATCHING", "WATCHING", "", "")),
		"buy leg":     strings.Replace(tossConditionalPage(tossConditionalRow("CO-1", "WATCHING", "WATCHING", "", "")), `"SELL"`, `"BUY"`, 1),
		"profit rate": strings.Replace(tossConditionalPage(tossConditionalRow("CO-1", "WATCHING", "WATCHING", "", "")), `"STOP"`, `"PROFIT_RATE"`, 1),
		"us row":      strings.Replace(tossConditionalPage(tossConditionalRow("CO-1", "WATCHING", "WATCHING", "", "")), `"KR"`, `"US"`, 1),
		"two legs": tossConditionalPage(tossConditionalRow("CO-1", "WATCHING", "WATCHING", "",
			`,"second":{"type":"STOP","status":"WATCHING","orderSide":"SELL","triggerPrice":"60000","orderPrice":"59900","triggeredOrderId":null}`)),
	} {
		if status, body = preflight(page); status != 422 {
			t.Fatalf("%s authorized as a stop: %d %s", name, status, body)
		}
	}
	// The scope account must be the configured Toss account.
	other := strings.Replace(tossStopScopeFixture, "TEST-ACCT", "OTHER-ACCT", 1)
	if status, _ = h.request("preflight", stopCommand{Scope: other, OrderNo: "CO-1", Venue: "KRX"}); status == 200 {
		t.Fatal("foreign account scope accepted")
	}
}

func TestTossKRStopSessionEndpointIsRegularOnly(t *testing.T) {
	for at, open := range map[string]bool{"2026-12-11 10:00:00": true, "2026-12-11 08:30:00": false, "2026-12-11 15:25:00": false, "2026-12-11 16:30:00": false} {
		h := newTossStopHarness(t, kstInstant(t, at), n6Calendar{})
		status, body := h.request("stop_session", stopCommand{Scope: tossStopScopeFixture, Venue: "KRX"})
		var decoded map[string]any
		_ = json.Unmarshal([]byte(body), &decoded)
		if status != 200 || (decoded["session_end_utc"] != nil) != open {
			t.Fatalf("%s: %d %s", at, status, body)
		}
	}
	h := newTossStopHarness(t, kstInstant(t, "2026-12-11 10:00:00"), n6Calendar{})
	if status, _ := h.request("stop_session", stopCommand{Scope: tossStopScopeFixture, Venue: "NXT"}); status != 422 {
		t.Fatalf("NXT accepted as a toss stop venue: %d", status)
	}
}

func tossObservation(t *testing.T, cmd stopCommand, receipt string, pages ...stopEvidencePage) stopObservation {
	t.Helper()
	contract, err := readStopContract()
	if err != nil {
		t.Fatal(err)
	}
	scope, err := parseStopScope(cmd.Scope)
	if err != nil {
		t.Fatal(err)
	}
	evidence := stopEvidence{Scope: cmd.Scope, QueryVenue: "KRX", Complete: true}
	for _, p := range pages {
		evidence.Pages = append(evidence.Pages, preserveStopFixture(t, contract, p.profile, p.raw))
	}
	return assembleStopObservation(contract, scope, stopRecord{Command: cmd, Attempted: true, Receipt: json.RawMessage(receipt)}, evidence)
}

type stopEvidencePage struct{ profile, raw string }

func tossReceipt(id string) string {
	return `{"order_response":{"version":1,"outcome":"accepted","reason":"broker_identifier_received","order_id":"` + id + `","received_order_id_valid":true}}`
}

func tossCancelCmd(order uint64) stopCommand {
	return stopCommand{Scope: tossStopScopeFixture, OperationID: "recon", Purpose: orderguard.DependentStopCancel, Symbol: "005930",
		TradingDate: "20261211", Stop: &stopOrder{OrderNo: "CO-1", Venue: "KRX", Ordered: order, TriggerPrice: 69000, LimitPrice: 68900}}
}

func TestTossKRStopObservationUntriggeredStates(t *testing.T) {
	cmd := tossCancelCmd(10)
	live := tossObservation(t, cmd, tossReceipt("CO-1"), stopEvidencePage{"toss_conditional", tossConditionalPage(tossConditionalRow("CO-1", "WATCHING", "WATCHING", "", ""))})
	if live.Decision.Status == "confirmed" && live.Decision.OrderState == "cancelled" || live.Input.State != "live" {
		t.Fatalf("a watching stop was treated as cancelled: %+v", live.Decision)
	}
	cancelled := tossObservation(t, cmd, tossReceipt("CO-1"), stopEvidencePage{"toss_conditional", tossConditionalPage(tossConditionalRow("CO-1", "EXPIRED", "CANCELED", "", ""))})
	if cancelled.Decision.Status != "confirmed" || cancelled.Decision.OrderState != "cancelled" || !cancelled.ChildrenComplete ||
		cancelled.CancelledQty == nil || *cancelled.CancelledQty != 10 || cancelled.FilledQty == nil || *cancelled.FilledQty != 0 || cancelled.ChildOrderNo != nil {
		t.Fatalf("untriggered cancel not confirmed: %+v", cancelled)
	}
	// A different order number or an absent row never confirms anything.
	missing := tossObservation(t, cmd, tossReceipt("CO-1"), stopEvidencePage{"toss_conditional", tossConditionalPage()})
	if missing.Decision.Status == "confirmed" {
		t.Fatalf("missing row confirmed: %+v", missing.Decision)
	}
	// A ledger placement is verified against the registered prices and quantity.
	place := stopCommand{Scope: tossStopScopeFixture, OperationID: "place", Purpose: orderguard.DecisionInput, Symbol: "005930",
		TradingDate: "20261211", Venue: "KRX", Side: "SELL", Quantity: 10, TriggerPrice: 69000, LimitPrice: 68900}
	if got := tossObservation(t, place, tossReceipt("CO-1"), stopEvidencePage{"toss_conditional", tossConditionalPage(tossConditionalRow("CO-1", "WATCHING", "WATCHING", "", ""))}); got.Decision.Status != "confirmed" || got.Decision.OrderState != "live" {
		t.Fatalf("placement not confirmed: %+v", got.Decision)
	}
	place.TriggerPrice = 69100
	if got := tossObservation(t, place, tossReceipt("CO-1"), stopEvidencePage{"toss_conditional", tossConditionalPage(tossConditionalRow("CO-1", "WATCHING", "WATCHING", "", ""))}); got.Decision.Status == "confirmed" {
		t.Fatalf("price drift confirmed: %+v", got.Decision)
	}
}

// Cancelling the conditional order never cancels the already triggered child.
func TestTossKRStopObservationTriggeredChildOrderMustBeReconciled(t *testing.T) {
	cmd := tossCancelCmd(10)
	// The group is closed/cancelled on the conditional side, but a child exists.
	group := tossConditionalPage(tossConditionalRow("CO-1", "COMPLETED", "CANCELED", "ORD-9", ""))
	for name, tc := range map[string]struct {
		orders string
		state  string
		status string
	}{
		"child pending":        {tossOrderRow("ORD-9", "PENDING", 0), "live", "unresolved"},
		"child partial":        {tossOrderRow("ORD-9", "PARTIAL_FILLED", 4), "live", "unresolved"},
		"child cancel pending": {tossOrderRow("ORD-9", "PENDING_CANCEL", 0), "live", "unresolved"},
		"child rejected":       {tossOrderRow("ORD-9", "REJECTED", 0), "", "unresolved"},
		"child absent":         {tossOrderRow("ORD-OTHER", "CANCELED", 0), "", "unresolved"},
	} {
		got := tossObservation(t, cmd, tossReceipt("CO-1"), stopEvidencePage{"toss_conditional", group}, stopEvidencePage{"toss_orders", `{"result":{"orders":[` + tc.orders + `],"hasNext":false,"nextCursor":null}}`})
		if got.Decision.Status != tc.status || got.Decision.OrderState == "cancelled" || got.Input.State != tc.state || got.Input.CancelConfirmed {
			t.Fatalf("%s: %+v input=%+v", name, got.Decision, got.Input)
		}
	}
	// No order list read at all: the child cannot be proven, so nothing is cancelled.
	noOrders := tossObservation(t, cmd, tossReceipt("CO-1"), stopEvidencePage{"toss_conditional", group})
	if noOrders.ChildrenComplete || noOrders.Decision.Status == "confirmed" || noOrders.Decision.OrderState == "cancelled" {
		t.Fatalf("triggered stop without child evidence: %+v", noOrders)
	}
	filled := tossObservation(t, cmd, tossReceipt("CO-1"), stopEvidencePage{"toss_conditional", group},
		stopEvidencePage{"toss_orders", `{"result":{"orders":[` + tossOrderRow("ORD-9", "FILLED", 10) + `],"hasNext":false,"nextCursor":null}}`})
	if filled.Decision.Status != "confirmed" || filled.Decision.OrderState != "filled" || !filled.ChildrenComplete ||
		filled.ChildOrderNo == nil || *filled.ChildOrderNo != "ORD-9" || filled.OrderNo != "ORD-9" ||
		filled.FilledQty == nil || *filled.FilledQty != 10 || filled.CumulativeAmount == nil || *filled.CumulativeAmount != 690000 {
		t.Fatalf("filled child: %+v", filled)
	}
	cancelledChild := tossObservation(t, cmd, tossReceipt("CO-1"), stopEvidencePage{"toss_conditional", group},
		stopEvidencePage{"toss_orders", `{"result":{"orders":[` + tossOrderRow("ORD-9", "CANCELED", 4) + `],"hasNext":false,"nextCursor":null}}`})
	if cancelledChild.Decision.Status != "confirmed" || cancelledChild.Decision.OrderState != "cancelled" ||
		cancelledChild.CancelledQty == nil || *cancelledChild.CancelledQty != 6 || *cancelledChild.FilledQty != 4 {
		t.Fatalf("cancelled child: %+v", cancelledChild)
	}
}

// The reconcile endpoint reads the order list only when a conditional row names
// a triggered child, and keeps the cancel unresolved while that child is live.
func TestTossKRStopReconcileReadsTriggeredChildOrders(t *testing.T) {
	regular := kstInstant(t, "2026-12-11 10:00:00")
	run := func(group, orders string) (map[string]any, []string) {
		h := newTossStopHarness(t, regular, n6Calendar{})
		cmd := h.registeredCancel("recon-"+strings.ReplaceAll(group[:20], `"`, ""), regular.Add(time.Minute).Unix())
		h.mu.Lock()
		h.lists["/api/v1/conditional-orders?CLOSED"] = group
		h.lists["/api/v1/orders?OPEN"] = orders
		h.mu.Unlock()
		if err := h.ledger.change(cmd.OperationID, func(r *stopRecord) error {
			r.Attempted, r.Receipt = true, json.RawMessage(tossReceipt("CO-1"))
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		status, body := h.request("reconcile", stopCommand{Scope: cmd.Scope, OperationID: cmd.OperationID})
		if status != 200 {
			t.Fatalf("reconcile HTTP %d %s", status, body)
		}
		var decoded map[string]any
		_ = json.Unmarshal([]byte(body), &decoded)
		calls, _ := h.wire()
		return decoded, calls
	}
	has := func(calls []string, want string) bool {
		for _, call := range calls {
			if call == want {
				return true
			}
		}
		return false
	}
	body, calls := run(tossConditionalPage(tossConditionalRow("CO-1", "EXPIRED", "CANCELED", "", "")), "")
	decision, _ := body["decision"].(map[string]any)
	if decision["status"] != "confirmed" || decision["order_state"] != "cancelled" || !has(calls, "GET /api/v1/conditional-orders?CLOSED") || has(calls, "GET /api/v1/orders?OPEN") {
		t.Fatalf("untriggered reconcile: %v calls=%v", body, calls)
	}
	body, calls = run(tossConditionalPage(tossConditionalRow("CO-1", "COMPLETED", "CANCELED", "ORD-9", "")),
		`{"result":{"orders":[`+tossOrderRow("ORD-9", "PENDING", 0)+`],"hasNext":false,"nextCursor":null}}`)
	decision, _ = body["decision"].(map[string]any)
	if decision["order_state"] == "cancelled" || decision["status"] == "confirmed" || !has(calls, "GET /api/v1/orders?OPEN") || !has(calls, "GET /api/v1/orders?CLOSED") || body["children_complete"] != true {
		t.Fatalf("triggered reconcile: %v calls=%v", body, calls)
	}
}

func TestTossKRStopRestoreSendsStopOnlyInKRXRegularSession(t *testing.T) {
	for _, tc := range []struct {
		name, at string
		sent     bool
	}{{"regular", "2026-12-11 10:00:00", true}, {"after", "2026-12-11 16:30:00", false}, {"premarket", "2026-12-11 08:30:00", false}} {
		t.Run(tc.name, func(t *testing.T) {
			h := newTossStopHarness(t, kstInstant(t, tc.at), n6Calendar{})
			future := h.clock.Wall().Add(time.Minute).Unix()
			qty, zero := uint64(10), uint64(0)
			stop := &stopOrder{OrderNo: "CO-1", Venue: "KRX", Ordered: 10, TriggerPrice: 69000, LimitPrice: 68900}
			base := func(id, purpose string) stopCommand {
				return stopCommand{Scope: tossStopScopeFixture, OperationID: id, Purpose: purpose, Symbol: "005930", TradingDate: "20261211"}
			}
			parent := base("dep-r", orderguard.DependentStopCancel)
			parent.Stop, parent.InputEnd = stop, &future
			obs := stopObservation{Decision: reconcile.Decision{Status: "confirmed"}, OrderNo: "CO-1", ChildrenComplete: true,
				FilledQty: &zero, CancelledQty: &qty, Revision: 1}
			exit := base("exit-r", orderguard.DecisionInput)
			exit.OwnerAck = &stopOwnerAck{OrderNo: "CO-1", CancelledQuantity: &qty, OwnerAccountingRevision: 1}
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
				"KRX", "SELL", qty, 69000, 68900, 1
			if err := h.ledger.write(stopRecord{Command: restore}); err != nil {
				t.Fatal(err)
			}
			status, body := h.request(restore.Purpose, restore)
			_, posts := h.wire()
			if tc.sent {
				if status != 200 || len(posts) != 1 || posts[0]["type"] != "SINGLE" {
					t.Fatalf("restore HTTP %d posts=%v %s", status, posts, body)
				}
				return
			}
			if len(h.mutations()) != 0 || strings.Contains(body, `"sent":true`) || !strings.Contains(body, tossStopRegularOnly) {
				t.Fatalf("restore outside regular sent or lacked the message: HTTP %d %s", status, body)
			}
		})
	}
}

func TestTossStopOrderIDsAreOpaqueAndLegacyNumbersKeepZeroTrimming(t *testing.T) {
	if !realStopOrderFor("toss", "gaZIG-dYMWil8AAXyPmlRg") || realStopOrderFor("toss", "") || realStopOrderFor("toss", "a b") ||
		realStopOrderFor("toss", strings.Repeat("a", 65)) || !realStopOrderFor("toss", strings.Repeat("a", 64)) {
		t.Fatal("toss order id shape")
	}
	if sameStopOrderFor("toss", "0abc", "abc") || !sameStopOrderFor("toss", "abc", "abc") {
		t.Fatal("toss ids must compare exactly")
	}
	if !sameStopOrderFor("kiwoom", "0000123", "123") || !sameStopOrderFor("kis", "0000123", "123") || realStopOrderFor("kiwoom", "abc") {
		t.Fatal("kis/kiwoom numeric comparison changed")
	}
}

func TestTossStopRequiresPositiveSellStopAndLimit(t *testing.T) {
	h := newTossStopHarness(t, kstInstant(t, "2026-12-11 10:00:00"), n6Calendar{})
	ctx := h.app.AcquireCtx(&fasthttp.RequestCtx{})
	defer h.app.ReleaseCtx(ctx)
	base := brokerOrderExecuteRequest{StockCode: "005930", Action: "SELL", OrderType: "limit", Price: 68900, StopPrice: 69000, Quantity: 10, IsBrokerStop: true}
	for name, mutate := range map[string]func(*brokerOrderExecuteRequest){
		"buy": func(r *brokerOrderExecuteRequest) { r.Action = "BUY" }, "no stop": func(r *brokerOrderExecuteRequest) { r.StopPrice = 0 },
		"no limit": func(r *brokerOrderExecuteRequest) { r.Price = 0 }, "no qty": func(r *brokerOrderExecuteRequest) { r.Quantity = 0 },
		"nxt": func(r *brokerOrderExecuteRequest) { r.Venue = "NXT" },
	} {
		req := base
		mutate(&req)
		if _, err := executeTossConditionalStop(ctx, h.d, "prod", "kr", "", "2026-12-11", req); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
	if len(h.mutations()) != 0 {
		t.Fatalf("invalid stops reached the wire: %v", h.mutations())
	}
}

// B2: Toss ORDERING ("조건 충족 — 주문 생성 진행 중") or leg ORDERED without a
// triggeredOrderId yet MUST stay unresolved with ChildrenComplete=false, NEVER
// confirmed as an untriggered live stop with filled=0.
func TestTossStopOrderingWithoutTriggeredChildStaysUnresolved(t *testing.T) {
	place := stopCommand{
		Scope: tossStopScopeFixture, OperationID: "op-ordering", Purpose: orderguard.DecisionInput,
		Symbol: "005930", TradingDate: "20261211", Venue: "KRX", Side: "SELL",
		Quantity: 10, TriggerPrice: 69000, LimitPrice: 68900,
	}
	for name, tc := range map[string]struct{ state, legState string }{
		"group_ordering": {"ORDERING", "ORDERING"},
		"leg_ordering":   {"WATCHING", "ORDERING"},
		"leg_ordered":    {"WATCHING", "ORDERED"},
	} {
		t.Run(name, func(t *testing.T) {
			obs := tossObservation(t, place, tossReceipt("CO-1"),
				stopEvidencePage{"toss_conditional", tossConditionalPage(tossConditionalRow("CO-1", tc.state, tc.legState, "", ""))})
			if obs.ChildrenComplete || obs.Decision.Status == "confirmed" || obs.Input.State == "live" {
				t.Fatalf("%s must remain unresolved with ChildrenComplete=false: obs=%+v", name, obs)
			}
		})
	}
}
