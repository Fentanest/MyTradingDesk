package handlers

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/fentanest/mytradingdesk/order-guard-go/reconcile"
	"github.com/koreainvestment/open-trading-api/api-gateway-go/ussession"
	"github.com/valyala/fasthttp"
)

// toss/us (WTS #13-3) reuses the toss/kr conditional-order adapter: only the market
// inputs differ (USD at 4 decimals, US trading day, every open US session).

func tossUSScope(date string) string {
	return `["fixture","job","toss","prod","TEST-ACCT","AAPL","` + date + `","us"]`
}

func newTossUSStopHarness(t *testing.T, at time.Time, calendar LiveCalendarReader) (*tossStopHarness, string, string) {
	t.Helper()
	h := newTossStopHarness(t, at, calendar)
	RegisterOverseasStockOrderGenerated(h.app.Group("/api/overseas-stock/order"), h.d)
	date := ussession.At(at).TradingDate
	return h, tossUSScope(strings.ReplaceAll(date, "-", "")), date
}

func (h *tossStopHarness) usInitialStop(scope, date, id string, end int64) stopCommand {
	h.t.Helper()
	cmd := stopCommand{Scope: scope, OperationID: id, Purpose: orderguard.DecisionInput, Symbol: "AAPL",
		TradingDate: strings.ReplaceAll(date, "-", ""), Venue: "NAS", Side: "SELL", Quantity: 5, TriggerPrice: 2_100_500, LimitPrice: 2_099_500, InputEnd: &end}
	if err := h.ledger.register(cmd, h.clock.Wall()); err != nil {
		h.t.Fatal(err)
	}
	return cmd
}

func tossUSRow(id, state, legState, triggered string) string {
	row := tossConditionalRow(id, state, legState, triggered, "")
	row = strings.Replace(row, `"005930"`, `"AAPL"`, 1)
	row = strings.Replace(row, `"KR"`, `"US"`, 1)
	row = strings.Replace(row, `"quantity":"10"`, `"quantity":"5"`, 1)
	row = strings.Replace(row, `"triggerPrice":"69000"`, `"triggerPrice":"210.05"`, 1)
	return strings.Replace(row, `"orderPrice":"68900"`, `"orderPrice":"209.95"`, 1)
}

func tossUSOrderRow(id, state string, filled int) string {
	row := tossOrderRow(id, state, filled)
	row = strings.Replace(row, `"005930"`, `"AAPL"`, 1)
	row = strings.Replace(row, `"price":"68900","quantity":"10"`, `"price":"209.95","quantity":"5"`, 1)
	row = strings.Replace(row, `"currency":"KRW"`, `"currency":"USD"`, 1)
	return strings.Replace(row, `"filledAmount":"690000"`, `"filledAmount":"1049.75"`, 1)
}

func TestTossUSStopTradingDateFollowsTheUSSession(t *testing.T) {
	us := stopScope{Provider: "toss", Market: "us"}
	for _, tc := range []struct{ et, want string }{
		{"2026-12-10 11:00:00", "20261210"},
		{"2026-12-10 19:59:59", "20261210"},
		{"2026-12-10 20:00:00", "20261211"}, // daytime session belongs to the next trading day
		{"2026-12-10 23:59:59", "20261211"},
		{"2026-12-11 00:00:00", "20261211"},
	} {
		if got := stopTradingDate(us, etInstant(t, tc.et)); got != tc.want {
			t.Fatalf("%s -> %s want %s", tc.et, got, tc.want)
		}
	}
	if _, err := parseStopScope(tossUSScope("20261210")); err != nil {
		t.Fatal(err)
	}
}

