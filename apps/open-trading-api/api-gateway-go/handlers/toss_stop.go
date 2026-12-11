package handlers

// Toss broker-resident stop (conditional order) support, shared by toss/kr and
// the future toss/us slice: every function takes the market ("kr"|"us") and the
// market-specific facts (session gate, expireDate, symbol form) come from the
// caller or the broker-stop contract. Official wire coordinates:
//
//	docs/broker-apis/toss_openapi.json
//	  POST   /api/v1/conditional-orders        create (type SINGLE, orderType LIMIT,
//	                                           expireDate, first{orderSide,triggerPrice,orderPrice})
//	  DELETE /api/v1/conditional-orders/{id}   204 No Content; 409 already-processing
//	  GET    /api/v1/conditional-orders        status OPEN|CLOSED, cursor pages
//	  GET    /api/v1/orders                    the triggered child order (first.triggeredOrderId)
//
// Session: domestic conditional orders trigger only in the KRX regular session,
// so toss/kr is fail-closed to the calendar `regular` window. Overseas ones
// "발동됩니다 장 구분과 상관없이, 거래 가능한 모든 시간대에" so toss/us opens every
// calendar-open US session (daytime|premarket|regular|after) and nothing else. Cancelling the
// conditional order never cancels an already triggered child order; the child is
// reconciled from /api/v1/orders and a missing/unproven child is never "cancelled".

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/fentanest/mytradingdesk/order-guard-go/reconcile"
	"github.com/gofiber/fiber/v2"
)

// tossStopRegularOnly is the operator-facing rejection for a stop request that
// is outside the verified session.
const tossStopRegularOnly = "이 증권사·세션에서는 증권사 손절을 걸 수 없습니다"

// tossStopPriceText renders a registered-ledger price exactly as the wire carries
// it: whole won for kr, USD at 4 decimals (integer fixed point) for us.
func tossStopPriceText(market string, value uint64) string {
	if market == "us" {
		return formatScaledUSD4(value)
	}
	return strconv.FormatUint(value, 10)
}

func tossStopSymbol(market, raw string) string {
	if market == "us" {
		return normalizeUSStopSymbol(raw)
	}
	return normalizeDomesticStockCode(raw)
}

// tossConditionalStopBody builds the official SINGLE/LIMIT SELL create request.
func tossConditionalStopBody(clientOrderID, symbol string, quantity int, triggerPrice, orderPrice, expireDate string) map[string]any {
	return map[string]any{
		"clientOrderId": clientOrderID,
		"symbol":        symbol,
		"type":          "SINGLE",
		"quantity":      strconv.Itoa(quantity),
		"orderType":     "LIMIT",
		"expireDate":    expireDate,
		"first": map[string]any{
			"orderSide":    "SELL",
			"triggerPrice": triggerPrice,
			"orderPrice":   orderPrice,
		},
	}
}

// tossStopOrder is the market-neutral conditional-stop intent. Trigger and Limit
// are the exact wire strings: whole won for kr, USD at 4 decimals for us (never a
// float). Venue is the caller's confirmed exchange ("" = the contract default).
type tossStopOrder struct {
	Action, StockCode, Venue string
	Quantity                 int
	Trigger, Limit           string
	Positive                 bool
}

// executeTossConditionalStop places a broker-resident KR stop (whole-won prices).
// expireDate is the market's YYYY-MM-DD supplied by the caller (KST date for kr).
func executeTossConditionalStop(c *fiber.Ctx, d *Deps, profile, market, venue, expireDate string, req brokerOrderExecuteRequest) (fiber.Map, error) {
	return placeTossConditionalStop(c, d, profile, market, venue, expireDate, tossStopOrder{
		Action: req.Action, StockCode: req.StockCode, Venue: req.Venue, Quantity: req.Quantity,
		Trigger: strconv.Itoa(req.StopPrice), Limit: strconv.Itoa(req.Price), Positive: req.StopPrice > 0 && req.Price > 0})
}

