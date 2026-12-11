package orderguard

import (
	"testing"
	"time"
)

const tossStopBody = `{"symbol":"005930","type":"SINGLE","quantity":"10","orderType":"LIMIT","expireDate":"2026-12-11","clientOrderId":"c-1","first":{"orderSide":"SELL","triggerPrice":"69000","orderPrice":"68900"}}`

func TestTossConditionalOrderWireIsStrictlyClassified(t *testing.T) {
	cl, err := Classify("toss", "POST", "/api/v1/conditional-orders", "", []byte(tossStopBody))
	if err != nil || cl.Operation != New || cl.Market != Unknown {
		t.Fatalf("create: %+v %v", cl, err)
	}
	cl, err = Classify("toss", "POST", "/api/v1/conditional-orders/abc-1/modify", "", []byte(tossStopBody))
	if err != nil || cl.Operation != Revise {
		t.Fatalf("modify: %+v %v", cl, err)
	}
	cl, err = Classify("toss", "DELETE", "/api/v1/conditional-orders/abc-1", "", []byte("null"))
	if err != nil || cl.Operation != Cancel {
		t.Fatalf("delete: %+v %v", cl, err)
	}
	if cl, err = Classify("toss", "DELETE", "/api/v1/conditional-orders/abc-1", "", nil); err != nil || cl.Operation != Cancel {
		t.Fatalf("delete without body: %+v %v", cl, err)
	}
	for name, tc := range map[string]struct{ method, path, body string }{
		"nested object in first":  {"POST", "/api/v1/conditional-orders", `{"symbol":"005930","first":{"orderSide":"SELL","x":{"a":1}}}`},
		"array in first":          {"POST", "/api/v1/conditional-orders", `{"symbol":"005930","first":{"orderSide":["SELL"]}}`},
		"nested object top level": {"POST", "/api/v1/conditional-orders", `{"symbol":"005930","extra":{"a":1},"first":{"orderSide":"SELL"}}`},
		"array top level":         {"POST", "/api/v1/conditional-orders", `{"symbol":"005930","legs":[1],"first":{"orderSide":"SELL"}}`},
		"nested object in second": {"POST", "/api/v1/conditional-orders", `{"first":{"orderSide":"SELL"},"second":{"orderSide":"SELL","y":{"a":1}}}`},
		"first not an object":     {"POST", "/api/v1/conditional-orders", `{"symbol":"005930","first":"SELL"}`},
		"first null":              {"POST", "/api/v1/conditional-orders", `{"symbol":"005930","first":null}`},
		"first missing":           {"POST", "/api/v1/conditional-orders", `{"symbol":"005930"}`},
		"duplicate first":         {"POST", "/api/v1/conditional-orders", `{"first":{"orderSide":"SELL"},"first":{"orderSide":"BUY"}}`},
		"POST to an id":           {"POST", "/api/v1/conditional-orders/abc-1", tossStopBody},
		"unknown suffix":          {"POST", "/api/v1/conditional-orders/abc-1/cancel", tossStopBody},
		"empty id modify":         {"POST", "/api/v1/conditional-orders//modify", tossStopBody},
		"deep path":               {"POST", "/api/v1/conditional-orders/a/b/modify", tossStopBody},
		"delete collection":       {"DELETE", "/api/v1/conditional-orders", ""},
		"delete with body":        {"DELETE", "/api/v1/conditional-orders/abc-1", `{"a":1}`},
		"delete deeper":           {"DELETE", "/api/v1/conditional-orders/abc-1/modify", ""},
		"delete other toss route": {"DELETE", "/api/v1/orders/abc-1", ""},
		"delete query":            {"DELETE", "/api/v1/conditional-orders/abc-1?x=1", ""},
		"prefix look-alike":       {"POST", "/api/v1/conditional-orders-x", tossStopBody},
	} {
		if _, err := Classify("toss", tc.method, tc.path, "", []byte(tc.body)); err == nil {
			t.Fatalf("%s was classified", name)
		}
	}
	// Nested objects stay rejected on the ordinary order routes and for other providers.
	if _, err := Classify("toss", "POST", "/api/v1/orders", "", []byte(`{"symbol":"005930","first":{"orderSide":"SELL"}}`)); err == nil {
		t.Fatal("nested object accepted on /api/v1/orders")
	}
	if _, err := Classify("kiwoom", "DELETE", "/api/v1/conditional-orders/abc-1", "", nil); err == nil {
		t.Fatal("DELETE accepted for another provider")
	}
}