func TestTossUSStopSignedInitialStopOpensEverySessionAndNothingElse(t *testing.T) {
	for name, at := range map[string]string{"daytime": "2026-12-10 22:00:00", "premarket": "2026-12-10 08:00:00",
		"regular": "2026-12-10 11:00:00", "after": "2026-12-10 17:00:00"} {
		t.Run(name, func(t *testing.T) {
			now := etInstant(t, at)
			h, scope, date := newTossUSStopHarness(t, now, n6Calendar{})
			cmd := h.usInitialStop(scope, date, "toss-us-"+name, now.Add(time.Minute).Unix())
			status, body := h.request(cmd.Purpose, cmd)
			_, posts := h.wire()
			record, _ := h.ledger.read(cmd.OperationID)
			if status != 200 || len(posts) != 1 || !record.Attempted {
				t.Fatalf("HTTP %d posts=%d %s", status, len(posts), body)
			}
			first, _ := posts[0]["first"].(map[string]any)
			if posts[0]["symbol"] != "AAPL" || posts[0]["type"] != "SINGLE" || posts[0]["orderType"] != "LIMIT" ||
				posts[0]["quantity"] != "5" || posts[0]["expireDate"] != date || first["orderSide"] != "SELL" ||
				first["triggerPrice"] != "210.05" || first["orderPrice"] != "209.95" || len(first) != 3 {
				t.Fatalf("conditional order wire: %v", posts[0])
			}
			if _, _ = h.request(cmd.Purpose, cmd); len(h.mutations()) != 1 {
				t.Fatalf("replay re-sent: %v", h.mutations())
			}
		})
	}
	for name, tc := range map[string]struct {
		at       string
		calendar LiveCalendarReader
	}{
		"weekend":       {"2026-12-12 11:00:00", n6Calendar{}},
		"holiday":       {"2026-12-10 11:00:00", n6Calendar{state: map[string]string{"regular": "KnownClosed"}}},
		"calendar gone": {"2026-12-10 11:00:00", n6Calendar{state: map[string]string{"regular": "Unknown"}}},
		// O1: early-close day (Black Friday 2026-11-27, after closes 17:00 ET) at 17:30 ET must fail closed.
		"after early close": {
			"2026-11-27 17:30:00",
			hotfixBSpecialEntry("us", "regular", "20261127", []boundaryWindow{
				{WindowCode: "premarket", Start: "04:00:00", End: "09:30:00"},
				{WindowCode: "regular", Start: "09:30:00", End: "13:00:00"},
				{WindowCode: "after", Start: "13:00:00", End: "17:00:00"},
			}, nil),
		},
	} {
		t.Run(name, func(t *testing.T) {
			now := etInstant(t, tc.at)
			h, scope, date := newTossUSStopHarness(t, now, tc.calendar)
			cmd := h.usInitialStop(scope, date, "closed-"+name, now.Add(time.Minute).Unix())
			status, body := h.request(cmd.Purpose, cmd)
			record, _ := h.ledger.read(cmd.OperationID)
			if len(h.mutations()) != 0 || record.Attempted || strings.Contains(body, `"sent":true`) ||
				!strings.Contains(body, "order_session_unavailable") {
				t.Fatalf("HTTP %d sends=%v attempted=%v %s", status, h.mutations(), record.Attempted, body)
			}
		})
	}
}

// The window kind "STOP" is US-wide for toss only; KR toss, Kiwoom and unknown
// phases keep their narrower rules.
func TestTossUSStopWindowKindOpensOnlyTossTradingPhases(t *testing.T) {
	for _, phase := range []string{"daytime", "premarket", "regular", "after"} {
		if !orderWindowPhaseAllowed("toss", "us", "regular", "", "STOP", phase) {
			t.Fatalf("toss us STOP closed in %s", phase)
		}
	}
	for _, phase := range []string{"closed", "", "overnight"} {
		if orderWindowPhaseAllowed("toss", "us", "regular", "", "STOP", phase) {
			t.Fatalf("toss us STOP opened in %q", phase)
		}
	}
	if orderWindowPhaseAllowed("kiwoom", "us", "regular", "", "STOP", "regular") ||
		orderWindowPhaseAllowed("kiwoom", "us", "regular", "", "34", "premarket") || !orderWindowPhaseAllowed("kiwoom", "us", "regular", "", "34", "regular") ||
		orderWindowPhaseAllowed("toss", "kr", "krx", "KRX", "STOP", "pre") {
		t.Fatal("other provider/market stop windows changed")
	}
}