// placeTossConditionalStop is the shared kr/us create path.
func placeTossConditionalStop(c *fiber.Ctx, d *Deps, profile, market, venue, expireDate string, req tossStopOrder) (fiber.Map, error) {
	spec := brokerStopSpecFor("toss", market)
	if !spec.Supported {
		return nil, errBrokerStopUnsupported("toss")
	}
	denied := func() error {
		if c != nil && d != nil {
			if opID, _ := c.Locals(reconcileOpKey{}).(string); opID != "" {
				d.recordReconcileNoSend(opID, "stop_admission_rejected")
				c.Locals(reconcileRecordedKey{}, true)
			}
		}
		return fiber.NewError(fiber.StatusBadRequest, tossStopRegularOnly)
	}
	if !strings.EqualFold(req.Action, "SELL") || !req.Positive || req.Quantity <= 0 {
		return nil, denied()
	}
	if venue == "" {
		venue = spec.InitialDefaultVenue
	}
	if !spec.allowsVenue(venue) || (req.Venue != "" && req.Venue != venue) {
		return nil, denied()
	}
	symbol := tossStopSymbol(market, req.StockCode)
	if symbol == "" || expireDate == "" {
		return nil, denied()
	}
	if err := n18Check(d, orderguard.New); err != nil {
		return nil, err
	}
	if d.Toss == nil || !d.Toss.Available(profile) {
		return nil, fiber.NewError(400, "toss credentials not configured")
	}
	body := tossConditionalStopBody(tossClientOrderID(c), symbol, req.Quantity, req.Trigger, req.Limit, expireDate)
	if stop, ok := c.Locals(stopEvidenceKey{}).(stopEgress); ok {
		if err := stop.Ledger.change(stop.OperationID, func(record *stopRecord) error {
			cmd := record.Command
			first, _ := body["first"].(map[string]any)
			if cmd.Scope != stop.Scope || record.Attempted || cmd.Symbol != symbol || cmd.Quantity != uint64(req.Quantity) ||
				cmd.TriggerPrice == 0 || first["triggerPrice"] != tossStopPriceText(market, cmd.TriggerPrice) ||
				first["orderPrice"] != tossStopPriceText(market, cmd.LimitPrice) || (cmd.Venue != "" && cmd.Venue != venue) ||
				(record.WireVenue != "" && record.WireVenue != venue) {
				return orderguard.InputUnavailable()
			}
			record.WireVenue = venue
			return nil
		}); err != nil {
			return nil, err
		}
	}
	// Outside the verified session nothing is sent: the window layer opens the KRX
	// regular session (kr) or the calendar-open US sessions (us) for kind "STOP".
	ctx, err := orderWindowContext(c, d, "toss", market, venue, spec.OrderTypeCode, orderguard.New)
	if err != nil {
		var denial *orderguard.Denial
		if errors.As(err, &denial) {
			return nil, &orderguard.Denial{Code: denial.Code, Message: tossStopRegularOnly, PolicyRevision: denial.PolicyRevision}
		}
		return nil, err
	}
	responseRaw, raw, err := d.Toss.Call(ctx, profile, http.MethodPost, "/api/v1/conditional-orders", body, true)
	if opID, _ := c.Locals(reconcileOpKey{}).(string); opID != "" && len(responseRaw) > 0 {
		var respErr *orderguard.ResponseError
		if errors.As(err, &respErr) {
			d.recordReconcileDecision(opID, respErr.Decision, responseRaw)
		} else {
			status := fiber.StatusOK
			if err != nil {
				status = brokerErrorStatus(err)
			}
			d.recordReconcileHttpOutcome(opID, "toss", "/api/v1/conditional-orders", "", status, responseRaw)
		}
		c.Locals(reconcileRecordedKey{}, true)
	}
	err = preserveCommonOrderResponse(d, responseRaw, err)
	if err != nil {
		return nil, err
	}
	orderID := asString(asMap(raw["result"])["conditionalOrderId"])
	return fiber.Map{
		"status":  "success",
		"message": "증권사 손절이 접수되었습니다",
		"data": fiber.Map{
			"order_id": orderID,
			"status":   "submitted",
			"message":  "증권사 손절이 접수되었습니다",
		},
		"logs": []any{},
		"toss": raw,
	}, nil
}

