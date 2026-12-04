package marketdata

import "encoding/json"

const KRXVIWaitingForSnapshot = "waiting_for_vi_snapshot"

// EntryConfirmation carries evidence for one KIS safety signal. KRX VI's
// RegistrationAckAt attests to the subscription only. The gateway verifies
// the candidate separately.
type EntryConfirmation struct {
	RegistrationAckAt    int64  `json:"registration_ack_at,omitempty"`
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
