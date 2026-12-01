package handlers

import (
	"testing"
)

// brokerFor must map only explicit providers. Missing/unknown is fail-closed.
func TestBrokerRegistry(t *testing.T) {
	cases := map[string]string{
		"kis":     "kis",
		"kiwoom":  "kiwoom",
		"ls":      "ls",
		"toss":    "toss",
		"":        "unavailable",
		"unknown": "unavailable",
	}
	for provider, want := range cases {
		if got := brokerFor(provider).Name(); got != want {
			t.Errorf("brokerFor(%q).Name() = %q, want %q", provider, got, want)
		}
	}
}

// Capabilities must reflect the B2 broker-resident-stop support matrix:
// KIS·키움 = supported, LS·토스 = not.
func TestBrokerCapabilitiesStopMatrix(t *testing.T) {
	want := map[string]bool{"kis": true, "kiwoom": true, "ls": false, "toss": false}
	for provider, supported := range want {
		if got := brokerFor(provider).Capabilities().BrokerResidentStop; got != supported {
			t.Errorf("%s BrokerResidentStop = %v, want %v", provider, got, supported)
		}
	}
}

func TestBrokerCapabilitiesFillKindMatrix(t *testing.T) {
	want := map[string]string{
		"kis": "native", "kiwoom": "native", "ls": "native", "toss": "reconciled",
	}
	for provider, kind := range want {
		if got := brokerFor(provider).Capabilities().FillKind; got != kind {
			t.Errorf("%s FillKind = %q, want %q", provider, got, kind)
		}
	}
}

// Only KIS owns the generated KIS-compatible overseas reservation routes.
// Keep this capability independent from the broad Overseas adapter flag so a
// future broker cannot be enabled merely by changing a UI provider-name check.
func TestBrokerCapabilitiesOverseasReservationMatrix(t *testing.T) {
	want := map[string]bool{"kis": true, "kiwoom": false, "ls": false, "toss": false}
	for provider, supported := range want {
		if got := brokerFor(provider).Capabilities().OverseasReservation; got != supported {
			t.Errorf("%s OverseasReservation = %v, want %v", provider, got, supported)
		}
	}
}

// LS and 토스 must reject a broker-resident-stop order with a clear error rather
// than silently degrading to a normal order. The early return touches neither the
// fiber ctx nor Deps, so nil args are safe here.
func TestLSTossRejectBrokerStop(t *testing.T) {
	stopReq := brokerOrderExecuteRequest{
		StockCode:    "005930",
		Action:       "BUY",
		Quantity:     1,
		StopPrice:    70000,
		IsBrokerStop: true,
	}
	for _, b := range []AccountBroker{lsBroker{}, tossBroker{}} {
		if _, err := b.PlaceOrder(nil, nil, "", stopReq); err == nil {
			t.Errorf("%s.PlaceOrder with broker stop: expected error, got nil", b.Name())
		} else if err.Error() != executionProviderDisplay(b.Name())+" 스톱 주문 미지원" {
			t.Errorf("%s.PlaceOrder error = %q, want broker-stop-unsupported message", b.Name(), err.Error())
		}
	}
}

// applyKiwoomBrokerStop must set trde_tp=28 + cond_uv only for a real broker stop,
// and default ord_uv to the trigger price when no limit price was given.
func TestApplyKiwoomBrokerStop(t *testing.T) {
	spec := brokerStopSpecFor("kiwoom", "kr")
	if !spec.Supported || !spec.RequiresTrigger || !spec.RequiresLimit {
		t.Fatalf("Kiwoom stop contract unavailable: %+v", spec)
	}
	// Normal order: untouched.
	normal := map[string]any{"trde_tp": "0", "ord_uv": "0"}
	applyKiwoomBrokerStop(normal, brokerOrderExecuteRequest{}, 0)
	if normal["trde_tp"] != "0" {
		t.Errorf("normal order trde_tp mutated: %v", normal["trde_tp"])
	}
	if _, ok := normal["cond_uv"]; ok {
		t.Errorf("normal order got cond_uv: %v", normal["cond_uv"])
	}

	// Broker stop, market intent (orderPrice 0): ord_uv defaults to trigger.
	mkt := map[string]any{"trde_tp": "3", "ord_uv": "0"}
	applyKiwoomBrokerStop(mkt, brokerOrderExecuteRequest{IsBrokerStop: true, StopPrice: 70000}, 0)
	if mkt["trde_tp"] != spec.OrderTypeCode {
		t.Errorf("stop trde_tp = %v, want %s", mkt["trde_tp"], spec.OrderTypeCode)
	}
	if mkt["cond_uv"] != "70000" {
		t.Errorf("stop cond_uv = %v, want 70000", mkt["cond_uv"])
	}
	if mkt["ord_uv"] != "70000" {
		t.Errorf("stop ord_uv = %v, want 70000 (defaulted to trigger)", mkt["ord_uv"])
	}

	// Broker stop, limit intent (orderPrice>0): ord_uv keeps the limit price.
	lim := map[string]any{"trde_tp": "0", "ord_uv": "69500"}
	applyKiwoomBrokerStop(lim, brokerOrderExecuteRequest{IsBrokerStop: true, StopPrice: 70000}, 69500)
	if lim["trde_tp"] != spec.OrderTypeCode || lim["cond_uv"] != "70000" {
		t.Errorf("stop limit: trde_tp=%v cond_uv=%v", lim["trde_tp"], lim["cond_uv"])
	}
	if lim["ord_uv"] != "69500" {
		t.Errorf("stop limit ord_uv = %v, want 69500 (kept)", lim["ord_uv"])
	}

	// IsBrokerStop but no price: no-op (malformed → treated as normal).
	noPrice := map[string]any{"trde_tp": "0"}
	applyKiwoomBrokerStop(noPrice, brokerOrderExecuteRequest{IsBrokerStop: true, StopPrice: 0}, 0)
	if noPrice["trde_tp"] != "0" {
		t.Errorf("no-price stop mutated trde_tp: %v", noPrice["trde_tp"])
	}
}

// applyKisBrokerStop injects stop_price into the core-engine body only for a real
// broker stop.
func TestApplyKisBrokerStop(t *testing.T) {
	stop := map[string]any{}
	applyKisBrokerStop(stop, brokerOrderExecuteRequest{IsBrokerStop: true, StopPrice: 70000})
	if stop["stop_price"] != 70000 {
		t.Errorf("stop_price = %v, want 70000", stop["stop_price"])
	}

	normal := map[string]any{}
	applyKisBrokerStop(normal, brokerOrderExecuteRequest{})
	if _, ok := normal["stop_price"]; ok {
		t.Errorf("normal order got stop_price: %v", normal["stop_price"])
	}
}