// cancelTossConditionalStop cancels a conditional order (DELETE, 204 No Content).
// It never cancels an already triggered child order; reconciliation does that.
func cancelTossConditionalStop(c *fiber.Ctx, d *Deps, profile, market string, stop stopEgress, req brokerOrderCancelRequest) (fiber.Map, error) {
	if !brokerStopSpecFor("toss", market).Supported {
		return nil, errBrokerStopUnsupported("toss")
	}
	id := strings.TrimSpace(req.OrderNo)
	if !realStopOrderFor("toss", id) {
		return nil, fiber.NewError(400, "order_no is required")
	}
	if d.Toss == nil || !d.Toss.Available(profile) {
		return nil, fiber.NewError(400, "toss credentials not configured")
	}
	record, err := stop.Ledger.read(stop.OperationID)
	if err != nil || record.Command.Scope != stop.Scope || record.Command.Stop == nil ||
		!sameStopOrderFor("toss", record.Command.Stop.OrderNo, id) {
		return nil, orderguard.InputUnavailable()
	}
	ctx, err := orderWindowContext(c, d, "toss", market, record.Command.Stop.Venue, brokerStopSpecFor("toss", market).OrderTypeCode, orderguard.Cancel)
	if err != nil {
		return nil, err
	}
	cancelPath := "/api/v1/conditional-orders/" + url.PathEscape(id)
	responseRaw, raw, err := d.Toss.Call(ctx, profile, http.MethodDelete, cancelPath, nil, true)
	if opID, _ := c.Locals(reconcileOpKey{}).(string); opID != "" && (err == nil || len(responseRaw) > 0) {
		var respErr *orderguard.ResponseError
		if errors.As(err, &respErr) {
			d.recordReconcileDecision(opID, respErr.Decision, responseRaw)
		} else {
			status := fiber.StatusNoContent
			if err != nil {
				status = brokerErrorStatus(err)
			}
			d.recordReconcileDecision(opID, orderguard.ClassifyTossConditionalCancel(cancelPath, status, responseRaw, true), responseRaw)
		}
		c.Locals(reconcileRecordedKey{}, true)
	}
	err = preserveCommonOrderResponse(d, responseRaw, err)
	if err != nil {
		return nil, err
	}
	return fiber.Map{
		"status":   "success",
		"success":  true,
		"order_no": id,
		"message":  "증권사 손절 조건주문이 취소되었습니다",
		"toss":     raw,
	}, nil
}

