package marketdata

import "encoding/json"

// EntryConfirmation is one axis signal of the feed's KIS entry-safety gate
// (decision 8, 2026-10-22): VI is confirmed by its registration ACK on the live
// socket, market operation by an MKO frame on the live socket; a disconnect or
// reconnect unconfirms both at once.
type EntryConfirmation struct {
	RegistrationRevision uint64 `json:"registration_revision,omitempty"`
	State                string `json:"state"`
	LastConfirmedAt      int64  `json:"last_confirmed_at"`
	LastReceivedAt       int64  `json:"last_received_at"`
	Measured             bool   `json:"measured"`
	Reason               string `json:"reason"`
}

type EntrySafety struct {
	SocketGeneration uint64                       `json:"socket_generation,omitempty"`
	Provider         string                       `json:"provider"`
	Connected        bool                         `json:"connected"`
	LastReceivedAt   int64                        `json:"last_received_at"`
	ObservedAt       int64                        `json:"observed_at"`
	BusinessDate     string                       `json:"business_date"`
	VI               map[string]EntryConfirmation `json:"vi"`
	Markets          map[string]EntryConfirmation `json:"markets"`
}

func ParseEntrySafety(status map[string]string) EntrySafety {
	var out EntrySafety
	if json.Unmarshal([]byte(status["entry_safety"]), &out) != nil {
		return EntrySafety{}
	}
	return out
}