func TestTossUSStopPrepareBuildsConditionalOrderAndRejectsEverythingElse(t *testing.T) {
	h, _, _ := newTossUSStopHarness(t, etInstant(t, "2026-12-10 11:00:00"), n6Calendar{})
	ctx := h.app.AcquireCtx(&fasthttp.RequestCtx{})
	defer h.app.ReleaseCtx(ctx)
	raw := func(mod func(map[string]any)) map[string]any {
		r := usStopRaw(mod)
		delete(r, "session")
		return r
	}
	call, err := prepareOverseasCall(ctx, "toss", "order", raw(nil))
	if err != nil || call.TossStop == nil || call.HTTPMethod != "POST" || call.Resource != "/api/v1/conditional-orders" || call.Session != "STOP" ||
		call.TossStop.Trigger != "210.05" || call.TossStop.Limit != "209.95" || call.TossStop.Quantity != 5 || call.TossStop.Venue != "NAS" {
		t.Fatalf("prepare: %+v %v", call, err)
	}
	for name, mod := range map[string]func(map[string]any){
		"buy":       func(r map[string]any) { r["ord_dv"] = "buy" },
		"no limit":  func(r map[string]any) { r["OVRS_ORD_UNPR"] = "0" },
		"fraction":  func(r map[string]any) { r["ORD_QTY"] = "1.5" },
		"no stop":   func(r map[string]any) { r["stop_price"] = "abc" },
		"bad venue": func(r map[string]any) { r["OVRS_EXCG_CD"] = "KRX" },
	} {
		if _, err := prepareOverseasCall(ctx, "toss", "order", raw(mod)); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
	if _, err := prepareOverseasCall(ctx, "toss", "revise-cancel", raw(func(r map[string]any) { r["RVSE_CNCL_DVSN_CD"] = "01"; r["ORGN_ODNO"] = "x" })); err == nil {
		t.Fatal("stop modify accepted")
	}
}

func TestTossUSStopDependentCancelDeletesConditionalOrder(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		ok     bool
	}{{"204", 204, true}, {"409", 409, false}} {
		t.Run(tc.name, func(t *testing.T) {
			regular := etInstant(t, "2026-12-10 11:00:00")
			h, scope, date := newTossUSStopHarness(t, regular, n6Calendar{})
			h.deleteStatus = tc.status
			order := stopOrder{OrderNo: "CO-1", Venue: "NAS", Ordered: 5, TriggerPrice: 2_100_500, LimitPrice: 2_099_500}
			ref, err := h.ledger.evidence(stopPreflightEvidence{
				Proof: stopPreflight{Scope: scope, Stop: order, Complete: true, PossibleQty: 5},
				Query: stopEvidence{Scope: scope, Complete: true},
			})
			if err != nil {
				t.Fatal(err)
			}
			end := regular.Add(time.Minute).Unix()
			cmd := stopCommand{Scope: scope, OperationID: "us-cancel-" + tc.name, Purpose: orderguard.DependentStopCancel,
				Symbol: "AAPL", TradingDate: strings.ReplaceAll(date, "-", ""), Stop: &order, EvidenceRef: ref, InputEnd: &end}
			if err := h.ledger.register(cmd, regular); err != nil {
				t.Fatal(err)
			}
			status, body := h.request(cmd.Purpose, cmd)
			record, _ := h.ledger.read(cmd.OperationID)
			decision := stopReceiptDecision(record.Receipt)
			if got := h.mutations(); len(got) != 1 || got[0] != "DELETE /api/v1/conditional-orders/CO-1" || !record.Attempted {
				t.Fatalf("cancel wire %v attempted=%v HTTP %d %s", got, record.Attempted, status, body)
			}
			if tc.ok != (status == 200 && decision.Outcome == orderguard.ResponseAccepted) {
				t.Fatalf("HTTP %d %+v %s", status, decision, body)
			}
		})
	}
}

