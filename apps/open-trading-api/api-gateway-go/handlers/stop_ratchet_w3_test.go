package handlers

import (
	"testing"

	orderguard "github.com/fentanest/mytradingdesk/order-guard-go"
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
