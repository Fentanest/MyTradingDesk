package marketdata

import "testing"

func TestP3JMissingAndUnmeasuredSafetyAreNotConfirmed(t *testing.T) {
	for _, raw := range []string{"", `{`, `{"provider":"kis","connected":true,"vi":{"krx":{"state":"unconfirmed","measured":false,"last_received_at":123}},"markets":{"krx:kospi":{"state":"unconfirmed","measured":false}}}`} {
		got := ParseEntrySafety(map[string]string{"entry_safety": raw})
		if got.VI["krx"].Measured || got.VI["krx"].State == "confirmed" {
			t.Fatal("missing/measurement-free data became confirmed")
		}
	}
	got := ParseEntrySafety(map[string]string{"entry_safety": `{"provider":"kis","last_received_at":123,"vi":{"krx":{"state":"confirmed","measured":true,"last_confirmed_at":122}}}`})
	if got.LastReceivedAt != 123 || got.VI["krx"].LastConfirmedAt != 122 || !got.VI["krx"].Measured {
		t.Fatal("confirmation wire fields lost")
	}
}