func TestTossUSStopPreflightBindsMarketAndConfirmedExchange(t *testing.T) {
	regular := etInstant(t, "2026-12-10 11:00:00")
	h, scope, _ := newTossUSStopHarness(t, regular, n6Calendar{})
	preflight := func(page, venue string) (int, string) {
		h.mu.Lock()
		h.lists["/api/v1/conditional-orders?OPEN"] = page
		h.mu.Unlock()
		return h.request("preflight", stopCommand{Scope: scope, OrderNo: "CO-1", Venue: venue})
	}
	status, body := preflight(tossConditionalPage(tossUSRow("CO-1", "WATCHING", "WATCHING", "")), "NYS")
	var proof struct {
		Stop        stopOrder `json:"stop"`
		PossibleQty uint64    `json:"possible_qty"`
	}
	_ = json.Unmarshal([]byte(body), &proof)
	if status != 200 || proof.Stop.Venue != "NYS" || proof.Stop.TriggerPrice != 2_100_500 || proof.Stop.LimitPrice != 2_099_500 ||
		proof.Stop.Ordered != 5 || proof.PossibleQty != 5 {
		t.Fatalf("preflight %d %s", status, body)
	}
	for name, tc := range map[string]struct{ page, venue string }{
		"kr row":    {strings.Replace(tossConditionalPage(tossUSRow("CO-1", "WATCHING", "WATCHING", "")), `"US"`, `"KR"`, 1), "NAS"},
		"triggered": {tossConditionalPage(tossUSRow("CO-1", "ORDERED", "ORDERED", "ORD-9")), "NAS"},
		"krx venue": {tossConditionalPage(tossUSRow("CO-1", "WATCHING", "WATCHING", "")), "KRX"},
		"no venue":  {tossConditionalPage(tossUSRow("CO-1", "WATCHING", "WATCHING", "")), ""},
	} {
		if status, body = preflight(tc.page, tc.venue); status == 200 {
			t.Fatalf("%s authorized as a stop: %s", name, body)
		}
	}
}

func TestTossUSStopSessionEndpointOpensEveryTradingSession(t *testing.T) {
	for at, open := range map[string]bool{"2026-12-10 22:00:00": true, "2026-12-10 08:00:00": true, "2026-12-10 11:00:00": true,
		"2026-12-10 17:00:00": true, "2026-12-12 11:00:00": false} {
		h, scope, _ := newTossUSStopHarness(t, etInstant(t, at), n6Calendar{})
		status, body := h.request("stop_session", stopCommand{Scope: scope, Venue: "NAS"})
		var decoded map[string]any
		_ = json.Unmarshal([]byte(body), &decoded)
		if status != 200 || (decoded["session_end_utc"] != nil) != open {
			t.Fatalf("%s: %d %s", at, status, body)
		}
	}
}

func tossUSObservation(t *testing.T, cmd stopCommand, pages ...stopEvidencePage) stopObservation {
	t.Helper()
	contract, err := readStopContract()
	if err != nil {
		t.Fatal(err)
	}
	scope, err := parseStopScope(cmd.Scope)
	if err != nil {
		t.Fatal(err)
	}
	evidence := stopEvidence{Scope: cmd.Scope, QueryVenue: "NAS", Complete: true}
	for _, p := range pages {
		evidence.Pages = append(evidence.Pages, preserveStopFixture(t, contract, p.profile, p.raw))
	}
	return assembleStopObservation(contract, scope, stopRecord{Command: cmd, Attempted: true, Receipt: json.RawMessage(tossReceipt("CO-1"))}, evidence)
}

