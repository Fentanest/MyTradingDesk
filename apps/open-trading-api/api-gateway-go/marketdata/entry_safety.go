package marketdata

import "encoding/json"

// EntryConfirmation distinguishes received data from the separately reviewed live
// measurement gate. A subscription ACK never confirms a market safety signal.
type EntryConfirmation struct {
	State           string `json:"state"`
	LastConfirmedAt int64  `json:"last_confirmed_at"`
	LastReceivedAt  int64  `json:"last_received_at"`
	Measured        bool   `json:"measured"`
	Reason          string `json:"reason"`
}

type EntrySafety struct {
	Provider       string                       `json:"provider"`
	Connected      bool                         `json:"connected"`
	LastReceivedAt int64                        `json:"last_received_at"`
	ObservedAt     int64                        `json:"observed_at"`
	BusinessDate   string                       `json:"business_date"`
	VI             map[string]EntryConfirmation `json:"vi"`
	Markets        map[string]EntryConfirmation `json:"markets"`
}

func ParseEntrySafety(status map[string]string) EntrySafety {
	var out EntrySafety
	if json.Unmarshal([]byte(status["entry_safety"]), &out) != nil {
		return EntrySafety{}
	}
	return out
}
