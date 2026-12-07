package handlers

// CALIMP-P3-F1: freeze the complete pre-2026 WTS publication, including the
// official rows absent from the old ledger snapshot. Never reconstruct proof.
import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

const wtsFrozenFile = "wts-calendar-history-frozen-20261019.json"
const wtsFrozenSHA256 = "1114e5a1e590fc97493699e1fa995c6dbf44b44d6da4e520678fbe4bc16f3419"

type wtsFrozenHistory struct {
	SchemaVersion  int      `json:"schema_version"`
	Cutoff         string   `json:"cutoff"`
	ContractSHA256 string   `json:"contract_sha256"`
	Entries        []wtsDay `json:"entries"`
}

func loadWTSFrozen(c slotContract) (wtsFrozenHistory, os.FileInfo, error) {
	var d wtsFrozenHistory
	path := filepath.Join(slotContractDir(), wtsFrozenFile)
	before, err := os.Stat(path)
	if err != nil {
		return d, nil, err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return d, nil, err
	}
	after, err := os.Stat(path)
	if err != nil || !sameWTSFile(before, after) || calendarHash(raw) != wtsFrozenSHA256 {
		return d, nil, fmt.Errorf("wts_frozen_sha256")
	}
	if err := json.Unmarshal(raw, &d); err != nil {
		return d, nil, err
	}
	if d.SchemaVersion != 1 || d.Cutoff != wtsHistoryCutoff || d.ContractSHA256 != c.hash {
		return d, nil, fmt.Errorf("wts_frozen_contract")
	}
	return d, after, nil
}

func wtsFrozenRows(d wtsFrozenHistory) map[[3]string]wtsDay {
	rows := make(map[[3]string]wtsDay, len(d.Entries))
	for _, row := range d.Entries {
		e := row.Entry
		rows[[3]string{e.Market, e.Venue, e.Date}] = row
	}
	return rows
}