// A fired conditional order is decided only by its child order (toss_orders).
func TestTossUSStopObservationReconcilesTriggeredChildOrder(t *testing.T) {
	cmd := stopCommand{Scope: tossUSScope("20261210"), OperationID: "recon", Purpose: orderguard.DependentStopCancel, Symbol: "AAPL",
		TradingDate: "20261210", Stop: &stopOrder{OrderNo: "CO-1", Venue: "NAS", Ordered: 5, TriggerPrice: 2_100_500, LimitPrice: 2_099_500}}
	conditional := stopEvidencePage{"toss_conditional", tossConditionalPage(tossUSRow("CO-1", "WATCHING", "WATCHING", ""))}
	if got := tossUSObservation(t, cmd, conditional); got.Input.State != "live" || got.Decision.OrderState == "cancelled" {
		t.Fatalf("watching us stop: %+v", got)
	}
	krRow := strings.Replace(tossConditionalPage(tossUSRow("CO-1", "WATCHING", "WATCHING", "")), `"US"`, `"KR"`, 1)
	if got := tossUSObservation(t, cmd, stopEvidencePage{"toss_conditional", krRow}); got.Decision.Status == "confirmed" {
		t.Fatalf("KR row confirmed a US stop: %+v", got.Decision)
	}
	group := stopEvidencePage{"toss_conditional", tossConditionalPage(tossUSRow("CO-1", "COMPLETED", "CANCELED", "ORD-9"))}
	orders := func(row string) stopEvidencePage {
		return stopEvidencePage{"toss_orders", `{"result":{"orders":[` + row + `],"hasNext":false,"nextCursor":null}}`}
	}
	if got := tossUSObservation(t, cmd, group); got.ChildrenComplete || got.Decision.OrderState == "cancelled" {
		t.Fatalf("triggered stop without child evidence: %+v", got)
	}
	for name, row := range map[string]string{"pending": tossUSOrderRow("ORD-9", "PENDING", 0), "partial": tossUSOrderRow("ORD-9", "PARTIAL_FILLED", 2)} {
		if got := tossUSObservation(t, cmd, group, orders(row)); got.Input.State != "live" || got.Input.CancelConfirmed || got.Decision.OrderState == "cancelled" {
			t.Fatalf("%s child: %+v input=%+v", name, got.Decision, got.Input)
		}
	}
	filled := tossUSObservation(t, cmd, group, orders(tossUSOrderRow("ORD-9", "FILLED", 5)))
	if filled.Decision.Status != "confirmed" || filled.Decision.OrderState != "filled" || filled.ChildOrderNo == nil || *filled.ChildOrderNo != "ORD-9" ||
		filled.FilledQty == nil || *filled.FilledQty != 5 || filled.CumulativeAmount == nil || *filled.CumulativeAmount != 10_497_500 {
		t.Fatalf("filled child: %+v", filled)
	}
	cancelled := tossUSObservation(t, cmd, group, orders(tossUSOrderRow("ORD-9", "CANCELED", 2)))
	if cancelled.Decision.Status != "confirmed" || cancelled.Decision.OrderState != "cancelled" ||
		cancelled.CancelledQty == nil || *cancelled.CancelledQty != 3 {
		t.Fatalf("cancelled child: %+v", cancelled)
	}
	// A placement is verified against the registered USD prices and share count.
	place := stopCommand{Scope: tossUSScope("20261210"), OperationID: "place", Purpose: orderguard.DecisionInput, Symbol: "AAPL",
		TradingDate: "20261210", Venue: "NAS", Side: "SELL", Quantity: 5, TriggerPrice: 2_100_500, LimitPrice: 2_099_500}
	if got := tossUSObservation(t, place, conditional); got.Decision.Status != "confirmed" || got.Decision.OrderState != "live" {
		t.Fatalf("placement not confirmed: %+v", got.Decision)
	}
	place.TriggerPrice = 2_100_600
	if got := tossUSObservation(t, place, conditional); got.Decision.Status == "confirmed" {
		t.Fatalf("price drift confirmed: %+v", got.Decision)
	}
}

