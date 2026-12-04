package marketdata

import (
	"encoding/json"
	"time"
)

const KRXVIWaitingForSnapshot = "waiting_for_vi_snapshot"

// EntrySocket identifies the session that supplied a particular safety signal.
type EntrySocket struct {
	Generation     uint64 `json:"generation"`
	BusinessDate   string `json:"business_date"`
	Connected      bool   `json:"connected"`
	LastReceivedAt int64  `json:"last_received_at"`
}

func (s *EntrySocket) Current(date string, now time.Time) bool {
	return s != nil && s.Connected && s.Generation > 0 && s.BusinessDate == date &&
		s.LastReceivedAt > 0 && s.LastReceivedAt <= now.UnixMilli() &&
		now.UnixMilli()-s.LastReceivedAt <= (90*time.Second).Milliseconds()
}

// EntryConfirmation carries evidence for one KIS safety signal. KRX VI's
// RegistrationAckAt attests to the subscription only. The gateway verifies
// the candidate separately.
type EntryConfirmation struct {
	Socket               *EntrySocket `json:"socket,omitempty"`
	RegistrationAckAt    int64        `json:"registration_ack_at,omitempty"`
	RegistrationRevision uint64       `json:"registration_revision,omitempty"`
	State                string       `json:"state"`
	LastConfirmedAt      int64        `json:"last_confirmed_at"`
	LastReceivedAt       int64        `json:"last_received_at"`
	Measured             bool         `json:"measured"`
	Reason               string       `json:"reason"`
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
