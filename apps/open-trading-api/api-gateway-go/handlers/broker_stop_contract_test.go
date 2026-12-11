package handlers

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/gofiber/fiber/v2"
	"github.com/valyala/fasthttp"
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
	// toss/kr is activated (WTS #13-2): conditional-orders SINGLE/LIMIT, KRX regular
	// session only. toss/us (WTS #13-3) is below.
	tk := brokerStopSpecFor("toss", "kr")
	if !tk.Supported || tk.OrderTypeCode != "STOP" || tk.InitialDefaultVenue != "KRX" || tk.RequiresOrgNo ||
		!tk.RequiresTrigger || !tk.RequiresLimit || !tk.allowsVenue("KRX") || tk.allowsVenue("NXT") ||
		tk.allowsVenue("SOR") || !tk.matchesOpenOrderType("STOP") || tk.matchesOpenOrderType("00") {
		t.Fatalf("toss/kr stop wire spec drifted: %+v", tk)
	}
	// toss/us (WTS #13-3): same SINGLE/LIMIT conditional order on NAS/NYS/AMS with
	// no default exchange (the confirmed listing is mandatory).
	tu := brokerStopSpecFor("toss", "us")
	if !tu.Supported || tu.OrderTypeCode != "STOP" || tu.InitialDefaultVenue != "" || tu.RequiresOrgNo ||
		!tu.RequiresTrigger || !tu.RequiresLimit || !tu.allowsVenue("NAS") || !tu.allowsVenue("NYS") ||
		!tu.allowsVenue("AMS") || tu.allowsVenue("KRX") || !tu.matchesOpenOrderType("STOP") || tu.matchesOpenOrderType("00") {
		t.Fatalf("toss/us stop wire spec drifted: %+v", tu)
	}
	// kiwoom/us is activated (WTS #13-1): ust20001 trde_tp 34 STOP LIMIT on NAS/NYS/AMS
	// with no default exchange (the confirmed listing is mandatory).
	us := brokerStopSpecFor("kiwoom", "us")
	if !us.Supported || us.OrderTypeCode != "34" || us.InitialDefaultVenue != "" || us.RequiresOrgNo ||
		!us.RequiresTrigger || !us.RequiresLimit || !us.allowsVenue("NAS") || !us.allowsVenue("NYS") ||
		!us.allowsVenue("AMS") || us.allowsVenue("KRX") || !us.matchesOpenOrderType("34") ||
		!us.matchesOpenOrderType("STOP LIMIT") || us.matchesOpenOrderType("00") {
		t.Fatalf("kiwoom/us stop wire spec drifted: %+v", us)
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
	contract, err := readStopContract()
	if err != nil {
		t.Fatal(err)
	}
	scope, err := parseStopScope(cmd.Scope)
	if err != nil {
		t.Fatal(err)
	}
	app := fiber.New()
	ctx := app.AcquireCtx(&fasthttp.RequestCtx{})
	defer app.ReleaseCtx(ctx)
	deps := &Deps{}
	checkObservation := func(want bool) {
		t.Helper()
		observation, err := ledger.observe(ctx, deps, contract, scope, cmd)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(observation)
		if err != nil {
			t.Fatal(err)
		}
		var wire struct {
			Attempted *bool `json:"attempted"`
		}
		if err := json.Unmarshal(raw, &wire); err != nil || wire.Attempted == nil || *wire.Attempted != want ||
			observation.ReceiptOperationID != cmd.OperationID || len(observation.Receipt) != 0 ||
			observation.OrderNo != "" || observation.Input.Operation != "stop_new" {
			t.Fatalf("wanted attempted=%t, got %s (%v)", want, raw, err)
		}
	}
	checkObservation(false)

	// Claim during observation assembly, after observe has read the ledger.
	// No broker client is configured, so the history query stays offline.
	var claimed bool
	deps.OrderAuthority = &OrderAuthority{Now: func() time.Time {
		if !claimed {
			claimed = true
			if err := ledger.claimAttempt(cmd.OperationID, cmd.Scope, now); err != nil {
				t.Fatal(err)
			}
		}
		return now
	}}
	if _, err := ledger.observe(ctx, deps, contract, scope, cmd); err == nil ||
		err.Error() != "stop reconciliation input changed during query" {
		t.Fatalf("stale unattempted observation was not rejected: %v", err)
	}
	checkObservation(true)
	if ledger.claimAttempt(cmd.OperationID, cmd.Scope, now) == nil {
		t.Fatal("duplicate reattachment egress accepted")
	}
}