// tossStopAccountMatches binds the registered scope to the configured Toss
// brokerage account (account number or sequence), never to a caller claim.
func tossStopAccountMatches(d *Deps, scope stopScope) bool {
	if d == nil || d.Toss == nil || scope.Provider != "toss" || scope.Account == "" || !d.Toss.Available(scope.Profile) {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	account, err := d.Toss.Account(ctx, scope.Profile)
	if err != nil {
		return false
	}
	return account.AccountNo == scope.Account || strconv.FormatInt(account.AccountSeq, 10) == scope.Account
}

type tossStopPage struct {
	Profile string
	Tag     string
	Raw     []byte
}

const tossStopMaxPages = 50

// tossReadPages follows cursor pages of one list query to its last page. A
// repeated cursor or an exhausted page budget is an incomplete query.
func tossReadPages(ctx context.Context, d *Deps, profile, base, tag, rowProfile string) ([]tossStopPage, error) {
	var pages []tossStopPage
	cursor := ""
	seen := map[string]bool{"": true}
	for len(pages) < tossStopMaxPages {
		path := base
		if cursor != "" {
			path += "&cursor=" + url.QueryEscape(cursor)
		}
		raw, parsed, err := d.Toss.Call(ctx, profile, http.MethodGet, path, nil, true)
		if err != nil {
			return pages, err
		}
		pages = append(pages, tossStopPage{Profile: rowProfile, Tag: tag + "#" + strconv.Itoa(len(pages)), Raw: raw})
		result := asMap(parsed["result"])
		hasNext, ok := result["hasNext"].(bool)
		if !ok {
			return pages, errors.New("Toss stop query has no hasNext")
		}
		if !hasNext {
			return pages, nil
		}
		next := asString(result["nextCursor"])
		if next == "" || seen[next] {
			return pages, errors.New("Toss stop query repeated or lost a cursor")
		}
		cursor = next
		seen[cursor] = true
	}
	return pages, errors.New("Toss stop query incomplete")
}

// tossStopPages reads the conditional orders of the scope symbol (OPEN for a
// preflight; OPEN and CLOSED for reconciliation). When reconciling and any row
// names a triggered child order, the account order list is read too so the child's
// fill/cancel state is observed instead of assumed.
func tossStopPages(ctx context.Context, d *Deps, scope stopScope, history bool) ([]tossStopPage, error) {
	if !tossStopAccountMatches(d, scope) {
		return nil, errors.New("Toss execution account mismatch")
	}
	base := "/api/v1/conditional-orders?symbol=" + url.QueryEscape(scope.Symbol) + "&limit=100&status="
	statuses := []string{"OPEN"}
	if history {
		statuses = append(statuses, "CLOSED")
	}
	var pages []tossStopPage
	triggered := false
	for _, status := range statuses {
		got, err := tossReadPages(ctx, d, scope.Profile, base+status, "conditional-"+status, "toss_conditional")
		pages = append(pages, got...)
		if err != nil {
			return pages, err
		}
	}
	if !history {
		return pages, nil
	}
	for _, page := range pages {
		var body struct {
			Result struct {
				Orders []struct {
					Symbol string `json:"symbol"`
					First  struct {
						Triggered *string `json:"triggeredOrderId"`
					} `json:"first"`
					Second *struct {
						Triggered *string `json:"triggeredOrderId"`
					} `json:"second"`
				} `json:"conditionalOrders"`
			} `json:"result"`
		}
		if json.Unmarshal(page.Raw, &body) != nil {
			return pages, errors.New("Toss conditional page is unreadable")
		}
		for _, row := range body.Result.Orders {
			if tossStopSymbol(scope.Market, row.Symbol) != scope.Symbol {
				continue
			}
			if row.First.Triggered != nil && *row.First.Triggered != "" ||
				row.Second != nil && row.Second.Triggered != nil && *row.Second.Triggered != "" {
				triggered = true
			}
		}
	}
	if !triggered {
		return pages, nil
	}
	for _, status := range []string{"OPEN", "CLOSED"} {
		got, err := tossReadPages(ctx, d, scope.Profile, "/api/v1/orders?limit=100&status="+status, "orders-"+status, "toss_orders")
		pages = append(pages, got...)
		if err != nil {
			return pages, err
		}
	}
	return pages, nil
}

// assembleTossStopObservation turns conditional-order (and, once triggered,
// child-order) rows into the shared reconcile decision. Group quantities are
// derived from the explicit group/child state: a conditional order that has not
// triggered has filled 0; an explicitly cancelled one has remaining 0 and its
// whole quantity cancelled. A triggered conditional order is decided only by its
// child order; a missing or unrecognised child leaves the observation unresolved.
func assembleTossStopObservation(contract reconcile.Contract, scope stopScope, record stopRecord, evidence stopEvidence) stopObservation {
	cmd := record.Command
	in := reconcile.Input{OperationID: cmd.OperationID, Version: 1, ExpectedScope: cmd.Scope,
		ObservedScope: evidence.Scope, ReadOK: evidence.Complete, Complete: evidence.Complete,
		Identity: "order_number", Operation: "stop_new"}
	result := stopObservation{TradingDate: scope.TradingDate, Symbol: scope.Symbol,
		Venue: evidence.QueryVenue, ReceiptOperationID: cmd.OperationID, Attempted: record.Attempted,
		Receipt: record.Receipt, ChildrenComplete: evidence.Complete}
	receipt := stopReceiptDecision(record.Receipt)
	target := receipt.OrderID
	if target == "" && record.Attempted && receipt.Outcome == orderguard.ResponseUnknown && receipt.IdentifierValid {
		target = receipt.ReceivedOrderID
	}
	if cmd.Purpose == orderguard.DecisionInput && cmd.TriggerPrice == 0 {
		in.Operation = "new"
	}
	if cmd.Stop != nil {
		in.Operation, target = "stop_cancel", cmd.Stop.OrderNo
		if cmd.Purpose == "orphan_cancel" {
			in.Operation = "orphan_cancel"
		}
	}
	if !realStopOrderFor("toss", target) {
		result.Input, result.Decision = in, reconcile.Decide(contract, in)
		return result
	}
	var original stopFacts
	var orders []stopFacts
	for _, page := range evidence.Pages {
		for _, row := range page.Rows {
			fact := stopFacts(row)
			if scope.symbolOf(fact.text("symbol")) != scope.Symbol {
				continue
			}
			if page.Profile == "toss_orders" {
				orders = append(orders, fact)
			} else if sameStopOrderFor("toss", fact.text("order_no"), target) {
				in.Candidates++
				original = fact
			}
		}
	}
	if original == nil {
		result.Input, result.Decision = in, reconcile.Decide(contract, in)
		return result
	}
	result.OriginalOrderNo, result.OrderNo = target, target
	in.ExpectedOrderNo, in.OrderNo, in.OriginalOrderNo = target, target, target
	ordered := scope.qty(original, "ordered_qty")
	in.StopVerified = original.stopType(scope)
	in.Ordered = stopQuantityString(ordered)
	// The conditional order must be exactly the single-leg stop of this market we registered.
	in.Conflicting = !original.seller(scope) || !scope.spec().allowsVenue(evidence.QueryVenue) ||
		original.text("market") != strings.ToUpper(scope.Market) || original.text("second_stop_type") != "" ||
		original.text("second_triggered_order_no") != ""
	if cmd.Stop == nil {
		in.Conflicting = in.Conflicting || cmd.Quantity == 0 || in.Ordered != strconv.FormatUint(cmd.Quantity, 10)
		if in.Operation == "stop_new" {
			trigger, price := scope.price(original, "stop_price"), scope.price(original, "limit_price")
			in.Conflicting = in.Conflicting || trigger == nil || price == nil ||
				*trigger != cmd.TriggerPrice || *price != cmd.LimitPrice
		}
	} else {
		in.Conflicting = in.Conflicting || !in.StopVerified ||
			(cmd.Stop.Ordered != 0 && in.Ordered != strconv.FormatUint(cmd.Stop.Ordered, 10))
	}
	cancelOp := in.Operation == "stop_cancel" || in.Operation == "orphan_cancel"
	zero := uint64(0)
	state, legState := original.text("state"), original.text("stop_state")
	triggeredID := original.text("triggered_order_no")
	switch {
	case triggeredID != "":
		// The conditional order fired: its child order owns fills and remainder.
		// Cancelling the conditional order does not cancel that child.
		var child stopFacts
		matches := 0
		for _, fact := range orders {
			if sameStopOrderFor("toss", fact.text("order_no"), triggeredID) {
				child = fact
				matches++
			}
		}
		result.ChildrenComplete = false
		if matches != 1 {
			in.Conflicting = in.Conflicting || matches > 1
			break
		}
		childNo := child.text("order_no")
		result.ChildOrderNo = &childNo
		childOrdered, childFilled := scope.qty(child, "ordered_qty"), scope.qty(child, "filled_qty")
		result.ChildrenComplete = evidence.Complete && realStopOrderFor("toss", childNo) && child.seller(scope) &&
			ordered != nil && childOrdered != nil && childFilled != nil && *childOrdered == *ordered && *childFilled <= *childOrdered
		if !result.ChildrenComplete {
			in.Conflicting = in.Conflicting || child.text("side") != "" && !child.seller(scope)
			break
		}
		remaining := *childOrdered - *childFilled
		result.OrderNo, in.ExpectedOrderNo, in.OrderNo = childNo, childNo, childNo
		result.FilledQty, result.CumulativeAmount = childFilled, scope.price(child, "cumulative_filled_amount")
		in.Filled = stopQuantityString(childFilled)
		switch child.text("state") {
		case "PENDING", "PENDING_CANCEL", "PENDING_REPLACE", "PARTIAL_FILLED":
			if remaining > 0 {
				result.ChildRemaining = &remaining
				in.Remaining, in.State = stopQuantityString(&remaining), "live"
			} else {
				result.ChildrenComplete = false
			}
		case "FILLED":
			if remaining == 0 {
				result.ChildRemaining = &zero
				in.Remaining, in.State = "0", "filled"
				if cancelOp {
					result.CancelledQty = &zero
				}
			} else {
				result.ChildrenComplete = false
			}
		case "CANCELED":
			cancelled := remaining
			result.ChildRemaining, result.CancelledQty = &zero, &cancelled
			in.Remaining, in.Cancelled, in.State = "0", stopQuantityString(&cancelled), "cancelled"
			in.CancelConfirmed = true
		default:
			// REJECTED, REPLACED, *_REJECTED or an unknown code is not proof.
			result.ChildrenComplete = false
		}
	case (state == "WATCHING" || state == "PAUSED") && (legState == "WATCHING" || legState == "PAUSED"):
		if ordered != nil {
			result.FilledQty, result.ChildRemaining = &zero, ordered
			in.Filled, in.Remaining, in.State = "0", in.Ordered, "live"
		}
	case state == "ORDERING" || legState == "ORDERING" || legState == "ORDERED":
		// docs/broker-apis/toss_openapi.json:12846: ORDERING = condition triggered,
		// child order creation in progress (triggeredOrderId may still be null).
		// Never confirm filled=0 / live until the child order is observed.
		result.ChildrenComplete = false
	case (state == "EXPIRED" || state == "COMPLETED") && (legState == "CANCELED" || legState == "EXPIRED"):
		// Cancelled or expired before any trigger: no child order exists.
		if ordered != nil {
			result.FilledQty, result.ChildRemaining, result.CancelledQty = &zero, &zero, ordered
			in.Filled, in.Remaining, in.Cancelled, in.State = "0", "0", in.Ordered, "cancelled"
			in.CancelConfirmed = true
		}
	}
	result.Input, result.Decision = in, reconcile.Decide(contract, in)
	return result
}