func TestTossConditionalGateDependentCancelAndRestore(t *testing.T) {
	now := time.Date(2026, 12, 11, 1, 0, 0, 0, time.UTC)
	gate := &Gate{DefaultPolicy(), fixedWallClock{now}}
	cancelWindow := func(until int64) *ExecutionWindow {
		return &ExecutionWindow{InputValidUntilUTC: until, InputValidityReason: DependentStopCancel}
	}
	if err := gate.Wire("toss", "DELETE", "/api/v1/conditional-orders/abc-1", "", nil, cancelWindow(now.Unix()+60)); err != nil {
		t.Fatalf("valid dependent cancel: %v", err)
	}
	if err := gate.Wire("toss", "DELETE", "/api/v1/conditional-orders/abc-1", "", nil, cancelWindow(now.Unix()-1)); err == nil {
		t.Fatal("expired dependent cancel passed")
	}
	if err := gate.Wire("toss", "DELETE", "/api/v1/conditional-orders/abc-1", "", nil, cancelWindow(0)); err == nil {
		t.Fatal("dependent cancel without a deadline passed")
	}
	if err := gate.Wire("kis", "POST", "/uapi/domestic-stock/v1/trading/order-rvsecncl", "TTTC0013U", []byte(`{"RVSE_CNCL_DVSN_CD":"02"}`), cancelWindow(now.Unix()+60)); err == nil {
		t.Fatal("another provider's cancel passed the dependent-stop gate")
	}
	restore := func(body string) error {
		w := &ExecutionWindow{StartUTC: now.Unix() - 60, EndUTC: now.Unix() + 600, InputValidityReason: StopRestore}
		return gate.Wire("toss", "POST", "/api/v1/conditional-orders", "", []byte(body), w)
	}
	if err := restore(tossStopBody); err != nil {
		t.Fatalf("valid restore: %v", err)
	}
	for name, body := range map[string]string{
		"buy":        `{"symbol":"005930","type":"SINGLE","orderType":"LIMIT","first":{"orderSide":"BUY","triggerPrice":"1","orderPrice":"1"}}`,
		"market":     `{"symbol":"005930","type":"SINGLE","orderType":"MARKET","first":{"orderSide":"SELL","triggerPrice":"1","orderPrice":"1"}}`,
		"oco":        `{"symbol":"005930","type":"OCO","orderType":"LIMIT","first":{"orderSide":"SELL","triggerPrice":"1","orderPrice":"1"}}`,
		"no trigger": `{"symbol":"005930","type":"SINGLE","orderType":"LIMIT","first":{"orderSide":"SELL","orderPrice":"1"}}`,
		"no price":   `{"symbol":"005930","type":"SINGLE","orderType":"LIMIT","first":{"orderSide":"SELL","triggerPrice":"1"}}`,
		"second":     `{"symbol":"005930","type":"SINGLE","orderType":"LIMIT","first":{"orderSide":"SELL","triggerPrice":"1","orderPrice":"1"},"second":{"orderSide":"SELL"}}`,
	} {
		if restore(body) == nil {
			t.Fatalf("restore of a %s conditional order passed", name)
		}
	}
	if err := gate.Wire("toss", "POST", "/api/v1/orders", "", []byte(`{"symbol":"005930","side":"SELL"}`),
		&ExecutionWindow{StartUTC: now.Unix() - 60, EndUTC: now.Unix() + 600, InputValidityReason: StopRestore}); err == nil {
		t.Fatal("an ordinary toss order passed the stop-restore gate")
	}
}

type fixedWallClock struct{ now time.Time }

func (c fixedWallClock) Wall() time.Time     { return c.now }
func (c fixedWallClock) Mono() time.Duration { return 0 }

func TestTossConditionalCancelDecisionTreats204AsAcceptedAnd409AsUnconfirmed(t *testing.T) {
	path := "/api/v1/conditional-orders/abc-1"
	if d := ClassifyTossConditionalCancel(path, 204, nil, true); d.Outcome != ResponseAccepted {
		t.Fatalf("204 No Content: %+v", d)
	}
	conflict := []byte(`{"error":{"requestId":"r","code":"already-processing","message":"busy"}}`)
	if d := ClassifyTossConditionalCancel(path, 409, conflict, true); d.Outcome == ResponseAccepted || d.Outcome == ResponseRejected {
		t.Fatalf("409 must stay unconfirmed: %+v", d)
	}
	if d := ClassifyTossConditionalCancel(path, 204, []byte(`{"x":1}`), true); d.Outcome == ResponseAccepted {
		t.Fatalf("204 with a body accepted: %+v", d)
	}
	if d := ClassifyTossConditionalCancel(path, 200, nil, true); d.Outcome == ResponseAccepted {
		t.Fatalf("empty 200 accepted: %+v", d)
	}
	if d := ClassifyTossConditionalCancel(path, 404, []byte(`{"error":{"requestId":"r","code":"conditional-order-not-found","message":"x"}}`), true); d.Outcome != ResponseRejected {
		t.Fatalf("404 not-found: %+v", d)
	}
	if d := ClassifyOrderResponse("toss", "/api/v1/conditional-orders", "", 200, []byte(`{"result":{"conditionalOrderId":"gaZIG-1","clientOrderId":null}}`), true); d.Outcome != ResponseAccepted || d.OrderID != "gaZIG-1" {
		t.Fatalf("create response: %+v", d)
	}
	if d := ClassifyOrderResponse("toss", "/api/v1/conditional-orders", "", 200, []byte(`{"result":{}}`), true); d.Outcome == ResponseAccepted {
		t.Fatalf("create without id accepted: %+v", d)
	}
}
