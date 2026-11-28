package orderguard

import (
	"testing"
	"time"
)

func TestDecisionInputLimitSelectsEarliestReason(t *testing.T) {
	for _, tc := range []struct {
		session, input int64
		code           string
	}{{200, 90, "order_input_expired"}, {90, 200, "order_session_ended"}, {90, 90, "order_session_ended"}} {
		w := ExecutionWindow{StartUTC: 1, EndUTC: tc.session}
		w = w.WithInputValidity(tc.input)
		d, ok := w.Check(time.Unix(100, 0)).(*Denial)
		if !ok || d.Code != tc.code || d.Sent {
			t.Fatalf("reason mismatch: %+v", d)
		}
	}
	w := ExecutionWindow{StartUTC: 1, EndUTC: 200}
	if w.Check(time.Unix(100, 0)) != nil {
		t.Fatal("manual request gained an input deadline")
	}
}
