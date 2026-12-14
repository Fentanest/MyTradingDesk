package handlers

import (
	"testing"
	"time"

	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
	"github.com/fentanest/mytradingdesk/order-guard-go/reconcile"
)

// W3: a ratchet target is valid only on a dependent cancellation, strictly above
// the cancelled trigger, with 0 < limit <= trigger; a restore must match it.
func TestStopRatchetTargetValidationAndRestoreMatch(t *testing.T) {
	stop := &stopOrder{OrderNo: "1", Venue: "KRX", Ordered: 5, TriggerPrice: 100, LimitPrice: 99}
	base := stopCommand{Purpose: orderguard.DependentStopCancel, Stop: stop}
	if !base.validRatchet() {
		t.Fatal("no ratchet fields must stay valid")
	}
	for name, c := range map[string]stopCommand{
		"equal":     {Purpose: orderguard.DependentStopCancel, Stop: stop, RatchetTrigger: 100, RatchetLimit: 99},
		"lower":     {Purpose: orderguard.DependentStopCancel, Stop: stop, RatchetTrigger: 90, RatchetLimit: 89},
		"limit>trg": {Purpose: orderguard.DependentStopCancel, Stop: stop, RatchetTrigger: 110, RatchetLimit: 111},
		"limit=0":   {Purpose: orderguard.DependentStopCancel, Stop: stop, RatchetTrigger: 110},
		"wrong":     {Purpose: "orphan_cancel", Stop: stop, RatchetTrigger: 110, RatchetLimit: 109},
	} {
		if c.validRatchet() {
			t.Fatalf("%s must be rejected", name)
		}
	}
	up := stopCommand{Purpose: orderguard.DependentStopCancel, Stop: stop, RatchetTrigger: 110, RatchetLimit: 108}
	if !up.validRatchet() {
		t.Fatal("strictly higher target must be valid")
	}
	if !restoreMatches(up, stopCommand{TriggerPrice: 110, LimitPrice: 108}) {
		t.Fatal("restore at the declared target must match")
	}
	if restoreMatches(up, stopCommand{TriggerPrice: 100, LimitPrice: 99}) || restoreMatches(up, stopCommand{TriggerPrice: 120, LimitPrice: 118}) {
		t.Fatal("restore at any other price must not match a ratchet cancellation")
	}
	if !restoreMatches(base, stopCommand{TriggerPrice: 100, LimitPrice: 99}) || restoreMatches(base, stopCommand{TriggerPrice: 110, LimitPrice: 108}) {
		t.Fatal("without ratchet only the original prices may be restored")
	}
}

func u64(v uint64) *uint64 { return &v }

