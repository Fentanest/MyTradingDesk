package handlers

import (
	"strings"
	"testing"
	"time"

	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
)

func TestBrokerStopContract(t *testing.T) {
	for _, tc := range []struct {
		provider, market, kind, label, status string
		org                                   bool
	}{
		{"kis", "kr", "22", "22", "", true},
		{"kiwoom", "kr", "28", "스톱지정가", "", false},
		{"kis", "us", "", "", "unsupported", false},
		{"ls", "kr", "", "", "unsupported", false},
		{"ls", "us", "", "", "unsupported", false},
		{"kiwoom", "us", "", "", "deferred", false},
		{"toss", "kr", "", "", "deferred", false},
		{"toss", "us", "", "", "deferred", false},
	} {
		spec := brokerStopSpecFor(tc.provider, tc.market)
		if spec.Supported != (tc.kind != "") || spec.Status != tc.status || spec.OrderTypeCode != tc.kind {
			t.Fatalf("%s/%s: unexpected contract %+v", tc.provider, tc.market, spec)
		}
		if spec.Supported && (spec.InitialDefaultVenue != "KRX" || !spec.allowsVenue("KRX") || !spec.allowsVenue("NXT") ||
			spec.allowsVenue("SOR") || !spec.matchesOpenOrderType(tc.label) || !spec.RequiresTrigger ||
			!spec.RequiresLimit || spec.RequiresOrgNo != tc.org) {
			t.Fatalf("%s/%s: unexpected stop wire spec %+v", tc.provider, tc.market, spec)
		}
	}
	if !brokerStopSpecFor("kiwoom", "kr").matchesOpenOrderType("stop_limit") ||
		brokerStopSpecFor("kiwoom", "kr").matchesOpenOrderType("28") {
		t.Fatal("Kiwoom pending-order evidence differs from its send code")
	}
}

func TestStopReattachmentRegistrationRetainsOriginalVenueAndPrices(t *testing.T) {
	ledger := stopLedgerAt(t.TempDir())
	now := time.Date(2026, 10, 6, 10, 0, 0, 0, kstZone)
	deadline := now.Add(time.Minute).Unix()
	const exitID = "sell"
	for _, record := range []stopRecord{
		{Command: stopCommand{Scope: stopScopeFixture, OperationID: "cancel", Purpose: orderguard.DependentStopCancel,
			Stop: &stopOrder{Venue: "NXT", TriggerPrice: 93, LimitPrice: 92}}, ExitOperation: exitID},
		{Command: stopCommand{Scope: stopScopeFixture, OperationID: exitID, Purpose: orderguard.DecisionInput,
			CancelOperationID: "cancel"}, Attempted: true},
	} {
		if err := ledger.write(record); err != nil {
			t.Fatal(err)
		}
	}
	cmd := stopCommand{Scope: stopScopeFixture, OperationID: exitID + ":reattach", Purpose: orderguard.DecisionInput,
		Symbol: "005930", TradingDate: "20261006", Side: "SELL", OrderType: "limit", Quantity: 3,
		ReattachOf: exitID, InputEnd: &deadline, Venue: "NXT", TriggerPrice: 93, LimitPrice: 92}
	changed := cmd
	changed.Venue = "KRX"
	if ledger.register(changed, now) == nil {
		t.Fatal("changed venue admitted")
	}
	changed = cmd
	changed.TriggerPrice++
	if ledger.register(changed, now) == nil {
		t.Fatal("changed trigger admitted")
	}
	changed = cmd
	changed.Scope = strings.Replace(changed.Scope, "005930", "000660", 1)
	if ledger.register(changed, now) == nil {
		t.Fatal("different symbol admitted")
	}
	if err := ledger.register(cmd, now); err != nil {
		t.Fatal(err)
	}
	if err := ledger.claimAttempt(cmd.OperationID, cmd.Scope, now); err != nil {
		t.Fatal(err)
	}
	if ledger.claimAttempt(cmd.OperationID, cmd.Scope, now) == nil {
		t.Fatal("duplicate reattachment egress accepted")
	}
}