func TestTossUSStopReconcileReadsTriggeredChildOrders(t *testing.T) {
	regular := etInstant(t, "2026-12-10 11:00:00")
	run := func(group, orders string) (map[string]any, []string) {
		h, scope, date := newTossUSStopHarness(t, regular, n6Calendar{})
		order := stopOrder{OrderNo: "CO-1", Venue: "NAS", Ordered: 5, TriggerPrice: 2_100_500, LimitPrice: 2_099_500}
		ref, err := h.ledger.evidence(stopPreflightEvidence{Proof: stopPreflight{Scope: scope, Stop: order, Complete: true, PossibleQty: 5},
			Query: stopEvidence{Scope: scope, Complete: true}})
		if err != nil {
			t.Fatal(err)
		}
		end := regular.Add(time.Minute).Unix()
		cmd := stopCommand{Scope: scope, OperationID: "recon-" + strings.ReplaceAll(group[:25], `"`, ""), Purpose: orderguard.DependentStopCancel,
			Symbol: "AAPL", TradingDate: strings.ReplaceAll(date, "-", ""), Stop: &order, EvidenceRef: ref, InputEnd: &end}
		if err := h.ledger.register(cmd, regular); err != nil {
			t.Fatal(err)
		}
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
	body, calls := run(tossConditionalPage(tossUSRow("CO-1", "EXPIRED", "CANCELED", "")), "")
	decision, _ := body["decision"].(map[string]any)
	if decision["status"] != "confirmed" || decision["order_state"] != "cancelled" || has(calls, "GET /api/v1/orders?OPEN") {
		t.Fatalf("untriggered reconcile: %v calls=%v", body, calls)
	}
	body, calls = run(tossConditionalPage(tossUSRow("CO-1", "COMPLETED", "CANCELED", "ORD-9")),
		`{"result":{"orders":[`+tossUSOrderRow("ORD-9", "PENDING", 0)+`],"hasNext":false,"nextCursor":null}}`)
	decision, _ = body["decision"].(map[string]any)
	if decision["order_state"] == "cancelled" || decision["status"] == "confirmed" || !has(calls, "GET /api/v1/orders?OPEN") || !has(calls, "GET /api/v1/orders?CLOSED") {
		t.Fatalf("triggered reconcile: %v calls=%v", body, calls)
	}
}

func TestTossUSStopRestoreSendsStopInEveryOpenSessionOnly(t *testing.T) {
	for _, tc := range []struct {
		name, at string
		sent     bool
	}{{"regular", "2026-12-10 11:00:00", true}, {"after", "2026-12-10 17:00:00", true}, {"premarket", "2026-12-10 08:00:00", true},
		{"daytime", "2026-12-10 22:00:00", true}, {"weekend", "2026-12-12 11:00:00", false}} {
		t.Run(tc.name, func(t *testing.T) {
			now := etInstant(t, tc.at)
			h, scope, date := newTossUSStopHarness(t, now, n6Calendar{})
			day := strings.ReplaceAll(date, "-", "")
			future := now.Add(time.Minute).Unix()
			qty, zero := uint64(5), uint64(0)
			stop := &stopOrder{OrderNo: "CO-1", Venue: "NAS", Ordered: 5, TriggerPrice: 2_100_500, LimitPrice: 2_099_500}
			base := func(id, purpose string) stopCommand {
				return stopCommand{Scope: scope, OperationID: id, Purpose: purpose, Symbol: "AAPL", TradingDate: day}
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
				"NAS", "SELL", qty, 2_100_500, 2_099_500, 1
			if err := h.ledger.write(stopRecord{Command: restore}); err != nil {
				t.Fatal(err)
			}
			status, body := h.request(restore.Purpose, restore)
			_, posts := h.wire()
			if tc.sent {
				first, _ := posts[0]["first"].(map[string]any)
				if status != 200 || len(posts) != 1 || posts[0]["expireDate"] != date || first["triggerPrice"] != "210.05" {
					t.Fatalf("restore HTTP %d posts=%v %s", status, posts, body)
				}
				return
			}
			if len(h.mutations()) != 0 || strings.Contains(body, `"sent":true`) {
				t.Fatalf("restore outside an open session sent: HTTP %d %s", status, body)
			}
		})
	}
}

func TestTossUSStopOrderingWithoutTriggeredChildStaysUnresolved(t *testing.T) {
	contract, err := readStopContract()
	if err != nil {
		t.Fatal(err)
	}
	scopeStr := tossUSScope("20261210")
	scope, err := parseStopScope(scopeStr)
	if err != nil {
		t.Fatal(err)
	}
	record := stopRecord{
		Command: stopCommand{
			Scope: scopeStr, OperationID: "op-us-ordering", Purpose: orderguard.DecisionInput,
			Symbol: "AAPL", TradingDate: "20261210", Venue: "NAS", Side: "SELL",
			Quantity: 5, TriggerPrice: 2_100_500, LimitPrice: 2_099_500,
		},
		Attempted: true,
		Receipt:   json.RawMessage(tossReceipt("CO-1")),
	}
	page := preserveStopFixture(t, contract, "toss_conditional", tossConditionalPage(tossUSRow("CO-1", "ORDERING", "ORDERING", "")))
	obs := assembleTossStopObservation(contract, scope, record, stopEvidence{
		Scope: scopeStr, Complete: true, QueryVenue: "NAS", Pages: []reconcile.Page{page},
	})
	if obs.ChildrenComplete || obs.Decision.Status == "confirmed" || obs.Input.State == "live" {
		t.Fatalf("US ORDERING without triggeredOrderId must stay unresolved: obs=%+v", obs)
	}
}