// Real ledger path: a ratchet restore is accepted only after a confirmed, fully
// cancelled, unfilled stop with no linked exit, at exactly the declared target.
func TestStopRatchetRestoreRegistrationEndToEnd(t *testing.T) {
	const scope = stopScopeFixture
	stop := &stopOrder{OrderNo: "1", Venue: "KRX", Ordered: 10, TriggerPrice: 93, LimitPrice: 92}
	setup := func(t *testing.T, filled uint64, exitOp string, ratchet bool) (stopLedger, stopCommand) {
		ledger := stopLedgerAt(t.TempDir())
		cancelCmd := stopCommand{Scope: scope, OperationID: "cancel-1", Purpose: orderguard.DependentStopCancel,
			Symbol: "005930", TradingDate: "20261006", Stop: stop}
		if ratchet {
			cancelCmd.RatchetTrigger, cancelCmd.RatchetLimit = 95, 94
		}
		obs := &stopObservation{ChildrenComplete: true, FilledQty: u64(filled), CancelledQty: u64(10 - filled), Revision: 30}
		obs.Decision.Status = "confirmed"
		if err := ledger.write(stopRecord{Command: cancelCmd, Observation: obs, ExitOperation: exitOp}); err != nil {
			t.Fatal(err)
		}
		ref, err := ledger.evidence(stopHistoryEvidence{Query: stopEvidence{Scope: scope},
			Observation: stopObservation{Input: reconcile.Input{OperationID: "cancel-1"}, Revision: 30, FilledQty: u64(filled), CancelledQty: u64(10 - filled)}})
		if err != nil {
			t.Fatal(err)
		}
		return ledger, stopCommand{Scope: scope, OperationID: "restore-1", Purpose: orderguard.StopRestore,
			Symbol: "005930", TradingDate: "20261006", Venue: "KRX", Quantity: 10 - filled, EvidenceRef: ref,
			TriggerPrice: 95, LimitPrice: 94, OwnerRevision: 30,
			Permit: &stopPermit{CancelOperationID: "cancel-1", ResolvedObservationRevision: 30}}
	}
	now := time.Date(2026, 10, 6, 10, 0, 0, 0, kstZone)
	ledger, cmd := setup(t, 0, "", true)
	if err := ledger.register(cmd, now); err != nil {
		t.Fatalf("zero-fill ratchet restore must register: %v", err)
	}
	// The one physical send can be claimed (no exit operation exists for a ratchet).
	claim := func(l stopLedger, c stopCommand, tamper func(*stopRecord)) error {
		if tamper != nil {
			parent, err := l.read("cancel-1")
			if err != nil {
				t.Fatal(err)
			}
			tamper(&parent)
			if err := l.write(parent); err != nil {
				t.Fatal(err)
			}
		}
		return l.claimAttempt(c.OperationID, c.Scope, now)
	}
	if err := claim(ledger, cmd, nil); err != nil {
		t.Fatalf("ratchet restore send claim must pass: %v", err)
	}
	if claim(ledger, cmd, nil) == nil {
		t.Fatal("a second claim must be refused")
	}
	for name, tamper := range map[string]func(*stopRecord){
		"partial fill":   func(r *stopRecord) { r.Observation.FilledQty = u64(4) },
		"linked exit":    func(r *stopRecord) { r.ExitOperation = "exit-1" },
		"short cancel":   func(r *stopRecord) { r.Observation.CancelledQty = u64(6) },
		"unconfirmed":    func(r *stopRecord) { r.Observation.Decision.Status = "pending" },
		"incomplete":     func(r *stopRecord) { r.Observation.ChildrenComplete = false },
		"stale revision": func(r *stopRecord) { r.Observation.Revision = 29 },
	} {
		l, c := setup(t, 0, "", true)
		if err := l.register(c, now); err != nil {
			t.Fatal(err)
		}
		if claim(l, c, tamper) == nil {
			t.Fatalf("%s must refuse the send claim", name)
		}
	}
	// A DecisionInput exit may never be linked to a ratchet cancellation.
	{
		l, _ := setup(t, 0, "", true)
		end := now.Add(time.Minute).Unix()
		exit := stopCommand{Scope: stopScopeFixture, OperationID: "exit-x", Purpose: orderguard.DecisionInput,
			Symbol: "005930", TradingDate: "20261006", CancelOperationID: "cancel-1", InputEnd: &end,
			Side: "SELL", OrderType: "limit", Quantity: 5, LimitPrice: 90}
		if l.register(exit, now) == nil {
			t.Fatal("an exit must not be linkable to a ratchet cancellation")
		}
	}
	for name, mutate := range map[string]func(*stopCommand){
		"trigger": func(c *stopCommand) { c.TriggerPrice = 93 },
		"limit":   func(c *stopCommand) { c.LimitPrice = 95 },
	} {
		l, c := setup(t, 0, "", true)
		mutate(&c)
		if l.register(c, now) == nil {
			t.Fatalf("%s mismatch must be refused", name)
		}
	}
	if l, c := setup(t, 4, "", true); true {
		c.TriggerPrice, c.LimitPrice = 95, 94
		if l.register(c, now) == nil {
			t.Fatal("a partially filled ratchet stop must never be restored")
		}
	}
	if l, c := setup(t, 0, "exit-1", true); l.register(c, now) == nil {
		t.Fatal("a ratchet cancel with a linked exit must be refused")
	}
	// Ordinary restore (no ratchet) still demands the proven exit non-submission.
	if l, c := setup(t, 0, "", false); true {
		c.TriggerPrice, c.LimitPrice = 93, 92
		if l.register(c, now) == nil {
			t.Fatal("ordinary restore without a linked no-send exit must stay refused")
		}
	}
}
